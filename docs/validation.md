# 验证与交付

## 自动化回归

```powershell
go test '-coverpkg=./...' '-coverprofile=coverage.out' ./...
go tool cover -func coverage.out
go vet ./...
```

回归覆盖 SQLite 迁移与备份、并发修订、幂等与租约恢复、项目及身份边界、中文和标识符召回、向量指纹切换、模型关闭和断线降级、证据校验、跨项目审核晋升，以及 Skill 评估和按 digest 发布与回滚。HTTP 测试运行 Gin 路由，Streamable HTTP 测试用官方 SDK 客户端验证工具发现、调用和越权拒绝。

最近一次全包覆盖率为 60.6%。Windows CLI 实测候选创建、审核、搜索、一致性快照、相对路径恢复和完整性检查。联调脚本在临时目录启动发行二进制并验证 CLI 和 MCP。

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\test-cli-and-mcp.ps1 -Binary .\dist\aivemem-windows-amd64.exe
```

## 本机运行和发行

在 Windows AMD64 上用 Go 1.26.5 构建和测试，完成 Windows、Linux、macOS 的 AMD64 与 ARM64 交叉构建。发行版使用 `CGO_ENABLED=0` 和 Gin 的 `nomsgpack` 标签，二进制和 SHA-256 位于 `dist/`。CI 按构建矩阵在各目标的原生运行器上执行测试、静态检查和构建，并验证二进制版本。 [GitHub Actions 运行器](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-release.ps1
```

客户端使用临时配置连接本地服务。Codex 0.169.0 和 0.174.0 通过真实 app-server，在 stdio 和 Streamable HTTP 上发现七项工具，搜索返回合成来源并拒绝越权项目。Claude Code 2.1.330 通过 stdio 健康检查，OpenCode 2.2.5 以旧版握手模式通过 Streamable HTTP 连接检查。

AiveMemory 1.3.0 在 Windows 上用 Claude Code 2.1.330 和本地模拟模型验证原生 Hook。模型请求收到项目经验，回合结束后提交显式更正。独立 Runtime 测试覆盖 REST 写入、审核、MCP 召回、项目隔离和实时撤销。指定示例环境的 Python 后，同一测试执行 LangGraph 的 REST 召回与反馈。

```powershell
$env:AIVEMEM_LANGGRAPH_PYTHON = 'C:/path/to/venv/Scripts/python.exe'
go test -count=1 ./tests/integration -run TestStandalonePartnerClientsShareOnlyApprovedProjectMemory -v
```

Windows AMD64 空闲工作集为 20.4 MiB，多次启动约 20–67 MiB。SQLite 默认每个连接约 2 MiB 页缓存。动态查询和模型任务需单独测量。

## AiveOS 社区版

本机验证 Hub 连接独立 Go 服务及按需启动记忆服务。认证后的 Runner 事件需先确认项目映射，重复事件只生成一个候选。审核后可在项目内召回，跨项目读取被拒绝。记忆服务离线时会话路径继续工作。Windows Edge 验证 Settings 记忆中心的桌面和 393 × 852 移动布局。

社区版 Server 0.1.99 通过 624 项测试，跳过 1 项既有测试。Web 0.1.178 通过 244 项测试。类型检查和生产构建通过。部署和复现见社区版 `docs/aivememory.md`。

## 检索、模型与规模

- 合成数据比较无记忆、FTS、混合检索和重排，实测本地 Qwen3-Embedding 与 BGE-M3 的 512 维向量。 [检索评估](retrieval-evaluation.md)
- 100 万条文本的高选择性串行 top-12 FTS 查询 P95 为 22.00 ms，快照备份与恢复通过。100 万条 512 维向量精确扫描 P95 为 15.87 秒，可用查询时限和扫描上限控制资源。 [存储规模评估](storage-benchmark.md)

## 尚需现场验证

自动化测试使用合成案例。真实项目的 Agent 任务成功率、纠错复发率、Token 成本和 Skill 升级前后的业务成功率需用获许可的案例和模型环境测量。Antigravity 及各 Provider 的续接、压缩、终止和 attach/managed 组合需在目标版本验证。当前实测记录覆盖 Windows AMD64，其他发行目标另有交叉构建证据，原生测试由发行工作流执行。
