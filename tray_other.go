//go:build !windows

package main

import (
	"context"
	"errors"
	"log/slog"
)

func withTray(context.Context, string, config, *slog.Logger) error {
	return errors.New("-tray is available only on Windows")
}
