# agent-lab-go

《AI Agent 工程》跟练项目的 Go 参考实现，与 TypeScript 版 [`agent-lab/`](../agent-lab/README.md) 功能对等。课程项目页上每个 TypeScript 代码块后面的 Go 版本，就是从这里直接生成的（`scripts/sync-code.py`）。

P1–P7 全部移植完成，测试与 TS 版一一对应。

## 环境

- Go 1.24+，纯 Go，不需要 cgo
- 依赖（`go.mod`）：
  - `github.com/google/jsonschema-go`：从 Go struct 推导 JSON Schema 并按它校验模型给的参数，承担 TS 版 zod 的角色（MCP 官方 Go SDK 也用它）
  - `modernc.org/sqlite`：纯 Go 的 SQLite 驱动（P3 起）；锁在 v1.46.1，它是要求 Go ≤ 1.24 的最新版本
  - `golang.org/x/sync/errgroup`：限制并发的批处理（P2）
  - `github.com/modelcontextprotocol/go-sdk`：MCP 官方 Go SDK，服务端与客户端都用它（P5）；锁在 v1.4.0，它是要求 Go ≤ 1.24 的最新版本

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

go run ./cmd/memory ingest chat.json        # P4：从对话抽取并更新记忆
go run ./cmd/memory recall "月报导出谁负责"   #     检索并显示打分明细
go run ./cmd/memory profile 同事甲           #     综合一份人物档案

go run ./cmd/mcp --pin                    # P5：审阅 MCP 工具定义并写入 mcp-lock.json
go run ./cmd/mcp                          #     用 MCP 日程工具跑一次 agent（服务端经 go run ./cmd/mcp-server 启动）

