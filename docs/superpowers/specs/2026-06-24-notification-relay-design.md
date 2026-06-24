# 内部通知投递服务（Notification Relay）设计文档

> 版本：v1 设计稿　日期：2026-06-24　语言/技术栈：Go

---

## 1. 问题理解

企业内部多个业务系统（注册引流、订阅付款、商品购买等）在关键事件发生时，需要调用**外部供应商的 HTTP(S) API** 进行通知（如通知广告系统、CRM、库存系统）。

不同供应商的 API 请求地址、Header、Body 格式各不相同；而业务系统：

- **不关心**外部 API 的返回值；
- 只要求通知请求能被**稳定、可靠地送达**。

每个业务系统各自实现一套"可靠投递"（持久化、重试、退避、死信）是重复劳动，也容易做错。因此抽出一个**内部通知投递服务**，统一承接"可靠送达"这一通用能力。

本文档的核心不在功能堆叠，而在于**清晰界定边界、明确可靠性语义、并有意识地控制复杂度与安全风险**。

---

## 2. 核心模型：注册制中继（Registered-Destination Relay）

本服务是一个**注册制中继**，区分两个维度：

| 维度 | 是否透传 | 说明 |
|---|---|---|
| **内容**（body） | 透传 | 本服务不理解、不转换业务负载，原样投递 |
| **目标**（投递到哪） | **不开放** | 业务方不能填任意 URL，只能引用**预先注册**的 `destination` |

这样既保留了"本服务不背负各供应商业务格式知识"的简洁性，又通过注册制把"投递目标"约束在已审核的供应商集合内，从接口层根除"开放代理 / SSRF"风险（见 §7 安全设计）。

两个核心概念：

- **Destination（投递目标）**：由运维/管理员**预先注册**的一条外部供应商连接配置——真实 URL、HTTP 方法、静态 Header、鉴权凭证、超时与重试默认值等。业务方只看得到 `destination_id`。
- **Notification（通知）**：业务方提交的一次投递请求，引用某个 `destination_id`，携带 body、可选动态 Header 与幂等键。

---

## 3. 系统边界（设计要求①）

### 3.1 本服务解决的问题

- 接收业务系统提交的通知请求，**持久化**，保证进程崩溃/重启不丢任务。
- **可靠投递**：失败重试 + 指数退避 + 抖动（jitter）。
- **失败分类**：区分"可重试"（5xx / 超时 / 网络错误 / 408 / 429）与"永久失败"（其余 4xx）。
- **幂等去重**：业务方可携带 `idempotency_key`，避免重复提交产生重复投递任务。
- **状态可查询**：业务方可查询某条通知的状态与尝试历史。
- **异步快速返回**：接收即落库返回 `202`，不让业务方阻塞等待外部响应。
- **投递目标治理**：维护 destination 注册表，集中存管供应商 URL 与凭证；业务方不接触这些敏感信息。

### 3.2 本服务明确不解决的问题（及原因）

| 不做 | 原因 |
|---|---|
| 不拼装/转换供应商特定的 body 格式 | 业务方本就持有供应商对接知识；本服务承接的是"可靠送达"这一通用能力，不背负 N 个供应商的业务格式逻辑 |
| 不关心/不回传外部 API 的业务返回值 | 需求明确说明业务方不需要 |
| 不保证 exactly-once | 跨外部系统不可达成；强求是过度设计。采用 at-least-once（见 §6） |
| 不保证严格有序投递 | 多数通知场景不需要；引入全局顺序会带来串行瓶颈。v1 不做 |
| 不做 per-destination 熔断 / 动态限流 | v1 用全局并发上限即可；精细治理留作演进 |
| 不做完整多租户 / RBAC / 管理 UI | 超出 v1 范围；v1 用简单 API key + 管理员鉴权 |

---

## 4. 架构与组件

```
业务系统 ──POST /notifications (destination_id + body)──▶ [HTTP API 层]
                                                          │ 鉴权 + 校验 + 幂等 + 解析destination + 落库(pending)
                                                          ▼
管理员 ──/destinations CRUD (管理员鉴权)──▶ [Destination 注册表 (DB)]
                                                          │
                                                  [SQLite 持久化队列]
                                       状态: pending → in_flight → succeeded
                                                              ╲→ dead
                                                          ▲
                                                          │ ClaimDue(n): 原子领取到期任务
                                                  [Worker 池 (goroutines)]
                                                          │ 构造请求 + HTTP 投递 + 结果分类 + 退避
                                                          ▼
                                                    外部供应商 API

查询: GET /notifications/{id} ──▶ 状态 + 尝试历史
```

### 组件职责（小而单一，便于独立测试）

- **HTTP API 层**
  - `POST /notifications`：业务方提交（鉴权、校验、幂等检查、解析 destination 并快照、落库、返回 `202 + id`）。
  - `GET /notifications/{id}`：查询状态与尝试历史。
  - `POST/GET/PUT/DELETE /destinations`：destination 注册表管理（**独立管理员鉴权**）。
