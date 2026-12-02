package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func get(t *testing.T, c *http.Client, ctx context.Context, url string) (int, error) {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func TestRateIsRespected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	tr := NewTransport(nil, Options{RequestsPerSecond: 20, Burst: 1})
	c := &http.Client{Transport: tr}
	start := time.Now()
	for range 11 {
		if _, err := get(t, c, context.Background(), srv.URL); err != nil {
			t.Fatal(err)
		}
	}
	// 10 intervals of 50ms after the first request; no upper bound, so a
	// slow runner cannot fail this.
	if el := time.Since(start); el < 450*time.Millisecond {
		t.Fatalf("11 requests at 20/s took %v", el)
	}
	if st := tr.Stats(); st.Requests != 11 || st.Throttled < 9 {
		t.Fatalf("stats %+v", st)
	}
}

func TestMaxInFlight(t *testing.T) {
	var cur, peak atomic.Int64
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := cur.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		<-release
		cur.Add(-1)
	}))
	defer srv.Close()
	c := &http.Client{Transport: NewTransport(nil, Options{MaxInFlight: 2})}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := get(t, c, context.Background(), srv.URL); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)
	if p := peak.Load(); p != 2 {
		t.Errorf("peak in flight %d before release, want 2", p)
	}
	close(release)
	wg.Wait()
	if p := peak.Load(); p > 2 {
		t.Fatalf("peak in flight %d, want at most 2", p)
	}
}

// overloadServer answers the first request with status and the header,
// and every later one with 200, recording when each later one arrived.
func overloadServer(status int, retryAfter string) (*httptest.Server, *[]time.Time, *sync.Mutex) {
	var mu sync.Mutex
	var times []time.Time
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(status)
			return
		}
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
	}))
	return srv, &times, &mu
}

func TestRetryAfterPausesEveryone(t *testing.T) {
	srv, times, mu := overloadServer(http.StatusTooManyRequests, "1")
	defer srv.Close()
	tr := NewTransport(nil, Options{})
	c := &http.Client{Transport: tr}
	code, err := get(t, c, context.Background(), srv.URL)
	if err != nil || code != http.StatusTooManyRequests {
		t.Fatalf("first request: %d %v (the 429 must reach the caller)", code, err)
	}
	start := time.Now()
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := get(t, c, context.Background(), srv.URL); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(*times) != 3 {
		t.Fatalf("%d requests arrived", len(*times))
	}
	for _, at := range *times {
		if at.Sub(start) < 900*time.Millisecond {
			t.Fatalf("a request went out %v into a 1s Retry-After", at.Sub(start))
		}
	}
	if st := tr.Stats(); st.Overloaded != 1 || st.Paused != 3 {
		t.Fatalf("stats %+v", st)
	}
}

func TestRetryAfterDateAndCap(t *testing.T) {
	srv, times, mu := overloadServer(http.StatusServiceUnavailable, time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
	defer srv.Close()
	c := &http.Client{Transport: NewTransport(nil, Options{MaxPause: 300 * time.Millisecond})}
	if code, _ := get(t, c, context.Background(), srv.URL); code != http.StatusServiceUnavailable {
		t.Fatalf("first: %d", code)
	}
	start := time.Now()
	if _, err := get(t, c, context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	el := (*times)[0].Sub(start)
	if el < 250*time.Millisecond || el > 30*time.Second {
		t.Fatalf("an hour-long Retry-After capped at 300ms held the next request %v", el)
	}
}

func TestPlain503DoesNotPause(t *testing.T) {
	srv, times, mu := overloadServer(http.StatusServiceUnavailable, "")
	defer srv.Close()
	tr := NewTransport(nil, Options{})
	c := &http.Client{Transport: tr}
	get(t, c, context.Background(), srv.URL)
	start := time.Now()
	if _, err := get(t, c, context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if el := (*times)[0].Sub(start); el > 2*time.Second || tr.Stats().Paused != 0 {
		t.Fatalf("a 503 without Retry-After paused requests (%v, %+v)", el, tr.Stats())
	}
}

func TestContextCancelUnblocks(t *testing.T) {
	srv, _, _ := overloadServer(http.StatusTooManyRequests, "60")
	defer srv.Close()
	c := &http.Client{Transport: NewTransport(nil, Options{})}
	get(t, c, context.Background(), srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := get(t, c, ctx, srv.URL)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Fatalf("paused request: %v after %v", err, time.Since(start))
	}

	// The same for a request waiting on the rate limit.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer slow.Close()
	c2 := &http.Client{Transport: NewTransport(nil, Options{RequestsPerSecond: 0.01, Burst: 1})}
	get(t, c2, context.Background(), slow.URL) // uses the burst
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if _, err := get(t, c2, ctx2, slow.URL); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("rate-limited request: %v", err)
	}
}

func TestRetryAfterParse(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"0":                             0,
		"120":                           2 * time.Minute,
		"Tue, 01 Dec 2026 12:00:30 GMT": 30 * time.Second,
	} {
		if d, ok := retryAfter(v, now); !ok || d != want {
			t.Errorf("%q: %v %v", v, d, ok)
		}
	}
	for _, v := range []string{"", "-1", "soon"} {
		if _, ok := retryAfter(v, now); ok {
			t.Errorf("%q parsed", v)
		}
	}
}
