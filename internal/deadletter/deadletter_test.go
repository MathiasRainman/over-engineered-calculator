package deadletter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter/deadletterdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

var (
	operatorUser = auth.User{ID: "u-op", Name: "olga", Roles: []string{OperatorRole}}
	plainUser    = auth.User{ID: "u-2", Name: "bob", Roles: []string{"default-roles-calculator"}}
)

// unreachable is a Service whose database never answers; creating its pool does not connect.
func unreachable(t *testing.T) *Service {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool, slog.New(slog.DiscardHandler))
}

func TestCursor(t *testing.T) {
	r := deadletterdb.ListMessagesRow{ReceivedAt: time.Date(2026, 12, 1, 9, 0, 0, 123456000, time.FixedZone("x", 3600)), ID: uuid.NewV7()}
	got, ok := decodeCursor(encodeCursor(r))
	if !ok || !got.T.Equal(r.ReceivedAt) || got.ID != r.ID {
		t.Fatalf("round trip: got %+v, %v", got, ok)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	for _, c := range []string{"!!", "e30", b64([]byte(`{"t":"2026-12-01T00:00:00Z"}`)), b64([]byte(`[]`))} {
		if _, ok := decodeCursor(c); ok {
			t.Errorf("cursor %q accepted", c)
		}
	}
}

func TestDeliveryAttempts(t *testing.T) {
	for in, want := range map[string]int32{"5": 5, "0": 0, "": -1, "x": -1, "-1": -1, "99999999999": -1} {
		got := deliveryAttempts(map[string]string{AttrDeliveryCount: in})
		if (want < 0) != (got == nil) || (got != nil && *got != want) {
			t.Errorf("%q: got %v, want %d", in, got, want)
		}
	}
	if deliveryAttempts(nil) != nil {
		t.Error("no attributes: not nil")
	}
}

// Without the role the handlers answer 401 or 403 and never reach the database.
func TestHandlersNeedAnOperator(t *testing.T) {
	s := unreachable(t)
	for name, tc := range map[string]struct {
		ctx       context.Context
		forbidden bool
	}{
		"anonymous": {context.Background(), false},
		"no role":   {auth.WithUser(context.Background(), plainUser), true},
	} {
		list, err1 := s.ListDeadLetters(tc.ctx, deadletterapi.ListDeadLettersRequestObject{})
		replay, err2 := s.ReplayDeadLetter(tc.ctx, deadletterapi.ReplayDeadLetterRequestObject{Id: uuid.NewV7().String()})
		if err1 != nil || err2 != nil {
			t.Fatalf("%s: %v %v", name, err1, err2)
		}
		if tc.forbidden {
			_, ok1 := list.(deadletterapi.ListDeadLetters403ApplicationProblemPlusJSONResponse)
			_, ok2 := replay.(deadletterapi.ReplayDeadLetter403ApplicationProblemPlusJSONResponse)
			if !ok1 || !ok2 {
				t.Errorf("%s: got %T, %T; want 403s", name, list, replay)
			}
			continue
		}
		l, ok1 := list.(deadletterapi.ListDeadLetters401ApplicationProblemPlusJSONResponse)
		r, ok2 := replay.(deadletterapi.ReplayDeadLetter401ApplicationProblemPlusJSONResponse)
		if !ok1 || !ok2 || *l.Headers.WWWAuthenticate != "Bearer" || *r.Headers.WWWAuthenticate != "Bearer" {
			t.Errorf("%s: got %#v, %#v; want 401s with a challenge", name, list, replay)
		}
	}
}

func TestReadyzWithoutConsumerOrDatabase(t *testing.T) {
	s := unreachable(t)
	for _, subscribed := range []bool{false, true} {
		s.subscribed.Store(subscribed)
		resp, err := s.GetReadyz(context.Background(), deadletterapi.GetReadyzRequestObject{})
		if got, ok := resp.(deadletterapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok || got.Status != 503 || err != nil {
			t.Errorf("subscribed=%v: got %+v, %v; want 503", subscribed, resp, err)
		}
	}
}

// payload is a dead letter's data, with a marker that must never be listed.
var payload = []byte(`{"user_id":"secret-user","expression":"secret-expression"}`)

func storeOne(t *testing.T, s *Service, source, messageID string, attrs map[string]string) {
	t.Helper()
	outcome, err := s.store(t.Context(), source, events.Topic, messageID, attrs, deliveryAttempts(attrs), time.Now(), payload)
	if err != nil || outcome != outcomeStored {
		t.Fatalf("store %s/%s: %s %v", source, messageID, outcome, err)
	}
}

func asOperator(t *testing.T) context.Context {
	return auth.WithUser(t.Context(), operatorUser)
}

// A redelivery stores once; the same message id from another source is
// another message, since ids are unique within a topic only.
func TestStoreOnce(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.DiscardHandler))
	attrs := map[string]string{events.AttrEventID: uuid.NewV7().String(), events.AttrType: events.TypeCalculationPerformed, AttrDeliveryCount: "5"}
	storeOne(t, s, events.HistorySubscription, "7", attrs)
	outcome, err := s.store(t.Context(), events.HistorySubscription, events.Topic, "7", attrs, nil, time.Now(), payload)
	if err != nil || outcome != outcomeDuplicate {
		t.Fatalf("redelivery: %s %v", outcome, err)
	}
	storeOne(t, s, events.GameSubscription, "7", attrs)

	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deadletter.messages`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d rows, %v; want 2", n, err)
	}
	// No attributes, no data: still a dead letter, with NULLs.
	outcome, err = s.store(t.Context(), events.GameSubscription, events.Topic, "8", map[string]string{}, nil, time.Now(), nil)
	if err != nil || outcome != outcomeStored {
		t.Fatalf("bare message: %s %v", outcome, err)
	}
	var eventID, typ *string
	var attempts *int32
	if err := pool.QueryRow(t.Context(), `SELECT event_id, type, delivery_attempts FROM deadletter.messages WHERE message_id = '8'`).Scan(&eventID, &typ, &attempts); err != nil || eventID != nil || typ != nil || attempts != nil {
		t.Fatalf("bare message: %v %v %v %v", eventID, typ, attempts, err)
	}
}

// The list pages newest first and holds no payload.
func TestListPagesWithoutPayload(t *testing.T) {
	s := New(migratedPool(t), slog.New(slog.DiscardHandler))
	for i := range 3 {
		storeOne(t, s, events.HistorySubscription, string(rune('a'+i)), map[string]string{events.AttrEventID: uuid.NewV7().String(), AttrDeliveryCount: "5"})
	}
	var ids []string
	var cursor *string
	for page := 0; ; page++ {
		resp, err := s.ListDeadLetters(asOperator(t), deadletterapi.ListDeadLettersRequestObject{Params: deadletterapi.ListDeadLettersParams{Limit: new(int32(2)), Cursor: cursor}})
		got, ok := resp.(deadletterapi.ListDeadLetters200JSONResponse)
		if err != nil || !ok {
			t.Fatalf("page %d: %#v %v", page, resp, err)
		}
		b, _ := json.Marshal(got)
		if bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("payload")) {
			t.Fatalf("page %d holds the payload: %s", page, b)
		}
		for _, d := range got.Items {
			if d.Status != deadletterapi.Dead || *d.DeliveryAttempts != 5 || d.SourceSubscription != events.HistorySubscription {
				t.Errorf("item %+v", d)
			}
			ids = append(ids, d.MessageId)
		}
		if got.NextCursor == nil {
			break
		}
		cursor = got.NextCursor
	}
	if strings.Join(ids, "") != "cba" {
		t.Fatalf("message ids %v, want newest first c b a", ids)
	}

	resp, _ := s.ListDeadLetters(asOperator(t), deadletterapi.ListDeadLettersRequestObject{Params: deadletterapi.ListDeadLettersParams{Cursor: new("!!")}})
	if _, ok := resp.(deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse); !ok {
		t.Errorf("bad cursor: %T", resp)
	}
	resp, _ = s.ListDeadLetters(asOperator(t), deadletterapi.ListDeadLettersRequestObject{Params: deadletterapi.ListDeadLettersParams{Limit: new(int32(101))}})
	if _, ok := resp.(deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse); !ok {
		t.Errorf("limit 101: %T", resp)
	}
}

func onlyID(t *testing.T, s *Service) string {
	t.Helper()
	resp, err := s.ListDeadLetters(asOperator(t), deadletterapi.ListDeadLettersRequestObject{})
	got, ok := resp.(deadletterapi.ListDeadLetters200JSONResponse)
	if err != nil || !ok || len(got.Items) != 1 {
		t.Fatalf("list: %#v %v", resp, err)
	}
	return got.Items[0].Id
}

// A replay marks the row and puts the source topic and the original event
// id, type and payload in the outbox; a second replay and an unknown id change nothing.
func TestReplay(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.DiscardHandler))
	eventID := uuid.NewV7().String()
	const topic = "audit-events"
	attrs := map[string]string{events.AttrEventID: eventID, events.AttrType: events.TypeCalculationPerformed}
	if outcome, err := s.store(t.Context(), "audit-consumer", topic, "1", attrs, nil, time.Now(), payload); err != nil || outcome != outcomeStored {
		t.Fatalf("store: %s %v", outcome, err)
	}
	id := onlyID(t, s)

	resp, err := s.ReplayDeadLetter(asOperator(t), deadletterapi.ReplayDeadLetterRequestObject{Id: id})
	got, ok := resp.(deadletterapi.ReplayDeadLetter202JSONResponse)
	if err != nil || !ok || got.Status != deadletterapi.Replayed || got.SourceTopic != topic || *got.ReplayedBy != operatorUser.ID || got.ReplayedAt == nil {
		t.Fatalf("replay: %#v %v", resp, err)
	}
	rows, err := deadletterdb.New(pool).LockOutboxBatch(t.Context(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("outbox %v %v", rows, err)
	}
	replayed := replayAttributes(rows[0])
	if rows[0].Topic != topic || replayed[events.AttrEventID] != eventID || replayed[events.AttrType] != events.TypeCalculationPerformed || len(replayed) != 2 || !bytes.Equal(rows[0].Payload, payload) {
		t.Fatalf("outbox row %s %v %s", rows[0].Topic, replayed, rows[0].Payload)
	}

	again, err := s.ReplayDeadLetter(asOperator(t), deadletterapi.ReplayDeadLetterRequestObject{Id: id})
	if _, ok := again.(deadletterapi.ReplayDeadLetter409ApplicationProblemPlusJSONResponse); err != nil || !ok {
		t.Fatalf("second replay: %#v %v", again, err)
	}
	for _, unknown := range []string{uuid.NewV7().String(), "not-a-uuid"} {
		r, err := s.ReplayDeadLetter(asOperator(t), deadletterapi.ReplayDeadLetterRequestObject{Id: unknown})
		if _, ok := r.(deadletterapi.ReplayDeadLetter404ApplicationProblemPlusJSONResponse); err != nil || !ok {
			t.Errorf("%s: %#v %v", unknown, r, err)
		}
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deadletter.outbox`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d outbox rows, %v; want 1", n, err)
	}
}

