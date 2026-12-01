package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func noSleep(context.Context, time.Duration) error { return nil }

func TestFetcherRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	f := New()
	f.sleep = noSleep
	resp, err := f.Get(context.Background(), srv.URL, Options{})
	if err != nil || string(resp.Body) != "ok" || resp.ETag != `"v1"` {
		t.Fatalf("get = %+v, %v", resp, err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}

	calls.Store(0)
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	defer notFound.Close()
	if _, err := f.Get(context.Background(), notFound.URL, Options{}); err == nil || calls.Load() != 1 {
		t.Errorf("404 retried or accepted: calls=%d err=%v", calls.Load(), err)
	}
}
