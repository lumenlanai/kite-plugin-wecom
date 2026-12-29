package wecom

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lumenlanai/kite/pluginsdk/server"
)

const (
	pluginName     = "wecom"
	pluginVersion  = "1.0.0"
	toolSend       = "send_message"
	toolTest       = "test_webhook"
	requestTimeout = 10 * time.Second
	maxResponse    = 64 << 10
	maxWebhookURL  = 4096
	testMessage    = "Kite connection test: this is a read-only test message; no action is needed."

	wecomWebhookPath = "/cgi-bin/webhook/send"
	sendSchema       = `{"type":"object","properties":{"title":{"type":"string","maxLength":200},"body":{"type":"string","minLength":1,"maxLength":4000},"deepLink":{"type":"string","maxLength":2048}},"required":["body"],"additionalProperties":false}`
	testSchema       = `{"type":"object","properties":{},"additionalProperties":false}`
)

var allowedHosts = map[string]bool{
	"qyapi.weixin.qq.com": true,
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
}

var errRedirect = errors.New("redirects are not allowed")

type doer interface {
	Do(*http.Request) (*http.Response, error)
}

type plugin struct {
	client doer
	now    func() time.Time
}

// New returns the production WeCom group-bot plugin server.
func New() (*server.Server, error) {
	return newServer(newHTTPClient(), time.Now)
}

func newServer(client doer, now func() time.Time) (*server.Server, error) {
	if client == nil {
		client = newHTTPClient()
	}
	if now == nil {
		now = time.Now
	}
	p := plugin{client: client, now: now}
	return server.New(pluginName, pluginVersion, []server.Tool{
		{
			Name:        toolSend,
			Description: "Send a notification or message to the connected WeCom group bot",
			InputSchema: json.RawMessage(sendSchema),
			Call:        p.handle,
		},
		{
			Name:        toolTest,
			Description: "Send a read-only test message to the connected WeCom group bot",
			InputSchema: json.RawMessage(testSchema),
			Call:        p.handle,
		},
	})
}

func newHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialPublic,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: requestTimeout,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errRedirect
		},
	}
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, addr := range addresses {
		ip, ok := netip.AddrFromSlice(addr.IP)
		if !ok || !publicIP(ip.Unmap()) {
			lastErr = errors.New("blocked address")
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no address available")
	}
	return nil, lastErr
}

func publicIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

type message struct {
	Title    string
	Body     string
	DeepLink string
}

type credentials struct {
	url    []byte
	secret []byte
}

func (c *credentials) clear() {
	clear(c.url)
	clear(c.secret)
}

type webhookTarget struct {
	url       string
	sensitive [][]byte
}

type deliveryError struct {
	summary string
}

func (e *deliveryError) Error() string { return e.summary }

func clearBytesList(list [][]byte) {
	for _, item := range list {
		clear(item)
	}
}

func (p plugin) handle(ctx context.Context, call server.Call) (server.Result, error) {
	var msg message
	switch call.Name {
	case toolSend:
		var ok bool
		msg, ok = parseSendArgs(call.Arguments)
		if !ok {
			return errorResult("mcp_input_invalid", ""), nil
		}
	case toolTest:
		if !isEmptyObject(call.Arguments) {
			return errorResult("mcp_input_invalid", ""), nil
		}
	default:
		return errorResult("mcp_input_invalid", ""), nil
	}

	creds, code, ok := readCredentials(call)
	if !ok {
		return errorResult(code, ""), nil
	}
	defer creds.clear()

	target, ok := validateWebhookURL(creds.url)
	if !ok {
		return errorResult("webhook_invalid_host", ""), nil
	}

	deepLink := ""
	if call.Name == toolSend {
		deepLink, ok = validateDeepLink(msg.DeepLink)
		if !ok {
			return errorResult("mcp_input_invalid", ""), nil
		}
	} else {
		msg = message{Body: testMessage}
	}

	sensitive := append([][]byte{}, target.sensitive...)
	sensitive = append(sensitive, creds.secret)
	defer clearBytesList(sensitive)
	if err := p.send(ctx, target.url, msg, deepLink, sensitive); err != nil {
		return errorResult("delivery_failed", err.summary), nil
	}
	return okResult(), nil
}

