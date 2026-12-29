# 云鸢企业微信群机器人插件

[English](README.md)

向企业微信群机器人发送云鸢通知与消息。本插件是协议 `1.5` 的本地 `stdio` MCP
插件，凭据采用 `handoff` 方式交给插件。

## 连接方式

在云鸢中填写企业微信群机器人的 **Webhook 地址**。地址必须是
`qyapi.weixin.qq.com` 上的 HTTPS 地址，路径为 `/cgi-bin/webhook/send`，并带上
机器人的 `key` 查询参数。带用户信息、非默认端口、其它主机、异常路径和重定向都会
被拒绝，分别返回 `webhook_invalid_host` 或 `delivery_failed`。

## 工具

- `wecom_send_message`：以 `markdown` 消息发送 `body`（必填，1–4000 字符），
  可选 `title`（最多 200 字符）与 `deepLink`（最多 2048 字符）。当 `deepLink`
  是合法的 HTTPS 云鸢控制台链接时，消息末尾只附加一条只读控制台链接。额外字段
  （如系统事件键）会被拒绝并返回 `mcp_input_invalid`。
- `wecom_test_webhook`：使用当前连接发送一条只读测试消息，验证企业微信返回成功。
  该工具不接受参数。

两个工具均声明为 `risk: "write"`、`confirmWrite: true`。插件支持的事件为：
`authz_pending`、`delegation_done`、`delegation_failed`、`machine_offline`。

## 安全约束

群消息绝不包含审批按钮或回调动作。高危操作必须回到云鸢控制台，由用户本人核对并
确认；严禁在群里诱导审批。标题与正文会转义 Markdown、链接与 `@all` 注入。
`deepLink` 只接受 `https://`，并拒绝含一次性审批令牌的查询参数（`approvalToken`、
`confirmToken`、`oneTimeToken` 及其它别名）。HTTP 请求强制 10 秒超时，拒绝重定向，
并禁止连接私网或回环地址。

企业微信投递成功的条件是：Webhook 返回 HTTP 200 JSON 且 `errcode == 0`。错误摘要
会脱敏，响应与日志中都不会出现 Webhook key。

## 构建与验证

```sh
make package
go test -count=1 ./...
go vet ./...
go run ./cmd/release build -dist dist
```
