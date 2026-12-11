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

func TestDefaultsAreValid(test *testing.T) {
	snap := settings.Defaults()
	if snap.Version() != 0 || snap.Level() != slog.LevelInfo || snap.Int(settings.CalculateMaxLength) != 1024 {
		test.Fatalf("defaults %v", snap.Values())
	}
	if len(snap.Values()) != len(settings.Catalogue()) {
		test.Fatalf("values %v", snap.Values())
	}
}

func TestCheck(test *testing.T) {
	for _, tc := range []struct {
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
		if err := settings.Check(tc.key, tc.value); (err == nil) != tc.ok {
			test.Errorf("%s=%q: %v", tc.key, tc.value, err)
		}
	}
}

func TestKnown(test *testing.T) {
	if err := settings.Known("log_level"); err != nil {
		test.Errorf("log_level: %v", err)
	}
	if err := settings.Known("nope"); !errors.Is(err, settings.ErrUnknownKey) {
		test.Errorf("nope: %v", err)
	}
}

// A snapshot takes defaults for missing keys, ignores unknown ones and
// refuses a bad value, naming the key but not the value.
func TestNewSnapshot(test *testing.T) {
	snap, err := settings.NewSnapshot(4, map[string]string{"calculate.max_depth": "5", "future.key": "x"})
	if err != nil {
		test.Fatal(err)
	}
	if snap.Version() != 4 || snap.Int(settings.CalculateMaxDepth) != 5 || snap.Int(settings.CalculateMaxLength) != 1024 {
		test.Fatalf("snapshot %v", snap.Values())
	}
	if _, ok := snap.Values()["future.key"]; ok {
		test.Error("unknown key kept")
	}
	_, err = settings.NewSnapshot(5, map[string]string{"calculate.max_depth": "secretvalue"})
	if err == nil || !strings.Contains(err.Error(), "calculate.max_depth") || strings.Contains(err.Error(), "secretvalue") {
		test.Fatalf("error %v", err)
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
	mu  sync.Mutex
	buf bytes.Buffer
}

func (buf *syncBuffer) Write(data []byte) (int, error) {
	buf.mu.Lock()
	defer buf.mu.Unlock()
	return buf.buf.Write(data)
}

func (buf *syncBuffer) String() string {
	buf.mu.Lock()
	defer buf.mu.Unlock()
	return buf.buf.String()
}

func setup(test *testing.T) *fixture {
	test.Helper()
	fake := pubsubtest.Start(test)
	ps, err := pubsub.Open(test.Context(), pubsubtest.ProjectID)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = ps.Close() })
	logs := &syncBuffer{}
	fix := &fixture{
		fake:   fake,
		srv:    settingstest.Start(test),
		ps:     ps,
		level:  new(slog.LevelVar),
		logs:   logs,
		logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}
	fix.before = fix.subscriptions(test)
	return fix
}

func (fix *fixture) start(test *testing.T, opts settings.Options) (*settings.Client, error) {
	test.Helper()
	if opts.URL == "" {
		opts.URL = fix.srv.URL
	}
	opts.Service, opts.Level = "history", fix.level
	return settings.Start(test.Context(), opts, fix.ps, fix.logger)
}

// run starts the client'snap Run and stops it at the end of the test.
func run(test *testing.T, client *settings.Client) {
	test.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { client.Run(ctx); close(done) }()
	test.Cleanup(func() { cancel(); <-done })
}

func (fix *fixture) subscriptions(test *testing.T) []string {
	test.Helper()
	resp, err := fix.fake.GServer.ListSubscriptions(test.Context(), &pubsubpb.ListSubscriptionsRequest{Project: "projects/" + pubsubtest.ProjectID})
	if err != nil {
		test.Fatal(err)
	}
	var names []string
	for _, snap := range resp.GetSubscriptions() {
		names = append(names, snap.GetName())
	}
	return names
}

// sameSubscriptions fails when the client made or deleted a subscription.
func (fix *fixture) sameSubscriptions(test *testing.T) {
	test.Helper()
	if got := fix.subscriptions(test); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(fix.before))) {
		test.Fatalf("subscriptions changed from %v to %v", fix.before, got)
	}
}

func TestEventsApplyNewerVersionsOnly(test *testing.T) {
	fix := setup(test)
	fix.level.Set(slog.LevelWarn) // as from LOG_LEVEL
	client, err := fix.start(test, settings.Options{})
	if err != nil {
		test.Fatal(err)
	}
	if client.Snapshot().Version() != 0 || fix.level.Level() != slog.LevelInfo {
		test.Fatalf("start: version %d level %v", client.Snapshot().Version(), fix.level.Level())
	}
	run(test, client)

	v1 := fix.srv.Set(test, map[string]string{"calculate.max_length": "8", "log_level": "debug"})
	settingstest.Eventually(test, "version 1", func() bool { return client.Snapshot().Version() == 1 })
	if client.Snapshot().Int(settings.CalculateMaxLength) != 8 || fix.level.Level() != slog.LevelDebug {
		test.Fatalf("after v1: %v %v", client.Snapshot().Values(), fix.level.Level())
	}

	fix.srv.Set(test, map[string]string{"calculate.max_length": "9"})
	settingstest.Eventually(test, "version 2", func() bool { return client.Snapshot().Version() == 2 })
	settingstest.Publish(test, v1) // late duplicate of an older version
	settingstest.Publish(test, events.ConfigChanged{Version: 3, Settings: map[string]string{"calculate.max_length": "10"}})
	settingstest.Eventually(test, "version 3", func() bool { return client.Snapshot().Version() == 3 })
	if client.Snapshot().Int(settings.CalculateMaxLength) != 10 {
		test.Fatalf("after v3: %v", client.Snapshot().Values())
	}
}

