# WeCom group bot for Kite

[简体中文](README.zh-CN.md)

Send Kite notifications and messages to a WeCom group bot webhook. The plugin is
a local `stdio` MCP plugin using protocol `1.5` and `handoff` credentials.

## Connection

Connect the plugin in Kite with the **Webhook URL** of a WeCom group bot. The
URL must be HTTPS on `qyapi.weixin.qq.com` under `/cgi-bin/webhook/send`,
including the bot `key` query parameter. User information, non-default ports,
other hosts, malformed paths and redirects are rejected with
`webhook_invalid_host` or `delivery_failed`.

## Tools

- `wecom_send_message` — sends `body` (required, 1–4000 characters) with
  optional `title` (up to 200 characters) and `deepLink` (up to 2048
  characters) as a `markdown` message. When `deepLink` is a valid HTTPS Kite
  console URL, the message appends a single read-only console link. Extra fields
  such as system event keys are rejected (`mcp_input_invalid`).
- `wecom_test_webhook` — sends one read-only test message with the current
  connection and verifies that WeCom accepts it. It takes no arguments.

Both tools are declared as `risk: "write"` with `confirmWrite: true`, and the
plugin supports these notification events: `authz_pending`, `delegation_done`,
`delegation_failed` and `machine_offline`.

## Safety

Group messages never contain approval buttons or callback actions. High-risk
operations must return to the Kite console and be verified and confirmed there;
never induce approvals in a group chat. Titles and bodies are escaped for
Markdown, link and `@all` injections. `deepLink` accepts only `https://` and
rejects one-time approval token query parameters (`approvalToken`,
`confirmToken`, `oneTimeToken`, and similar aliases). HTTP requests use a
10-second timeout, reject redirects and never follow private or loopback
addresses.

WeCom delivery succeeds only when the webhook returns HTTP 200 JSON with
`errcode == 0`. Error summaries are redacted so webhook keys never appear in
responses or logs.

## Build and verify

```sh
make package
go test -count=1 ./...
go vet ./...
go run ./cmd/release build -dist dist
```
