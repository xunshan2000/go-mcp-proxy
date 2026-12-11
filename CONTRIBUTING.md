# Contributing

Use Go 1.25 or later. This repository embeds its HTML, CSS, JavaScript, and Windows notification-area icon in the Go binary; no frontend build step is required.

```sh
go test -count=1 ./...
go vet ./...
go build ./...
```

- Run `gofmt` on changed Go files. Keep fixes focused and add tests for observable protocol, compatibility, or security behavior.
- Run the gateway with `serve -config <file>` and a disposable loopback configuration when testing the dashboard or transport. For Windows tray changes, also build with `-ldflags '-H=windowsgui'` and verify the notification icon and menu.
- Document user-visible changes in both README files. Include your OS, Go version, and the steps or commands you used to verify the change in your pull request.
- Never commit runtime configuration, credentials, tokenized URLs, logs, or application binaries. Use [private vulnerability reporting](SECURITY.md) for security issues.
