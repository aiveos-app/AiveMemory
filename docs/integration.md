# HTTP 与 AiveOS 接入

业务请求使用 `Authorization: Bearer <token>`，`GET /healthz` 可直接访问。管理员凭据仅供 Hub 和本机管理客户端使用。

REST 错误返回 `error.code`、`error.message` 和 `request_id`。对象缺失或越权访问共用同一错误，冲突返回 409。集合用 `limit` 和 `offset` 分页，结果位于 `items`。

Gin 处理路由、认证和请求体上限。认证后，`/mcp` 调用 Go MCP SDK 的 `mcp.NewStreamableHTTPHandler`，stdio 子命令使用 `mcp.StdioTransport`。

## HTTP 操作

| 路径 | 操作 |
| --- | --- |
| `GET /healthz`、`GET /v1/status` | 进程健康、数据库、模型、索引和任务状态 |
| `GET /v1/profile` | 查看当前凭据绑定的主体 |
| `GET/POST /v1/credentials`、`DELETE /v1/credentials/{id}` | 管理员列出、签发和撤销项目凭据 |
| `GET/POST /v1/projects`、`GET/POST /v1/project-bindings` | 项目及 Runner/Provider/工作目录的确认映射 |
| `POST /v1/project-directories/discover`、`GET /v1/project-directories`、`PATCH /v1/project-directories/:id` | 自动登记 Runner 工作目录，读取目录和 Agent 的项目关联，控制目录记忆 |
| `POST /v1/events` | 提交脱敏的会话事件、来源和幂等键 |
| `GET /v1/observations`、`DELETE /v1/observations/{id}` | 查询和删除会话记录，支持按项目、执行机、会话、类型或关键词筛选 |
| `GET/POST /v1/memories` | 列表和新建，支持 `kind`、`project_id`、`type` 和 `status` 过滤 |
| `GET/PATCH/DELETE /v1/memories/{id}` | 详情、带 `version` 的更新、归档后的永久删除，删除版本在查询参数中 |
| `GET /v1/memories/{id}/revisions`、`POST /v1/memories/{id}/review` | 历史和审核 |
| `POST /v1/search`、`POST /v1/context`、`POST /v1/feedback` | 记忆召回和独立验证反馈 |
| `POST /v1/lessons/context` | 按首轮任务检索生效的项目经验及适用的个人和通用知识 |
| `GET/POST /v1/jobs`、`GET /v1/jobs/{id}`、`POST /v1/jobs/{id}/cancel` | 后台任务和取消 |
| `GET /v1/skills`、`GET /v1/skills/{id}`、`GET /v1/skills/{id}/versions/{version}` | Skill 列表、当前发布指针、版本包 |
| `POST /v1/skills/candidates`、`POST /v1/skills/{id}/versions/{version}/evaluation` | 来源提案及外部测试结果 |
| `POST /v1/skills/{id}/versions/{version}/review`、`POST /v1/skills/{id}/publish`、`POST /v1/skills/{id}/rollback` | 审核、发布和回滚 |
| `GET /v1/audit`、`POST /v1/backup` | 审计与服务端快照任务 |

搜索参数为 `query`、`scope`、`limit` 和可选 `applicability`。`offset` 对排序后的候选分页，`has_more` 表示还有候选。从 `1.3.3` 起，搜索返回检索候选范围内的 `total`，会话记录、记忆、Skill 和任务列表也返回按当前筛选计算的 `total`。上下文请求接受 `token_budget`，响应以 `reference_only` 标明信任级别，`degraded` 列出关闭、缺少当前索引或超时等原因。

首轮经验查询提交 `project_id`、`query` 和可用的 `applicability` 条件。内核校验项目授权，用 SQLite 查找相关的生效经验，并按权限使用当前用户的个人偏好和满足全部适用条件的通用经验。同一主题以项目经验优先。`items` 最多三条，包含 `id`、`revision`、`title` 和 `summary`。空查询或含凭据特征的查询返回空列表。

## AiveOS 连接

AiveOS 社区版 Hub 使用私有内核凭据。Runner 通过 Hub 会话和 Runner 认证登记工作目录、发送脱敏事件。同一 Runner 的同一目录默认共用项目并启用记忆，已有确认映射优先。

Hub 通过可信头部传入 `X-AiveMemory-Runner`、`X-AiveMemory-Provider` 和 `X-AiveMemory-Session`，用目录 ID 限定项目事件及经验召回。直连内核的受限 Runner profile 使用服务端配置的身份。重试复用事件幂等键，原始会话和回放由 Runner 原生运行时保存。

从 `1.3.2` 起，`GET /v1/status` 返回 `automatic_capture`、`observations` 和 `automatic_learning`。Runner 在提交 `user_prompt`、`tool_activity` 和 `assistant_reply` 等事件前筛查内容，内核继续校验长度和敏感文本。采集结果可通过 `GET /v1/observations` 查看，`query`、`kind`、`project_id`、`runner_id`、`session_id` 可组合使用。默认启用自动学习，带证据的经验可自动生效，并在记忆详情保留来源和修订。关闭学习时仍可保存和查看会话记录。

从 `1.3.3` 起，回合事件可携带原始发生时间 `occurred_at`。标记为 `historical` 且缺少可靠时间的导入仅保留会话记录。学习队列会保存待处理回合，并在模型或队列恢复后检查来源权限，再继续提炼。管理员可通过 `GET /v1/status` 的 `learning` 查看待处理、重试、失败和最近完成时间。

`lesson_recall` 记录本次回合提供的经验版本。独立测试结果在命令、作用域、会话、回合、经验版本和适用环境均匹配时才计入该经验的验证。同一会话的重复结果不会重复计分。符合证据条件的短流程也可按经验召回。

授权环境执行 Skill 评估，通过 HTTP 提交环境、结果、来源和内容摘要。人工审核和发布绑定同一 digest，AiveOS 通过 Runner 安装及启用。

项目凭据可在线签发和撤销，范围限定为绑定项目，省略搜索范围时使用该项目。明文凭据仅在签发时返回，也可使用 TOML 静态授权。 [外部客户端](external-clients.md) · [OpenAPI](openapi.yaml)

可选的模型服务使用 OpenAI 兼容 `/embeddings` 和 `/chat/completions`，LLM 返回结构化对象。Rerank 发送 `POST /rerank`，请求含 `model`、`query`、`documents`、`top_n`，响应的 `results[].index` 为零基序号。模型请求禁用 URL 重定向。
