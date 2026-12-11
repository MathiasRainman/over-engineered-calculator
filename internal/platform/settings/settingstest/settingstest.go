// Package settingstest is a fake config service for the tests of the
// services that read runtime settings: it serves GET /v1/settings and
// publishes ConfigChanged to the Pub/Sub fake of pubsubtest.
package settingstest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
)

// Server is a fake config service.
type Server struct {
	URL string

	mu       sync.Mutex
	version  int64
	settings map[string]string
	down     bool
	held     chan struct{} // closed to release held answers; nil when not holding
	waiting  chan struct{} // gets one value per held answer
}

// Start serves version 0 with no stored values, so every setting takes its
// default. Start pubsubtest first when Set should publish.
func Start(test *testing.T) *Server {
	test.Helper()
	srv := &Server{settings: map[string]string{}}
	hs := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		srv.mu.Lock()
		if srv.down || req.Method != http.MethodGet || req.URL.Path != "/v1/settings" {
			srv.mu.Unlock()
			http.Error(res, "unavailable", http.StatusServiceUnavailable)
			return
		}
		body, _ := json.Marshal(map[string]any{"version": srv.version, "settings": srv.settings})
		held, waiting := srv.held, srv.waiting
		srv.mu.Unlock()
		if held != nil {
			select {
			case waiting <- struct{}{}:
			default:
			}
			<-held
		}
		res.Header().Set("Content-Type", "application/json")
		_, _ = res.Write(body)
	}))
	test.Cleanup(hs.Close)
	srv.URL = hs.URL
	return srv
}

// SetDown makes GET /v1/settings answer 503 while down is true.
func (srv *Server) SetDown(down bool) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.down = down
}

// Hold makes GET /v1/settings answer with the values as they are when it is
// asked, but only once release is called. waiting gets a value when an
// answer is held.
func (srv *Server) Hold() (waiting <-chan struct{}, release func()) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	held, wait := make(chan struct{}), make(chan struct{}, 1)
	srv.held, srv.waiting = held, wait
	return wait, func() {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		srv.held, srv.waiting = nil, nil
		close(held)
	}
}

// Store merges values into the stored set as the next version without
// publishing, as if the event were lost, and returns the version.
func (srv *Server) Store(values map[string]string) events.ConfigChanged {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.version++
	maps.Copy(srv.settings, values)
	return events.ConfigChanged{Version: srv.version, Settings: maps.Clone(srv.settings)}
}

// Restore replaces the stored set with values at version, which may be lower
// than the current one, without publishing, as after a restore of the
// config schema from a backup.
func (srv *Server) Restore(version int64, values map[string]string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.version = version
	srv.settings = maps.Clone(values)
}

// Set stores values as the next version and publishes its ConfigChanged to
// the pubsubtest fake.
func (srv *Server) Set(test *testing.T, values map[string]string) events.ConfigChanged {
	test.Helper()
	ev := srv.Store(values)
	Publish(test, ev)
	return ev
}

// Publish sends ev to the config-changed topic of the pubsubtest fake.
func Publish(test *testing.T, ev events.Event) {
	test.Helper()
	client, err := pubsub.Open(test.Context(), pubsubtest.ProjectID)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	pub, err := client.Publisher(test.Context(), events.ConfigTopic)
	if err != nil {
		test.Fatal(err)
	}
	defer pub.Stop()
	data, err := events.Encode(ev)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := pub.Publish(test.Context(), data, events.Attributes(uuid.NewV7(), ev.EventType())); err != nil {
		test.Fatal(err)
	}
}

// Eventually polls cond every 10 ms for up to 10 s.
func Eventually(test *testing.T, what string, cond func() bool) {
	test.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			test.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
