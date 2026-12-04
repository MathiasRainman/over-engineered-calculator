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

func TestRequested(test *testing.T) {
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
			test.Errorf("Requested(%v) = %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestProbe(test *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
		res.WriteHeader(http.StatusServiceUnavailable)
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
		test.Run(tt.name, func(test *testing.T) {
			err := probe(context.Background(), http.DefaultClient, tt.url)
			if (err != nil) != tt.wantErr {
				test.Fatalf("probe() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestRunUsesHTTPAddrPort(test *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/healthz" {
			res.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	parsed, err := url.Parse(srv.URL)
	if err != nil {
		test.Fatal(err)
	}
	env := func(val string) func(string) (string, bool) {
		return func(key string) (string, bool) { return val, key == "HTTP_ADDR" }
	}

	var out bytes.Buffer
	if err := Run(env(":"+parsed.Port()), &out); err != nil {
		test.Errorf("listening port: %v", err)
	}
	if out.Len() != 0 {
		test.Errorf("success wrote %q, want nothing", out.String())
	}

	out.Reset()
	if err := Run(env("nonsense"), &out); err == nil {
		test.Error("bad HTTP_ADDR: want an error")
	}
	if got := out.String(); !strings.HasPrefix(got, "healthcheck: ") || strings.Count(got, "\n") != 1 {
		test.Errorf("failure output = %q, want one healthcheck line", got)
	}
}
