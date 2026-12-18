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
func unreachable(test *testing.T) *Service {
	test.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	return New(pool, slog.New(slog.DiscardHandler))
}

func TestCursor(test *testing.T) {
	row := deadletterdb.ListMessagesRow{ReceivedAt: time.Date(2026, 12, 1, 9, 0, 0, 123456000, time.FixedZone("x", 3600)), ID: uuid.NewV7()}
	got, ok := decodeCursor(encodeCursor(row))
	if !ok || !got.Received.Equal(row.ReceivedAt) || got.ID != row.ID {
		test.Fatalf("round trip: got %+v, %v", got, ok)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	for _, raw := range []string{"!!", "e30", b64([]byte(`{"t":"2026-12-01T00:00:00Z"}`)), b64([]byte(`[]`))} {
		if _, ok := decodeCursor(raw); ok {
			test.Errorf("cursor %q accepted", raw)
		}
	}
}

func TestDeliveryAttempts(test *testing.T) {
	for in, want := range map[string]int32{"5": 5, "0": 0, "": -1, "x": -1, "-1": -1, "99999999999": -1} {
		got := deliveryAttempts(map[string]string{AttrDeliveryCount: in})
		if (want < 0) != (got == nil) || (got != nil && *got != want) {
			test.Errorf("%q: got %v, want %d", in, got, want)
		}
	}
	if deliveryAttempts(nil) != nil {
		test.Error("no attributes: not nil")
	}
}

// Without the role the handlers answer 401 or 403 and never reach the database.
func TestHandlersNeedAnOperator(test *testing.T) {
	svc := unreachable(test)
	for name, tc := range map[string]struct {
		ctx       context.Context
		forbidden bool
	}{
		"anonymous": {context.Background(), false},
		"no role":   {auth.WithUser(context.Background(), plainUser), true},
	} {
		list, err1 := svc.ListDeadLetters(tc.ctx, deadletterapi.ListDeadLettersRequestObject{})
		replay, err2 := svc.ReplayDeadLetter(tc.ctx, deadletterapi.ReplayDeadLetterRequestObject{Id: uuid.NewV7().String()})
		if err1 != nil || err2 != nil {
			test.Fatalf("%s: %v %v", name, err1, err2)
		}
		if tc.forbidden {
			_, ok1 := list.(deadletterapi.ListDeadLetters403ApplicationProblemPlusJSONResponse)
			_, ok2 := replay.(deadletterapi.ReplayDeadLetter403ApplicationProblemPlusJSONResponse)
			if !ok1 || !ok2 {
				test.Errorf("%s: got %T, %T; want 403s", name, list, replay)
			}
			continue
		}
		list401, ok1 := list.(deadletterapi.ListDeadLetters401ApplicationProblemPlusJSONResponse)
		replay401, ok2 := replay.(deadletterapi.ReplayDeadLetter401ApplicationProblemPlusJSONResponse)
		if !ok1 || !ok2 || *list401.Headers.WWWAuthenticate != "Bearer" || *replay401.Headers.WWWAuthenticate != "Bearer" {
			test.Errorf("%s: got %#v, %#v; want 401s with a challenge", name, list, replay)
		}
	}
}

func TestReadyzWithoutConsumerOrDatabase(test *testing.T) {
	svc := unreachable(test)
	for _, subscribed := range []bool{false, true} {
		svc.subscribed.Store(subscribed)
		resp, err := svc.GetReadyz(context.Background(), deadletterapi.GetReadyzRequestObject{})
		if got, ok := resp.(deadletterapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok || got.Status != 503 || err != nil {
			test.Errorf("subscribed=%v: got %+v, %v; want 503", subscribed, resp, err)
		}
	}
}

// payload is a dead letter's data, with a marker that must never be listed.
var payload = []byte(`{"user_id":"secret-user","expression":"secret-expression"}`)

func storeOne(test *testing.T, svc *Service, source, messageID string, attrs map[string]string) {
	test.Helper()
	outcome, err := svc.store(test.Context(), source, events.Topic, messageID, attrs, deliveryAttempts(attrs), time.Now(), payload)
	if err != nil || outcome != outcomeStored {
		test.Fatalf("store %s/%s: %s %v", source, messageID, outcome, err)
	}
}

func asOperator(test *testing.T) context.Context {
	return auth.WithUser(test.Context(), operatorUser)
}

// A redelivery stores once; the same message id from another source is
// another message, since ids are unique within a topic only.
func TestStoreOnce(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.DiscardHandler))
	attrs := map[string]string{events.AttrEventID: uuid.NewV7().String(), events.AttrType: events.TypeCalculationPerformed, AttrDeliveryCount: "5"}
	storeOne(test, svc, events.HistorySubscription, "7", attrs)
	outcome, err := svc.store(test.Context(), events.HistorySubscription, events.Topic, "7", attrs, nil, time.Now(), payload)
	if err != nil || outcome != outcomeDuplicate {
		test.Fatalf("redelivery: %s %v", outcome, err)
	}
	storeOne(test, svc, events.GameSubscription, "7", attrs)

	var count int
	if err := pool.QueryRow(test.Context(), `SELECT count(*) FROM deadletter.messages`).Scan(&count); err != nil || count != 2 {
		test.Fatalf("%d rows, %v; want 2", count, err)
	}
	// No attributes, no data: still a dead letter, with NULLs.
	outcome, err = svc.store(test.Context(), events.GameSubscription, events.Topic, "8", map[string]string{}, nil, time.Now(), nil)
	if err != nil || outcome != outcomeStored {
		test.Fatalf("bare message: %s %v", outcome, err)
	}
	var eventID, typ *string
	var attempts *int32
	if err := pool.QueryRow(test.Context(), `SELECT event_id, type, delivery_attempts FROM deadletter.messages WHERE message_id = '8'`).Scan(&eventID, &typ, &attempts); err != nil || eventID != nil || typ != nil || attempts != nil {
		test.Fatalf("bare message: %v %v %v %v", eventID, typ, attempts, err)
	}
}

