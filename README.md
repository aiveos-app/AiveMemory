# AiveMemory

AiveMemory 为 Coding Agent 提供本地记忆、证据驱动的经验学习和可审核的 Skill 版本管理。独立程序使用 SQLite，供 AiveOS Hub、CLI 和 MCP 客户端调用。

HTTP 使用 [Gin](https://github.com/gin-gonic/gin)。stdio 和 Streamable HTTP 使用 [官方 Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk)。

## 安装与启动

使用 Go 1.25 或更新版本构建。Windows 下可将输出名改为 `aivemem.exe`。

```sh
CGO_ENABLED=0 go build -trimpath -tags=nomsgpack -o aivemem ./cmd/aivemem
```

将 `config.example.toml` 复制为 `config.toml`。设置 `AIVEMEM_ADMIN_TOKEN` 为随机高熵字符串，再启动服务。服务默认仅监听 `127.0.0.1:24810`。CLI 默认连接该地址，也可通过 `--url`、`AIVEMEM_URL` 或 TOML 中的 `client.url` 指定 Hub 地址。

```sh
./aivemem serve --config config.toml
./aivemem status --config config.toml
./aivemem search --query "构建缓存 E_BUILD_0042"
```

配置优先级为 CLI、环境变量、TOML、默认值。Go 二进制可离线处理全文检索、人工审核、反馈、规则维护和备份。启用模型后再运行 `aivemem jobs enqueue --type reindex --yes`，以建立当前 Embedding 指纹的索引。模型变更需要重新执行此命令。索引未就绪时，状态与检索响应会报告降级。

## 保存和审核

用 `POST /v1/projects` 创建项目，得到稳定项目 ID。CLI 使用带真实来源的 JSON 草案，以下内容用于本地演示。

```json
{
  "scope": { "kind": "user" },
  "type": "lesson",
  "topic_key": "reproducible-build-check",
  "title": "记录依赖锁文件",
  "content": "复现构建时，先确认当前工作区使用的依赖锁文件。",
  "evidence": [{ "kind": "observation", "reference": "demo:setup-note" }]
}
```

```sh
./aivemem remember --file lesson.json
./aivemem review MEMORY_ID --revision 1 --reason "已审核适用范围" --yes
./aivemem show MEMORY_ID
./aivemem jobs list
```

普通任务召回只使用当前有效的 active 记忆。全文匹配、技术标识符匹配和可选向量匹配通过 RRF 合并。响应先提供摘要和来源 ID，正文可按 ID 渐进读取。项目记忆可由多个授权 Runner 和 Agent 共享。Runner、Agent 和会话专属记忆需要匹配对应身份。

AiveOS 社区版连接运行时 `1.2.0` 并开启记忆总开关后，Agent 工作目录会随会话登记。记忆中心可逐目录控制采集和首轮召回，首轮查询返回最多三条已生效的相关经验。 [接口说明](docs/integration.md)

## MCP

为 Agent 单独设置 `auth.profiles`，显式列出授权项目，将该 profile 对应的凭据注入客户端环境里的 `AIVEMEM_TOKEN`。stdio 客户端启动 `aivemem mcp --config config.toml`，它会代理到运行中的 Hub 或独立内核。支持 Streamable HTTP 的客户端可连接 `http://127.0.0.1:24810/mcp` 并发送 profile Bearer Token。MCP 提供搜索、详情、上下文、候选提交、反馈、反思和 Skill 提案七项工具。

## 运维与交付

- 停止服务可使用 Ctrl+C 或 SIGTERM。退出时运行时关闭监听并释放后台租约。
- `aivemem doctor` 检查现有 SQLite 数据库。升级前使用 `aivemem backup --output /path/snapshot.db --yes` 创建一致性快照和校验清单。
- 停止服务后，使用 `aivemem restore --input /path/snapshot.db --data-dir /path/new-dir --yes` 恢复至新的数据目录。先检查恢复数据，再切换服务配置。
- 管理员可用 `aivemem export --output memory.jsonl --yes` 导出当前记忆和来源。导出期间如果继续写入，使用 SQLite 快照满足完整一致性及恢复需求。
- 归档保留历史。永久删除清理当前库中的内容、索引及由其派生的记录。由用户管理的历史快照也需要按保留策略处置。

[HTTP 与 AiveOS 接入](docs/integration.md) · [验证与复现](docs/validation.md) · [第三方来源](THIRD_PARTY_NOTICES.md)