- **Destination Registry**：destinations 表的读写；注册时执行合法性校验（见 §7）。
- **Store（`Queue` 接口）**：封装 SQLite 队列，方法 `Enqueue / ClaimDue / MarkSucceeded / MarkRetry / MarkDead / Get`。**接口隔离底层存储**，未来换 Postgres / MQ 不动上层逻辑。
- **Dispatcher / Worker 池**：固定数量 goroutine，定时轮询 `ClaimDue` → 构造并发送请求 → 按结果更新状态。全局并发上限。
- **HTTP Client**：带超时、连接池、**禁止跟随重定向**。
- **Config**：监听端口、worker 数、重试参数、超时、API key 等。

---

## 5. 数据模型

### `destinations`

| 字段 | 说明 |
|---|---|
| `id` | 业务可读的稳定标识，如 `crm.contact.update` |
| `name` | 描述 |
| `url` | 真实目标 URL（注册时校验，见 §7） |
| `method` | HTTP 方法，默认 `POST` |
| `headers` | 静态注入 Header（JSON），如 `Content-Type` |
| `auth` | 鉴权凭证（如 Bearer token）；**加密/脱敏存储**，查询接口不回显明文 |
| `timeout_ms` | 单次投递超时默认值 |
| `max_retries` | 该目标默认最大重试次数 |
| `enabled` | 是否启用；停用后不再接受新通知 |
| `created_at` / `updated_at` | 时间戳 |

### `notifications`

| 字段 | 说明 |
|---|---|
| `id` | UUID |
| `idempotency_key` | 业务方提供，唯一约束（可空） |
| `destination_id` | 引用的目标 |
| `snapshot_url` / `snapshot_method` / `snapshot_headers` | **入队时快照**解析出的目标连接信息，保证后续改注册表不影响在途任务、便于审计 |
| `body` | 业务负载（原样透传） |
| `dynamic_headers` | 业务方提交的可选动态 Header（静态/鉴权 Header 优先，冲突时不被覆盖） |
| `status` | `pending` / `in_flight` / `succeeded` / `dead` |
| `attempts` / `max_retries` | 已尝试次数 / 上限 |
| `next_attempt_at` | 下次可投递时间（退避用） |
| `claimed_at` | 租约时间戳，用于回收崩溃 worker 卡住的任务 |
| `last_error` / `last_status_code` | 最近一次失败原因 |
| `source` / `event_type` | **纯可观测性标签**，本服务只存储/查询/出指标，投递逻辑零依赖 |
| `created_at` / `updated_at` | 时间戳 |

> `source` / `event_type` 用于补偿"注册制中继不感知业务语义"带来的可观测性损失（例如查询"订阅付款通知的成功率"），但绝不参与任何投递分支。

---

## 6. 可靠性与失败处理（设计要求②）

### 6.1 投递语义：at-least-once

业务方"只要送达、不关心返回值"，因此 **at-least-once** 是最朴素、可靠、可落地的语义。

- **代价**：重试可能导致外部收到重复请求（外部已成功但响应丢失）。
- **缓解**：建议外部 API 幂等；透传业务方的请求/幂等 ID（通过动态 Header）。
- **为何不做 exactly-once**：跨外部系统不可达成，属于过度设计。

### 6.2 失败分类与重试

| 投递结果 | 处理 |
|---|---|
| `2xx` | `succeeded` |
| `4xx`（除 `408` / `429`） | **永久失败 → `dead`**，不重试（重试无意义，是请求本身问题） |
| `408` / `429` / `5xx` / 网络错误 / 超时 | **可重试**：指数退避 + 抖动 |

- **退避**：`delay = min(base * factor^attempts, cap)` 再叠加随机抖动；超过 `max_retries` → `dead`（死信，保留记录供排查/手动重投）。
- **外部长期不可用**：退避到 `cap` 后按 `cap` 间隔继续，最终由 `max_retries` / 最大存活时间兜底，避免任务无限堆积。

### 6.3 崩溃与恢复

- 任务持久化在 DB；进程重启后 worker 重新捞取到期任务。
- 投递中途崩溃的任务通过**租约 / 可见性超时**回收：`in_flight` 且 `claimed_at` 超过 visibility timeout 的任务，被重新标记为可领取，避免永久卡死。
- `ClaimDue` 用事务 + 条件更新原子领取，保证多 worker 不会抢到同一条任务。

### 6.4 状态机

```
pending ──claim──▶ in_flight ──2xx──▶ succeeded
   ▲                   │
   │                   ├── 可重试且未超限 ──(退避, attempts++)──▶ pending
   │                   ├── 可重试且已超限 ─────────────────────▶ dead
   │                   └── 永久失败 ───────────────────────────▶ dead
   └── 租约超时回收 ◀── (worker 崩溃, in_flight 卡住)
```

---

## 7. 安全设计