// The list pages newest first and holds no payload.
func TestListPagesWithoutPayload(test *testing.T) {
	svc := New(migratedPool(test), slog.New(slog.DiscardHandler))
	for idx := range 3 {
		storeOne(test, svc, events.HistorySubscription, string(rune('a'+idx)), map[string]string{events.AttrEventID: uuid.NewV7().String(), AttrDeliveryCount: "5"})
	}
	var ids []string
	var cursor *string
	for page := 0; ; page++ {
		resp, err := svc.ListDeadLetters(asOperator(test), deadletterapi.ListDeadLettersRequestObject{Params: deadletterapi.ListDeadLettersParams{Limit: new(int32(2)), Cursor: cursor}})
		got, ok := resp.(deadletterapi.ListDeadLetters200JSONResponse)
		if err != nil || !ok {
			test.Fatalf("page %d: %#v %v", page, resp, err)
		}
		body, _ := json.Marshal(got)
		if bytes.Contains(body, []byte("secret")) || bytes.Contains(body, []byte("payload")) {
			test.Fatalf("page %d holds the payload: %s", page, body)
		}
		for _, letter := range got.Items {
			if letter.Status != deadletterapi.DeadLetterStatusDead || *letter.DeliveryAttempts != 5 || letter.SourceSubscription != events.HistorySubscription {
				test.Errorf("item %+v", letter)
			}
			ids = append(ids, letter.MessageId)
		}
		if got.NextCursor == nil {
			break
		}
		cursor = got.NextCursor
	}
	if strings.Join(ids, "") != "cba" {
		test.Fatalf("message ids %v, want newest first c b a", ids)
	}

	resp, _ := svc.ListDeadLetters(asOperator(test), deadletterapi.ListDeadLettersRequestObject{Params: deadletterapi.ListDeadLettersParams{Cursor: new("!!")}})
	if _, ok := resp.(deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse); !ok {
		test.Errorf("bad cursor: %T", resp)
	}
	resp, _ = svc.ListDeadLetters(asOperator(test), deadletterapi.ListDeadLettersRequestObject{Params: deadletterapi.ListDeadLettersParams{Limit: new(int32(101))}})
	if _, ok := resp.(deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse); !ok {
		test.Errorf("limit 101: %T", resp)
	}
}

func onlyID(test *testing.T, svc *Service) string {
	test.Helper()
	resp, err := svc.ListDeadLetters(asOperator(test), deadletterapi.ListDeadLettersRequestObject{})
	got, ok := resp.(deadletterapi.ListDeadLetters200JSONResponse)
	if err != nil || !ok || len(got.Items) != 1 {
		test.Fatalf("list: %#v %v", resp, err)
	}
	return got.Items[0].Id
}

