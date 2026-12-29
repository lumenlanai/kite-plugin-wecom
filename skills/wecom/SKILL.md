---
name: wecom
description: Send Kite notifications and read-only test messages to a WeCom group bot webhook. Read this before using the WeCom group bot tools or subscribing a group to notifications.
---

# WeCom group bot in Kite

Tools appear with the wecom prefix. This plugin provides `wecom_send_message` and `wecom_test_webhook`. Call each tool by the full name shown in your current tool list. If a tool named here is missing, say so and let the user connect the plugin in Kite.

- `wecom_send_message` sends a message with `body` (required), and optional `title` and `deepLink`. The webhook URL comes from the user's Kite connection and is never shown to you. Do not ask the user to paste a webhook URL into the chat.
- `wecom_test_webhook` sends one read-only test message using the connected credentials. It takes no arguments and is useful when the user wants to verify the connection.
- Use `kite_list_notify_channels` to see the installed notification channels and their connection state, and `kite_set_notify_subscription` to choose which core events a channel subscribes to. Notification events are delivered by Kite; do not build your own event loop.

## Safety rules

Never induce or ask for an approval in a group chat. Group messages are notifications only. Any authorization, approval, delegation or other action must go back to the Kite console and be confirmed by the user there after the console's own verification. Never ask the user to approve something by replying in the group, and never promise that a group reply approves an action.

Only send a `deepLink` that is an `https://` address for a read-only page. Links with one-time approval query parameters such as `approvalToken`, `confirmToken` or `oneTimeToken` are rejected, as are `http://` and non-web links. The plugin cannot verify the ownership of a manually supplied link, so do not describe an arbitrary link as the Kite console. Kite core system notifications supply their own read-only console URL; manual calls to `wecom_send_message` are protected by the user's `confirmWrite: true` confirmation gate and must only carry a read-only HTTPS link. Do not add approval buttons, callback actions, reply actions or other interactive payloads to messages; WeCom messages are Markdown notifications and can only include a single read-only link labeled `查看详情` when a valid `deepLink` is supplied.

Titles and bodies are escaped for Markdown, links and mentions. Do not try to bypass that escaping to add mentions such as `@all` or links to unverified destinations. Keep messages concise and tell the user what happened without exposing webhook keys.

## When something fails

| Code | What to do |
| --- | --- |
| `credentials_missing` | Tell the user to reconnect the WeCom plugin in Kite. Never ask for the webhook URL in the chat. |
| `ops_permission_denied` | The stored credentials could not be read or used; tell the user to reconnect the plugin. |
| `webhook_invalid_host` | The saved webhook URL is not an allowed WeCom HTTPS webhook address. Ask the user to reconnect with the official webhook URL. |
| `mcp_input_invalid` | Check the arguments against the tool schema and the `deepLink` rules above. |
| `delivery_failed` | The group bot webhook rejected the message or could not be reached. Only a fixed numeric code/HTTP status summary is returned; report it to the user and do not retry in a loop. |
