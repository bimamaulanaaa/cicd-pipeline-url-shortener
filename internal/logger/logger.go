// Package logger wraps zerolog with a small, printf-compatible API used
// across the service. Output uses zerolog's ConsoleWriter so logs are
// human-readable in journalctl and Grafana Loki Explore.
package logger

import (
	"io"
	"os"
	"time"

	"github.com/rs/zerolog"
)

// Logger is a thin wrapper around zerolog.Logger. The zero value is a no-op
// logger, safe to use in tests without explicit construction.
type Logger struct {
	zl zerolog.Logger
}

// New returns a Logger writing to stdout via zerolog.ConsoleWriter. Colors
// are enabled only when stdout is a TTY (suppressed under journald/CI).
func New() *Logger {
	return NewWithWriter(os.Stdout)
}

// NewWithWriter is like New but lets callers redirect output (used in tests).
func NewWithWriter(w io.Writer) *Logger {
	zerolog.TimeFieldFormat = time.RFC3339

	out := zerolog.ConsoleWriter{
		Out:        w,
		TimeFormat: time.RFC3339,
		NoColor:    !isTTY(w),
	}

	zl := zerolog.New(out).With().Timestamp().Logger()
	return &Logger{zl: zl}
}

// NewNop returns a Logger that discards all output. Useful for tests where
// log noise would be distracting.
func NewNop() *Logger {
	return &Logger{zl: zerolog.Nop()}
}

// Info logs at INFO level. `format` accepts printf-style verbs when args
// are provided; pass it as a plain string when none are.
func (l *Logger) Info(format string, args ...any) {
	if len(args) == 0 {
		l.zl.Info().Msg(format)
		return
	}
	l.zl.Info().Msgf(format, args...)
}

// Error logs at ERROR level. Same format/args contract as Info.
func (l *Logger) Error(format string, args ...any) {
	if len(args) == 0 {
		l.zl.Error().Msg(format)
		return
	}
	l.zl.Error().Msgf(format, args...)
}

// Fatal logs at ERROR level and terminates the process with exit code 1.
// Prefer returning errors over Fatal except at startup.
func (l *Logger) Fatal(format string, args ...any) {
	if len(args) == 0 {
		l.zl.Error().Msg(format)
	} else {
		l.zl.Error().Msgf(format, args...)
	}
	os.Exit(1)
}

// Zerolog exposes the underlying zerolog.Logger for callers that want
// structured field methods (.Str / .Int / .Err / ...).
func (l *Logger) Zerolog() *zerolog.Logger {
	return &l.zl
}

// Close is retained for API compatibility with previous shippers. It is a
// no-op now that CloudWatch has been removed; stdout flushes implicitly.
func (l *Logger) Close() {
	// No-op: stdout writes are unbuffered at this layer, so there is
	// nothing to flush. Kept so existing callers can still `defer log.Close()`
	// without conditional logic.
}

// isTTY reports whether w is an *os.File attached to a terminal. Used to
// auto-toggle ANSI color codes.
func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}
