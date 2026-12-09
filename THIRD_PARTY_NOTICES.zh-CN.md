# 第三方组件与参考资料

`go.mod` 和 `go.sum` 锁定了完整的依赖关系。可在对应版本的源码中查看许可证文本。运行 `go mod download` 后，也可在 Go 模块缓存中查看源码和许可证。

| 直接依赖组件 | 锁定版本 | 许可证 | 用途 |
| --- | --- | --- | --- |
| [Gin](https://github.com/gin-gonic/gin) | v1.10.1 | MIT | HTTP 路由与中间件 |
| [官方 Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk) | v1.4.0 | MIT | 工具模式定义、Streamable HTTP 和 stdio |
| [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | v1.42.2 | 模块所附的 BSD 风格许可证 | 支持跨平台 FTS5 的 SQLite 驱动 |
| [SQLite](https://sqlite.org/copyright.html) | 随锁定版本的驱动一同分发 | 公有领域 | SQL、WAL、FTS5 和 BM25 |
| [go-toml](https://github.com/pelletier/go-toml) | v2.2.4 | MIT | 严格解析配置 |
| [go-yaml](https://github.com/go-yaml/yaml) | v3.0.1 | Apache-2.0 和 MIT，详见模块许可证 | 解析 Agent Skill 的前置元数据 |

## 设计参考

- Engram 的 `11521f4f3776db6d94dc17c11731bad35b71c7bc` 提交采用 MIT 许可证。AiveMemory 参考了其 `internal/store/store.go`、记忆核心与接口文档，用于确定 SQLite 和 FTS 的存储层边界、项目命名方式以及轻量的传输层设计。AiveMemory 针对自身的数据模式实现了乐观版本控制和权限判定。 [Engram](https://github.com/Gentleman-Programming/engram/tree/11521f4f3776db6d94dc17c11731bad35b71c7bc)
- 学习、维护和 Skill 审核的设计参考了 AgentMemory、ECC、MemSearch、SkillHone、Tigerless、Self-Improvement、Claudeception、Compound Engineering 和 OpenClaw。相关源文件与提交记录见学习参考资料。 [学习参考资料](docs/learning-references.md)
- 传输层的项目隔离回归测试参考了 AgentMemory 的第 926 号议题。 [上游议题](https://github.com/rohitg00/agentmemory/issues/926)
- Skill 包和前置元数据解析器参考了 Agent Skills 规范。 [Agent Skills 规范](https://agentskills.io/specification)
- 示例查询指令和外部模型服务配置参考了 Qwen3 Embedding 文档。选型时评估了 llama.cpp 和 ONNX Runtime 作为外部推理方案，也评估了 SQLite 相关替代方案的可移植性。 [Qwen3 Embedding](https://huggingface.co/Qwen/Qwen3-Embedding-0.6B) · [llama.cpp](https://github.com/ggml-org/llama.cpp) · [ONNX Runtime](https://onnxruntime.ai/docs/get-started/with-c.html) · [ncruces/go-sqlite3](https://github.com/ncruces/go-sqlite3) · [sqlite-vec](https://github.com/asg017/sqlite-vec)

上述应用为设计提供参考。AiveMemory 运行时使用其公开接口以及 `go.mod` 列出的依赖。`ref/` 下的应用源码仅供设计参考，独立于 AiveMemory 的发行内容。