func parseSendArgs(raw json.RawMessage) (message, bool) {
	fields, ok := decodeObject(raw)
	if !ok {
		return message{}, false
	}
	for key := range fields {
		switch key {
		case "title", "body", "deepLink":
		default:
			return message{}, false
		}
	}
	bodyRaw, present := fields["body"]
	if !present {
		return message{}, false
	}
	body, ok := decodeString(bodyRaw)
	if !ok || body == "" || utf8.RuneCountInString(body) > 4000 {
		return message{}, false
	}
	msg := message{Body: body}
	if rawTitle, present := fields["title"]; present {
		title, ok := decodeString(rawTitle)
		if !ok || utf8.RuneCountInString(title) > 200 {
			return message{}, false
		}
		msg.Title = title
	}
	if rawLink, present := fields["deepLink"]; present {
		link, ok := decodeString(rawLink)
		if !ok || utf8.RuneCountInString(link) > 2048 {
			return message{}, false
		}
		msg.DeepLink = link
	}
	return msg, true
}

func decodeObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return nil, false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, false
	}
	return fields, true
}

func isEmptyObject(raw json.RawMessage) bool {
	fields, ok := decodeObject(raw)
	return ok && len(fields) == 0
}

func decodeString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func readCredentials(call server.Call) (credentials, string, bool) {
	raw, present := call.Meta[server.MetaCredentials]
	if !present || len(bytes.TrimSpace(raw)) == 0 {
		return credentials{}, "credentials_missing", false
	}
	var payload struct {
		WebhookURL string `json:"webhook_url"`
		Secret     string `json:"secret"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		clear(raw)
		return credentials{}, "ops_permission_denied", false
	}
	clear(raw)
	if payload.WebhookURL == "" {
		payload.Secret = ""
		return credentials{}, "credentials_missing", false
	}
	creds := credentials{url: []byte(payload.WebhookURL), secret: []byte(payload.Secret)}
	payload.WebhookURL = ""
	payload.Secret = ""
	return creds, "", true
}

func validateWebhookURL(raw []byte) (webhookTarget, bool) {
	if len(raw) == 0 || len(raw) > maxWebhookURL || !utf8.Valid(raw) {
		return webhookTarget{}, false
	}
	original := string(raw)
	if strings.TrimSpace(original) != original {
		return webhookTarget{}, false
	}
	for _, r := range original {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return webhookTarget{}, false
		}
	}
	u, err := url.Parse(original)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" || u.Fragment != "" {
		return webhookTarget{}, false
	}
	host := strings.ToLower(u.Hostname())
	if !allowedHosts[host] {
		return webhookTarget{}, false
	}
	if port := u.Port(); port != "" && port != "443" {
		return webhookTarget{}, false
	}
	hostPort := strings.ToLower(u.Host)
	if hostPort != host && hostPort != host+":443" {
		return webhookTarget{}, false
	}
	if u.EscapedPath() != u.Path {
		return webhookTarget{}, false
	}
	if !validWebhookPath(u.Path) {
		return webhookTarget{}, false
	}
	if u.RawQuery == "" || strings.Contains(u.RawQuery, "&") {
		return webhookTarget{}, false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 {
		return webhookTarget{}, false
	}
	keys, ok := query["key"]
	if !ok || len(keys) != 1 || !validQueryValue(keys[0]) {
		return webhookTarget{}, false
	}
	u.Scheme = "https"
	u.Host = host
	canonical := u.String()
	sensitive := [][]byte{[]byte(original), []byte(canonical), []byte(keys[0])}
	return webhookTarget{url: canonical, sensitive: sensitive}, true
}

func validQueryValue(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validWebhookPath(pathValue string) bool {
	if path.Clean(pathValue) != pathValue {
		return false
	}
	for _, segment := range strings.Split(pathValue, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return pathValue == wecomWebhookPath
}

func validateDeepLink(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	if !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return "", false
	}
	if strings.ContainsAny(raw, " \t\r\n\\\"'<>()") {
		return "", false
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return "", false
	}
	if queryHasApprovalToken(u.RawQuery) {
		return "", false
	}
	if u.Fragment != "" {
		fragmentQuery := u.Fragment
		if idx := strings.IndexByte(fragmentQuery, '?'); idx >= 0 {
			fragmentQuery = fragmentQuery[idx+1:]
		}
		if queryHasApprovalToken(fragmentQuery) {
			return "", false
		}
	}
	return u.String(), true
}

func queryHasApprovalToken(rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return true
	}
	normalizer := strings.NewReplacer("_", "", "-", "", ".", "")
	for key := range values {
		normalized := strings.ToLower(normalizer.Replace(key))
		if strings.Contains(normalized, "token") || strings.Contains(normalized, "approval") || strings.Contains(normalized, "confirm") {
			return true
		}
	}
	return false
}

func escapeMarkdown(value string) string {
	var b strings.Builder
	lineStart := true
	for _, r := range value {
		switch r {
		case '\\', '*', '_', '~', '`', '[', ']', '(', ')', '!', '|', '{', '}':
			b.WriteByte('\\')
			b.WriteRune(r)
			lineStart = false
		case '#', '-', '+':
			if lineStart {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
			lineStart = false
		case '<':
			b.WriteString("&lt;")
			lineStart = false
		case '>':
			b.WriteString("&gt;")
			lineStart = false
		case '&':
			b.WriteString("&amp;")
			lineStart = false
		case '@':
			b.WriteString("&#64;")
			lineStart = false
		case '\r':
		case '\n':
			b.WriteRune('\n')
			lineStart = true
		case '\t':
			b.WriteRune('\t')
		default:
			if !unicode.IsControl(r) {
				b.WriteRune(r)
				if r != ' ' {
					lineStart = false
				}
			}
		}
	}
	return b.String()
}

