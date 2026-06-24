#!/usr/bin/env bash
# scripts/dev.sh — 一键启动本地开发环境：mock vendors + relay (含 /admin Web UI)
#
# 用法：
#   ./scripts/dev.sh            启动（保留现有 relay.db 数据）
#   ./scripts/dev.sh --fresh    启动前清空 relay.db 与 logs/
#   ./scripts/dev.sh --no-seed  不自动注册三个示例 destination
#
# Ctrl+C 停止全部子进程。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

FRESH=0
SEED=1
for arg in "$@"; do
  case "$arg" in
    --fresh)   FRESH=1 ;;
    --no-seed) SEED=0 ;;
    -h|--help) sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "未知参数：$arg" >&2; exit 2 ;;
  esac
done

# --- 前置检查 ---------------------------------------------------------------
[ -f .env ] || { echo "✗ 缺少 .env，请先：cp .env.example .env 并填入 RELAY_ADMIN_TOKEN" >&2; exit 1; }
set -a; source ./.env; set +a
# dev 模式必须允许私网地址，否则 localhost 的 mock vendor 无法注册（SSRF 校验会拒绝）
export RELAY_ALLOW_PRIVATE_URLS=true
: "${RELAY_ADMIN_TOKEN:?RELAY_ADMIN_TOKEN 未设置，请检查 .env}"
API_KEY="${RELAY_API_KEYS%%,*}"   # 取逗号分隔的第一个 api key

for p in 8080 9001 9002 9003; do
  if lsof -iTCP:"$p" -sTCP:LISTEN -P >/dev/null 2>&1; then
    echo "✗ 端口 $p 已被占用——先停止占用进程（make stop，或 kill 对应 PID）" >&2
    exit 1
  fi
done

# --- 可选：清空状态 ---------------------------------------------------------
if [ "$FRESH" = 1 ]; then
  echo "→ 清空 relay.db 与 logs/"
  rm -f relay.db relay.db-shm relay.db-wal
  rm -f logs/*.jsonl 2>/dev/null || true
fi

# --- 构建 -------------------------------------------------------------------
BIN="$ROOT/bin"
mkdir -p "$BIN" .dev
echo "→ 构建二进制…"
go build -o "$BIN/mockvendors" ./cmd/mockvendors
go build -o "$BIN/relay" ./cmd/relay

# --- 启动 -------------------------------------------------------------------
"$BIN/mockvendors" >".dev/mockvendors.log" 2>&1 &
MV_PID=$!
"$BIN/relay" >".dev/relay.log" 2>&1 &
RELAY_PID=$!
echo "$MV_PID $RELAY_PID" > .dev/pids

_cleaned=0
cleanup() {
  [ "$_cleaned" = 1 ] && return; _cleaned=1
  echo; echo "→ 停止服务 (mock=$MV_PID relay=$RELAY_PID)…"
  kill "$MV_PID" "$RELAY_PID" 2>/dev/null || true
  rm -f .dev/pids
}
trap cleanup INT TERM EXIT

# --- 等待 relay 就绪 --------------------------------------------------------
printf "→ 等待 relay 就绪"
for _ in $(seq 1 50); do
  if curl -sf -o /dev/null "http://localhost:8080/admin"; then printf " ✓\n"; break; fi
  if ! kill -0 "$RELAY_PID" 2>/dev/null; then
    printf " ✗\nrelay 启动失败，日志：\n"; cat .dev/relay.log; exit 1
  fi
  printf "."; sleep 0.2
done

# --- 可选：注册三个示例 destination（幂等：忽略 409 已存在）-----------------
seed_one() {  # $1=id $2=url $3=bearer
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST http://localhost:8080/destinations \
    -H "X-Admin-Token: $RELAY_ADMIN_TOKEN" -H "Content-Type: application/json" \
    -d "{\"id\":\"$1\",\"url\":\"$2\",\"headers\":{\"Authorization\":\"Bearer $3\",\"Content-Type\":\"application/json\"},\"enabled\":true}")
  case "$code" in
    201) echo "   ✓ 注册 $1" ;;
    409) echo "   • 已存在 $1" ;;
    *)   echo "   ✗ 注册 $1 失败 (HTTP $code)" ;;
  esac
}
if [ "$SEED" = 1 ]; then
  echo "→ 注册示例 destinations:"
  seed_one "ad-system.user-registered"   "http://localhost:9001/webhook/ad-conversion"    "ad-secret-token"
  seed_one "crm.subscription-paid"       "http://localhost:9002/webhook/contact-update"   "crm-secret-token"
  seed_one "inventory.product-purchased" "http://localhost:9003/webhook/inventory-change" "inventory-secret-token"
fi

# --- 访问信息 ---------------------------------------------------------------
cat <<EOF

────────────────────────────────────────────────
  ✅ 开发环境已就绪
  Web UI        http://localhost:8080/admin
  Relay API     http://localhost:8080
  Mock vendors  :9001 广告   :9002 CRM   :9003 库存
                  GET /requests 查看各 vendor 已收消息

  Admin Token   $RELAY_ADMIN_TOKEN
  API Key       $API_KEY

  提交一条测试通知：
    curl -X POST http://localhost:8080/notifications \\
      -H "X-API-Key: $API_KEY" -H "Content-Type: application/json" \\
      -d '{"destination_id":"ad-system.user-registered","idempotency_key":"t-'\$(date +%s)'","body":{"hi":"there"}}'

  日志：.dev/relay.log   .dev/mockvendors.log
  按 Ctrl+C 停止全部服务
────────────────────────────────────────────────
EOF

# --- 保持前台，等待子进程退出 ----------------------------------------------
wait
