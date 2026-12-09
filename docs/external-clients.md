# Connect an external client

Start AiveMemory at the default address `127.0.0.1:24810`. For manual setup, run `aivemem init` and `aivemem serve`. Clients can share a project's approved memories with separate credentials. [Installation](releases.md)

```sh
aivemem project create --id demo --name "Demo project"
aivemem credential issue --project demo --name "Codex read only" --capabilities memory:read --output /absolute/private/path/codex-memory.token
```

Save the credential in an existing private directory outside the project, such as `C:\Users\you\AppData\Local\codex-memory.token` on Windows. The issue command prints its ID and path. Find the ID with `aivemem credential list` and revoke access with `aivemem credential revoke ID`.

## Client entry points

| Client | Transport | Automatic integration |
| --- | --- | --- |
| Claude Code | MCP stdio | [Opt-in project hooks](claude-code.md) |
| Codex | MCP stdio or Streamable HTTP | AiveOS first-turn integration |
| OpenCode | MCP Streamable HTTP or stdio | AiveOS first-turn integration on supported managed runtimes |
| LangGraph | [REST context and feedback](../examples/langgraph) | Retrieval and feedback nodes |
| Custom apps | [REST and OpenAPI](openapi.yaml), [Go client](../pkg/client) | |

MCP exposes search, record details, budgeted context, candidate submission, feedback, reflection and Skill proposals. Match the credential's capabilities to the tools. A write credential can submit candidates for an administrator to approve.

### Codex stdio

Set the token path in your Codex configuration. On Windows, use `aivemem.exe` or an absolute binary path.

```toml
[mcp_servers.aivememory]
command = "aivemem"
args = ["mcp", "--token-file", "/absolute/private/path/codex-memory.token"]
```

Test `memory_search` with a phrase from the approved lesson. Searches without a scope use the credential's project. [Quickstart](../README.md#保存审核并检索第一条记忆)

### Claude Code stdio

```sh
claude mcp add --transport stdio --scope local aivememory -- aivemem mcp --token-file /absolute/private/path/claude-memory.token
claude mcp list
```

[Automatic hook setup](claude-code.md) · [Claude Code MCP documentation](https://code.claude.com/docs/en/mcp)

### OpenCode Streamable HTTP

For OpenCode V2, set `AIVEMEM_TOKEN` from its project credential file before starting the client.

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

OpenCode V1 puts servers directly under `mcp`. Check the connection with `opencode mcp list`. [OpenCode MCP documentation](https://opencode.ai/docs/mcp-servers)

### REST

`POST /v1/search` accepts an explicit project and defaults to the credential's project.

```sh
curl -sS http://127.0.0.1:24810/v1/search \
  -H "Authorization: Bearer $AIVEMEM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"scope":{"kind":"project","project_id":"demo"},"query":"依赖锁文件","limit":5}'
```

Configure the project ID and credential in the application, and treat returned memory as reference data. The CLI and Go client require HTTPS for remote endpoints. A TLS reverse proxy can provide HTTPS. [LAN listening](releases.md#局域网访问) · [HTTP scopes and endpoints](integration.md)
