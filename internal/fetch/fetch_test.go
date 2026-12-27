package fetch

import (
	"context"
	"errors"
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
}

func TestFetcherGivesUp(t *testing.T) {
	for _, c := range []struct {
		status int // 0 drops the connection
		calls  int32
	}{{400, 1}, {404, 1}, {429, 3}, {500, 3}, {0, 3}} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if c.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(c.status)
		}))
		f := New()
		f.sleep = noSleep
		_, err := f.Get(context.Background(), srv.URL, Options{})
		srv.Close()
		var he *HTTPError
		if err == nil || errors.As(err, &he) != (c.status != 0) || he != nil && he.Status != c.status {
			t.Errorf("status %d: err = %v", c.status, err)
		}
		if n := calls.Load(); n != c.calls {
			t.Errorf("status %d: %d calls, want %d", c.status, n, c.calls)
		}
	}
}
