.PHONY: help build run dev dev-fresh stop test

help: ## 显示可用命令
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

build: ## 编译 relay 二进制到 bin/relay
	@go build -o bin/relay ./cmd/relay && echo "已编译 -> bin/relay"

run: build ## 加载 .env 并启动 relay 服务（部署 / 真实环境）
	@[ -f .env ] || { echo "缺少 .env，请先：cp .env.example .env"; exit 1; }
	@set -a; . ./.env; set +a; ./bin/relay

dev: ## 本地开发：mock vendors + relay + Web UI，并注册三个示例 destination
	@./scripts/dev.sh

dev-fresh: ## 同 dev，但启动前清空 relay.db 与 logs/
	@./scripts/dev.sh --fresh

stop: ## 停止 dev 启动的服务
	@if [ -f .dev/pids ]; then kill $$(cat .dev/pids) 2>/dev/null && echo "已停止"; rm -f .dev/pids; else echo "无运行中的 dev 服务 (.dev/pids 不存在)"; fi

test: ## 运行全部 Go 单元 / 集成测试
	@go test ./...