func composeMarkdown(title, body, deepLink string) string {
	var b strings.Builder
	if title != "" {
		b.WriteString("### ")
		b.WriteString(escapeMarkdown(title))
		b.WriteString("\n")
	}
	b.WriteString(escapeMarkdown(body))
	if deepLink != "" {
		b.WriteString("\n\n[查看详情](")
		b.WriteString(deepLink)
		b.WriteString(")")
	}
	return b.String()
}

func (p plugin) send(ctx context.Context, webhookURL string, msg message, deepLink string, sensitive [][]byte) *deliveryError {
	content := composeMarkdown(msg.Title, msg.Body, deepLink)
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]any{"content": content},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return &deliveryError{summary: "webhook delivery failed (request encoding failed)"}
	}
	return post(ctx, p.client, webhookURL, body, sensitive)
}

func post(ctx context.Context, client doer, webhookURL string, body []byte, sensitive [][]byte) *deliveryError {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return &deliveryError{summary: "webhook delivery failed (invalid request)"}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", pluginName+"/"+pluginVersion)
	response, err := client.Do(request)
	if err != nil {
		summary := "request failed"
		switch {
		case errors.Is(err, errRedirect):
			summary = "redirect refused"
		case errors.Is(err, context.DeadlineExceeded):
			summary = "request timed out"
		case errors.Is(err, context.Canceled):
			summary = "request canceled"
		default:
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				summary = "request timed out"
			}
		}
		return &deliveryError{summary: redactSummary(summary, sensitive)}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return &deliveryError{summary: fmt.Sprintf("webhook delivery failed (http_status=%d)", response.StatusCode)}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return &deliveryError{summary: "webhook delivery failed (response read failed)"}
	}
	if len(raw) > maxResponse {
		return &deliveryError{summary: "webhook delivery failed (response too large)"}
	}
	return checkResponse(raw, sensitive)
}

func checkResponse(raw []byte, sensitive [][]byte) *deliveryError {
	_ = sensitive
	var status struct {
		ErrCode *int `json:"errcode"`
	}
	if err := json.Unmarshal(raw, &status); err != nil || status.ErrCode == nil {
		return &deliveryError{summary: "webhook delivery failed (invalid response)"}
	}
	if *status.ErrCode != 0 {
		return &deliveryError{summary: fmt.Sprintf("webhook delivery failed (errcode=%d)", *status.ErrCode)}
	}
	return nil
}

func redactSummary(summary string, sensitive [][]byte) string {
	var cleaned strings.Builder
	for _, r := range summary {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			cleaned.WriteByte(' ')
			continue
		}
		cleaned.WriteRune(r)
	}
	out := strings.Join(strings.Fields(cleaned.String()), " ")
	for _, secret := range sensitive {
		if len(secret) == 0 {
			continue
		}
		token := string(secret)
		out = strings.ReplaceAll(out, token, "[redacted]")
		if escaped := url.QueryEscape(token); escaped != token {
			out = strings.ReplaceAll(out, escaped, "[redacted]")
		}
		if escaped := url.PathEscape(token); escaped != token {
			out = strings.ReplaceAll(out, escaped, "[redacted]")
		}
	}
	if utf8.RuneCountInString(out) > 240 {
		runes := []rune(out)
		out = string(runes[:240]) + "…"
	}
	if out == "" {
		out = "delivery failed"
	}
	return out
}

func errorResult(code, summary string) server.Result {
	detail := map[string]any{"code": code}
	if summary != "" {
		detail["message"] = summary
	}
	raw, _ := json.Marshal(detail)
	content, _ := json.Marshal(map[string]string{"type": "text", "text": string(raw)})
	return server.Result{
		Content:           []json.RawMessage{content},
		StructuredContent: detail,
		IsError:           true,
	}
}

func okResult() server.Result {
	detail := map[string]any{"ok": true}
	raw, _ := json.Marshal(detail)
	content, _ := json.Marshal(map[string]string{"type": "text", "text": string(raw)})
	return server.Result{
		Content:           []json.RawMessage{content},
		StructuredContent: detail,
	}
}
