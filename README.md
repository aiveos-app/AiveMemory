# AiveMemory

AiveMemory 是本地优先的 MIT 开源项目记忆服务。Claude Code、Codex、OpenCode、AiveOS 和自建 Agent 可以在授权范围内复用同一项目的已审核经验。Go Runtime 使用 SQLite，全文检索可离线运行。

HTTP 使用 [Gin](https://github.com/gin-gonic/gin)。stdio 和 Streamable HTTP 使用 [官方 Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk)。

## 独立安装与启动

体验 `main` 分支的更新时，请从带 `Pre-release` 标记的版本页面复制安装命令。以下命令适用于最新正式版。 [下载版本](https://github.com/aidreamwin/AiveMemory/releases)

**Linux / macOS**

```sh
curl -fsSL 'https://github.com/aidreamwin/AiveMemory/releases/latest/download/aivemem-install.sh' | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aidreamwin/AiveMemory/releases/latest/download/aivemem-install.ps1').RawContentStream.ToArray())))
```

重复运行同一条命令即可升级。安装器自动选架构、校验下载并初始化首次安装的配置。安装后运行 `aivemem serve`，服务默认监听 `127.0.0.1:24810`。 [安装目录、升级备份与手动安装](docs/releases.md)

```sh
aivemem serve
```

```sh
aivemem status
aivemem project create --id demo --name "Demo project"
```

配置优先级为 CLI、环境变量、TOML、默认值。Go 二进制可离线处理全文检索、人工审核、反馈、规则维护和备份。启用模型后再运行 `aivemem jobs enqueue --type reindex --yes`，以建立当前 Embedding 指纹的索引。模型变更需要重新执行此命令。索引未就绪时，状态与检索响应会报告降级。

## 保存和审核

把下面的草案保存为 `lesson.json`，将 `demo` 换成相应的项目 ID。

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

普通任务召回只使用当前有效的 active 记忆。全文匹配、技术标识符匹配和可选向量匹配通过 RRF 合并。响应先提供摘要和来源 ID，正文可按 ID 渐进读取。项目记忆可由多个授权 Runner 和 Agent 共享。Runner、Agent 和会话专属记忆需要匹配对应身份。

AiveOS 社区版连接运行时 `1.2.0` 并开启记忆总开关后，Agent 工作目录会随会话登记。记忆中心可逐目录控制采集和首轮召回，首轮查询返回最多三条已生效的相关经验。 [接口说明](docs/integration.md)

## 外部工具接入

用 `aivemem credential issue` 为每个客户端签发项目凭据。stdio 客户端运行 `aivemem mcp --token-file TOKEN_FILE`，支持 Streamable HTTP 的客户端可向 `http://127.0.0.1:24810/mcp` 发送 Bearer Token。Claude Code 可显式启用工作区 Hook，在新会话首轮添加参考经验，并把使用「更正：」标记的内容提交为候选。 [快速接入与兼容性](docs/external-clients.md) · [Claude Code](docs/claude-code.md)

自建应用可使用 [OpenAPI](docs/openapi.yaml) 或 [Go SDK](pkg/client)，也可以运行 [LangGraph 示例](examples/langgraph)。

## 运维与交付

- 停止服务可使用 Ctrl+C 或 SIGTERM。退出时运行时关闭监听并释放后台租约。
- `aivemem doctor` 检查现有 SQLite 数据库。升级前使用 `aivemem backup --output /path/snapshot.db --yes` 创建一致性快照和校验清单。
- 停止服务后，使用 `aivemem restore --input /path/snapshot.db --data-dir /path/new-dir --yes` 恢复至新的数据目录。先检查恢复数据，再切换服务配置。
- 管理员可用 `aivemem export --output memory.jsonl --yes` 导出当前记忆和来源。导出期间如果继续写入，使用 SQLite 快照满足完整一致性及恢复需求。
- 归档保留历史。永久删除清理当前库中的内容、索引及由其派生的记录。由用户管理的历史快照也需要按保留策略处置。

[HTTP 与 AiveOS 接入](docs/integration.md) · [验证与复现](docs/validation.md) · [第三方来源](THIRD_PARTY_NOTICES.zh-CN.md) · [Third-party notices](THIRD_PARTY_NOTICES.md)
