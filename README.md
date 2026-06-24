# Notification Relay

一个轻量级的通知中继服务：接收调用方提交的通知请求，异步可靠地投递到预注册的目标端点（Webhook）。

架构设计、数据模型与技术取舍的完整说明见：
[`docs/superpowers/specs/2026-06-24-notification-relay-design.md`](docs/superpowers/specs/2026-06-24-notification-relay-design.md)

---

## 如何运行

```bash
RELAY_ADMIN_TOKEN=my-admin-secret \
RELAY_API_KEYS=key1,key2 \
go run ./cmd/relay
```

环境变量说明：

| 变量 | 必填 | 说明 |
|------|------|------|
| `RELAY_ADMIN_TOKEN` | **必填** | 管理员 Token，用于注册/管理目标端点 |
| `RELAY_API_KEYS` | 可选 | 调用方 API Key（逗号分隔），用于提交通知 |
| `RELAY_ADDR` | 可选 | 监听地址，默认 `:8080` |
| `RELAY_DB_PATH` | 可选 | SQLite 数据库路径，默认 `relay.db` |

其余配置（工作线程数、轮询间隔、重试参数等）均有默认值，详见 `internal/config/config.go`。

---

## API 示例

### 1. 注册目标端点（需 Admin Token）

```bash
curl -X POST http://localhost:8080/destinations \
  -H "X-Admin-Token: my-admin-secret" \
  -H "Content-Type: application/json" \
  -d '{
    "id": "vendor-webhook",
    "name": "Vendor Webhook",
    "url": "https://vendor.example.com/hooks/events",
    "method": "POST",
    "headers": {"Content-Type": "application/json"},
    "auth": "Bearer your-vendor-token",
    "timeout_ms": 10000,
    "max_retries": 8,
    "enabled": true
  }'
```

响应（201 Created）：

```json
{
  "id": "vendor-webhook",
  "name": "Vendor Webhook",
  "url": "https://vendor.example.com/hooks/events",
  "method": "POST",
  "headers": {"Content-Type": "application/json"},
  "auth": "***",
  "timeout_ms": 10000,
  "max_retries": 8,
  "enabled": true
}
```

> 注：`auth` 字段在读取时始终返回 `***`（已脱敏）。

### 2. 提交通知（需 API Key）

```bash
curl -X POST http://localhost:8080/notifications \
  -H "X-API-Key: key1" \
  -H "Content-Type: application/json" \
  -d '{
    "destination_id": "vendor-webhook",
    "body": {"event": "order.paid", "order_id": "123"},
    "headers": {"X-Request-ID": "req-abc"},
    "idempotency_key": "order-123-paid",
    "source": "billing",
    "event_type": "order.paid"
  }'
```

响应（202 Accepted）：

```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "status": "pending"
}
```

### 3. 查询通知状态（需 API Key）

```bash
curl http://localhost:8080/notifications/550e8400-e29b-41d4-a716-446655440000 \
  -H "X-API-Key: key1"
```

响应（200 OK）：

```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "destination_id": "vendor-webhook",
  "status": "succeeded",
  "attempts": 1,
  "max_retries": 8,
  "last_error": "",
  "last_status_code": 200,
  "source": "billing",
  "event_type": "order.paid"
}
```

状态值：`pending` → `succeeded` / `retrying` / `dead`

---

## 如何测试

```bash
go test ./...
```

---

## 可靠性语义

- **At-least-once 投递**：通知持久化到 SQLite 后立即返回 202，后台 Dispatcher 异步投递。
- **重试退避**：失败后按指数退避（可配置 base/factor/cap）重新投递，直至成功或达到 `max_retries` 上限。
- **死信**：超过重试次数或遇到不可重试错误（4xx 非 408/429）时，状态置为 `dead`，保留最后一次错误信息。
- **租约防重**：Dispatcher 通过租约机制防止多实例重复投递同一条通知。

## 安全边界

- **注册制**：只有预先注册的目标端点才能接收通知，不支持调用方传入任意 URL。
- **SSRF 防护**：注册目标 URL 时校验 DNS 解析结果，拒绝私有/回环/元数据地址。
- **双重鉴权**：管理操作使用 `X-Admin-Token`，通知提交使用 `X-API-Key`，权限严格隔离。
- **禁止重定向**：HTTP 客户端不跟随重定向，防止 SSRF 绕过。
- **凭证脱敏**：目标端点的 `auth` 字段在 API 响应中始终返回 `***`。