// A replay marks the row and puts the source topic and the original event
// id, type and payload in the outbox; a second replay and an unknown id change nothing.
func TestReplay(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.DiscardHandler))
	eventID := uuid.NewV7().String()
	const topic = "audit-events"
	attrs := map[string]string{events.AttrEventID: eventID, events.AttrType: events.TypeCalculationPerformed}
	if outcome, err := svc.store(test.Context(), "audit-consumer", topic, "1", attrs, nil, time.Now(), payload); err != nil || outcome != outcomeStored {
		test.Fatalf("store: %s %v", outcome, err)
	}
	id := onlyID(test, svc)

	resp, err := svc.ReplayDeadLetter(asOperator(test), deadletterapi.ReplayDeadLetterRequestObject{Id: id})
	got, ok := resp.(deadletterapi.ReplayDeadLetter202JSONResponse)
	if err != nil || !ok || got.Status != deadletterapi.DeadLetterStatusReplayed || got.SourceTopic != topic || *got.ReplayedBy != operatorUser.ID || got.ReplayedAt == nil {
		test.Fatalf("replay: %#v %v", resp, err)
	}
	rows, err := deadletterdb.New(pool).LockOutboxBatch(test.Context(), 10)
	if err != nil || len(rows) != 1 {
		test.Fatalf("outbox %v %v", rows, err)
	}
	replayed := replayAttributes(rows[0])
	if rows[0].Topic != topic || replayed[events.AttrEventID] != eventID || replayed[events.AttrType] != events.TypeCalculationPerformed || len(replayed) != 2 || !bytes.Equal(rows[0].Payload, payload) {
		test.Fatalf("outbox row %s %v %s", rows[0].Topic, replayed, rows[0].Payload)
	}

	again, err := svc.ReplayDeadLetter(asOperator(test), deadletterapi.ReplayDeadLetterRequestObject{Id: id})
	if _, ok := again.(deadletterapi.ReplayDeadLetter409ApplicationProblemPlusJSONResponse); err != nil || !ok {
		test.Fatalf("second replay: %#v %v", again, err)
	}
	for _, unknown := range []string{uuid.NewV7().String(), "not-a-uuid"} {
		res, err := svc.ReplayDeadLetter(asOperator(test), deadletterapi.ReplayDeadLetterRequestObject{Id: unknown})
		if _, ok := res.(deadletterapi.ReplayDeadLetter404ApplicationProblemPlusJSONResponse); err != nil || !ok {
			test.Errorf("%s: %#v %v", unknown, res, err)
		}
	}
	var count int
	if err := pool.QueryRow(test.Context(), `SELECT count(*) FROM deadletter.outbox`).Scan(&count); err != nil || count != 1 {
		test.Fatalf("%d outbox rows, %v; want 1", count, err)
	}
}

// Marking and the outbox row are one transaction: when the outbox insert
// fails, the dead letter stays dead.
func TestReplayIsOneTransaction(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.DiscardHandler))
	storeOne(test, svc, events.HistorySubscription, "1", map[string]string{events.AttrEventID: uuid.NewV7().String()})
	id := onlyID(test, svc)
	if _, err := pool.Exec(test.Context(), `ALTER TABLE deadletter.outbox ADD CONSTRAINT refuse CHECK (false) NOT VALID`); err != nil {
		test.Fatal(err)
	}
	if resp, err := svc.ReplayDeadLetter(asOperator(test), deadletterapi.ReplayDeadLetterRequestObject{Id: id}); err == nil {
		test.Fatalf("replay succeeded: %#v", resp)
	}
	var status string
	var replayedAt *time.Time
	if err := pool.QueryRow(test.Context(), `SELECT status, replayed_at FROM deadletter.messages`).Scan(&status, &replayedAt); err != nil || status != "dead" || replayedAt != nil {
		test.Fatalf("after a failed replay: %s %v %v", status, replayedAt, err)
	}
}

// Retention deletes 30 days after a replay and 90 days after arrival.
func TestRetention(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.DiscardHandler))
	for _, msgID := range []string{"dead-89", "dead-91", "replayed-29", "replayed-31"} {
		storeOne(test, svc, events.HistorySubscription, msgID, nil)
	}
	if _, err := pool.Exec(test.Context(), `
		UPDATE deadletter.messages SET received_at = now() - interval '100 days',
		       status = 'replayed', replayed_by = 'u', replayed_at = now() - split_part(message_id, '-', 2)::int * interval '1 day'
		WHERE message_id LIKE 'replayed-%';
		UPDATE deadletter.messages SET received_at = now() - split_part(message_id, '-', 2)::int * interval '1 day'
		WHERE message_id LIKE 'dead-%'`); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancel(test.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Retain(ctx, pool, time.Hour, slog.New(slog.DiscardHandler))
	}()
	deadline := time.Now().Add(10 * time.Second)
	var left []string
	for time.Now().Before(deadline) {
		rows, err := pool.Query(test.Context(), `SELECT message_id FROM deadletter.messages ORDER BY message_id`)
		if err != nil {
			test.Fatal(err)
		}
		left = left[:0]
		for rows.Next() {
			var msgID string
			if err := rows.Scan(&msgID); err != nil {
				test.Fatal(err)
			}
			left = append(left, msgID)
		}
		if strings.Join(left, ",") == "dead-89,replayed-29" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if strings.Join(left, ",") != "dead-89,replayed-29" {
		test.Fatalf("left %v, want dead-89 and replayed-29", left)
	}
}

