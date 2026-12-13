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

### 无模型自动学习

开启自动学习后，新入库的用户消息、决定和纠正按句提取，每条消息最多保留 8 个主题。同一主题在同一条消息中以最后一条识别结果为准。例如「如何安装？以后都用中文回复。本项目统一使用 pnpm。每次提交前运行测试。」会产生一条个人偏好、一条项目约定和一条项目习惯候选。助手回复不会作为用户指示。规则跳过带问号的句子、常见临时要求、含脱敏标记或代码围栏的消息。

| 类型 | 首次出现 | 后续独立证据（无反例时） |
| --- | --- | --- |
| 明确个人偏好 / 项目约定 | 90% / 85%，立即生效 | 个人偏好采用最新值 |
| 项目测试命令 | 成功后 50%，候选 | 第二次成功 70%，生效 |
| 项目工作习惯 / 修改后测试流程 | 40%，候选 | 第二次 55%，第三次 70% 生效 |

项目内按 Runner、Provider 和会话组合去重，取同一主题的最新结果。工作习惯会去掉「请」「每次」「以后」等常见开头再比较正文，不做任意同义改写匹配。候选不会自动注入会话。失败会扣分，生效后分数不足的经验转为 stale。手动删除来源会重算相关经验。

流程识别要求同一项目、Runner、Provider、会话和回合中，先入库已完成的文件修改，再收到带精确命令、匹配环境和退出码的受支持测试。流程记录两项来源，任一来源删除都会撤销该次支持。召回时同一命令的普通测试经验和对应流程合占一个名额。缺少环境的历史测试无法生成流程。重复投递仍按原事件去重。只有在新版开启学习时采集、具备学习权限且仍保留的记录可重新分析。
### 持续观察、交接和经验管理

开启学习后，服务在 SQLite 中按项目、Runner、Provider、会话和回合记录待分析事件。后台空闲时每 15 秒检查一次，每轮最多处理 32 批，每批读取同一回合最多 128 条记录。重启后继续处理，分析时重新检查凭据和目录权限。规则重学不调用外部模型，不恢复删除、过期、学习关闭期间或旧版缺少授权信息的记录。

- 用户说「不对，这个项目用 pnpm，不要再用 npm」时，项目包管理器主题更新，旧值不再贡献分数。「提交前跑测试」和「每次提交前运行测试」使用同一习惯主题。一般同义改写由可选的模型反思提出合并建议，保留审核。
- 观察器从受支持的代码检索、资料查询、文件修改、格式化和精确测试信号提取验证流程。新版 Runner 还上报结构化操作，供通用序列学习使用。测试失败后修改文件并复验通过可生成恢复候选。允许参考同一会话前一小时最多 12 条之前回合的测试。不会推断具体根因。工作流和恢复实践使用 40%、55%、70% 的独立会话晋升规则。
- 交接记忆为项目内的 episodic 类型。以下为无模型时的行为。每个会话保留最新有目标和结果的已完成回合，摘要包含目标摘录、修改标记、最近一次精确测试和助手自述。查询「继续上次任务」时优先召回同项目最近交接。摘要限于已采集内容，助手自述不构成测试证明。交接随来源回合到期清理。
- 提交、依赖、测试失败、修改后验证等查询可以按触发标签优先召回。仍需满足作用域、有效期、环境和上下文预算。召回只提供参考，不会执行命令。定时维护对同一环境的自动测试经验和修改后测试流程生成待审核 Skill，仍需验证和批准。
- 自动推断经验按最近成功证据时间衰减。每满 30 天乘以独立支持次数（上限 4），扣 10 个百分点。明确偏好、项目约定和手工接管的经验不参与。维护开启时分批检查，证据变化也会重算。单纯被召回不会增加支持次数。
- 同一用户的两个项目出现相同主题、相同内容、环境一致且各自至少 80% 的生效经验时，报告给出可晋升的记忆 ID。管理员审核后可共享到个人范围。已有跨项目测试命令仍采用独立的自动评分机制。

直接连接 AiveMemory 服务，使用管理员凭据。以下命令中的项目和记忆 ID 需替换为实际值。

```sh
aivemem learning report --project app
aivemem learning replay --project app
aivemem learning export MEMORY_ID --project app --output practices.json
aivemem learning import --project other --file practices.json
aivemem review MEMORY_ID --decision promote --revision 3 --reason "已核对多个项目的适用范围" --yes
```

