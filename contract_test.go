package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lumenlanai/kite/pluginsdk/contract"
	"github.com/lumenlanai/kite/pluginsdk/manifest"
	"github.com/lumenlanai/kite/pluginsdk/server"
)

func TestMain(m *testing.M) {
	bin := filepath.Join("bin", "kite-plugin-wecom")
	if err := os.MkdirAll("bin", 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build plugin binary: %v\n%s", err, output)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func TestContract(t *testing.T) {
	checkCode := func(want string) func(t *testing.T, result json.RawMessage, err error) {
		return func(t *testing.T, result json.RawMessage, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			var reply struct {
				IsError           bool `json:"isError"`
				StructuredContent struct {
					Code string `json:"code"`
				} `json:"structuredContent"`
			}
			if err := json.Unmarshal(result, &reply); err != nil || !reply.IsError || reply.StructuredContent.Code != want {
				t.Fatalf("expected %s, got %s (%v)", want, result, err)
			}
		}
	}
	meta := func(credentials string) map[string]json.RawMessage {
		return map[string]json.RawMessage{server.MetaCredentials: json.RawMessage(credentials)}
	}
	contract.Run(t, contract.Options{
		Root: ".",
		Calls: []contract.Call{
			{
				Server: "wecom", Tool: "send_message", Arguments: json.RawMessage(`{"body":"hello"}`),
				Check: checkCode("credentials_missing"),
			},
			{
				Server: "wecom", Tool: "send_message", Arguments: json.RawMessage(`{"body":"hello"}`),
				Meta:  meta(`{"webhook_url":"https://evil.example/cgi-bin/webhook/send?key=abc"}`),
				Check: checkCode("webhook_invalid_host"),
			},
			{
				Server: "wecom", Tool: "send_message",
				Arguments: json.RawMessage(`{"body":"hello","deepLink":"http://insecure.example/trust"}`),
				Meta:      meta(`{"webhook_url":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"}`),
				Check:     checkCode("mcp_input_invalid"),
			},
			{
				Server: "wecom", Tool: "test_webhook", Arguments: json.RawMessage(`{"extra":true}`),
				Meta:  meta(`{"webhook_url":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"}`),
				Check: checkCode("mcp_input_invalid"),
			},
		},
	})
}

func TestManifestAndIcons(t *testing.T) {
	pluginJSON, err := os.ReadFile("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	mcpJSON, err := os.ReadFile("mcp.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(pluginJSON, mcpJSON)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "wecom" || m.Version != "1.0.0" || m.Protocol != "1.5" || m.ToolPrefix != "wecom" || m.Category != "other" {
		t.Fatalf("unexpected manifest header: %+v", m)
	}
	if !slices.Equal(m.Hosts, []string{"qyapi.weixin.qq.com"}) {
		t.Fatalf("hosts = %v", m.Hosts)
	}
	if m.Notify == nil || m.Notify.SendTool != "send_message" || m.Notify.TestTool != "test_webhook" ||
		!slices.Equal(m.Notify.Events, []string{"authz_pending", "delegation_done", "delegation_failed", "machine_offline"}) {
		t.Fatalf("unexpected notify section: %+v", m.Notify)
	}
	for _, name := range []string{"send_message", "test_webhook"} {
		tool := m.Tools[name]
		if tool.Risk != "write" || !tool.ConfirmWrite || tool.Server != "wecom" {
			t.Fatalf("tool %s has unexpected manifest entry: %+v", name, tool)
		}
	}
	if m.Connect == nil || m.Connect.Site.ID != "wecom" || len(m.Connect.Methods) != 1 {
		t.Fatalf("unexpected connect section: %+v", m.Connect)
	}
	method := m.Connect.Methods[0]
	if method.ID != "webhook_url" || method.CredentialType != "webhook_url" || method.Delivery.Mode != "handoff" {
		t.Fatalf("unexpected connect method: %+v", method)
	}
	if len(method.Fields) != 1 || method.Fields[0].Key != "webhook_url" || method.Fields[0].VaultField != "webhook_url" {
		t.Fatalf("method fields = %+v", method.Fields)
	}
	if len(m.Servers) != 1 || m.Servers["wecom"].Type != "stdio" || m.Servers["wecom"].Command != "./bin/kite-plugin-wecom" {
		t.Fatalf("mcp servers = %+v", m.Servers)
	}
	var raw map[string]any
	if err := json.Unmarshal(pluginJSON, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["author"].(map[string]any)["name"] != "Lumenlan" || raw["license"] != "Apache-2.0" ||
		raw["repository"] != "https://github.com/lumenlanai/kite-plugin-wecom" {
		t.Fatalf("unexpected root metadata: %s", pluginJSON)
	}
	if !strings.Contains(string(pluginJSON), `"protocol": "1.5"`) {
		t.Fatal("plugin.json is not protocol 1.5")
	}

	svg, err := os.ReadFile("assets/icon.svg")
	if err != nil {
		t.Fatal(err)
	}
	png, err := os.ReadFile("assets/icon.png")
	if err != nil {
		t.Fatal(err)
	}
	icon, ok := manifest.SelectIcon(map[string][]byte{"assets/icon.svg": svg, "assets/icon.png": png})
	if !ok || icon.Type != "image/svg+xml" || len(icon.Body) == 0 {
		t.Fatalf("SVG icon failed validation: ok=%v type=%s", ok, icon.Type)
	}
	pngIcon, ok := manifest.SelectIcon(map[string][]byte{"assets/icon.png": png})
	if !ok || pngIcon.Type != "image/png" || len(pngIcon.Body) == 0 {
		t.Fatalf("PNG icon failed validation: ok=%v type=%s", ok, pngIcon.Type)
	}
}
