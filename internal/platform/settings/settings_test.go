package settings_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings/settingstest"
)

func TestDefaultsAreValid(t *testing.T) {
	d := settings.Defaults()
	if d.Version() != 0 || d.Level() != slog.LevelInfo || d.Int(settings.CalculateMaxLength) != 1024 {
		t.Fatalf("defaults %v", d.Values())
	}
	if len(d.Values()) != len(settings.Catalogue()) {
		t.Fatalf("values %v", d.Values())
	}
}

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		key, value string
		ok         bool
	}{
		{"log_level", "debug", true},
		{"log_level", "DEBUG", false},
		{"log_level", "trace", false},
		{"calculate.max_length", "8", true},
		{"calculate.max_length", "0", false},
		{"calculate.max_length", "65537", false},
		{"calculate.max_length", " 8", false},
		{"calculate.max_length", "8.0", false},
		{"calculate.max_factorial", "0", true},
		{"calculate.max_exponent", "9001", false},
		{"calculate.max_depth", "1000", true},
		{"game.mantissa_places", "0", true},
		{"game.mantissa_places", "20", true},
		{"game.mantissa_places", "21", false},
		{"game.full_rate_seconds", "10", true},
		{"game.full_rate_seconds", "601", false},
		{"game.away_cap_hours", "24", true},
		{"game.away_cap_hours", "0", false},
		{"game.bonus_every_seconds", "60", true},
		{"game.bonus_every_seconds", "0", false},
		{"game.bonus_burst", "1", true},
		{"game.bonus_burst", "0", false},
		{"nope", "1", false},
	} {
		if err := settings.Check(c.key, c.value); (err == nil) != c.ok {
			t.Errorf("%s=%q: %v", c.key, c.value, err)
		}
	}
}

func TestKnown(t *testing.T) {
	if err := settings.Known("log_level"); err != nil {
		t.Errorf("log_level: %v", err)
	}
	if err := settings.Known("nope"); !errors.Is(err, settings.ErrUnknownKey) {
		t.Errorf("nope: %v", err)
	}
}

// A snapshot takes defaults for missing keys, ignores unknown ones and
// refuses a bad value, naming the key but not the value.
func TestNewSnapshot(t *testing.T) {
	s, err := settings.NewSnapshot(4, map[string]string{"calculate.max_depth": "5", "future.key": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Version() != 4 || s.Int(settings.CalculateMaxDepth) != 5 || s.Int(settings.CalculateMaxLength) != 1024 {
		t.Fatalf("snapshot %v", s.Values())
	}
	if _, ok := s.Values()["future.key"]; ok {
		t.Error("unknown key kept")
	}
	_, err = settings.NewSnapshot(5, map[string]string{"calculate.max_depth": "secretvalue"})
	if err == nil || !strings.Contains(err.Error(), "calculate.max_depth") || strings.Contains(err.Error(), "secretvalue") {
		t.Fatalf("error %v", err)
	}
}

type fixture struct {
	fake   *pstest.Server
	srv    *settingstest.Server
	ps     *pubsub.Client
	level  *slog.LevelVar
	logs   *syncBuffer
	logger *slog.Logger
	before []string // the subscriptions when the test began
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func setup(t *testing.T) *fixture {
	t.Helper()
	fake := pubsubtest.Start(t)
	ps, err := pubsub.Open(t.Context(), pubsubtest.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ps.Close() })
	logs := &syncBuffer{}
	fix := &fixture{
		fake:   fake,
		srv:    settingstest.Start(t),
		ps:     ps,
		level:  new(slog.LevelVar),
		logs:   logs,
		logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}
	fix.before = fix.subscriptions(t)
	return fix
}

func (f *fixture) start(t *testing.T, opts settings.Options) (*settings.Client, error) {
	t.Helper()
	if opts.URL == "" {
		opts.URL = f.srv.URL
	}
	opts.Service, opts.Level = "history", f.level
	return settings.Start(t.Context(), opts, f.ps, f.logger)
}

// run starts the client's Run and stops it at the end of the test.
func run(t *testing.T, c *settings.Client) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (f *fixture) subscriptions(t *testing.T) []string {
	t.Helper()
	resp, err := f.fake.GServer.ListSubscriptions(t.Context(), &pubsubpb.ListSubscriptionsRequest{Project: "projects/" + pubsubtest.ProjectID})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range resp.GetSubscriptions() {
		names = append(names, s.GetName())
	}
	return names
}

// sameSubscriptions fails when the client made or deleted a subscription.
func (f *fixture) sameSubscriptions(t *testing.T) {
	t.Helper()
	if got := f.subscriptions(t); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(f.before))) {
		t.Fatalf("subscriptions changed from %v to %v", f.before, got)
	}
}