go run ./cmd/evals --suite regression --k 3        # P6：跑回归评测（需要真实模型）
go run ./cmd/evals-align human.jsonl judge.jsonl   #     判官与人工标注对齐
go run ./cmd/evals-from-traces traces/*.jsonl      #     从 trace 生成候选评测任务

go run ./cmd/harness tasks/export-filter.json      # P7：驾驭编码 agent 完成一个开发任务（先改任务里的 repo 路径）
```

P3、P4 的数据默认写在当前目录的 `agent-lab.db`，可用环境变量 `AGENT_LAB_DB` 指定别的路径；设置 `SEND_WEBHOOK_URL` 后改用 webhook 发送，否则写进 `sent.jsonl`。P7 的 worktree 建在 `~/.agent-lab/worktrees/`，收尾时把 `.harness/` 归档到 `~/.agent-lab/runs/`。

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
| P4 | `src/memory/store.ts` | `memory/store.go` |
| | `src/memory/retrieve.ts` | `memory/retrieve.go` |
| | `src/memory/ingest.ts` | `memory/ingest.go` |
| | `src/memory/profile.ts` | `memory/profile.go` |
| | `src/memory/main.ts` | `cmd/memory/main.go` |
| | `prompts/memory-*.md` | `prompts/memory-*.md` |
| | `tests/memory.test.ts` | `memory/memory_test.go` |
| P5 | `mcp-server/calendar.ts` | `mcpserver/calendar.go` |
| | `mcp-server/index.ts` | `mcpserver/server.go`；入口 `cmd/mcp-server/main.go` |
| | `src/mcp-client.ts` | `mcpclient/client.go`（锁定流程 `--pin` 在 `cmd/mcp/main.go`） |
| | `src/main-mcp.ts` | `cmd/mcp/main.go` |
| | `mcp-lock.json` | `mcp-lock.json`（Go 版自己的哈希） |
| | `tests/calendar.test.ts` | `mcpserver/calendar_test.go` |
| | `tests/mcp-client.test.ts` | `mcpclient/client_test.go` |
| P6 | `evals/types.ts` | `evals/types.go` |
| | `evals/tasks.jsonl` | `evals/tasks.jsonl` |
| | `evals/graders/code.ts` | `evals/grader.go` |
| | `evals/graders/judge.ts` | `evals/judge.go` |
| | `evals/failure-modes.ts` | `evals/failure_modes.go` |
| | `evals/targets.ts` | `evals/targets.go` |
| | `evals/runner.ts` | `evals/runner.go` |
| | `evals/metrics.ts` | `evals/metrics.go` |
| | `evals/report.ts` | `evals/report.go` |
| | `evals/cli.ts` | `cmd/evals/main.go` |
| | `evals/align.ts` | `evals/align.go`；入口 `cmd/evals-align/main.go` |
| | `evals/from-traces.ts` | `evals/from_traces.go`；入口 `cmd/evals-from-traces/main.go` |
| | `.github/workflows/evals.yml` | `.github/workflows/evals.yml` |
| | `tests/evals.test.ts` | `evals/evals_test.go` |
| P7 | `tasks/export-filter.json` | `tasks/export-filter.json` |
| | `harness/task.ts` | `harness/task.go` |
| | `harness/sh.ts` | `harness/sh.go` |
| | `harness/worktree.ts` | `harness/worktree.go` |
| | `harness/features.ts` | `harness/features.go` |
| | `harness/progress.ts` | `harness/progress.go` |
| | `harness/agent.ts` | `harness/agent.go` |
| | `harness/stop-hook.ts` | `harness/stop_hook.go`（作为 `go run ./cmd/harness stop-hook` 运行） |
| | `harness/prompts.ts` | `harness/prompts.go` |
| | `harness/main.ts` | `cmd/harness/main.go` |
| | `tests/harness.test.ts` | `harness/harness_test.go` |

每个测试前的注释写明它拦的是哪种 bug，与 TS 版一一对应。

## 与 TS 版的差异

- 取消与超时用 `context.Context`，对应 TS 的 `AbortSignal`；用户叫停时 `agent.Run` 返回 `context.Canceled`。
- 判别联合改成带 `Role`/`Kind` 字段的 struct；工具参数是 `json.RawMessage`，校验前不可信。
- 参数校验错误来自 jsonschema-go，一次只报告第一处违规（zod 会列出全部）；模型改完再错，下一轮会看到下一处。
- `tools.ReadNote` 用 `os.Root` 打开笔记，目录里指向目录外的符号链接也会被拒绝。
- SQLite 连接池只开一个连接：同一时刻本来就只有一个写者，内存库也不会因为换连接而变成空库。事务里的读写一律走 `*sql.Tx`，需要能放进事务的函数接收 `store.DBTX`。
- 时间参数显式传 `time.Time`（库里存 Unix 毫秒），测试不依赖当前时间。
- MCP（P5）：Go SDK 的服务端对不合 schema 的参数返回 invalid params 协议错误而非 isError 结果，客户端把它转成 `*tools.ArgsError`，loop 照样按"参数不合法"回灌，连接不受影响。工具定义哈希对 `{name, description, inputSchema}` 的 JSON 取值，与 TS 版不通用，所以 Go 版有自己的 `mcp-lock.json`。启动服务端子进程时只传 HOME、LOGNAME、PATH、SHELL、TERM、USER 这几个环境变量。
- 档案修改（P4）在一个事务里完成"批准 + 写档案"，直接走 `proposals.Transition`，不经 `proposals.Approve`（单连接下嵌套事务会死锁）。
- 评测（P6）：`graders/` 并进 `evals` 包，避免循环引用；断言是带 `Op` 字段的 struct，`matches` 用 RE2 语法；任务文件拒绝拼错的字段名（zod 的 `z.object` 会悄悄丢掉）。
- 驾驭器（P7）：Stop hook 就是驾驭器自己（`os.Executable()` 加 `stop-hook` 子命令）；`--allowedTools` 写的是 `go test`/`go vet`/`go build`，按练习仓库的命令调整。
- `.github/workflows/evals.yml` 只有把 `agent-lab-go` 单独作为仓库根时才会被 GitHub 执行（TS 版同理）。

## 数据库迁移

迁移清单在 `store/migrations.go`，按顺序执行、只往末尾追加；改表就加一条新迁移，不改已有的。
