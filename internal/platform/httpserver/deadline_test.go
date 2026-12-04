package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDeadline(test *testing.T) {
	var err error
	handler := deadline(20 * time.Millisecond)(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		// Stands in for a database call that never answers.
		<-req.Context().Done()
		err = req.Context().Err()
	}))
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		test.Fatal("the handler's context never ended")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		test.Errorf("context error %v, want DeadlineExceeded", err)
	}
}

func TestDeadlineEndsBeforeWriteTimeout(test *testing.T) {
	if requestTimeout >= writeTimeout {
		test.Errorf("requestTimeout %v leaves no time to write before writeTimeout %v", requestTimeout, writeTimeout)
	}
}
