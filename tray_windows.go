package main

import (
	"context"
	_ "embed"
	"log/slog"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

//go:embed tray.ico
var trayIcon []byte

func withTray(ctx context.Context, url string, logger *slog.Logger, run func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- run(ctx)
		<-ready
		systray.Quit()
	}()
	systray.Run(func() {
		systray.SetIcon(trayIcon)
		systray.SetTooltip("MCP Gateway")
		open := systray.AddMenuItem("打开管理界面", "打开 MCP 网关管理界面")
		close(ready)
		go func() {
			address := windows.StringToUTF16Ptr(url)
			for {
				select {
				case <-ctx.Done():
					return
				case <-open.ClickedCh:
					if err := windows.ShellExecute(0, nil, address, nil, nil, windows.SW_SHOWNORMAL); err != nil {
						logger.Warn("opening gateway dashboard", "error", err)
					}
				}
			}
		}()
	}, cancel)
	cancel()
	return <-finished
}
