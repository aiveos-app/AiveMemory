# Third-party components and references

`go.mod` and `go.sum` pin the complete dependency graph. Sources and license texts are available at the pinned versions, also in the Go module cache after `go mod download`.

| Direct component | Locked version | License | Use |
| --- | --- | --- | --- |
| [Gin](https://github.com/gin-gonic/gin) | v1.10.1 | MIT | HTTP routing and middleware |
| [Official Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk) | v1.4.0 | MIT | Tool schemas, Streamable HTTP, stdio |
| [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | v1.42.2 | BSD-shaped license in the module | SQLite driver with portable FTS5 |
| [SQLite](https://sqlite.org/copyright.html) | Distributed inside the pinned driver | Public domain | SQL, WAL, FTS5 and BM25 |
| [go-toml](https://github.com/pelletier/go-toml) | v2.2.4 | MIT | Strict configuration decoding |
| [go-yaml](https://github.com/go-yaml/yaml) | v3.0.1 | Apache-2.0 and MIT, as described in the module license | Agent Skill frontmatter |

## Design references

- Engram at `11521f4f3776db6d94dc17c11731bad35b71c7bc` (MIT) informed the SQLite and FTS store boundary, pragmatic project naming, and thin transports. Reviewed `internal/store/store.go` and the memory-core and interfaces docs. AiveMemory implements optimistic revisions and permission predicates for its own schema. [Engram](https://github.com/Gentleman-Programming/engram/tree/11521f4f3776db6d94dc17c11731bad35b71c7bc)
- AgentMemory, ECC, MemSearch, SkillHone, Tigerless, Self-Improvement, Claudeception, Compound Engineering and OpenClaw informed learning, maintenance and Skill review designs. Source files and commits are recorded in the learning references. [Learning references](docs/learning-references.md)
- AgentMemory issue 926 informed the transport-level project-isolation regression. [Upstream issue](https://github.com/rohitg00/agentmemory/issues/926)
- The Agent Skills specification informed the package and frontmatter parser. [Agent Skills specification](https://agentskills.io/specification)
- Qwen3 Embedding documentation informed the example query instruction and external provider setup. llama.cpp and ONNX Runtime were assessed as external inference options. SQLite alternatives were assessed for portability. [Qwen3 Embedding](https://huggingface.co/Qwen/Qwen3-Embedding-0.6B) · [llama.cpp](https://github.com/ggml-org/llama.cpp) · [ONNX Runtime](https://onnxruntime.ai/docs/get-started/with-c.html) · [ncruces/go-sqlite3](https://github.com/ncruces/go-sqlite3) · [sqlite-vec](https://github.com/asg017/sqlite-vec)

The referenced applications informed design. The runtime uses their public interfaces and the dependencies listed in `go.mod`. No application source from `ref/` is redistributed with AiveMemory.
