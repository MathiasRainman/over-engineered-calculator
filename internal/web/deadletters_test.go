package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

var deadLetterOperator = &auth.User{ID: "user-op", Name: "ops", Token: "t", Roles: []string{OperatorRole}}

const (
	deadID     = "0193a5e0-0000-7000-8000-000000000001"
	replayedID = "0193a5e0-0000-7000-8000-000000000002"
	otherID    = "0193a5e0-0000-7000-8000-000000000003"
)

// deadLettersServer is serverAs with the dead-letters page on source.
func deadLettersServer(user *auth.User, source DeadLetters) (http.Handler, *bytes.Buffer) {
	var logs bytes.Buffer
	mux := http.NewServeMux()
	handler := (&Handler{calc: &CalculatorMock{}, history: history(nil), logger: logging.New(&logs, logging.Options{Level: slog.LevelInfo})}).WithDeadLetters(source)
	handler.session = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			if user != nil {
				req = req.WithContext(auth.WithUser(req.Context(), *user))
			}
			next.ServeHTTP(res, req)
		})
	}
	handler.Register(mux)
	return mux, &logs
}

// letterPage is a page of three dead letters, one already replayed.
func letterPage() deadletterapi.DeadLetterPage {
	received := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	replayed := received.Add(time.Hour)
	return deadletterapi.DeadLetterPage{NextCursor: new("older"), Items: []deadletterapi.DeadLetter{
		{Id: deadID, SourceSubscription: "history-calculations", SourceTopic: "calculations", Type: new("calculation.performed"),
			EventId: new("ev-1"), DeliveryAttempts: new(int32(5)), ReceivedAt: received, Status: deadletterapi.DeadLetterStatusDead},
		{Id: replayedID, SourceSubscription: "game-calculations", SourceTopic: "calculations", ReceivedAt: received.Add(-time.Minute),
			ReplayedAt: &replayed, Status: deadletterapi.DeadLetterStatusReplayed},
		{Id: otherID, SourceSubscription: "game-calculations", SourceTopic: "calculations", Type: new("calculation.performed"),
			DeliveryAttempts: new(int32(5)), ReceivedAt: received.Add(-2 * time.Minute), Status: deadletterapi.DeadLetterStatusDead},
	}}
}

// deadLetterService lists page and answers a bulk replay with replay.
func deadLetterService(page deadletterapi.DeadLetterPage, replay func(deadletterapi.ReplayRequest) *deadletterapi.ReplayDeadLettersResponse) *DeadLettersMock {
	return &DeadLettersMock{
		ListDeadLettersWithResponseFunc: func(context.Context, *deadletterapi.ListDeadLettersParams, ...deadletterapi.RequestEditorFn) (*deadletterapi.ListDeadLettersResponse, error) {
			return &deadletterapi.ListDeadLettersResponse{HTTPResponse: new(status(200)), JSON200: &page}, nil
		},
		ReplayDeadLettersWithResponseFunc: func(_ context.Context, body deadletterapi.ReplayRequest, _ ...deadletterapi.RequestEditorFn) (*deadletterapi.ReplayDeadLettersResponse, error) {
			return replay(body), nil
		},
	}
}

// replayAll answers every id with outcome.
func replayAll(outcome deadletterapi.ReplayResultOutcome) func(deadletterapi.ReplayRequest) *deadletterapi.ReplayDeadLettersResponse {
	return func(body deadletterapi.ReplayRequest) *deadletterapi.ReplayDeadLettersResponse {
		var results []deadletterapi.ReplayResult
		for _, id := range body.Ids {
			results = append(results, deadletterapi.ReplayResult{Id: id, Outcome: outcome})
		}
		return &deadletterapi.ReplayDeadLettersResponse{HTTPResponse: new(status(200)), JSON200: &deadletterapi.ReplayResults{Results: results}}
	}
}

