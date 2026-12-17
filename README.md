# go-mcp-proxy

[简体中文](README.zh-CN.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

A local Go gateway that aggregates MCP tools, prompts, resources, and resource templates behind one Streamable HTTP endpoint. Register that endpoint once per client, then manage upstream servers in one place. The gateway also provides a `stdio` adapter for local clients, an embedded dashboard, and an optional Windows notification-area icon. It does not require Docker, Node.js, or another gateway; individual upstreams may have their own dependencies.

## Quick start

Use Go **1.25 or later**. Clone this repository and build from its root:

```powershell
go build -trimpath -o go-mcp-proxy.exe .
.\go-mcp-proxy.exe serve
```

On macOS or Linux, build with `go build -trimpath -o go-mcp-proxy .` and run `./go-mcp-proxy serve`. The tray is Windows-only.

1. Open [the dashboard](http://127.0.0.1:19090/). On first launch, the gateway creates `~/.go-mcp-proxy/config.json` with distinct random HTTP and administrator tokens. On Windows the directory is `%USERPROFILE%\.go-mcp-proxy`.
2. Choose **添加服务** (Add server). Supported Windows browsers running as the gateway user can manage the dashboard directly at its configured IPv4 loopback address. Otherwise, enter `adminToken` from the local file when prompted. For a local process, enter its executable and argument array; for a remote server, enter its endpoint and any required headers. Clear **添加后立即启用** to save a service without starting it.
3. Register the gateway using [one of the connection methods below](#connect-clients). New upstreams do not need separate client entries. An already connected client may need a refresh if it does not process MCP list-change notifications.

The dashboard uses Simplified Chinese. The **全部** (All), **已启动** (Enabled) and **未启用** (Disabled) tabs filter services by their on/off switch. Enabled services include those reconnecting. **查看当前令牌** reveals the HTTP token, **随机生成新令牌** generates a preview, and **更新** applies it after confirmation. Closing the dialog discards an unapplied preview.

Select **可用工具** (Available tools) or a service's tool count to browse published tools. Search names and upstream descriptions, filter by service, and copy the exact names exposed to MCP clients. Browsing the catalog does not invoke tools.

The gateway refreshes on upstream change notifications and every 15 seconds. The open catalog follows changes, including grants and revocations. Use its refresh button to check the selected service or all connected services immediately.

## Connect clients

### Local stdio (recommended)

Set the command to the absolute path of the console build and arguments to `["stdio"]`. The adapter connects to the running gateway and reads its address and token from the local configuration. Pass `stdio -config <path>` if the daemon uses a non-default configuration.

```powershell
# Codex
codex mcp add go-mcp-proxy -- C:\Tools\go-mcp-proxy.exe stdio

# Claude Code
claude mcp add --scope user --transport stdio go-mcp-proxy -- C:\Tools\go-mcp-proxy.exe stdio
```

For omp, add this entry to the active profile's `mcp.json` (default: `~/.omp/agent/mcp.json`). In T3 Code, register the same command and argument in the environment's MCP settings:

```json
{
  "mcpServers": {
    "go-mcp-proxy": {
      "type": "stdio",
      "command": "C:\\Tools\\go-mcp-proxy.exe",
      "args": ["stdio"]
    }
  }
}
```

### Streamable HTTP

Use `http://127.0.0.1:19090/mcp` and send `Authorization: Bearer <HTTP_TOKEN>`. Read the token from the local configuration or select **查看当前令牌** in the dashboard.

If a client cannot set an authorization header, set `"allowURLToken": true` in the local configuration and restart. The endpoint becomes `http://127.0.0.1:19090/mcp/<HTTP_TOKEN>`; omit the authorization header on this route. This compatibility mode is off by default. **Treat the entire URL as a credential.** It can appear in client configuration, browser history, and proxy logs. Query-string tokens are not supported.

The gateway is loopback-only. ChatGPT's cloud service cannot connect to `127.0.0.1` on your PC. For remote integrations, see [Security](SECURITY.md) and the [OpenAI connection requirements](https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt). Do not expose an unrestricted local tool catalog to the internet.

## Configuration

[`upstreams.example.json`](upstreams.example.json) contains a sample `mcpServers` block. Copy that block into the generated configuration and replace the illustrative commands and URLs; keep the generated tokens. The gateway does not expand environment variable references in JSON values. Values under `env` are passed explicitly to local child processes; `headers` supplies literal HTTP or SSE request headers.

| Field | Behavior |
| --- | --- |
| `listen` | Numeric loopback address and port. Default: `127.0.0.1:19090`. |
| `token` | HTTP credential. It is independent from `adminToken`. |
| `adminToken` | Enables dashboard management. Used for authorization when local browser verification is unavailable. Omit to disable management. |
| `allowURLToken` | Opt-in for `/mcp/<token>`; the token must use 32–128 URL-safe letters, digits, `_`, or `-`. |
| `mcpServers` | Map of upstream IDs to definitions. IDs start with a lowercase letter and contain lowercase letters, digits, and single hyphen separators, up to 48 characters. |
| `type` | `stdio`, `http` (Streamable HTTP), or `sse` (legacy, upstream only). |
| `disabled` | Set `true` on an upstream to keep its configuration without connecting, publishing tools, prompts or resources, or affecting health checks. Defaults to `false`. |
| `command`, `args`, `env`, `cwd` | Subprocess settings for `stdio`. Prefer an absolute executable path. |
| `url`, `headers` | Remote upstream settings. Use HTTPS or loopback HTTP. Redirects are not followed. |
| `startupTimeoutMs`, `callTimeoutMs` | Per-upstream deadlines. Defaults: 30 s and 60 s. |
| `disableStandaloneSSE` | Optional on `http` upstreams that do not support a standalone SSE notification stream. |

Adding, removing, or changing an upstream does not require a restart. Invalid edits leave the last valid runtime configuration in place. Changes to the bind address, administrator token, or URL-token setting require a restart. HTTP token rotation in the dashboard is live: old credentials and active requests using them are revoked. Reopen local `stdio` client sessions or update credentials on direct HTTP clients.

To validate a file or list tools per upstream without printing tokens:

```powershell
.\go-mcp-proxy.exe check-config -config C:\Path\To\config.json
.\go-mcp-proxy.exe inspect
```

Tool and prompt names are prefixed with the upstream ID and normalized for client compatibility. Resource URIs are namespaced. A single upstream session is shared across clients; keep tools that maintain private per-client state on a separate connection. The gateway is not a multi-tenant authorization layer and does not relay every optional MCP feature, including upstream sampling, elicitation, and roots callbacks.

## Windows tray and login startup

Build a **separate** Windows GUI binary; keep the console build for `stdio` clients. Run the GUI build directly, rather than through a `cmd.exe` wrapper.

```powershell
go build -trimpath -ldflags '-H=windowsgui' -o go-mcp-proxy-server.exe .
$dir = Join-Path $HOME '.go-mcp-proxy'
New-Item -ItemType Directory -Path $dir -Force | Out-Null
$server = (Resolve-Path '.\go-mcp-proxy-server.exe').Path
$gatewayLog = Join-Path $dir 'gateway.log'
Start-Process -FilePath $server -ArgumentList "serve -tray -log-file `"$gatewayLog`""
```

Right-click **MCP Gateway** and select **重启网关** (Restart gateway) to reread the configuration, disconnect existing sessions and reconnect enabled upstreams. The tray process and scheduled task stay running. If the configuration is invalid or a new port is already in use, the gateway keeps serving its current configuration.

For automatic startup, create a task in Windows Task Scheduler with an **At log on** trigger for your account and **Run only when user is logged on**. Set its program to the full path of `go-mcp-proxy-server.exe` and its arguments to `serve -tray -log-file "<absolute path to gateway.log>"`. Stop any manually started instance before you start the scheduled one. The tray icon may be in the notification area's overflow menu. Closing a browser or MCP client does not stop the scheduled gateway.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| Connection refused | Start the gateway before opening a client; check the configured bind address and, for a scheduled task, its log. |
| HTTP `401` | Use the HTTP token, not `adminToken`. A token rotation invalidates old headers and old URLs. |
| URL entry returns `404` | Enable `allowURLToken` and restart; omit any trailing slash. |
| One upstream is unavailable | Check its command or URL, credentials and transport. The dashboard shows unavailable upstreams separately from connected ones. |
| A legacy HTTP upstream closes during initialization | If it accepts ordinary MCP POST requests but does not provide a standalone event stream, try `disableStandaloneSSE`. |

## License

[MIT](LICENSE). Built with the [official Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk) and [Fyne Systray](https://github.com/fyne-io/systray).
