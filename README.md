# AiveMemory

**让 Agent 记住项目中已经验证过的经验。**

[![CI](https://github.com/aiveos-app/AiveMemory/actions/workflows/go.yml/badge.svg)](https://github.com/aiveos-app/AiveMemory/actions/workflows/go.yml)
[![Go 1.25+](https://img.shields.io/badge/go-1.25%2B-00ADD8.svg)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)

AiveMemory 是本地优先、MIT 开源的 AI Agent 记忆服务。它让 Claude Code、Codex、OpenCode、AiveOS 和自建 Agent 复用有证据的项目约定、个人偏好和通用经验，减少重复摸索和上下文丢失。记忆保存在本机 SQLite，全文检索可离线运行。

## 为什么选择 AiveMemory

- **本地优先**：记忆、来源和审核记录都保存在本机，不依赖云端服务。
- **持续观察**：自动归纳常用流程和测试失败后的复验记录，支持跨会话交接、经验衰减和跨项目晋升建议。用 `aivemem learning report --project app` 查看学习结果。[管理命令与证据规则](docs/integration.md#持续观察交接和经验管理)
- **自动学习**：AiveOS 提交的脱敏会话记录可直接查看。内核从证据中学习，符合条件的经验自动生效，保留来源、理由和修订记录。
- **项目内共享**：同一项目的多个授权 Runner 和 Agent 复用同一份经验，同时支持 Runner、Agent 和会话级隔离。
- **离线可用**：全文匹配和技术标识符匹配无需模型，启用 Embedding 后再叠加向量召回。
- **接入简单**：CLI、MCP、HTTP、OpenAPI 和 Go SDK 均可接入，Claude Code 可显式开启工作区 Hook。

## 快速开始

支持 Linux、macOS 和 Windows 的 AMD64、ARM64。安装器校验下载、初始化配置和凭据，启动服务并注册开机自启。Linux 使用 systemd，macOS 安装时会调用 `sudo`。

**Linux / macOS**

```sh
curl -fsSL 'https://github.com/aiveos-app/AiveMemory/releases/latest/download/aivemem-install.sh' | sh
```

**Windows 管理员 PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aiveos-app/AiveMemory/releases/latest/download/aivemem-install.ps1').RawContentStream.ToArray())))
```

[预发行版、升级和安装选项](docs/releases.md) · [GitHub Releases](https://github.com/aiveos-app/AiveMemory/releases)

## 保存、审核并检索第一条记忆

服务默认监听 `127.0.0.1:24810`。

```sh
aivemem status
aivemem project create --id demo --name "Demo project"
```

将草案保存为 `lesson.json`。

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

运行 `remember` 后，用它返回的记忆 ID 替换 `MEMORY_ID`。管理员审核通过后即可检索。

```sh
aivemem remember --file lesson.json
aivemem review MEMORY_ID --revision 1 --reason "已审核适用范围" --yes
aivemem search --project demo --query "依赖锁文件"
```

## 接入客户端

为每个客户端签发独立的项目凭据。 [Claude Code](docs/claude-code.md) · [Codex、OpenCode 与 LangGraph](docs/external-clients.md) · [HTTP 与 AiveOS](docs/integration.md) · [OpenAPI](docs/openapi.yaml) · [Go SDK](pkg/client)

## 配置

运行 `aivemem configure` 交互配置服务和模型，也可直接编辑 TOML。 [配置向导](docs/releases.md#配置)

配置优先级从高到低为 CLI、环境变量、TOML、默认值。启用或更换 Embedding 模型后运行 `aivemem jobs enqueue --type reindex --yes` 重建向量索引。索引未就绪时，服务会报告降级。 [配置示例](config.example.toml)

## 运维

- 检查数据库用 `aivemem doctor`。
- 创建 SQLite 快照和校验清单用 `aivemem backup --output /path/snapshot.db --yes`。
- 停止服务后，用 `aivemem restore --input /path/snapshot.db --data-dir /path/new-dir --yes` 恢复到新目录。检查数据后再切换配置。
- 导出记忆及来源用 `aivemem export --output memory.jsonl --yes`。并发写入时用 SQLite 快照保证一致性。
- 归档保留历史。永久删除会清理当前库中的记录、索引和派生数据。历史快照按各自的保留策略处理。

## 开发

需要 Go 1.25 或更新版本。Windows 可将输出名改为 `aivemem.exe`。

```sh
CGO_ENABLED=0 go build -trimpath -tags=nomsgpack -o aivemem ./cmd/aivemem
go test ./...
```

[验证与复现](docs/validation.md) · [检索评估](docs/retrieval-evaluation.md) · [存储基准](docs/storage-benchmark.md)

## 许可证

[MIT](LICENSE) · 第三方声明 [中文](THIRD_PARTY_NOTICES.zh-CN.md) / [English](THIRD_PARTY_NOTICES.md)
