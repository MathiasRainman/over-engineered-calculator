package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

type fakeSessions struct {
	deleted []string
	err     error
}

func (fake *fakeSessions) DeleteUserSessions(_ context.Context, userID string) error {
	if fake.err != nil {
		return fake.err
	}
	fake.deleted = append(fake.deleted, userID)
	return nil
}

// services is one fake of history, game and deadletter that answers each
// removal with the status in answers, 204 when absent.
type services struct {
	mu      sync.Mutex
	calls   []string
	answers map[string]int
}

func (fake *services) ServeHTTP(res http.ResponseWriter, req *http.Request) {
	call := req.Method + " " + req.URL.Path
	fake.mu.Lock()
	fake.calls = append(fake.calls, call+" "+req.Header.Get("Authorization"))
	status, ok := fake.answers[call]
	fake.mu.Unlock()
	if !ok {
		status = http.StatusNoContent
	}
	if status != http.StatusNoContent {
		res.Header().Set("Content-Type", "application/problem+json")
		res.WriteHeader(status)
		_, _ = fmt.Fprintf(res, `{"type":"about:blank","title":"failed","status":%d}`, status)
		return
	}
	res.WriteHeader(status)
}

func removalGateway(test *testing.T, fake *services, sessions *fakeSessions, logs *bytes.Buffer) *Gateway {
	test.Helper()
	srv := httptest.NewServer(fake)
	test.Cleanup(srv.Close)
	hist, _ := historyapi.NewClientWithResponses(srv.URL, historyapi.WithRequestEditorFn(auth.Forward))
	game, _ := gameapi.NewClientWithResponses(srv.URL, gameapi.WithRequestEditorFn(auth.Forward))
	dl, _ := deadletterapi.NewClientWithResponses(srv.URL, deadletterapi.WithRequestEditorFn(auth.Forward))
	return New(nil, hist, game, fakeDB{}, slog.New(slog.NewJSONHandler(logs, nil))).WithRemoval(dl, sessions)
}

func TestRemoveMyData(test *testing.T) {
	ctx := auth.WithUser(context.Background(), auth.User{ID: "user-1", Name: "ada", Token: "tok-1"})
	wantCalls := []string{
		"DELETE /v1/calculations Bearer tok-1",
		"DELETE /v1/game Bearer tok-1",
		"DELETE /v1/me/dead-letters Bearer tok-1",
	}

	test.Run("every service removes", func(test *testing.T) {
		fake, sessions, logs := &services{}, &fakeSessions{}, &bytes.Buffer{}
		got, err := removalGateway(test, fake, sessions, logs).RemoveMyData(ctx, api.RemoveMyDataRequestObject{})
		if _, ok := got.(api.RemoveMyData204Response); !ok || err != nil {
			test.Fatalf("got %T %v", got, err)
		}
		slices.Sort(fake.calls)
		if !slices.Equal(fake.calls, wantCalls) {
			test.Errorf("calls %v, want %v", fake.calls, wantCalls)
		}
		if !slices.Equal(sessions.deleted, []string{"user-1"}) {
			test.Errorf("sessions deleted for %v", sessions.deleted)
		}
	})

	test.Run("one service fails", func(test *testing.T) {
		fake := &services{answers: map[string]int{"DELETE /v1/game": http.StatusInternalServerError}}
		sessions, logs := &fakeSessions{}, &bytes.Buffer{}
		got, err := removalGateway(test, fake, sessions, logs).RemoveMyData(ctx, api.RemoveMyDataRequestObject{})
		if _, ok := got.(api.RemoveMyData503ApplicationProblemPlusJSONResponse); !ok || err != nil {
			test.Fatalf("got %T %v", got, err)
		}
		// The others still ran, and the sessions stay so the user can repeat.
		if len(fake.calls) != 3 || len(sessions.deleted) != 0 {
			test.Errorf("calls %v, sessions deleted %v", fake.calls, sessions.deleted)
		}
		if !strings.Contains(logs.String(), "game answered 500") || strings.Contains(logs.String(), "tok-1") {
			test.Errorf("want the failure logged once without the token: %s", logs.String())
		}
	})

	test.Run("sessions fail", func(test *testing.T) {
		sessions := &fakeSessions{err: errors.New("database down")}
		got, _ := removalGateway(test, &services{}, sessions, &bytes.Buffer{}).RemoveMyData(ctx, api.RemoveMyDataRequestObject{})
		if _, ok := got.(api.RemoveMyData503ApplicationProblemPlusJSONResponse); !ok {
			test.Fatalf("got %T", got)
		}
	})

	test.Run("no user", func(test *testing.T) {
		fake := &services{}
		got, err := removalGateway(test, fake, &fakeSessions{}, &bytes.Buffer{}).RemoveMyData(context.Background(), api.RemoveMyDataRequestObject{})
		if refused, ok := got.(api.RemoveMyData401ApplicationProblemPlusJSONResponse); !ok || err != nil || *refused.Headers.WWWAuthenticate != "Bearer" {
			test.Fatalf("got %T %v", got, err)
		}
		if len(fake.calls) != 0 {
			test.Errorf("a service was called: %v", fake.calls)
		}
	})
}
