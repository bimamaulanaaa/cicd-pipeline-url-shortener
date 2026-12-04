package logger

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestNew_ReturnsNonNil(t *testing.T) {
	l := New()
	if l == nil {
		t.Fatal("New() returned nil")
	}
	if l.Zerolog() == nil {
		t.Fatal("Zerolog() returned nil")
	}
}

func TestNewWithWriter_InfoOutputsLevelAndMessage(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter(&buf)
	l.Info("postgres: connected")

	got := buf.String()
	if !strings.Contains(got, "INF") {
		t.Errorf("expected INF level marker in output, got: %q", got)
	}
	if !strings.Contains(got, "postgres: connected") {
		t.Errorf("expected message in output, got: %q", got)
	}
}

func TestNewWithWriter_ErrorOutputsLevelAndMessage(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter(&buf)
	l.Error("redis: dial failed")

	got := buf.String()
	if !strings.Contains(got, "ERR") {
		t.Errorf("expected ERR level marker, got: %q", got)
	}
	if !strings.Contains(got, "redis: dial failed") {
		t.Errorf("expected message in output, got: %q", got)
	}
}

func TestNewWithWriter_PrintfFormatting(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter(&buf)
	l.Info("server: listening on :%s", "8080")

	got := buf.String()
	if !strings.Contains(got, "server: listening on :8080") {
		t.Errorf("expected printf expansion, got: %q", got)
	}
}

func TestNewWithWriter_NoArgsSkipsFormatting(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter(&buf)
	// A bare percent should pass through unchanged when no args are provided.
	l.Info("100%% complete")

	got := buf.String()
	if !strings.Contains(got, "100%% complete") {
		t.Errorf("expected literal output, got: %q", got)
	}
}

func TestNewWithWriter_ErrorPrintfFormatting(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter(&buf)
	l.Error("rabbitmq: %d retries failed: %v", 3, "timeout")

	got := buf.String()
	if !strings.Contains(got, "3 retries failed: timeout") {
		t.Errorf("expected printf expansion, got: %q", got)
	}
}

func TestNewNop_DiscardsOutput(t *testing.T) {
	l := NewNop()
	// Nop logger has no observable writer; ensure calls don't panic.
	l.Info("ignored")
	l.Error("ignored")
	// Underlying logger is the zerolog Nop logger — should still be retrievable.
	if l.Zerolog() == nil {
		t.Fatal("Nop logger should still expose underlying zerolog.Logger")
	}
}

func TestZerolog_ReturnsUnderlying(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter(&buf)

	zl := l.Zerolog()
	if zl == nil {
		t.Fatal("Zerolog() returned nil")
	}
	zl.Info().Str("module", "redis").Msg("connecting")

	got := buf.String()
	if !strings.Contains(got, "connecting") {
		t.Errorf("expected message in output via Zerolog(), got: %q", got)
	}
	if !strings.Contains(got, "module=redis") {
		t.Errorf("expected structured field via Zerolog(), got: %q", got)
	}
}

func TestClose_NoPanic(t *testing.T) {
	l := New()
	l.Close()
	// Calling twice must also be safe.
	l.Close()
}

func TestIsTTY_BufferReturnsFalse(t *testing.T) {
	var buf bytes.Buffer
	if isTTY(&buf) {
		t.Error("expected isTTY(*bytes.Buffer) == false")
	}
}

func TestIsTTY_NonFileReturnsFalse(t *testing.T) {
	// Any io.Writer that isn't *os.File must return false without panicking.
	var w writerOnly
	if isTTY(w) {
		t.Error("expected isTTY(non-file writer) == false")
	}
}

func TestIsTTY_StdoutInTest(t *testing.T) {
	// Under `go test`, stdout is a pipe, never a TTY.
	if isTTY(os.Stdout) {
		t.Error("expected isTTY(os.Stdout) == false under go test")
	}
}

// writerOnly is an io.Writer that is deliberately not *os.File so isTTY's
// type assertion fails.
type writerOnly struct{}

func (writerOnly) Write(p []byte) (int, error) { return len(p), nil }
