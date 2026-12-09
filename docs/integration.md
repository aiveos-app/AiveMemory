# HTTP 与 AiveOS 接入

除 `GET /healthz` 外，HTTP 请求使用 `Authorization: Bearer <token>`。管理员凭据仅配置在 Hub 或本机管理客户端。REST 错误含 `error.code`、`error.message` 和 `request_id`。无权访问的对象与不存在的对象返回相同的资源错误。冲突返回 409。集合使用 `items`，可用 `limit` 和 `offset` 分页。

Gin 管理 REST 路由、认证和请求体上限。Gin 的 `/mcp` 路由在认证后调用官方 Go MCP SDK 的 `mcp.NewStreamableHTTPHandler`，stdio 子命令运行 SDK 的 `mcp.StdioTransport`。

## HTTP 操作

| 路径 | 操作 |
| --- | --- |
| `GET /healthz`、`GET /v1/status` | 进程健康、数据库、模型、索引和任务状态 |
| `GET /v1/profile` | 查看当前凭据绑定的主体 |
| `GET/POST /v1/credentials`、`DELETE /v1/credentials/{id}` | 管理员列出、签发和撤销项目凭据 |
| `GET/POST /v1/projects`、`GET/POST /v1/project-bindings` | 项目及 Runner/Provider/工作目录的确认映射 |
| `POST /v1/project-directories/discover`、`GET /v1/project-directories`、`PATCH /v1/project-directories/:id` | 自动登记 Runner 工作目录，读取目录和 Agent 的项目关联，控制目录记忆 |
| `POST /v1/events` | 提交完成回合的脱敏来源和幂等键 |
| `GET/POST /v1/memories` | 列表和新建，支持 `kind`、`project_id`、`type` 和 `status` 过滤 |
| `GET/PATCH/DELETE /v1/memories/{id}` | 详情、带 `version` 的更新、归档后的永久删除，删除版本在查询参数中 |
| `GET /v1/memories/{id}/revisions`、`POST /v1/memories/{id}/review` | 历史和审核 |
| `POST /v1/search`、`POST /v1/context`、`POST /v1/feedback` | 记忆召回和独立验证反馈 |
| `POST /v1/lessons/context` | 按首轮任务检索当前项目的已批准经验摘要 |
| `GET/POST /v1/jobs`、`GET /v1/jobs/{id}`、`POST /v1/jobs/{id}/cancel` | 后台任务和取消 |
| `GET /v1/skills`、`GET /v1/skills/{id}`、`GET /v1/skills/{id}/versions/{version}` | Skill 列表、当前发布指针、版本包 |
| `POST /v1/skills/candidates`、`POST /v1/skills/{id}/versions/{version}/evaluation` | 来源提案及外部测试结果 |
| `POST /v1/skills/{id}/versions/{version}/review`、`POST /v1/skills/{id}/publish`、`POST /v1/skills/{id}/rollback` | 审核、发布和回滚 |
| `GET /v1/audit`、`POST /v1/backup` | 审计与服务端快照任务 |

搜索请求使用 `query`、`scope`、`limit` 和可选 `applicability`。从 `1.2.1` 起，可使用 `offset` 对本次检索排序后的候选结果翻页。响应的 `has_more` 表示候选中还有后续结果。上下文请求接受 `token_budget`。回传的 `degraded` 包含关闭、缺少当前索引、超时等原因。上下文的 `reference_only` 表示其内容的信任级别。

首轮经验查询提交 `project_id` 和任务 `query`。内核校验项目授权，在本机 SQLite 全文和标识符索引中查找当前生效的项目经验。响应 `items` 最多含三条，每条提供 `id`、`revision`、`title` 和 `summary`。空查询、无匹配及含凭据特征的查询返回空列表。带有额外适用条件的经验可通过显式检索时提供条件来召回。

## AiveOS 连接

AiveOS 社区版的 Hub 使用私有内核凭据。Runner 通过 Hub 现有会话和 Runner 认证传输边界登记工作目录并发送脱敏事件。同一台 Runner 的同一目录默认共用项目并启用记忆。已有确认映射继续生效。Hub 以可信头部传入 `X-AiveMemory-Runner`、`X-AiveMemory-Provider`、`X-AiveMemory-Session`，并用目录 ID 约束项目事件及经验召回。直接连接内核的受限 Runner profile 使用服务器配置的身份。事件重试复用相同的幂等键。原始会话及其回放仍由 Runner 原生运行时保存。

Skill 评估由授权环境执行，并经 HTTP 提交环境、结果、来源和内容摘要。人工审核和发布绑定同一 digest。安装和启用由 AiveOS 通过 Runner 执行。

新签发的项目凭据可以在服务运行中使用和撤销。它们的作用域限定为指定项目，省略搜索范围时也会使用该项目。明文凭据仅在签发时返回。旧版 TOML 静态授权继续可用。 [外部客户端](external-clients.md) · [OpenAPI](openapi.yaml)

模型服务属于独立可选组件。OpenAI 兼容 Embedding 请求使用 `/embeddings`，LLM 使用 `/chat/completions` 结构化对象。Rerank 适配器使用 `POST /rerank`，请求字段为 `model`、`query`、`documents`、`top_n`，响应使用 `results[].index` 的零基序号。同一配置中的 URL 重定向被禁用。
