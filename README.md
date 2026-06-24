# Notification Relay

一个轻量级的通知中继服务：接收调用方提交的通知请求，异步可靠地投递到预注册的目标端点（Webhook）。

- 架构设计、数据模型与技术取舍的完整说明见：[`DESIGN.md`](DESIGN.md)
- AI 协作过程、方案取舍与关键决策见：[`AI使用说明.md`](AI使用说明.md)

> 运行、部署、测试统一通过 `make` 完成。`make help` 查看全部命令。

---

## 部署与运行

### 1. 配置环境变量

```bash
cp .env.example .env
# 编辑 .env，至少填写 RELAY_ADMIN_TOKEN
```

主要环境变量（其余均有默认值，详见 `.env.example`）：

| 变量 | 必填 | 说明 |
|------|------|------|
| `RELAY_ADMIN_TOKEN` | **必填** | 管理员 Token，用于注册/管理目标端点 |
| `RELAY_API_KEYS` | 可选 | 调用方 API Key（逗号分隔），用于提交通知 |
| `RELAY_ADDR` | 可选 | 监听地址，默认 `:8080` |
| `RELAY_DB_PATH` | 可选 | SQLite 数据库路径，默认 `relay.db` |
| `RELAY_ALLOW_PRIVATE_URLS` | 可选 | `true` 时允许注册 localhost/私有 IP，**仅本地开发**；生产保持关闭 |

### 2. 构建并启动（部署）

```bash
make build   # 编译到 bin/relay
make run     # 加载 .env 并启动 relay（默认监听 :8080）
```

`make run` 用于真实/生产环境：只启动 relay，投递目标应为可公网解析的 https 地址（SSRF 防护默认拒绝私有/回环/元数据地址）。启动后浏览器访问管理后台 `http://localhost:8080/admin`，首次会要求输入 `RELAY_ADMIN_TOKEN`（保存在浏览器 `localStorage`）。

### 3. 本地开发（含 Mock Vendors + Web UI）

一条命令拉起 mock vendors + relay + Web UI，并自动注册三个示例 destination：

```bash
make dev          # 保留现有 relay.db 数据
make dev-fresh    # 启动前清空 relay.db 与 logs/
make stop         # 停止（或在前台按 Ctrl+C）
```

`make dev` 会自动开启 `RELAY_ALLOW_PRIVATE_URLS`，否则 SSRF 防护会拒绝 `localhost` 目标。三个 mock vendor 模拟下游系统：

| 端口 | 系统 | Webhook 路径 |
|------|------|--------------|
| `:9001` | 广告系统 | `/webhook/ad-conversion` |
| `:9002` | CRM 系统 | `/webhook/contact-update` |
| `:9003` | 库存系统 | `/webhook/inventory-change` |

mock vendor 收到的请求写入 `logs/<destination-id>.jsonl`，并保留内存最近 100 条；可在管理后台「收到的请求」tab 实时查看完整 headers 与 body。

**管理后台 — 目标端点管理**

![Web UI — 目标端点管理](docs/webui.png)

**管理后台 — 收到的请求**

![Web UI — 收到的请求](docs/request_record.png)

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

> 注：`auth` 字段在读取时始终返回 `***`（已脱敏）。重复注册同一 `id` 返回 `409 Conflict`。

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

## 测试

### 单元 / 集成测试

```bash
make test     # 等价于 go test ./...
```

### 端到端 API 测试（`requests.http`）

项目根目录的 [`requests.http`](./requests.http) 是一套完整的端到端用例，覆盖：目标端点的注册/查询/更新/删除、向三个 mock vendor 提交通知、查询投递状态、幂等性验证、错误场景（未知 destination / 鉴权失败 / SSRF 防护）。

```bash
make dev                      # 先拉起本地环境（mock vendors + relay + 示例 destination）
httpyac requests.http --all   # 跑全套用例（需 npm install -g httpyac）
```

也可用 **VS Code REST Client** 或 **JetBrains HTTP Client** 打开 `requests.http` 逐条执行。

> `requests.http` 顶部的 `@adminToken` / `@apiKey` 默认使用 `.env.example` 中的示例值，与 `make dev` 加载的 `.env` 一致；若修改了 `.env`，记得同步顶部变量。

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
