# agent-lab-go

《AI Agent 工程》跟练项目的 Go 参考实现，与 TypeScript 版 [`agent-lab/`](../agent-lab/README.md) 功能对等。课程项目页上每个 TypeScript 代码块后面的 Go 版本，就是从这里直接生成的（`scripts/sync-code.py`）。

目前移植了 P1–P3；P4–P7 尚未移植，位置已在下表留好。

## 环境

- Go 1.24+，纯 Go，不需要 cgo
- 依赖（`go.mod`）：
  - `github.com/google/jsonschema-go`：从 Go struct 推导 JSON Schema 并按它校验模型给的参数，承担 TS 版 zod 的角色（MCP 官方 Go SDK 也用它）
  - `modernc.org/sqlite`：纯 Go 的 SQLite 驱动（P3 起）；锁在 v1.46.1，它是要求 Go ≤ 1.24 的最新版本
  - `golang.org/x/sync/errgroup`：限制并发的批处理（P2）

```bash
go vet ./...
go test ./...        # 全部测试，用 FakeModel 与内存 SQLite 离线运行，不调用真实模型、不访问网络
```

## 常用命令

```bash
go run ./cmd/agent "上海现在几点？(1200-300)*1.06 是多少？"   # P1：跑一次 agent
go run ./cmd/triage tickets.json                              # P2：批量分诊

go run ./cmd/cli triage tickets.json      # P3：分诊并生成待审批的回复提案
go run ./cmd/cli list                     #     列出提案
go run ./cmd/cli approve <id> --edit "改写后的正文"
go run ./cmd/cli reject <id> --reason "理由"
go run ./cmd/cli send                     #     发出发件箱里排队的消息（带幂等键，重复执行不会重发）
```

P3 的数据默认写在当前目录的 `agent-lab.db`，可用环境变量 `AGENT_LAB_DB` 指定别的路径；设置 `SEND_WEBHOOK_URL` 后改用 webhook 发送，否则写进 `sent.jsonl`。

## 接入真实模型

所有项目只依赖 `model` 包里的 `Model` 接口。自带的适配器 `model/openai` 直连任意 OpenAI Chat Completions 兼容端点，模型需要支持工具调用。Go 不会自动读取 `.env`，先导入环境变量：

```bash
cp .env.example .env    # 填入 LLM_BASE_URL、LLM_API_KEY、LLM_MODEL
set -a; source .env; set +a
```

`.env` 已在 `.gitignore` 里，不要把密钥提交进仓库。

## TS 文件与 Go 文件对照

| 项目 | TypeScript（`agent-lab/`） | Go（`agent-lab-go/`） |
|---|---|---|
| P1 | `src/model.ts` | `model/model.go` |
| | `src/fake-model.ts` | `model/fake.go` |
| | `src/tools.ts` | `tools/tools.go`；zod 的"推导 + 校验"在 `schema/schema.go` |
| | `src/loop.ts` | `agent/loop.go` |
| | `src/models/openai-compatible.ts` | `model/openai/compatible.go` |
| | `src/main.ts` | `cmd/agent/main.go` |
| | `tests/loop.test.ts` | `agent/loop_test.go` |
| P2 | `src/structured.ts` | `structured/structured.go` |
| | `src/triage/schema.ts` | `triage/analysis.go` |
| | `src/triage/prompt.ts` | `prompts/prompts.go`（提示词文件用 `go:embed` 嵌进程序） |
| | `prompts/triage.md` | `prompts/triage.md` |
| | `src/triage/pipeline.ts` | `triage/pipeline.go` |
| | `src/triage/batcher.ts` | `triage/batcher.go` |
| | `src/triage/main.ts` | `cmd/triage/main.go` |
| | `tests/structured.test.ts` | `structured/structured_test.go` |
| | `tests/triage.test.ts` | `triage/triage_test.go` |
| P3 | `src/store/migrations.ts` | `store/migrations.go`（已含 P4 的第 2 个迁移，与 TS 版一致） |
| | `src/store/db.ts` | `store/db.go` |
| | `src/proposals.ts` | `proposals/proposals.go` |
| | `src/policy.ts` | `policy/policy.go` |
| | `src/outbox.ts` | `outbox/outbox.go` |
| | `src/senders.ts` | `outbox/senders.go` |
| | `src/fake-message-api.ts` | `outbox/fakeapi.go` |
| | `src/cli.ts` | `cmd/cli/main.go` |
| | `tests/approval.test.ts` | `outbox/approval_test.go` |
| P4 | `src/memory/`、`prompts/memory-*.md` | 待移植 |
| P5 | `mcp-server/`、`src/mcp-client.ts`、`src/main-mcp.ts` | 待移植 |
| P6 | `evals/` | 待移植 |
| P7 | `harness/`、`tasks/` | 待移植 |

每个测试前的注释写明它拦的是哪种 bug，与 TS 版一一对应。

## 与 TS 版的差异

- 取消与超时用 `context.Context`，对应 TS 的 `AbortSignal`；用户叫停时 `agent.Run` 返回 `context.Canceled`。
- 判别联合改成带 `Role`/`Kind` 字段的 struct；工具参数是 `json.RawMessage`，校验前不可信。
- 参数校验错误来自 jsonschema-go，一次只报告第一处违规（zod 会列出全部）；模型改完再错，下一轮会看到下一处。
- `tools.ReadNote` 用 `os.Root` 打开笔记，目录里指向目录外的符号链接也会被拒绝。
- SQLite 连接池只开一个连接：同一时刻本来就只有一个写者，内存库也不会因为换连接而变成空库。事务里的读写一律走 `*sql.Tx`，需要能放进事务的函数接收 `store.DBTX`。
- 时间参数显式传 `time.Time`（库里存 Unix 毫秒），测试不依赖当前时间。

## 数据库迁移

迁移清单在 `store/migrations.go`，按顺序执行、只往末尾追加；改表就加一条新迁移，不改已有的。
