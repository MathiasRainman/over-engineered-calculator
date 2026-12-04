package healthprobe

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRequested(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{[]string{"/app"}, false},
		{[]string{"/app", "healthcheck"}, true},
		{[]string{"/app", "other"}, false},
	}
	for _, tt := range tests {
		if got := Requested(tt.args); got != tt.want {
			t.Errorf("Requested(%v) = %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestProbe(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	gone.Close() // nothing listens on its address any more

	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"ok", ok.URL, false},
		{"non-200", bad.URL, true},
		{"connection refused", gone.URL, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := probe(context.Background(), http.DefaultClient, tt.url)
			if (err != nil) != tt.wantErr {
				t.Fatalf("probe() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestRunUsesHTTPAddrPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	env := func(v string) func(string) (string, bool) {
		return func(k string) (string, bool) { return v, k == "HTTP_ADDR" }
	}

	var out bytes.Buffer
	if err := Run(env(":"+u.Port()), &out); err != nil {
		t.Errorf("listening port: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("success wrote %q, want nothing", out.String())
	}

	out.Reset()
	if err := Run(env("nonsense"), &out); err == nil {
		t.Error("bad HTTP_ADDR: want an error")
	}
	if got := out.String(); !strings.HasPrefix(got, "healthcheck: ") || strings.Count(got, "\n") != 1 {
		t.Errorf("failure output = %q, want one healthcheck line", got)
	}
}
