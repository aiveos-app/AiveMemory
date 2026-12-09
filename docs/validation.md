# 验证与交付

## 自动化回归

```powershell
go test '-coverpkg=./...' '-coverprofile=coverage.out' ./...
go tool cover -func coverage.out
go vet ./...
```

测试覆盖 SQLite 迁移和备份、并发修订、幂等和租约恢复、项目及身份边界、中文与标识符召回、向量指纹切换、模型关闭和断线降级、证据校验、跨项目审核晋升、Skill 评估和 digest 发布回滚。HTTP 测试直接通过 Gin 的实际路由，Streamable HTTP 使用官方 SDK 客户端完成工具发现、调用和越权拒绝。

最近一次全包覆盖率为 60.6%。Windows CLI 实测候选创建、审核、搜索、一致性快照、相对路径恢复和完整性检查。

Windows 下可复用以下命令，在临时目录拉起发行二进制、执行 CLI 及 MCP 客户端联调。

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\smoke-agents.ps1 -Binary .\dist\aivemem-windows-amd64.exe
```

## 本机运行和发行

使用 Go 1.26.5 在 Windows AMD64 上构建并测试。默认发行关闭 CGO，并使用 Gin 的 `nomsgpack` 标签生成 JSON 接口。Windows、Linux、macOS 的 AMD64 与 ARM64 二进制及 SHA-256 位于 `dist/`。六个目标均完成交叉构建。GitHub Actions 配置在六种原生环境执行回归和版本 smoke。 [GitHub Actions 运行器](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-release.ps1
```

Codex 0.169.0 和 0.174.0 使用独立配置与真实 app-server，在 stdio 和 Streamable HTTP 上发现七项工具，调用搜索返回合成来源并拒绝越权项目。Claude Code 2.1.330 通过 stdio 健康检查，OpenCode 2.2.5 通过 Streamable HTTP 连接检查。OpenCode 使用兼容旧版握手的模式。测试使用临时配置和本地服务。

在 1.3.0 上，使用 Windows 的 Claude Code 2.1.330 和本机模拟模型验证了原生 Hook。模型请求收到了项目经验，回合结束后提交了显式更正。独立 Runtime 集成测试另外覆盖 REST 写入、审核、MCP 召回、项目隔离与实时撤销。配置好示例的 Python 环境后，可以让同一个测试执行 LangGraph 的真实 REST 召回与反馈。

```powershell
$env:AIVEMEM_LANGGRAPH_PYTHON = 'C:/path/to/venv/Scripts/python.exe'
go test -count=1 ./tests/integration -run TestStandalonePartnerClientsShareOnlyApprovedProjectMemory -v
```

Windows AMD64 进程本次空闲工作集为 20.4 MiB，多次独立启动观测范围约 20–67 MiB。默认 SQLite page cache 为每个连接约 2 MiB。动态查询和模型任务的占用需要单独测量。

## AiveOS 社区版

本机检出执行了 AiveOS Hub 到独立 Go 服务的联调，以及 Hub 启动可选服务的联调。使用经认证的 Runner 事件，验证了必须先确认项目映射、重复事件只生成一个候选、用户审核后项目内可召回、其他项目拒绝读取。记忆服务离线时会话相关路径继续工作。Windows Edge 实测 Settings 记忆中心桌面布局和 393 × 852 移动布局。

AiveOS 社区版 Server 0.1.99 有 624 项测试通过、1 项既有测试跳过。Web 0.1.178 有 244 项测试通过。类型检查和生产构建通过。部署和复现命令见社区版检出目录的 `docs/aivememory.md`。

## 检索、模型与规模

检索报告包括无记忆、FTS、混合和重排的合成数据对比，也包括真实本地 Qwen3-Embedding 和 BGE-M3 的 512 维向量结果。 [检索评估](retrieval-evaluation.md)

在高选择性、串行 top-12 查询下，100 万条文本的 FTS P95 为 22.00 ms。该库通过快照备份与恢复验证。100 万条 512 维向量精确扫描的 P95 为 15.87 秒，可通过查询时限和扫描上限控制资源。 [存储规模评估](storage-benchmark.md)

## 尚需现场验证

真实项目的 Agent 任务成功率、纠错复发率、Token 成本与 Skill 升级前后的业务成功率需要经许可的案例和模型环境。当前测试使用合成案例。Antigravity 以及各 Provider 的续接、压缩、终止和 attach/managed 组合需要目标版本现场验证。Windows AMD64 之外的平台当前只有交叉构建证据，原生测试由发行工作流执行。
