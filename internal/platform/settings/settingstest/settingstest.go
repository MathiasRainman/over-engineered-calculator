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
}

// Start serves version 0 with no stored values, so every setting takes its
// default. Start pubsubtest first when Set should publish.
func Start(t *testing.T) *Server {
	t.Helper()
	s := &Server{settings: map[string]string{}}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.down || r.Method != http.MethodGet || r.URL.Path != "/v1/settings" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"version": s.version, "settings": s.settings})
	}))
	t.Cleanup(hs.Close)
	s.URL = hs.URL
	return s
}

// SetDown makes GET /v1/settings answer 503 while down is true.
func (s *Server) SetDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// Store merges values into the stored set as the next version without
// publishing, as if the event were lost, and returns the version.
func (s *Server) Store(values map[string]string) events.ConfigChanged {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version++
	maps.Copy(s.settings, values)
	return events.ConfigChanged{Version: s.version, Settings: maps.Clone(s.settings)}
}

// Restore replaces the stored set with values at version, which may be lower
// than the current one, without publishing, as after a restore of the
// config schema from a backup.
func (s *Server) Restore(version int64, values map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version = version
	s.settings = maps.Clone(values)
}

// Set stores values as the next version and publishes its ConfigChanged to
// the pubsubtest fake.
func (s *Server) Set(t *testing.T, values map[string]string) events.ConfigChanged {
	t.Helper()
	ev := s.Store(values)
	Publish(t, ev)
	return ev
}

// Publish sends ev to the config-changed topic of the pubsubtest fake.
func Publish(t *testing.T, ev events.Event) {
	t.Helper()
	c, err := pubsub.Open(t.Context(), pubsubtest.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	p, err := c.Publisher(t.Context(), events.ConfigTopic)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	data, err := events.Encode(ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(t.Context(), data, events.Attributes(uuid.NewV7(), ev.EventType())); err != nil {
		t.Fatal(err)
	}
}

// Eventually polls cond every 10 ms for up to 10 s.
func Eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
