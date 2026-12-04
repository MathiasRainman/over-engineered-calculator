package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDeadline(t *testing.T) {
	var err error
	h := deadline(20 * time.Millisecond)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Stands in for a database call that never answers.
		<-r.Context().Done()
		err = r.Context().Err()
	}))
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler's context never ended")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("context error %v, want DeadlineExceeded", err)
	}
}

func TestDeadlineEndsBeforeWriteTimeout(t *testing.T) {
	if requestTimeout >= writeTimeout {
		t.Errorf("requestTimeout %v leaves no time to write before writeTimeout %v", requestTimeout, writeTimeout)
	}
}
