//go:build !windows

package main

import (
	"context"
	"errors"
	"log/slog"
)

func withTray(context.Context, string, *slog.Logger, func(context.Context) error) error {
	return errors.New("-tray is available only on Windows")
}