// bulk replays ids as the operator and fails unless the answer is a 200.
func bulk(test *testing.T, svc *Service, ids ...string) []deadletterapi.ReplayResult {
	test.Helper()
	resp, err := svc.ReplayDeadLetters(asOperator(test), deadletterapi.ReplayDeadLettersRequestObject{Body: &deadletterapi.ReplayRequest{Ids: ids}})
	got, ok := resp.(deadletterapi.ReplayDeadLetters200JSONResponse)
	if err != nil || !ok || len(got.Results) != len(ids) {
		test.Fatalf("bulk replay %v: %#v %v", ids, resp, err)
	}
	for idx, result := range got.Results {
		if result.Id != ids[idx] {
			test.Fatalf("result %d is for %s, want %s", idx, result.Id, ids[idx])
		}
	}
	return got.Results
}

// outcomes lists the outcome of each result.
func outcomes(results []deadletterapi.ReplayResult) string {
	var out []string
	for _, result := range results {
		out = append(out, string(result.Outcome))
	}
	return strings.Join(out, ",")
}

// A bulk replay says per id what happened: replayed, replayed before, not
// there, or failed; a failure rolls back only its own message.
func TestBulkReplayPartialOutcomes(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.DiscardHandler))
	for _, msgID := range []string{"1", "2", "3"} {
		storeOne(test, svc, events.HistorySubscription, msgID, map[string]string{events.AttrEventID: uuid.NewV7().String()})
	}
	resp, _ := svc.ListDeadLetters(asOperator(test), deadletterapi.ListDeadLettersRequestObject{})
	page := resp.(deadletterapi.ListDeadLetters200JSONResponse)
	third, second, first := page.Items[0].Id, page.Items[1].Id, page.Items[2].Id

	results := bulk(test, svc, first, uuid.NewV7().String(), "not-a-uuid", second)
	if got := outcomes(results); got != "replayed,not_found,not_found,replayed" {
		test.Fatalf("outcomes %s", got)
	}
	if letter := results[0].DeadLetter; letter == nil || letter.Status != deadletterapi.DeadLetterStatusReplayed || *letter.ReplayedBy != operatorUser.ID || results[1].DeadLetter != nil {
		test.Fatalf("results %+v", results)
	}

	// Every outbox insert now fails: the third stays dead, the first is still replayed once.
	if _, err := pool.Exec(test.Context(), `ALTER TABLE deadletter.outbox ADD CONSTRAINT refuse CHECK (false) NOT VALID`); err != nil {
		test.Fatal(err)
	}
	if got := outcomes(bulk(test, svc, first, third)); got != "already_replayed,failed" {
		test.Fatalf("second batch: %s", got)
	}
	var dead, outbox int
	if err := pool.QueryRow(test.Context(), `SELECT (SELECT count(*) FROM deadletter.messages WHERE status = 'dead'), (SELECT count(*) FROM deadletter.outbox)`).Scan(&dead, &outbox); err != nil || dead != 1 || outbox != 2 {
		test.Fatalf("%d dead, %d in the outbox, %v; want 1 and 2", dead, outbox, err)
	}
}

// A bulk replay holds 1 to 100 distinct ids, and needs an operator.
func TestBulkReplayRefused(test *testing.T) {
	svc := unreachable(test)
	many := make([]string, maxLimit+1)
	for idx := range many {
		many[idx] = uuid.NewV7().String()
	}
	for name, ids := range map[string][]string{"none": {}, "too many": many, "twice": {many[0], many[0]}} {
		resp, err := svc.ReplayDeadLetters(asOperator(test), deadletterapi.ReplayDeadLettersRequestObject{Body: &deadletterapi.ReplayRequest{Ids: ids}})
		got, ok := resp.(deadletterapi.ReplayDeadLetters400ApplicationProblemPlusJSONResponse)
		if err != nil || !ok || got.Errors[0].Field != "ids" {
			test.Errorf("%s: %#v %v", name, resp, err)
		}
	}
	body := &deadletterapi.ReplayRequest{Ids: many[:1]}
	resp, _ := svc.ReplayDeadLetters(test.Context(), deadletterapi.ReplayDeadLettersRequestObject{Body: body})
	if _, ok := resp.(deadletterapi.ReplayDeadLetters401ApplicationProblemPlusJSONResponse); !ok {
		test.Errorf("anonymous: %T", resp)
	}
	resp, _ = svc.ReplayDeadLetters(auth.WithUser(test.Context(), plainUser), deadletterapi.ReplayDeadLettersRequestObject{Body: body})
	if _, ok := resp.(deadletterapi.ReplayDeadLetters403ApplicationProblemPlusJSONResponse); !ok {
		test.Errorf("no role: %T", resp)
	}
}

