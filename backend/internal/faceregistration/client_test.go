package faceregistration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryDelayHonoursRetryAfterAndCaps(t *testing.T) {
	resp := &http.Response{Header: http.Header{"Retry-After": []string{"4"}}}
	if d := retryDelay(resp, 0); d != 4*time.Second {
		t.Fatalf("got %v", d)
	}
	resp.Header.Set("Retry-After", "600")
	if d := retryDelay(resp, 0); d != 15*time.Second {
		t.Fatalf("cap: got %v", d)
	}
	if d := retryDelay(nil, 10); d != 10*time.Second {
		t.Fatalf("backoff cap: got %v", d)
	}
}

func TestWarmRecoversAfter429(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := NewClient(srv.URL).Warm(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestVerifyCaptureRetries429ThenSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"quality_score":0.9,"liveness_score":1,"model_name":"m","model_version":"v"}`))
	}))
	defer srv.Close()
	res, err := NewClient(srv.URL).VerifyCapture([]byte("img"), "c.jpg")
	if err != nil || res == nil || calls != 3 {
		t.Fatalf("res=%v err=%v calls=%d", res, err, calls)
	}
}