// replayPost posts form to the replay route as htmx does.
func replayPost(handler http.Handler, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/web/dead-letters/replay", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// letterRow is the table row of id in a rendered page.
func letterRow(test *testing.T, body, id string) string {
	test.Helper()
	idx := strings.Index(body, `<tr data-id="`+id+`"`)
	if idx < 0 {
		test.Fatalf("no row for %s", id)
	}
	end := strings.Index(body[idx:], "</tr>")
	return body[idx : idx+end]
}

func TestDeadLettersPage(test *testing.T) {
	source := deadLetterService(letterPage(), nil)
	handler, _ := deadLettersServer(deadLetterOperator, source)
	rec := send(handler, http.MethodGet, "/dead-letters?cursor=newer", nil)
	expect(test, rec, http.StatusOK, `<title>Dead letters · Over-engineered calculator</title>`, `href="/dead-letters" aria-current="page"`,
		`hx-post="/web/dead-letters/replay"`, `hx-target="#dead-letters"`, `name="cursor" value="newer"`,
		`Replay all shown (2)`, `href="/dead-letters?cursor=older"`, `<a href="/dead-letters">Newest</a>`)
	body := rec.Body.String()
	if inline.MatchString(body) {
		test.Errorf("the page has inline script or style: %s", inline.FindString(body))
	}
	dead := letterRow(test, body, deadID)
	for _, str := range []string{`name="id" value="` + deadID + `"`, `<code>history-calculations</code>`, `<code>calculation.performed</code>`,
		`<code>ev-1</code>`, `<time datetime="2026-12-11T09:30:00Z">2026-12-11 09:30:00 UTC</time>`, `data-label="Attempts"><span class="num">5</span>`, `dead-letter-dead`} {
		if !strings.Contains(dead, str) {
			test.Errorf("the dead row lacks %q:\n%s", str, dead)
		}
	}
	replayed := letterRow(test, body, replayedID)
	for _, str := range []string{`dead-letter-replayed`, `2026-12-11 10:30:00 UTC`, `unknown`} {
		if !strings.Contains(replayed, str) {
			test.Errorf("the replayed row lacks %q:\n%s", str, replayed)
		}
	}
	if strings.Contains(replayed, `type="checkbox"`) || strings.Contains(body, `name="shown" value="`+replayedID+`"`) {
		test.Error("a replayed letter can be selected")
	}
	calls := source.ListDeadLettersWithResponseCalls()
	if len(calls) != 1 || *calls[0].Params.Cursor != "newer" || *calls[0].Params.Limit != deadLetterPage {
		test.Fatalf("list calls %+v", calls)
	}
}

func TestDeadLettersEmpty(test *testing.T) {
	handler, _ := deadLettersServer(deadLetterOperator, deadLetterService(deadletterapi.DeadLetterPage{Items: []deadletterapi.DeadLetter{}}, nil))
	rec := send(handler, http.MethodGet, "/dead-letters", nil)
	expect(test, rec, http.StatusOK, `class="dead-letters-empty"`, `No dead letters.`)
	for _, absent := range []string{`<table`, `Replay selected`, `Older`} {
		if strings.Contains(rec.Body.String(), absent) {
			test.Errorf("the empty page has %q", absent)
		}
	}
}

// The link shows only to an operator; anyone else gets 403 on the page and
// on a replay, and the deadletter service is never asked.
func TestDeadLettersNeedTheRole(test *testing.T) {
	for _, tt := range []struct {
		name string
		user *auth.User
	}{{"anonymous", nil}, {"no role", settingsReader}, {"config writer", settingsWriter}} {
		test.Run(tt.name, func(test *testing.T) {
			source := deadLetterService(letterPage(), replayAll(deadletterapi.ReplayResultOutcomeReplayed))
			handler, _ := deadLettersServer(tt.user, source)
			expect(test, send(handler, http.MethodGet, "/dead-letters", nil), http.StatusForbidden, deadLettersForbidden)
			expect(test, replayPost(handler, url.Values{"scope": {"selected"}, "id": {deadID}}), http.StatusForbidden, deadLettersForbidden)
			expect(test, send(handler, http.MethodPost, "/web/dead-letters/replay", url.Values{"scope": {"shown"}, "shown": {deadID}}), http.StatusForbidden, deadLettersForbidden)
			if count := len(source.ListDeadLettersWithResponseCalls()) + len(source.ReplayDeadLettersWithResponseCalls()); count != 0 {
				test.Errorf("deadletter was called %d times", count)
			}
			if home := send(handler, http.MethodGet, "/", nil); strings.Contains(home.Body.String(), `href="/dead-letters"`) {
				test.Error("the navigation links to the dead letters")
			}
		})
	}
	handler, _ := deadLettersServer(deadLetterOperator, deadLetterService(letterPage(), nil))
	expect(test, send(handler, http.MethodGet, "/", nil), http.StatusOK, `<li><a href="/dead-letters">Dead letters</a></li>`)
}

// Replay selected sends the ticked ids, replay all shown the page's dead
// ones; the answer is the same page again with each outcome.
func TestReplayDeadLetters(test *testing.T) {
	var sent [][]string
	source := deadLetterService(letterPage(), func(body deadletterapi.ReplayRequest) *deadletterapi.ReplayDeadLettersResponse {
		sent = append(sent, body.Ids)
		results := []deadletterapi.ReplayResult{{Id: body.Ids[0], Outcome: deadletterapi.ReplayResultOutcomeReplayed}}
		for _, id := range body.Ids[1:] {
			results = append(results, deadletterapi.ReplayResult{Id: id, Outcome: deadletterapi.ReplayResultOutcomeFailed})
		}
		return &deadletterapi.ReplayDeadLettersResponse{HTTPResponse: new(status(200)), JSON200: &deadletterapi.ReplayResults{Results: results}}
	})
	handler, _ := deadLettersServer(deadLetterOperator, source)

	rec := replayPost(handler, url.Values{"scope": {"selected"}, "id": {deadID}, "shown": {deadID, otherID}, "cursor": {"newer"}})
	expect(test, rec, http.StatusOK, `<div id="dead-letters"`, `Replayed 1 of 1.`)
	if strings.Contains(rec.Body.String(), "<html") {
		test.Error("an htmx replay answered the whole page")
	}
	if row := letterRow(test, rec.Body.String(), deadID); !strings.Contains(row, "replayed now") {
		test.Errorf("the row lacks its outcome:\n%s", row)
	}

	rec = replayPost(handler, url.Values{"scope": {"shown"}, "id": {otherID}, "shown": {deadID, otherID, deadID}})
	expect(test, rec, http.StatusOK, `Replayed 1 of 2; 1 failed and can be tried again.`)
	if row := letterRow(test, rec.Body.String(), otherID); !strings.Contains(row, "failed, try again") {
		test.Errorf("the row lacks its outcome:\n%s", row)
	}
	// Without htmx, the answer is the whole page.
	expect(test, send(handler, http.MethodPost, "/web/dead-letters/replay", url.Values{"scope": {"selected"}, "id": {otherID}}), http.StatusOK,
		`<html lang="en">`, `Replayed 1 of 1.`)

	if len(sent) != 3 || !slices.Equal(sent[0], []string{deadID}) || !slices.Equal(sent[1], []string{deadID, otherID}) || !slices.Equal(sent[2], []string{otherID}) {
		test.Fatalf("replays sent %v", sent)
	}
	calls := source.ListDeadLettersWithResponseCalls()
	if len(calls) != 3 || calls[0].Params.Cursor == nil || *calls[0].Params.Cursor != "newer" || calls[1].Params.Cursor != nil {
		test.Fatalf("the page was not listed again at its cursor: %+v", calls)
	}
}

func TestReplayDeadLettersNothingSelected(test *testing.T) {
	source := deadLetterService(letterPage(), nil)
	handler, _ := deadLettersServer(deadLetterOperator, source)
	expect(test, replayPost(handler, url.Values{"scope": {"selected"}, "shown": {deadID}}), http.StatusBadRequest,
		"Select from 1 to 50 dead letters to replay.", `<table`)
	if len(source.ReplayDeadLettersWithResponseCalls()) != 0 {
		test.Error("deadletter was asked to replay nothing")
	}
}

// The role was lost, or the deadletter service fails: the operator sees
// why, and only a failure is logged.
func TestDeadLettersFailures(test *testing.T) {
	forbidden := deadLetterService(letterPage(), func(deadletterapi.ReplayRequest) *deadletterapi.ReplayDeadLettersResponse {
		return &deadletterapi.ReplayDeadLettersResponse{HTTPResponse: new(status(403)), ApplicationproblemJSON403: &api.Problem{Status: 403}}
	})
	handler, logs := deadLettersServer(deadLetterOperator, forbidden)
	expect(test, replayPost(handler, url.Values{"scope": {"selected"}, "id": {deadID}}), http.StatusForbidden, deadLettersForbidden)
	if logs.Len() != 0 {
		test.Errorf("a 403 was logged: %s", logs)
	}

	down := &DeadLettersMock{
		ListDeadLettersWithResponseFunc: func(context.Context, *deadletterapi.ListDeadLettersParams, ...deadletterapi.RequestEditorFn) (*deadletterapi.ListDeadLettersResponse, error) {
			return nil, &url.Error{Op: "Get", URL: "http://deadletter", Err: errors.New("connection refused")}
		},
		ReplayDeadLettersWithResponseFunc: func(context.Context, deadletterapi.ReplayRequest, ...deadletterapi.RequestEditorFn) (*deadletterapi.ReplayDeadLettersResponse, error) {
			return &deadletterapi.ReplayDeadLettersResponse{HTTPResponse: new(status(500))}, nil
		},
	}
	handler, logs = deadLettersServer(deadLetterOperator, down)
	expect(test, send(handler, http.MethodGet, "/dead-letters", nil), http.StatusServiceUnavailable, deadLettersFailed)
	expect(test, replayPost(handler, url.Values{"scope": {"selected"}, "id": {deadID}}), http.StatusInternalServerError, "The dead letters could not be replayed.")
	if count := strings.Count(logs.String(), `"message":"request failed"`); count != 2 {
		test.Errorf("%d errors logged, want 2: %s", count, logs)
	}
}

// A replay from another site is refused before it reaches the handler.
func TestReplayDeadLettersCrossSite(test *testing.T) {
	source := deadLetterService(letterPage(), nil)
	handler, _ := deadLettersServer(deadLetterOperator, source)
	req := httptest.NewRequest(http.MethodPost, "/web/dead-letters/replay", strings.NewReader("scope=selected&id="+deadID))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(source.ReplayDeadLettersWithResponseCalls()) != 0 {
		test.Fatalf("status %d, %d replays", rec.Code, len(source.ReplayDeadLettersWithResponseCalls()))
	}
}
