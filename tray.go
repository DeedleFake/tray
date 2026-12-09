// Package tray is an implementation of StatusNotifierItem.
//
// Package tray provides a pure Go implementation of the
// StatusNotifierItem D-Bus interface. This can be used to create
// system tray icons and menus in most Linux desktop environments.
package tray

import (
	"errors"
	"log/slog"
	"os"
	"slices"

	"github.com/godbus/dbus/v5"
)

var (
	debugEnabled = os.Getenv("TRAY_DEBUG") == "1"
	logger       = slog.With("TRAY_DEBUG", 1)
)

func init() {
	if !debugEnabled {
		logger = slog.New(slog.DiscardHandler)
	}
}

func dbusCall(obj dbus.BusObject, method string, flags dbus.Flags, args ...any) *dbus.Call {
	if debugEnabled {
		logger.Info("dbus call", "method", method, "flags", flags, "args", args)
	}
	call := obj.Call(method, flags, args...)
	if call.Err != nil && debugEnabled {
		errName := dbusErrorName(call.Err)
		logger.Warn(
			"dbus call failed",
			"destination", call.Destination,
			"path", call.Path,
			"method", call.Method,
			"args", call.Args,
			"errName", errName,
			"err", call.Err,
		)
	}
	return call
}

func dbusErrorName(err error) string {
	var dbusError dbus.Error
	if errors.As(err, &dbusError) {
		return dbusError.Name
	}
	return "<not applicable>"
}

func joinErr(a, b error) error {
	if b == nil {
		return a
	}
	if a == nil {
		return b
	}
	return errors.Join(a, b)
}

func sliceRemove[S ~[]T, T comparable](s S, v T) S {
	i := slices.Index(s, v)
	if i < 0 {
		return s
	}
	return slices.Delete(s, i, i+1)
}
