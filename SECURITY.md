# Security policy

## Reporting a vulnerability

Use GitHub's **Security > Report a vulnerability** form for private reports. Include the affected commit or version, impact, and a minimal reproduction using a disposable setup. Do not submit live tokens, tokenized URLs, internal endpoints, or tool output containing private data. If private reporting is unavailable, open an issue asking for a private reporting channel and omit the details.

## Deployment model

- The gateway binds only to a numeric loopback address. It is intended for a trusted local user, not as a public or multi-tenant gateway. On Windows, keep the configuration under your user profile with an ACL limited to your account and trusted system administrators; on Unix use an owner-only directory and file.
- `/mcp` and `/healthz` require an HTTP Bearer token. With `adminToken` configured, dashboard operations require that credential or a verified local Windows browser request. The latter checks the exact IPv4 loopback connection, browser process name, Windows user and same-origin request headers. Treat all programs running under that account as trusted; a process name alone does not establish browser identity. Omit `adminToken` to disable dashboard management. Never forward the dashboard or `/api/` outside the machine.
- The gateway does not distinguish authorized MCP clients by tool, identity, or project. Possession of the HTTP credential grants access to the configured catalog, including any write-capable or process-execution tools. Use a separate instance with explicitly selected, least-privilege upstreams for external clients. Do not assume a client confirmation prompt is an access-control boundary.
- Prefer an HTTPS-based authenticated tunnel or reverse proxy for external access. Do not expose a local gateway that has production database, SSH, or other privileged tools. Ensure any proxy serves only intended routes and does not expose dashboard or management APIs.
- Path credentials are disabled by default. When enabled, treat the entire `/mcp/<token>` URL as a secret. It can be captured by clients, monitoring, access logs, or screenshots even if gateway logs omit it. Prefer the `Authorization` header. If a tokenized URL leaks, rotate the HTTP token in the dashboard and update affected clients.
- Defining a `stdio` upstream starts a program under the gateway user's permissions. Treat the upstream configuration and administrator token as equivalent to permission to run code as that user. Review tool descriptions and tool output as untrusted input.