// Marking and the outbox row are one transaction: when the outbox insert
// fails, the dead letter stays dead.
func TestReplayIsOneTransaction(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.DiscardHandler))
	storeOne(t, s, events.HistorySubscription, "1", map[string]string{events.AttrEventID: uuid.NewV7().String()})
	id := onlyID(t, s)
	if _, err := pool.Exec(t.Context(), `ALTER TABLE deadletter.outbox ADD CONSTRAINT refuse CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if resp, err := s.ReplayDeadLetter(asOperator(t), deadletterapi.ReplayDeadLetterRequestObject{Id: id}); err == nil {
		t.Fatalf("replay succeeded: %#v", resp)
	}
	var status string
	var replayedAt *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT status, replayed_at FROM deadletter.messages`).Scan(&status, &replayedAt); err != nil || status != "dead" || replayedAt != nil {
		t.Fatalf("after a failed replay: %s %v %v", status, replayedAt, err)
	}
}

// Retention deletes 30 days after a replay and 90 days after arrival.
func TestRetention(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.DiscardHandler))
	for _, m := range []string{"dead-89", "dead-91", "replayed-29", "replayed-31"} {
		storeOne(t, s, events.HistorySubscription, m, nil)
	}
	if _, err := pool.Exec(t.Context(), `
		UPDATE deadletter.messages SET received_at = now() - interval '100 days',
		       status = 'replayed', replayed_by = 'u', replayed_at = now() - split_part(message_id, '-', 2)::int * interval '1 day'
		WHERE message_id LIKE 'replayed-%';
		UPDATE deadletter.messages SET received_at = now() - split_part(message_id, '-', 2)::int * interval '1 day'
		WHERE message_id LIKE 'dead-%'`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Retain(ctx, pool, time.Hour, slog.New(slog.DiscardHandler))
	}()
	deadline := time.Now().Add(10 * time.Second)
	var left []string
	for time.Now().Before(deadline) {
		rows, err := pool.Query(t.Context(), `SELECT message_id FROM deadletter.messages ORDER BY message_id`)
		if err != nil {
			t.Fatal(err)
		}
		left = left[:0]
		for rows.Next() {
			var m string
			if err := rows.Scan(&m); err != nil {
				t.Fatal(err)
			}
			left = append(left, m)
		}
		if strings.Join(left, ",") == "dead-89,replayed-29" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if strings.Join(left, ",") != "dead-89,replayed-29" {
		t.Fatalf("left %v, want dead-89 and replayed-29", left)
	}
}
