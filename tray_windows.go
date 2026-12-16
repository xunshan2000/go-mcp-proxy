package main

import (
	"context"
	_ "embed"
	"log/slog"
	"net"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

//go:embed tray.ico
var trayIcon []byte

func withTray(ctx context.Context, path string, cfg config, logger *slog.Logger) error {
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan error, 1)
	systray.Run(func() {
		systray.SetIcon(trayIcon)
		systray.SetTooltip("MCP Gateway")
		open := systray.AddMenuItem("打开管理界面", "打开 MCP 网关管理界面")
		restart := systray.AddMenuItem("重启网关", "重新加载配置并连接所有上游服务")
		go func() {
			finished <- runTray(ctx, path, cfg, listener, logger, open, restart)
			systray.Quit()
		}()
	}, cancel)
	cancel()
	return <-finished
}

func runTray(ctx context.Context, path string, cfg config, listener net.Listener, logger *slog.Logger, open, restart *systray.MenuItem) error {
	// Keep the tray and its scheduled process alive across server lifetimes.
	start := func(cfg config, listener net.Listener) (context.CancelFunc, <-chan error) {
		life, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			g := newGateway(logger)
			err := serveListener(life, g, listener, path, cfg)
			g.close()
			done <- err
		}()
		return stop, done
	}
	stop, done := start(cfg, listener)
	for {
		select {
		case err := <-done:
			stop()
			return err
		case <-open.ClickedCh:
			address := windows.StringToUTF16Ptr("http://" + cfg.Listen + "/")
			if err := windows.ShellExecute(0, nil, address, nil, nil, windows.SW_SHOWNORMAL); err != nil {
				logger.Warn("opening gateway dashboard", "error", err)
			}
		case <-restart.ClickedCh:
			next, err := readConfig(path)
			var replacement net.Listener
			if err == nil && next.Listen != cfg.Listen {
				replacement, err = net.Listen("tcp", next.Listen)
			}
			if err != nil {
				logger.Warn("gateway restart rejected", "error", err)
				message := windows.StringToUTF16Ptr("当前网关仍在运行。\n" + err.Error())
				_, _ = windows.MessageBox(0, message, windows.StringToUTF16Ptr("重启网关失败"), windows.MB_ICONERROR)
				continue
			}
			restart.Disable()
			restart.SetTitle("正在重启…")
			logger.Info("restarting gateway")
			stop()
			<-done
			if replacement == nil {
				replacement, err = net.Listen("tcp", next.Listen)
				if err != nil {
					return err
				}
			}
			cfg = next
			stop, done = start(cfg, replacement)
			restart.SetTitle("重启网关")
			restart.Enable()
		}
	}
}
