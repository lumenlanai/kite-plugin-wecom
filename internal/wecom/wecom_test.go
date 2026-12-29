package wecom

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/lumenlanai/kite/pluginsdk/server"
)

var testNow = time.Unix(1_700_000_000, 0).UTC()

type capturedRequest struct {
	method      string
	url         string
	contentType string
	body        []byte
}

type fakeDoer struct {
	calls  []capturedRequest
	status int
	body   string
	err    error
}

func (f *fakeDoer) Do(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	f.calls = append(f.calls, capturedRequest{
		method:      req.Method,
		url:         req.URL.String(),
		contentType: req.Header.Get("Content-Type"),
		body:        body,
	})
	if f.err != nil {
		return nil, f.err
	}
	status := f.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(f.body)),
		Request:    req,
	}, nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type toolReply struct {
	IsError           bool           `json:"isError"`
	StructuredContent map[string]any `json:"structuredContent"`
	Content           []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	raw string
}

func contentText(reply toolReply) string {
	var b strings.Builder
	for _, part := range reply.Content {
		b.WriteString(part.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func structuredText(t *testing.T, reply toolReply) string {
	t.Helper()
	raw, err := json.Marshal(reply.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func requireNoTextInChannels(t *testing.T, reply toolReply, forbidden ...string) {
	t.Helper()
	content := contentText(reply)
	structured := structuredText(t, reply)
	for _, text := range forbidden {
		if strings.Contains(content, text) || strings.Contains(structured, text) || strings.Contains(reply.raw, text) {
			t.Fatalf("result channels contain %q: %s", text, reply.raw)
		}
	}
}

func credentialsMeta(webhookURL, secret string) map[string]json.RawMessage {
	payload := map[string]string{"webhook_url": webhookURL}
	if secret != "" {
		payload["secret"] = secret
	}
	raw, _ := json.Marshal(payload)
	return map[string]json.RawMessage{server.MetaCredentials: raw}
}

func invoke(t *testing.T, srv *server.Server, tool, arguments string, meta map[string]json.RawMessage) toolReply {
	t.Helper()
	params := map[string]any{"name": tool, "arguments": json.RawMessage(arguments)}
	if meta != nil {
		params["_meta"] = meta
	}
	request, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  params,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := srv.Handle(context.Background(), request)
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  any             `json:"error"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatalf("decode response: %v: %s", err, raw)
	}
	if len(response.Result) == 0 {
		t.Fatalf("rpc returned an error: %s", raw)
	}
	var reply toolReply
	if err := json.Unmarshal(response.Result, &reply); err != nil {
		t.Fatalf("decode result: %v: %s", err, response.Result)
	}
	reply.raw = string(raw)
	return reply
}

func errorCode(reply toolReply) string {
	code, _ := reply.StructuredContent["code"].(string)
	return code
}

func errorMessage(reply toolReply) string {
	message, _ := reply.StructuredContent["message"].(string)
	return message
}

func requireOK(t *testing.T, reply toolReply) {
	t.Helper()
	if reply.IsError || reply.StructuredContent["ok"] != true {
		t.Fatalf("expected success, got %s", reply.raw)
	}
}

func requireError(t *testing.T, reply toolReply, code string) {
	t.Helper()
	if !reply.IsError || errorCode(reply) != code {
		t.Fatalf("expected error %q, got %s", code, reply.raw)
	}
}

func decodeBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode request body: %v: %s", err, body)
	}
	return payload
}

func markdownContent(t *testing.T, payload map[string]any) string {
	t.Helper()
	markdown, _ := payload["markdown"].(map[string]any)
	content, _ := markdown["content"].(string)
	return content
}

func TestSendMessageWithAndWithoutDeepLink(t *testing.T) {
	const webhookURL = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc"
	cases := []struct {
		name     string
		deepLink string
	}{
		{"with_deep_link", "https://kiteapp.example.com/trust?section=pending"},
		{"without_deep_link", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDoer{body: `{"errcode":0,"errmsg":"ok"}`}
			srv, err := newServer(fake, func() time.Time { return testNow })
			if err != nil {
				t.Fatal(err)
			}
			args := map[string]any{
				"title": "Alert [approve](https://evil.example) @all",
				"body":  "Line 1\n[click](https://evil.example)\n@all <at id=all></at> & *bold*",
			}
			if tc.deepLink != "" {
				args["deepLink"] = tc.deepLink
			}
			rawArgs, _ := json.Marshal(args)
			reply := invoke(t, srv, toolSend, string(rawArgs), credentialsMeta(webhookURL, ""))
			requireOK(t, reply)
			if len(fake.calls) != 1 {
				t.Fatalf("requests = %d, want 1", len(fake.calls))
			}
			call := fake.calls[0]
			if call.method != http.MethodPost || call.url != webhookURL || call.contentType != "application/json" {
				t.Fatalf("unexpected request: %+v", call)
			}
			rawBody := string(call.body)
			for _, forbidden := range []string{`@all`, `<at`, `](https://evil.example)`, `"callback"`, `"value"`, `"confirm"`, "前往控制台"} {
				if strings.Contains(rawBody, forbidden) {
					t.Fatalf("request body contains %q: %s", forbidden, rawBody)
				}
			}
			payload := decodeBody(t, call.body)
			if payload["msgtype"] != "markdown" {
				t.Fatalf("msgtype = %v", payload["msgtype"])
			}
			content := markdownContent(t, payload)
			for _, want := range []string{`### Alert \[approve\]\(https://evil.example\) &#64;all`, "&#64;all", "&lt;at", `\[click\]`, "&amp;"} {
				if !strings.Contains(content, want) {
					t.Fatalf("markdown content lacking %q: %q", want, content)
				}
			}
			if tc.deepLink != "" {
				wantLink := "[查看详情](" + tc.deepLink + ")"
				if !strings.Contains(content, wantLink) {
					t.Fatalf("markdown content lacks read-only link %q: %q", wantLink, content)
				}
				if strings.Count(content, "查看详情") != 1 {
					t.Fatalf("expected exactly one read-only link: %q", content)
				}
			} else if strings.Contains(content, "查看详情") || strings.Contains(content, "](http") {
				t.Fatalf("unlinked message contains a link: %q", content)
			}
		})
	}
}

func TestTestWebhookIsReadOnly(t *testing.T) {
	const webhookURL = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc"
	fake := &fakeDoer{body: `{"errcode":0,"errmsg":"ok"}`}
	srv, err := newServer(fake, func() time.Time { return testNow })
	if err != nil {
		t.Fatal(err)
	}
	reply := invoke(t, srv, toolTest, `{}`, credentialsMeta(webhookURL, ""))
	requireOK(t, reply)
	if len(fake.calls) != 1 {
		t.Fatalf("requests = %d, want 1", len(fake.calls))
	}
	rawBody := string(fake.calls[0].body)
	payload := decodeBody(t, fake.calls[0].body)
	if payload["msgtype"] != "markdown" {
		t.Fatalf("msgtype = %v", payload["msgtype"])
	}
	content := markdownContent(t, payload)
	if !strings.Contains(content, "read-only test message") {
		t.Fatalf("test message content = %q", content)
	}
	for _, forbidden := range []string{"前往控制台", "查看详情", "http", `"callback"`, `"value"`, `"singleTitle"`, "approvalToken", "confirmToken"} {
		if strings.Contains(rawBody, forbidden) {
			t.Fatalf("test webhook contains %q: %s", forbidden, rawBody)
		}
	}
}

func TestWebhookURLValidation(t *testing.T) {
	valid := []string{
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com:443/cgi-bin/webhook/send?key=wecom-key-abc",
	}
	invalid := []string{
		"http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"ftp://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://evil.example.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com.evil.example.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://user:pass@qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com:8443/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=%20",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=one&key=two",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc&foo=bar",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?KEY=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=%zz",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send/?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send/extra?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/./send?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/other?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send/../other?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/%73end?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc#fragment",
		" https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom key",
	}
	for _, webhookURL := range valid {
		fake := &fakeDoer{body: `{"errcode":0,"errmsg":"ok"}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, credentialsMeta(webhookURL, ""))
		requireOK(t, reply)
		if len(fake.calls) != 1 {
			t.Fatalf("%s: requests = %d, want 1", webhookURL, len(fake.calls))
		}
	}
	for _, webhookURL := range invalid {
		fake := &fakeDoer{body: `{"errcode":0,"errmsg":"ok"}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, credentialsMeta(webhookURL, ""))
		requireError(t, reply, "webhook_invalid_host")
		if len(fake.calls) != 0 {
			t.Fatalf("%s: invalid URL reached upstream (%d requests)", webhookURL, len(fake.calls))
		}
	}
}

func TestDeepLinkValidation(t *testing.T) {
	validLink := "https://kiteapp.example.com/trust?section=pending"
	fake := &fakeDoer{body: `{"errcode":0,"errmsg":"ok"}`}
	srv, _ := newServer(fake, func() time.Time { return testNow })
	args, _ := json.Marshal(map[string]string{"body": "hello", "deepLink": validLink})
	reply := invoke(t, srv, toolSend, string(args), credentialsMeta("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc", ""))
	requireOK(t, reply)
	if len(fake.calls) != 1 || !strings.Contains(string(fake.calls[0].body), validLink) {
		t.Fatalf("valid deep link was not sent: %s", fake.calls)
	}

	invalidLinks := []string{
		"http://kiteapp.example.com/trust",
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"/trust?section=pending",
		"https://kiteapp.example.com/trust?approvalToken=secret",
		"https://kiteapp.example.com/trust?confirmToken=secret",
		"https://kiteapp.example.com/trust?oneTimeToken=secret",
		"https://kiteapp.example.com/trust?one_time_token=secret",
		"https://kiteapp.example.com/trust?token=secret",
		"https://kiteapp.example.com/trust#approvalToken=secret",
		"https://user:pass@kiteapp.example.com/trust",
		"https://kiteapp.example.com/trust?section=a b",
		"https://",
	}
	for _, link := range invalidLinks {
		fake := &fakeDoer{body: `{"errcode":0,"errmsg":"ok"}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		args, _ := json.Marshal(map[string]string{"body": "hello", "deepLink": link})
		reply := invoke(t, srv, toolSend, string(args), credentialsMeta("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc", ""))
		requireError(t, reply, "mcp_input_invalid")
		if len(fake.calls) != 0 {
			t.Fatalf("%q: invalid deepLink reached upstream", link)
		}
	}
}

func TestHTTP200BusinessCodeStrict(t *testing.T) {
	const upstreamText = "UPSTREAM_FREE_TEXT_SAMPLE receipt for SAMPLE_ONLY"
	cases := []struct {
		name       string
		status     int
		body       string
		wantOK     bool
		wantDetail string
	}{
		{"ok_zero", http.StatusOK, `{"errcode":0,"errmsg":"ok"}`, true, ""},
		{"nonzero_errcode", http.StatusOK, `{"errcode":93000,"errmsg":"` + upstreamText + `"}`, false, "errcode=93000"},
		{"missing_errcode", http.StatusOK, `{}`, false, "invalid response"},
		{"null_errcode", http.StatusOK, `{"errcode":null,"errmsg":"` + upstreamText + `"}`, false, "invalid response"},
		{"invalid_json", http.StatusOK, upstreamText, false, "invalid response"},
		{"wrong_type", http.StatusOK, `{"errcode":"0","errmsg":"` + upstreamText + `"}`, false, "invalid response"},
		{"http_500", http.StatusInternalServerError, upstreamText, false, "http_status=500"},
		{"http_302", http.StatusFound, upstreamText, false, "http_status=302"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDoer{status: tc.status, body: tc.body}
			srv, _ := newServer(fake, func() time.Time { return testNow })
			reply := invoke(t, srv, toolSend, `{"body":"hello"}`, credentialsMeta("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc", ""))
			if tc.wantOK {
				requireOK(t, reply)
				return
			}
			requireError(t, reply, "delivery_failed")
			if !strings.Contains(strings.ToLower(errorMessage(reply)), strings.ToLower(tc.wantDetail)) {
				t.Fatalf("summary = %q, want it to mention %q", errorMessage(reply), tc.wantDetail)
			}
			requireNoTextInChannels(t, reply, upstreamText, "receipt for", "SAMPLE_ONLY")
		})
	}
}

func TestRedirectRefusedByProductionClient(t *testing.T) {
	client := newHTTPClient()
	if client.Timeout != requestTimeout {
		t.Fatalf("timeout = %s, want %s", client.Timeout, requestTimeout)
	}
	if client.CheckRedirect == nil {
		t.Fatal("production client has no CheckRedirect")
	}
	var calls int
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=other"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})
	srv, err := newServer(client, func() time.Time { return testNow })
	if err != nil {
		t.Fatal(err)
	}
	reply := invoke(t, srv, toolSend, `{"body":"hello"}`, credentialsMeta("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc", ""))
	requireError(t, reply, "delivery_failed")
	if calls != 1 {
		t.Fatalf("redirect target was followed: requests = %d, want 1", calls)
	}
	if !strings.Contains(errorMessage(reply), "redirect refused") {
		t.Fatalf("summary = %q, want redirect refused", errorMessage(reply))
	}
	if err := client.CheckRedirect(nil, nil); !errors.Is(err, errRedirect) {
		t.Fatalf("CheckRedirect error = %v, want errRedirect", err)
	}
	if publicIP(netip.MustParseAddr("127.0.0.1")) || publicIP(netip.MustParseAddr("10.0.0.1")) ||
		publicIP(netip.MustParseAddr("169.254.169.254")) || publicIP(netip.MustParseAddr("::1")) {
		t.Fatal("private or loopback IP was allowed")
	}
	if !publicIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public IP was blocked")
	}
}

func TestCredentialsErrorsAndRedaction(t *testing.T) {
	t.Run("credentials_missing", func(t *testing.T) {
		fake := &fakeDoer{body: `{"errcode":0}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, nil)
		requireError(t, reply, "credentials_missing")
		if len(fake.calls) != 0 {
			t.Fatal("request was sent without credentials")
		}
	})
	t.Run("credentials_empty", func(t *testing.T) {
		fake := &fakeDoer{body: `{"errcode":0}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, map[string]json.RawMessage{server.MetaCredentials: json.RawMessage(`{}`)})
		requireError(t, reply, "credentials_missing")
	})
	t.Run("credentials_malformed", func(t *testing.T) {
		fake := &fakeDoer{body: `{"errcode":0}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, map[string]json.RawMessage{server.MetaCredentials: json.RawMessage(`[]`)})
		requireError(t, reply, "ops_permission_denied")
	})
	t.Run("upstream_free_text_never_echoed", func(t *testing.T) {
		const (
			keyValue    = "wecom-key-abc"
			webhook     = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + keyValue
			upstreamMsg = "UPSTREAM_FREE_TEXT_SAMPLE receipt for SAMPLE_ONLY"
			upstream    = `{"errcode":93000,"errmsg":"` + upstreamMsg + ` key ` + keyValue + ` at ` + webhook + `"}`
		)
		fake := &fakeDoer{body: upstream}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, credentialsMeta(webhook, "SECRET123"))
		requireError(t, reply, "delivery_failed")
		requireNoTextInChannels(t, reply, keyValue, "SECRET123", webhook, "UPSTREAM_FREE_TEXT_SAMPLE", "receipt for", "SAMPLE_ONLY")
		if got := errorMessage(reply); got != "webhook delivery failed (errcode=93000)" {
			t.Fatalf("summary = %q, want fixed local summary", got)
		}
	})
	t.Run("network_error_redacted", func(t *testing.T) {
		const (
			keyValue = "wecom-key-abc"
			webhook  = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + keyValue
		)
		fake := &fakeDoer{err: errors.New("post " + webhook + " failed with SECRET123")}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, `{"body":"hello"}`, credentialsMeta(webhook, "SECRET123"))
		requireError(t, reply, "delivery_failed")
		for _, forbidden := range []string{keyValue, "SECRET123", webhook} {
			if strings.Contains(reply.raw, forbidden) {
				t.Fatalf("response leaked %q: %s", forbidden, reply.raw)
			}
		}
		if errorMessage(reply) != "request failed" {
			t.Fatalf("summary = %q, want request failed", errorMessage(reply))
		}
	})
}