注册制中继的安全目标：**本服务绝不能沦为开放转发代理 / SSRF 跳板**。

1. **API 面消除任意 URL**：业务方提交通知时只能填 `destination_id`，无法指定任意目标 URL → 从接口层根除开放代理风险。
2. **注册是受控的特权操作**：`/destinations` CRUD 使用**独立于业务调用方的管理员鉴权**（普通业务 API key 无权调用）。只有运维/管理员能新增目标。
3. **注册时合法性校验**：
   - scheme 必须为 `https`（或显式允许的 `http`）；拒绝 `file://` / `gopher://` 等。
   - 解析目标域名得到 IP 后，拒绝私网 / 环回 / 链路本地 / 云元数据地址（`10/8`、`172.16/12`、`192.168/16`、`127/8`、`169.254/16`）。
4. **投递时纵深防御**：投递前再次解析校验 IP（防 DNS rebinding）；**禁止跟随 HTTP 重定向**（防 `302` 把请求引向内网）。
5. **调用方鉴权**：业务方提交通知需携带 API key（v1 简单实现）。与注册表构成两层纵深防御——鉴权管"谁能用"，注册表管"能发到哪"。
6. **凭证保护**：destination 的 `auth` 凭证加密/脱敏存储，查询接口不回显明文。

---

## 8. API 设计（v1）

### 业务方接口（业务 API key）

```
POST /notifications
{
  "destination_id": "crm.contact.update",
  "body": "{...}",
  "headers": { "X-Request-Id": "..." },   // 可选动态头；静态/鉴权头优先
  "idempotency_key": "sub-9f3a...",         // 可选
  "source": "billing-service",              // 可选可观测性标签
  "event_type": "subscription.paid"         // 可选可观测性标签
}
→ 202 { "id": "...", "status": "pending" }
（命中 idempotency_key 已存在时返回原有 id）

GET /notifications/{id}
→ 200 { "id", "status", "attempts", "last_error", "last_status_code", ... }
```

### 管理员接口（管理员鉴权）

```
POST   /destinations        注册新目标（执行 §7 合法性校验）
GET    /destinations        列表（凭证脱敏）
GET    /destinations/{id}
PUT    /destinations/{id}    更新
DELETE /destinations/{id}    停用/删除
```

---

## 9. 配置

通过配置文件 / 环境变量提供：监听端口、SQLite 路径、worker 数与全局并发上限、重试参数（base / factor / cap / max_retries 默认值）、单次投递超时、可见性超时、业务 API key、管理员凭证。

---

## 10. 测试策略

MVP 目标：**可运行的核心链路 + 测试**。

- **单元测试**：退避计算、失败分类、幂等去重、静态/动态 Header 合并规则、SSRF 校验（私网/重定向被拒）。
- **集成测试**：用 `httptest.Server` 模拟外部 API 返回 `200` / `500` / 超时 / `429`，断言重试次数、最终状态、退避行为。
- **持久化 / 恢复测试**：重开 DB，未完成任务能被重新捞取；`in_flight` 租约超时被回收。
- **并发测试**：多 worker 不重复领取同一任务。

---

## 11. 取舍与演进（设计要求③）

### 11.1 认为"过度"、v1 不采纳的常见 AI 建议

| 不采纳 | 理由 |
|---|---|
| 第一天就上 Kafka / RabbitMQ / NATS | 中小流量下 SQLite 持久化队列已足够可靠；引入 MQ 徒增运维与评审成本，违背"管理复杂度" |
| 分布式事务 / exactly-once | 跨外部系统不可达成 |
| per-destination 熔断器 + 动态限流 + 优先级队列 | v1 用全局并发上限即可满足 |
| 供应商 body 模板引擎 | 注册制中继只接管连接信息，不转换 body，从根上避免这块复杂度 |
| 完整多租户 / RBAC / 管理后台 UI | 超出 MVP 范围 |

### 11.2 演进路线（流量 / 复杂度增长时）

1. **存储扩展**：`Queue` 接口替换为 Postgres（`SELECT … FOR UPDATE SKIP LOCKED`）→ 支持多实例并发抢任务。
2. **彻底解耦**：再替换为 NATS JetStream / Redis Streams，接入层与 worker 独立扩展。
3. **可观测性**：metrics（成功率 / 延迟 / 重试分布 / 死信数）+ 结构化日志 + trace。
4. **治理**：per-caller ACL（哪个业务系统只能用哪些 destination）、凭证轮转、动态注册 + 审批流、per-destination 限流 / 熔断。
5. **死信处理**：自动告警 + 手动/自动重投工作流。

---

## 12. AI 使用说明（交付物，随实现维护）

按作业要求，最终提交需包含一份"AI 使用说明"，记录：AI 在哪些关键处提供帮助、给出过哪些未采纳的建议、哪些关键决策由人做出及原因（例如：v1 拒绝 MQ、确立注册制中继以消除开放代理风险等）。该文档在实现阶段单独维护，不在本设计文档内展开。