对应接口为 `POST /v1/learning/report`、`replay`、`export`、`import`，均使用相同路径前缀。报告和重学接收 `{"project_id":"app"}`。报告返回等待事件数、会话数、状态计数、最近 30 条自动记忆和晋升建议。导出额外传入 `ids`，每批最多 24 条生效的 lesson 或 procedural。导出的正文可能含有项目细节，分享前应检查。导入包由目标项目 ID 和 items 组成，所有条目从候选开始，不继承来源的权限、置信度或审核状态。



从 `1.3.3` 起，回合事件可携带原始发生时间 `occurred_at`。标记为 `historical` 且缺少可靠时间的导入仅保留会话记录。学习队列会保存待处理回合，并在模型或队列恢复后检查来源权限，再继续提炼。管理员可通过 `GET /v1/status` 的 `learning` 查看待处理、重试、失败和最近完成时间。

`lesson_recall` 记录本次回合提供的经验版本。独立测试结果在命令、作用域、会话、回合、经验版本和适用环境均匹配时才计入该经验的验证。同一会话的重复结果不会重复计分。符合证据条件的短流程也可按经验召回。

授权环境执行 Skill 评估，通过 HTTP 提交环境、结果、来源和内容摘要。人工审核和发布绑定同一 digest，AiveOS 通过 Runner 安装及启用。

项目凭据可在线签发和撤销，范围限定为绑定项目，省略搜索范围时使用该项目。明文凭据仅在签发时返回，也可使用 TOML 静态授权。 [外部客户端](external-clients.md) · [OpenAPI](openapi.yaml)

可选的模型服务使用 OpenAI 兼容 `/embeddings` 和 `/chat/completions`，LLM 返回结构化对象。Rerank 发送 `POST /rerank`，请求含 `model`、`query`、`documents`、`top_n`，响应的 `results[].index` 为零基序号。模型请求禁用 URL 重定向。


### 工具序列、相似经验和语义交接

Runner 0.1.110 开始在工具事件上发送 `operation`，包含 tool、action、status。示例为 `{"tool":"shell","action":"npm.run.build","status":"done"}`。已知命令保留受限的动作名，其他工具用稳定摘要区分。文件变更仅传类别，操作字段不含参数、输出、文件路径或差异。哈希用于区分工具，并不保证无法猜出工具名。

观察器在已完成回合中检查最近一次失败或拒绝之后的成功操作，折叠相邻的同类操作。以最长窗口优先比较 2 至 8 步的连续序列，每回合最多记录 48 个不同窗口。第二个独立会话支持时出现候选，第三个会话支持后可生效并进入定时 Skill 提议。动作序列描述工作习惯，不能证明业务结果正确。

`aivemem learning clusters --project app` 或 `POST /v1/learning/clusters` 查看相似组。比较最近的项目经验和流程，按类型、状态各取最多 48 条。使用字符二元组 Jaccard 相似度（至少 0.65 且四个公共二元组），已启用且索引就绪时还使用当前版本的归一化向量（余弦至少 0.91）。校验环境、常见否定词及部分工具、路径、数字。相似组优先送入反思，合并需要审核。

配置提炼模型后，回合任务会结合上一条可用摘要和本轮预算内的观察，滚动归纳目标、诊断、尝试、决策、进展和下一步。使用同一次模型调用生成经验与交接，校验用户来源并保留依赖关系。前文缺失、超预算、模型不可用或摘要缺少有效引用时，使用可用上下文或本地摘录。摘要有损，核验时以原始证据为准。

### 独立 Agent 和命令

自动生成的 Skill 候选在 assets 下包含 Claude Code 和 OpenCode 的 Agent 与命令 Markdown 文件，共用 Skill 的版本、评估、审核和发布摘要。Agent 用于只读审查，命令用于按需执行检查。发布后可以分别导出到新文件。

```sh
aivemem capability SKILL_ID claude agent --output reviewer.md
aivemem capability SKILL_ID opencode command --output verify.md
```

HTTP 接口为 `POST /v1/skills/:id/capability`，请求示例为 `{"provider":"claude","kind":"command"}`。返回目标相对路径、正文、版本和摘要。CLI 只写用户指定的新文件，输出建议安装路径，不自动启用。导出时检查当前发布版本、评估、来源状态和修订号。如果来源已变更，需要重新生成和审核。