func TestInputValidation(t *testing.T) {
	longBody, _ := json.Marshal(map[string]string{"body": strings.Repeat("a", 4001)})
	longTitle, _ := json.Marshal(map[string]string{"body": "hello", "title": strings.Repeat("t", 201)})
	longLink, _ := json.Marshal(map[string]string{"body": "hello", "deepLink": "https://kiteapp.example.com/" + strings.Repeat("a", 2040)})
	invalidSendArgs := []string{
		`{}`,
		`{"body":""}`,
		`{"body":null}`,
		`{"body":123}`,
		`{"body":"hello","event":"authz_pending"}`,
		`{"body":"hello","extra":1}`,
		`{"body":"hello","title":null}`,
		`{"body":"hello","deepLink":null}`,
		string(longBody),
		string(longTitle),
		string(longLink),
	}
	for _, arguments := range invalidSendArgs {
		fake := &fakeDoer{body: `{"errcode":0}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolSend, arguments, credentialsMeta("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc", ""))
		requireError(t, reply, "mcp_input_invalid")
		if len(fake.calls) != 0 {
			t.Fatalf("invalid arguments reached upstream: %s", arguments)
		}
	}
	for _, arguments := range []string{`{"x":1}`, `{"body":"x"}`, `{"event":"authz_pending"}`} {
		fake := &fakeDoer{body: `{"errcode":0}`}
		srv, _ := newServer(fake, func() time.Time { return testNow })
		reply := invoke(t, srv, toolTest, arguments, credentialsMeta("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key-abc", ""))
		requireError(t, reply, "mcp_input_invalid")
		if len(fake.calls) != 0 {
			t.Fatalf("test_webhook accepted arguments: %s", arguments)
		}
	}
}

func TestToolSchemasAndServerInfo(t *testing.T) {
	srv, err := newServer(&fakeDoer{body: `{"errcode":0}`}, func() time.Time { return testNow })
	if err != nil {
		t.Fatal(err)
	}
	raw := srv.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	var initialized struct {
		Result struct {
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &initialized); err != nil || initialized.Result.ServerInfo.Name != pluginName ||
		initialized.Result.ServerInfo.Version != pluginVersion {
		t.Fatalf("initialize response = %s (%v)", raw, err)
	}
	raw = srv.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	var listed struct {
		Result struct {
			Tools []struct {
				Name        string          `json:"name"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Result.Tools) != 2 {
		t.Fatalf("tools = %d, want 2", len(listed.Result.Tools))
	}
	want := map[string]string{toolSend: sendSchema, toolTest: testSchema}
	for _, tool := range listed.Result.Tools {
		var got, expected any
		if err := json.Unmarshal(tool.InputSchema, &got); err != nil {
			t.Fatalf("%s schema: %v", tool.Name, err)
		}
		if err := json.Unmarshal([]byte(want[tool.Name]), &expected); err != nil {
			t.Fatal(err)
		}
		gotRaw, _ := json.Marshal(got)
		expectedRaw, _ := json.Marshal(expected)
		if string(gotRaw) != string(expectedRaw) {
			t.Fatalf("%s schema = %s, want %s", tool.Name, gotRaw, expectedRaw)
		}
	}
}
