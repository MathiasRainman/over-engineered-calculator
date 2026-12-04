// Package healthprobe is the container self-check. The images are distroless,
// with no shell or curl, so each service binary probes its own /healthz when
// its first argument is "healthcheck".
package healthprobe

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Command is the first argument that selects the probe.
const Command = "healthcheck"

// timeout bounds one probe.
const timeout = 3 * time.Second

// Requested reports whether args (os.Args) ask for the probe.
func Requested(args []string) bool {
	return len(args) > 1 && args[1] == Command
}

// Run probes http://127.0.0.1:<port>/healthz, where the port comes from
// HTTP_ADDR (default ":8080") read through lookup. It prints nothing on
// success. On failure it writes one line to stderr and returns the error; the
// caller picks the exit code. It reads no other configuration.
func Run(lookup func(string) (string, bool), stderr io.Writer) error {
	err := run(lookup)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "healthcheck: %v\n", err)
	}
	return err
}

func run(lookup func(string) (string, bool)) error {
	addr, ok := lookup("HTTP_ADDR")
	if !ok || addr == "" {
		addr = ":8080"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return fmt.Errorf("HTTP_ADDR has no port")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return probe(ctx, http.DefaultClient, "http://"+net.JoinHostPort("127.0.0.1", port)+"/healthz")
}

// probe does GET url and reports anything other than a 200 as an error.
func probe(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
