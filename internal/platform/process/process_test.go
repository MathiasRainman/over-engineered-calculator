package process

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

func TestStartExitCodes(t *testing.T) {
	opts := logging.Options{Level: slog.LevelError, Service: "test"}
	fails := func(context.Context, *slog.Logger) error { return errors.New("boom") }
	ok := func(context.Context, *slog.Logger) error { return nil }
	for _, tt := range []struct {
		name   string
		cfgErr error
		run    func(context.Context, *slog.Logger) error
		want   int
	}{
		{"bad config", errors.New("HTTP_ADDR is required"), ok, 2},
		{"run fails", nil, fails, 1},
		{"clean stop", nil, ok, 0},
	} {
		if got := Start(opts, tt.cfgErr, tt.run); got != tt.want {
			t.Errorf("%s: exit %d, want %d", tt.name, got, tt.want)
		}
	}
}

// TestSecondSignalEndsTheProcess runs the test binary again as a child that
// signals itself twice; the second signal must kill it.
func TestSecondSignalEndsTheProcess(t *testing.T) {
	if os.Getenv("PROCESS_SIGNAL_CHILD") == "1" {
		ctx, stop := InterruptContext()
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		<-ctx.Done()
		// stop runs in its own goroutine after ctx is done, so keep
		// signalling until one of the signals kills the process.
		for range 100 {
			_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
			time.Sleep(50 * time.Millisecond)
		}
		stop()
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSecondSignalEndsTheProcess$") //nolint:gosec // this test binary
	cmd.Env = append(os.Environ(), "PROCESS_SIGNAL_CHILD=1")
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("child exited with %v, want death by SIGINT", err)
	}
	ws, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
		t.Errorf("child ended with %v, want death by SIGINT", err)
	}
}

func TestVersion(t *testing.T) {
	if got := Version("v9.9.9"); got != "v9.9.9" {
		t.Errorf("Version(v9.9.9) = %q", got)
	}
	if Version("") == "" {
		t.Error("empty version without a build stamp")
	}
}
