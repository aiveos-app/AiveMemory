# AiveMemory

**让 Agent 记住项目中已经验证过的经验。**

[![CI](https://github.com/aidreamwin/AiveMemory/actions/workflows/go.yml/badge.svg)](https://github.com/aidreamwin/AiveMemory/actions/workflows/go.yml)
[![Go 1.25+](https://img.shields.io/badge/go-1.25%2B-00ADD8.svg)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)

AiveMemory 是本地优先、MIT 开源的 AI Agent 记忆服务。它让 Claude Code、Codex、OpenCode、AiveOS 和自建 Agent 在同一项目中复用经过审核的经验，例如项目约定、踩坑记录和已确认的修复方式，减少重复摸索和上下文丢失。记忆保存在本机 SQLite，全文检索可离线运行。

## 为什么选择 AiveMemory

- **本地优先**：记忆、来源和审核记录都保存在本机，不依赖云端服务。
- **先审核，后召回**：新经验先成为候选，管理员审核通过后才参与召回；修订、理由和证据会随记忆保留。
- **项目内共享**：同一项目的多个授权 Runner 和 Agent 复用同一份经验，同时支持 Runner、Agent 和会话级隔离。
- **离线可用**：全文匹配和技术标识符匹配无需模型，启用 Embedding 后再叠加向量召回。
- **接入简单**：CLI、MCP、HTTP、OpenAPI 和 Go SDK 均可接入，Claude Code 可显式开启工作区 Hook。

## 快速开始

### 1. 安装

支持 Windows、macOS 和 Linux 的 AMD64 / ARM64。安装器自动选择架构、校验 SHA-256，并完成首次配置。Linux / macOS 需要 `curl`、`tar`、`awk` 和 `sha256sum` 或 `shasum`；Windows 使用内置 PowerShell。

**Linux / macOS（正式版）**

```sh
curl -fsSL 'https://github.com/aidreamwin/AiveMemory/releases/latest/download/aivemem-install.sh' | sh
```

**Windows PowerShell（正式版）**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aidreamwin/AiveMemory/releases/latest/download/aivemem-install.ps1').RawContentStream.ToArray())))
```

重复运行同一条命令即可升级。 [安装目录、手动安装与升级说明](docs/releases.md) · [GitHub Releases](https://github.com/aidreamwin/AiveMemory/releases)

<details>
<summary>主分支预发行版（跟随 main 最新构建）</summary>

预发行版使用滚动 `latest` 标签，每次运行都会获取 `main` 最新通过 CI 的构建。

**Linux / macOS**

```sh
curl -fsSL 'https://github.com/aidreamwin/AiveMemory/releases/download/latest/aivemem-install.sh' | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aidreamwin/AiveMemory/releases/download/latest/aivemem-install.ps1').RawContentStream.ToArray())))
```

</details>

### 2. 启动服务

```sh
aivemem serve
```

服务默认监听 `127.0.0.1:24810`。另开终端确认状态并创建第一个项目：

```sh
aivemem status
aivemem project create --id demo --name "Demo project"
```

### 3. 保存、审核并检索第一条记忆

下面的草案使用刚创建的 `demo` 项目；如果项目 ID 不同，请相应替换。将内容保存为 `lesson.json`：

```json
{
  "scope": { "kind": "project", "project_id": "demo" },
  "type": "lesson",
  "topic_key": "reproducible-build-check",
  "title": "记录依赖锁文件",
  "content": "复现构建时，先确认当前工作区使用的依赖锁文件。",
  "evidence": [{ "kind": "observation", "reference": "demo:setup-note" }]
}
```

```sh
aivemem remember --file lesson.json
aivemem review MEMORY_ID --revision 1 --reason "已审核适用范围" --yes
aivemem search --project demo --query "依赖锁文件"
```

`MEMORY_ID` 是 `remember` 输出中的记忆 ID。

## 记忆如何流转

1. **保存候选**：`aivemem remember` 写入待审核经验，并附上来源和证据。
2. **人工审核**：管理员通过 `aivemem review` 通过或驳回指定修订；审核理由和证据会保留。
3. **进入召回**：只有当前有效的 active 记忆参与普通任务召回。
4. **持续维护**：反馈、规则维护、归档和永久删除都受支持；永久删除会同步清理索引及派生记录。

召回会合并全文匹配、技术标识符匹配和可选的向量匹配（RRF）。响应先返回摘要与来源 ID，正文可按 ID 渐进读取。

记忆可以属于项目、Runner、Agent 或会话。项目记忆可由多个授权 Runner 和 Agent 共享；其他范围需要匹配对应身份。

## 可选：模型与向量检索

模型能力是可选的。启用模型后运行：

```sh
aivemem jobs enqueue --type reindex --yes
```

以建立当前 Embedding 指纹的索引。更换模型后需要重新执行。索引未就绪时，`aivemem status` 和检索响应会报告降级。

配置优先级：CLI > 环境变量 > TOML > 默认值。示例见 [config.example.toml](config.example.toml)。

## 接入客户端

| 客户端 | 接入方式 | 说明 |
| --- | --- | --- |
| Claude Code | MCP stdio；可选工作区 Hook | 首轮加入参考经验，把「更正：」内容提交为候选。 [接入文档](docs/claude-code.md) |
| Codex | MCP stdio 或 Streamable HTTP | 使用项目凭据按需检索和提交候选。 |
| OpenCode | MCP Streamable HTTP 或 stdio | 使用项目凭据按需检索和提交候选。 |
| AiveOS 社区版 | 连接运行时并开启记忆总开关 | 按会话登记工作目录，可按目录控制采集和首轮召回。 [接口说明](docs/integration.md) |
| 自建应用 | REST / OpenAPI、Go SDK、LangGraph | [OpenAPI](docs/openapi.yaml) · [Go SDK](pkg/client) · [示例](examples/langgraph) |

用 `aivemem credential issue` 为每个客户端签发独立凭据，并把凭据文件放在项目目录之外：

```sh
aivemem credential issue --project demo --name "Codex" --capabilities memory:read --output /absolute/private/path/codex-memory.token
aivemem mcp --token-file /absolute/private/path/codex-memory.token
```

支持 Streamable HTTP 的客户端可向 `http://127.0.0.1:24810/mcp` 发送 Bearer Token。 [快速接入与兼容性](docs/external-clients.md)

## 运维

- **停止服务**：Ctrl+C 或 SIGTERM；运行时关闭监听并释放后台租约。
- **检查数据库**：`aivemem doctor`
- **升级前备份**：`aivemem backup --output /path/snapshot.db --yes` 创建一致性快照和校验清单。
- **恢复**：停止服务后运行 `aivemem restore --input /path/snapshot.db --data-dir /path/new-dir --yes`，先检查恢复数据再切换配置。
- **导出**：`aivemem export --output memory.jsonl --yes` 导出记忆和来源；导出期间仍有写入时，使用 SQLite 快照保证一致性。
- **归档与删除**：归档保留历史；永久删除清理当前库中的内容、索引及派生记录。自行管理的历史快照仍需按保留策略处置。

## 文档

| 文档 | 内容 |
| --- | --- |
| [安装、升级与发布](docs/releases.md) | 安装目录、升级、手动安装与发布流程 |
| [外部客户端接入](docs/external-clients.md) | Claude Code、Codex、OpenCode、LangGraph 等 |
| [HTTP 与 AiveOS 接入](docs/integration.md) | REST、MCP、认证与 AiveOS 集成 |
| [OpenAPI](docs/openapi.yaml) | HTTP API 定义 |
| [验证与复现](docs/validation.md) | 测试、构建与交付验证 |
| [检索效果评估](docs/retrieval-evaluation.md) | 合成工程数据上的检索评估 |
| [存储基准](docs/storage-benchmark.md) | SQLite 存储与检索实测 |

更多文档见 [docs/](docs/)。

## 开发

需要 Go 1.25 或更新版本。

```sh
CGO_ENABLED=0 go build -trimpath -tags=nomsgpack -o aivemem ./cmd/aivemem
go test ./...
```

Windows 下可将输出名改为 `aivemem.exe`。 [验证与复现](docs/validation.md)

## 许可证

MIT。第三方来源与许可证见 [中文](THIRD_PARTY_NOTICES.zh-CN.md) / [English](THIRD_PARTY_NOTICES.md)。
