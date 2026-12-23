package core

import "log/slog"

func logWarn(what string, err error) { slog.Warn(what+" failed", "error", err) }

// Warn logs what failed in the background.
func (a *App) Warn(what string, err error) { a.warn(what, err) }