// A bad value is dropped and logged once; the last good snapshot stays.
func TestInvalidEventKeepsLastGood(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{})
	if err != nil {
		test.Fatal(err)
	}
	run(test, client)
	bad := events.ConfigChanged{Version: 1, Settings: map[string]string{"calculate.max_length": "0"}}
	settingstest.Publish(test, bad)
	settingstest.Publish(test, bad)
	settingstest.Publish(test, events.ConfigChanged{Version: 2, Settings: map[string]string{"calculate.max_length": "7"}})
	settingstest.Eventually(test, "version 2", func() bool { return client.Snapshot().Version() == 2 })
	if n := strings.Count(fix.logs.String(), "settings rejected"); n != 1 {
		test.Fatalf("logged %d times: %s", n, fix.logs)
	}
}

// A lost event is caught by the refetch; config down keeps the snapshot.
func TestRefetch(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{RefetchEvery: 50 * time.Millisecond})
	if err != nil {
		test.Fatal(err)
	}
	run(test, client)
	fix.srv.Store(map[string]string{"calculate.max_depth": "3"})
	settingstest.Eventually(test, "the refetch", func() bool { return client.Snapshot().Version() == 1 })
	fix.srv.SetDown(true)
	time.Sleep(200 * time.Millisecond)
	if client.Snapshot().Int(settings.CalculateMaxDepth) != 3 || !strings.Contains(fix.logs.String(), "settings refetch failed") {
		test.Fatalf("while down: %v %s", client.Snapshot().Values(), fix.logs)
	}
}

// Start retries until config answers.
func TestStartRetries(test *testing.T) {
	fix := setup(test)
	fix.srv.SetDown(true)
	go func() { time.Sleep(1500 * time.Millisecond); fix.srv.SetDown(false) }()
	client, err := fix.start(test, settings.Options{StartTimeout: 10 * time.Second})
	if err != nil {
		test.Fatalf("start after config came up: %v", err)
	}
	run(test, client)
}

// Without an answer Start gives up and leaves no subscription behind.
func TestStartGivesUp(test *testing.T) {
	fix := setup(test)
	fix.srv.SetDown(true)
	begin := time.Now()
	_, err := fix.start(test, settings.Options{StartTimeout: 1500 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "no runtime settings") || time.Since(begin) < time.Second {
		test.Fatalf("start with config down: %v after %s", err, time.Since(begin))
	}
	fix.sameSubscriptions(test)
}

func TestStartRefusesInvalidSnapshot(test *testing.T) {
	fix := setup(test)
	fix.srv.Store(map[string]string{"log_level": "loud"})
	if _, err := fix.start(test, settings.Options{StartTimeout: 5 * time.Second}); err == nil || !strings.Contains(err.Error(), "refusing to start") {
		test.Fatalf("got %v", err)
	}
	fix.sameSubscriptions(test)
}

// A start stopped mid-retry, as by SIGTERM, still deletes its subscription
// although the caller'snap context is done.
func TestStartCancelledDeletesSubscription(test *testing.T) {
	fix := setup(test)
	fix.srv.SetDown(true)
	ctx, cancel := context.WithTimeout(test.Context(), 1500*time.Millisecond)
	defer cancel()
	_, err := settings.Start(ctx, settings.Options{URL: fix.srv.URL, Service: "history", StartTimeout: 30 * time.Second}, fix.ps, fix.logger)
	if err == nil || !strings.Contains(err.Error(), "start stopped") {
		test.Fatalf("start cancelled: %v", err)
	}
	fix.sameSubscriptions(test)
}

// An invalid refetch is logged once per version, not once ever.
func TestInvalidRefetchLoggedPerVersion(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{RefetchEvery: 20 * time.Millisecond})
	if err != nil {
		test.Fatal(err)
	}
	run(test, client)
	rejected := func() int { return strings.Count(fix.logs.String(), "settings rejected") }
	fix.srv.Store(map[string]string{"log_level": "loud"})
	settingstest.Eventually(test, "the first rejection", func() bool { return rejected() == 1 })
	time.Sleep(100 * time.Millisecond) // several refetches of the same version
	if count := rejected(); count != 1 {
		test.Fatalf("version 1 logged %d times", count)
	}
	fix.srv.Store(map[string]string{"calculate.max_depth": "3"}) // still loud: version 2 is invalid too
	settingstest.Eventually(test, "the second rejection", func() bool { return rejected() == 2 })
	if client.Snapshot().Version() != 0 {
		test.Fatalf("applied an invalid snapshot: %v", client.Snapshot().Values())
	}
}

