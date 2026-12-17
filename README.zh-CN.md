# go-mcp-proxy

[English](README.md) · [安全说明](SECURITY.md) · [贡献指南](CONTRIBUTING.md)

把多个 MCP 服务聚合到一个本机网关。Codex、Claude Code、omp、T3 Code 等客户端只登记一次，之后在网关增删上游，不用逐个修改客户端。支持 Streamable HTTP、本机 `stdio` 转接、浏览器管理界面和 Windows 通知区域图标。网关自身不需要 Docker、Node.js 或第二套网关；上游程序另有依赖时按其说明安装。

## 安装与启动

需要 **Go 1.25 或更新版本**。克隆仓库后，在项目根目录运行：

```powershell
go build -trimpath -o go-mcp-proxy.exe .
.\go-mcp-proxy.exe serve
```

macOS / Linux 使用 `go build -trimpath -o go-mcp-proxy .` 和 `./go-mcp-proxy serve`。托盘仅支持 Windows。

打开 [管理界面](http://127.0.0.1:19090/)。首次启动会创建 `~/.go-mcp-proxy/config.json`（Windows：`%USERPROFILE%\.go-mcp-proxy\config.json`），并生成互相独立的 HTTP 令牌和管理令牌。Windows 下，同一用户用 Edge、Chrome 等支持的浏览器直接访问本机 IPv4 监听地址即可管理。其他环境或身份校验失败时，请使用该文件中的 `adminToken` 授权。

- `stdio` 上游填写可执行程序、参数数组，可选环境变量和工作目录。
- Streamable HTTP 或 SSE 上游填写地址和所需请求头；仅接受 HTTPS 或回环地址上的 HTTP。
- 添加时可以取消「添加后立即启用」。列表开关可随时启停服务，停用后保留配置、停止连接并撤下对应工具、提示和资源。也可在 `mcpServers` 的对应服务中设置 `"disabled": true`。省略时默认启用，停用不计入连接故障。
- 「全部」「已启动」「未启用」按开关状态筛选。「已启动」也包含暂时未连接、正在重试的服务。
- 点「可用工具」浏览所有已发布的工具，或点服务行中的工具数量查看该服务的工具。可按名称、用途或调用名搜索，复制带网关前缀的调用名。说明来自上游，查看时不会调用工具。
- 网关收到变更通知后会重新拉取工具列表，也会每 15 秒检查一次。授权变化后，可在工具弹窗右上角点刷新，立即检查所选服务或全部已连接服务。已打开的列表会自动跟随变更；不处理列表变更通知的客户端可能需要重新连接。
- 可参考 [上游配置样例](upstreams.example.json)。把样例的 `mcpServers` 合并到本机配置，替换示例内容，保留自动生成的令牌。完整字段见 [英文配置表](README.md#configuration)。

## 连接客户端

**本机优先用 `stdio`。** 命令填控制台版 `go-mcp-proxy.exe` 的绝对路径，参数只填 `stdio`。Codex、Claude Code 的登记命令及 omp 配置例子见 [客户端接入](README.md#connect-clients)；T3 Code 在环境级 MCP 设置登记同一个命令。转接程序会读取正在运行的网关地址和令牌；使用自定义配置文件时，参数改为 `stdio -config <配置文件>`。

**直接用 HTTP。** 地址为 `http://127.0.0.1:19090/mcp`，请求头为 `Authorization: Bearer <HTTP令牌>`。点击「查看当前令牌」即可查看和复制。「随机生成新令牌」只生成预览，点击「更新」并确认后才会使旧令牌失效。关闭弹窗会丢弃未提交的令牌。

**URL 令牌兼容模式。** 只有客户端不能设置请求头时才建议启用。在配置里加 `"allowURLToken": true` 并重启，然后使用 `http://127.0.0.1:19090/mcp/<HTTP令牌>`，该路由不应再带 Authorization 请求头。轮换后旧令牌和旧链接立即失效；直连 HTTP 的客户端需更新凭据，`stdio` 客户端重开会话即可读取新令牌。不要在聊天、截图、工单或日志中分享完整 URL。

ChatGPT 云端不能直接访问你的 `127.0.0.1`。网关不会绑定公网地址。要接远端服务，先查看 [OpenAI 的连接要求](https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt)，并用独立、最小权限的工具入口，不要直接共享本机的 SSH、数据库写入或命令执行工具。

## Windows 托盘与自启

另建无控制台版，客户端仍使用原来的控制台版连接：

```powershell
go build -trimpath -ldflags '-H=windowsgui' -o go-mcp-proxy-server.exe .
$dir = Join-Path $HOME '.go-mcp-proxy'
New-Item -ItemType Directory -Path $dir -Force | Out-Null
$server = (Resolve-Path '.\go-mcp-proxy-server.exe').Path
$gatewayLog = Join-Path $dir 'gateway.log'
Start-Process -FilePath $server -ArgumentList "serve -tray -log-file `"$gatewayLog`""
```

右键点击托盘图标 **MCP Gateway**，可选择「打开管理界面」或「重启网关」。重启会重新读取配置，断开现有会话并重新连接已启用的上游。托盘进程和计划任务会继续运行。配置无效或新端口被占用时，网关会提示错误并继续使用原配置。

Windows 可能会把图标折叠在通知区域的隐藏图标中。要登录自启，可在任务计划程序添加当前用户的「登录时」触发器，程序直接指向无控制台版，不要经 `cmd.exe` 包装。完整参数见 [Windows 启动说明](README.md#windows-tray-and-login-startup)。同一地址只运行一个实例，关浏览器或客户端不会关闭网关。

## 日常维护

- 编辑上游定义会热更新。无效配置会保留上一份有效运行状态，不会清空现有服务。
- 修改地址、管理令牌或 URL 令牌开关，需要重启网关。从界面轮换 HTTP 令牌不需要重启。
- `go-mcp-proxy.exe check-config` 验证配置；`go-mcp-proxy.exe inspect` 统计当前可见工具。
- 网关会公开上游工具、提示、资源及资源模板，并给名称或 URI 加上上游标识。它不是多租户权限隔离系统，不转发上游的 sampling、elicitation 和 roots 回调。有独立会话状态的服务适合继续直连。

项目采用 [MIT 许可证](LICENSE)。