func TestEventsApplyNewerVersionsOnly(t *testing.T) {
	f := setup(t)
	f.level.Set(slog.LevelWarn) // as from LOG_LEVEL
	c, err := f.start(t, settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Snapshot().Version() != 0 || f.level.Level() != slog.LevelInfo {
		t.Fatalf("start: version %d level %v", c.Snapshot().Version(), f.level.Level())
	}
	run(t, c)

	v1 := f.srv.Set(t, map[string]string{"calculate.max_length": "8", "log_level": "debug"})
	settingstest.Eventually(t, "version 1", func() bool { return c.Snapshot().Version() == 1 })
	if c.Snapshot().Int(settings.CalculateMaxLength) != 8 || f.level.Level() != slog.LevelDebug {
		t.Fatalf("after v1: %v %v", c.Snapshot().Values(), f.level.Level())
	}

	f.srv.Set(t, map[string]string{"calculate.max_length": "9"})
	settingstest.Eventually(t, "version 2", func() bool { return c.Snapshot().Version() == 2 })
	settingstest.Publish(t, v1) // late duplicate of an older version
	settingstest.Publish(t, events.ConfigChanged{Version: 3, Settings: map[string]string{"calculate.max_length": "10"}})
	settingstest.Eventually(t, "version 3", func() bool { return c.Snapshot().Version() == 3 })
	if c.Snapshot().Int(settings.CalculateMaxLength) != 10 {
		t.Fatalf("after v3: %v", c.Snapshot().Values())
	}
}

// A bad value is dropped and logged once; the last good snapshot stays.
func TestInvalidEventKeepsLastGood(t *testing.T) {
	f := setup(t)
	c, err := f.start(t, settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c)
	bad := events.ConfigChanged{Version: 1, Settings: map[string]string{"calculate.max_length": "0"}}
	settingstest.Publish(t, bad)
	settingstest.Publish(t, bad)
	settingstest.Publish(t, events.ConfigChanged{Version: 2, Settings: map[string]string{"calculate.max_length": "7"}})
	settingstest.Eventually(t, "version 2", func() bool { return c.Snapshot().Version() == 2 })
	if n := strings.Count(f.logs.String(), "settings rejected"); n != 1 {
		t.Fatalf("logged %d times: %s", n, f.logs)
	}
}

// A lost event is caught by the refetch; config down keeps the snapshot.
func TestRefetch(t *testing.T) {
	f := setup(t)
	c, err := f.start(t, settings.Options{RefetchEvery: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c)
	f.srv.Store(map[string]string{"calculate.max_depth": "3"})
	settingstest.Eventually(t, "the refetch", func() bool { return c.Snapshot().Version() == 1 })
	f.srv.SetDown(true)
	time.Sleep(200 * time.Millisecond)
	if c.Snapshot().Int(settings.CalculateMaxDepth) != 3 || !strings.Contains(f.logs.String(), "settings refetch failed") {
		t.Fatalf("while down: %v %s", c.Snapshot().Values(), f.logs)
	}
}

// Start retries until config answers.
func TestStartRetries(t *testing.T) {
	f := setup(t)
	f.srv.SetDown(true)
	go func() { time.Sleep(1500 * time.Millisecond); f.srv.SetDown(false) }()
	c, err := f.start(t, settings.Options{StartTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("start after config came up: %v", err)
	}
	run(t, c)
}

// Without an answer Start gives up and leaves no subscription behind.
func TestStartGivesUp(t *testing.T) {
	g := setup(t)
	g.srv.SetDown(true)
	begin := time.Now()
	_, err := g.start(t, settings.Options{StartTimeout: 1500 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "no runtime settings") || time.Since(begin) < time.Second {
		t.Fatalf("start with config down: %v after %s", err, time.Since(begin))
	}
	g.sameSubscriptions(t)
}

func TestStartRefusesInvalidSnapshot(t *testing.T) {
	f := setup(t)
	f.srv.Store(map[string]string{"log_level": "loud"})
	if _, err := f.start(t, settings.Options{StartTimeout: 5 * time.Second}); err == nil || !strings.Contains(err.Error(), "refusing to start") {
		t.Fatalf("got %v", err)
	}
	f.sameSubscriptions(t)
}

// A start stopped mid-retry, as by SIGTERM, still deletes its subscription
// although the caller's context is done.
func TestStartCancelledDeletesSubscription(t *testing.T) {
	f := setup(t)
	f.srv.SetDown(true)
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	_, err := settings.Start(ctx, settings.Options{URL: f.srv.URL, Service: "history", StartTimeout: 30 * time.Second}, f.ps, f.logger)
	if err == nil || !strings.Contains(err.Error(), "start stopped") {
		t.Fatalf("start cancelled: %v", err)
	}
	f.sameSubscriptions(t)
}

// An invalid refetch is logged once per version, not once ever.
func TestInvalidRefetchLoggedPerVersion(t *testing.T) {
	f := setup(t)
	c, err := f.start(t, settings.Options{RefetchEvery: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c)
	rejected := func() int { return strings.Count(f.logs.String(), "settings rejected") }
	f.srv.Store(map[string]string{"log_level": "loud"})
	settingstest.Eventually(t, "the first rejection", func() bool { return rejected() == 1 })
	time.Sleep(100 * time.Millisecond) // several refetches of the same version
	if n := rejected(); n != 1 {
		t.Fatalf("version 1 logged %d times", n)
	}
	f.srv.Store(map[string]string{"calculate.max_depth": "3"}) // still loud: version 2 is invalid too
	settingstest.Eventually(t, "the second rejection", func() bool { return rejected() == 2 })
	if c.Snapshot().Version() != 0 {
		t.Fatalf("applied an invalid snapshot: %v", c.Snapshot().Values())
	}
}

// Every malformed event is logged; none changes the snapshot.
func TestMalformedEventsLoggedEach(t *testing.T) {
	f := setup(t)
	c, err := f.start(t, settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c)
	p, err := f.ps.Publisher(t.Context(), events.ConfigTopic)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	for range 2 {
		if _, err := p.Publish(t.Context(), []byte("{"), events.Attributes(uuid.NewV7(), events.TypeConfigChanged)); err != nil {
			t.Fatal(err)
		}
	}
	settingstest.Eventually(t, "two logs", func() bool { return strings.Count(f.logs.String(), "config event malformed") == 2 })
	if c.Snapshot().Version() != 0 {
		t.Fatalf("snapshot %v", c.Snapshot().Values())
	}
}

// After a restore of the config schema the service holds a lower version; a
// refetch applies it, warning once, and newer events apply again after it.
func TestRefetchAppliesLowerVersion(t *testing.T) {
	f := setup(t)
	c, err := f.start(t, settings.Options{RefetchEvery: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c)
	f.srv.Store(map[string]string{"calculate.max_depth": "3"})
	f.srv.Store(map[string]string{"calculate.max_depth": "4"})
	settingstest.Eventually(t, "version 2", func() bool { return c.Snapshot().Version() == 2 })
	f.srv.Restore(1, map[string]string{"calculate.max_depth": "3"})
	settingstest.Eventually(t, "the restored version", func() bool { return c.Snapshot().Version() == 1 })
	time.Sleep(100 * time.Millisecond) // several refetches of the same version
	if n := strings.Count(f.logs.String(), "older settings version"); n != 1 || c.Snapshot().Int(settings.CalculateMaxDepth) != 3 {
		t.Fatalf("warned %d times, %v", n, c.Snapshot().Values())
	}
	f.srv.Set(t, map[string]string{"calculate.max_depth": "5"})
	settingstest.Eventually(t, "version 2 again", func() bool { return c.Snapshot().Int(settings.CalculateMaxDepth) == 5 })
}

// An event keeps the strictly-newer rule: an older one is ignored.
func TestOlderEventIgnored(t *testing.T) {
	f := setup(t)
	c, err := f.start(t, settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c)
	settingstest.Publish(t, events.ConfigChanged{Version: 2, Settings: map[string]string{"calculate.max_depth": "4"}})
	settingstest.Eventually(t, "version 2", func() bool { return c.Snapshot().Version() == 2 })
	settingstest.Publish(t, events.ConfigChanged{Version: 1, Settings: map[string]string{"calculate.max_depth": "3"}})
	settingstest.Publish(t, events.ConfigChanged{Version: 3, Settings: map[string]string{"calculate.max_depth": "5"}})
	settingstest.Eventually(t, "version 3", func() bool { return c.Snapshot().Version() == 3 })
	if strings.Contains(f.logs.String(), "older settings version") {
		t.Fatalf("an older event was applied: %s", f.logs)
	}
}

// A missing subscription stops the start, and the client creates none.
func TestStartFailsWithoutSubscription(t *testing.T) {
	f := setup(t)
	_, err := settings.Start(t.Context(), settings.Options{URL: f.srv.URL, Service: "nobody"}, f.ps, f.logger)
	if err == nil || !strings.Contains(err.Error(), "subscriptions/config-changed-nobody does not exist") {
		t.Fatalf("got %v", err)
	}
	f.sameSubscriptions(t)
}

// Run neither creates nor deletes a subscription, and two clients of one
// service share it.
func TestRunLeavesSubscriptionAlone(t *testing.T) {
	f := setup(t)
	first, err := f.start(t, settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.start(t, settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { first.Run(ctx); second.Run(ctx); close(done) }()
	cancel()
	<-done
	f.sameSubscriptions(t)
}