// Every malformed event is logged; none changes the snapshot.
func TestMalformedEventsLoggedEach(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{})
	if err != nil {
		test.Fatal(err)
	}
	run(test, client)
	pub, err := fix.ps.Publisher(test.Context(), events.ConfigTopic)
	if err != nil {
		test.Fatal(err)
	}
	defer pub.Stop()
	for range 2 {
		if _, err := pub.Publish(test.Context(), []byte("{"), events.Attributes(uuid.NewV7(), events.TypeConfigChanged)); err != nil {
			test.Fatal(err)
		}
	}
	settingstest.Eventually(test, "two logs", func() bool { return strings.Count(fix.logs.String(), "config event malformed") == 2 })
	if client.Snapshot().Version() != 0 {
		test.Fatalf("snapshot %v", client.Snapshot().Values())
	}
}

// After a restore of the config schema the service holds a lower version; a
// refetch applies it, warning once, and newer events apply again after it.
func TestRefetchAppliesLowerVersion(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{RefetchEvery: 20 * time.Millisecond})
	if err != nil {
		test.Fatal(err)
	}
	run(test, client)
	fix.srv.Store(map[string]string{"calculate.max_depth": "3"})
	fix.srv.Store(map[string]string{"calculate.max_depth": "4"})
	settingstest.Eventually(test, "version 2", func() bool { return client.Snapshot().Version() == 2 })
	fix.srv.Restore(1, map[string]string{"calculate.max_depth": "3"})
	settingstest.Eventually(test, "the restored version", func() bool { return client.Snapshot().Version() == 1 })
	time.Sleep(100 * time.Millisecond) // several refetches of the same version
	if n := strings.Count(fix.logs.String(), "older settings version"); n != 1 || client.Snapshot().Int(settings.CalculateMaxDepth) != 3 {
		test.Fatalf("warned %d times, %v", n, client.Snapshot().Values())
	}
	fix.srv.Set(test, map[string]string{"calculate.max_depth": "5"})
	settingstest.Eventually(test, "version 2 again", func() bool { return client.Snapshot().Int(settings.CalculateMaxDepth) == 5 })
}

// A refetch answer that left the config service before a newer event
// arrived does not roll the snapshot back to it.
func TestRefetchDoesNotUndoNewerEvent(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{RefetchEvery: 20 * time.Millisecond})
	if err != nil {
		test.Fatal(err)
	}
	waiting, release := fix.srv.Hold()
	run(test, client)
	<-waiting // a refetch asked while the service held version 0
	fix.srv.Set(test, map[string]string{"calculate.max_depth": "4"})
	settingstest.Eventually(test, "version 1", func() bool { return client.Snapshot().Version() == 1 })
	release()
	time.Sleep(100 * time.Millisecond) // the held answer and later refetches
	if client.Snapshot().Version() != 1 || strings.Contains(fix.logs.String(), "older settings version") {
		test.Fatalf("rolled back to %d: %s", client.Snapshot().Version(), fix.logs)
	}
}

// An event keeps the strictly-newer rule: an older one is ignored.
func TestOlderEventIgnored(test *testing.T) {
	fix := setup(test)
	client, err := fix.start(test, settings.Options{})
	if err != nil {
		test.Fatal(err)
	}
	run(test, client)
	settingstest.Publish(test, events.ConfigChanged{Version: 2, Settings: map[string]string{"calculate.max_depth": "4"}})
	settingstest.Eventually(test, "version 2", func() bool { return client.Snapshot().Version() == 2 })
	settingstest.Publish(test, events.ConfigChanged{Version: 1, Settings: map[string]string{"calculate.max_depth": "3"}})
	settingstest.Publish(test, events.ConfigChanged{Version: 3, Settings: map[string]string{"calculate.max_depth": "5"}})
	settingstest.Eventually(test, "version 3", func() bool { return client.Snapshot().Version() == 3 })
	if strings.Contains(fix.logs.String(), "older settings version") {
		test.Fatalf("an older event was applied: %s", fix.logs)
	}
}

// A missing subscription stops the start, and the client creates none.
func TestStartFailsWithoutSubscription(test *testing.T) {
	fix := setup(test)
	_, err := settings.Start(test.Context(), settings.Options{URL: fix.srv.URL, Service: "nobody"}, fix.ps, fix.logger)
	if err == nil || !strings.Contains(err.Error(), "subscriptions/config-changed-nobody does not exist") {
		test.Fatalf("got %v", err)
	}
	fix.sameSubscriptions(test)
}

// Run neither creates nor deletes a subscription, and two clients of one
// service share it.
func TestRunLeavesSubscriptionAlone(test *testing.T) {
	fix := setup(test)
	first, err := fix.start(test, settings.Options{})
	if err != nil {
		test.Fatal(err)
	}
	second, err := fix.start(test, settings.Options{})
	if err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancel(test.Context())
	done := make(chan struct{})
	go func() { first.Run(ctx); second.Run(ctx); close(done) }()
	cancel()
	<-done
	fix.sameSubscriptions(test)
}
