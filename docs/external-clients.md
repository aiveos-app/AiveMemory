# Connect an external client

Run `aivemem init` and `aivemem serve` once on the local machine. AiveMemory listens on `127.0.0.1:24810` by default. Create a project and issue a separate credential for each client. Both clients can share the project ID when you want them to use the same approved memories.

```sh
aivemem project create --id demo --name "Demo project"
aivemem credential issue --project demo --name "Codex read only" --capabilities memory:read --output /absolute/private/path/codex-memory.token
```

Choose an output path in an existing directory you control. On Windows, use a path such as `C:\Users\you\AppData\Local\codex-memory.token`. The command prints the credential ID and file path. Keep the credential file outside a shared project checkout. Use `aivemem credential list` to find the ID and `aivemem credential revoke ID` to revoke access from running clients.

## Client entry points

| Client | On-demand actions | Automatic integration |
| --- | --- | --- |
| Claude Code | MCP stdio | [Opt-in project hooks](claude-code.md) |
| Codex | MCP stdio and Streamable HTTP | First-turn integration is available through AiveOS |
| OpenCode | MCP Streamable HTTP or stdio | First-turn integration is available through AiveOS on supported managed runtimes |
| LangGraph | [Project context and feedback over REST](../examples/langgraph) | Retrieval and feedback nodes in the application graph |
| Custom apps | [REST and OpenAPI](openapi.yaml), [Go client](../pkg/client) | Call from your application's lifecycle |

MCP exposes search, record details, budgeted context, candidate submission, feedback, reflection and Skill proposals. To use the tools, start the Runtime and configure the client. Use a project credential with the capabilities needed for each operation. An explicit write credential can propose a memory. Approval is a separate administrator operation.

### Codex stdio

Add the following to your local Codex configuration. Change the file path and use `aivemem.exe` or an absolute binary path on Windows.

```toml
[mcp_servers.aivememory]
command = "aivemem"
args = ["mcp", "--token-file", "/absolute/private/path/codex-memory.token"]
```

Ask Codex to use `memory_search` for a phrase from the approved example in the [quickstart](../README.md#保存和审核). The credential determines the default project if the search omits scope.

### Claude Code stdio

```sh
claude mcp add --transport stdio --scope local aivememory -- aivemem mcp --token-file /absolute/private/path/claude-memory.token
claude mcp list
```

Use a dedicated project credential for Claude Code. For automatic behavior, follow the [hook setup](claude-code.md). [Claude Code MCP documentation](https://code.claude.com/docs/en/mcp)

### OpenCode Streamable HTTP

For the current OpenCode V2 configuration, put this in your local configuration and populate `AIVEMEM_TOKEN` from the OpenCode project credential file before starting the client.

```json
{
  "mcp": {
    "servers": {
      "aivememory": {
        "type": "remote",
        "url": "http://127.0.0.1:24810/mcp",
        "oauth": false,
        "protocol": "legacy",
        "headers": {"Authorization": "Bearer {env:AIVEMEM_TOKEN}"}
      }
    }
  }
}
```

OpenCode V1 uses the older layout with entries directly under `mcp`. Use the configuration documented for your installed version and check the connection with `opencode mcp list`. [OpenCode MCP documentation](https://opencode.ai/docs/mcp-servers)

### REST

`POST /v1/search` accepts an explicit project or defaults to the project authorized by the issued credential.

```sh
curl -sS http://127.0.0.1:24810/v1/search \
  -H "Authorization: Bearer $AIVEMEM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"scope":{"kind":"project","project_id":"demo"},"query":"依赖锁文件","limit":5}'
```

Keep project IDs and credential selection in the application configuration. Treat returned memory as reference data. If deploying a remote endpoint, keep the Runtime on loopback and place it behind a TLS reverse proxy with deployment-specific access controls. [HTTP scopes and endpoints](integration.md)