// A signed-in user without the operator role removes the dead letters that
// carry their user id, dead and replayed, and the replays still waiting.
// Another user's and those whose payload does not parse stay.
func TestRemoveMyDeadLetters(test *testing.T) {
	pool := migratedPool(test)
	var logs bytes.Buffer
	svc := New(pool, slog.New(slog.NewJSONHandler(&logs, nil)))
	mine := []byte(`{"user_id":"u-2","expression":"secret-expression"}`)
	kept := map[string][]byte{
		"theirs":       []byte(`{"user_id":"u-3","expression":"1"}`),
		"not-json":     []byte(`u-2 {"user_id":"u-2"`),
		"bad-utf8":     append([]byte(`{"user_id":"u-2","x":"`), 0xff, '"', '}'),
		"nul":          []byte(`{"user_id":"u-2","x":"\u0000"}`),
		"number-id":    []byte(`{"user_id":2}`),
		"array":        []byte(`["u-2"]`),
		"nested-owner": []byte(`{"owner":{"user_id":"u-2"}}`),
	}
	store := func(messageID string, data []byte) {
		test.Helper()
		if outcome, err := svc.store(test.Context(), events.HistorySubscription, events.Topic, messageID, nil, nil, time.Now(), data); err != nil || outcome != outcomeStored {
			test.Fatalf("store %s: %s %v", messageID, outcome, err)
		}
	}
	for _, messageID := range []string{"mine-dead", "mine-replayed", "mine-waiting"} {
		store(messageID, mine)
	}
	for messageID, data := range kept {
		store(messageID, data)
	}
	// One replay already published, one still in the outbox; one replay of another user waits too.
	if _, err := pool.Exec(test.Context(), `
		UPDATE deadletter.messages SET status = 'replayed', replayed_at = now(), replayed_by = 'u-op' WHERE message_id IN ('mine-replayed', 'mine-waiting', 'theirs');
		INSERT INTO deadletter.outbox (id, topic, event_id, type, payload, traceparent)
		SELECT gen_random_uuid(), source_topic, event_id, type, payload, traceparent FROM deadletter.messages WHERE message_id IN ('mine-waiting', 'theirs')`); err != nil {
		test.Fatal(err)
	}

	ctx := auth.WithUser(test.Context(), plainUser)
	for range 2 {
		res, err := svc.RemoveMyDeadLetters(ctx, deadletterapi.RemoveMyDeadLettersRequestObject{})
		if _, ok := res.(deadletterapi.RemoveMyDeadLetters204Response); !ok || err != nil {
			test.Fatalf("remove: %#v %v", res, err)
		}
	}
	var left []string
	rows, err := pool.Query(test.Context(), `SELECT message_id FROM deadletter.messages ORDER BY message_id`)
	if err != nil {
		test.Fatal(err)
	}
	for rows.Next() {
		var messageID string
		if err := rows.Scan(&messageID); err != nil {
			test.Fatal(err)
		}
		left = append(left, messageID)
	}
	if want := "array,bad-utf8,nested-owner,not-json,nul,number-id,theirs"; strings.Join(left, ",") != want {
		test.Errorf("left %v, want %s", left, want)
	}
	var outbox []byte
	var waiting int
	if err := pool.QueryRow(test.Context(), `SELECT count(*), min(payload) FROM deadletter.outbox`).Scan(&waiting, &outbox); err != nil || waiting != 1 || !bytes.Equal(outbox, kept["theirs"]) {
		test.Errorf("outbox: %d rows, %s, %v; want only the other user's", waiting, outbox, err)
	}
	if strings.Contains(logs.String(), "secret-expression") {
		test.Errorf("a payload was logged: %s", logs.String())
	}

	anonymous, err := svc.RemoveMyDeadLetters(test.Context(), deadletterapi.RemoveMyDeadLettersRequestObject{})
	if got, ok := anonymous.(deadletterapi.RemoveMyDeadLetters401ApplicationProblemPlusJSONResponse); !ok || err != nil || *got.Headers.WWWAuthenticate != "Bearer" {
		test.Errorf("anonymous: %#v %v", anonymous, err)
	}
}
