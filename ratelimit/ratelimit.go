// Package ratelimit is an http.RoundTripper that keeps a GAHP a good
// citizen of the service it talks to: it bounds the request rate and the
// requests in flight, and when the service answers 429 Too Many Requests or
// 503 Service Unavailable with Retry-After, it holds every later request
// until that time has passed.
//
// It is mechanism only. Which service, what rate, and whether to retry an
// overloaded request are the backend's: the transport returns the 429 or
// 503 response unchanged.
//
// A GAHP runs per user per schedd, so the limits apply per process, which
// is per remote identity; they are not a site-wide cap.
package ratelimit

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

// Options configure a Transport.
type Options struct {
	// RequestsPerSecond is the sustained request rate; 0 is unlimited.
	RequestsPerSecond float64
	// Burst is how many requests may go at once after an idle spell
	// (default: RequestsPerSecond rounded up, at least 1).
	Burst int
	// MaxInFlight bounds concurrent requests; 0 is unlimited.
	MaxInFlight int
	// MaxPause caps how long a Retry-After may hold requests (default 5m).
	MaxPause time.Duration
	// DefaultPause holds requests after a 429 without Retry-After
	// (default 5s). A 503 without Retry-After does not pause.
	DefaultPause time.Duration
	Logger       *slog.Logger
}

// Stats are cumulative counters.
type Stats struct {
	// Requests sent to the service.
	Requests int64
	// Throttled requests waited for the rate limit or in-flight bound.
	Throttled int64
	// Paused requests waited for a Retry-After.
	Paused int64
	// Overloaded responses (429, or 503 with Retry-After) seen.
	Overloaded int64
}

// Transport is the rate-limiting RoundTripper.
type Transport struct {
	base http.RoundTripper
	opts Options
	lim  *rate.Limiter
	sem  chan struct{}
	log  *slog.Logger
	now  func() time.Time

	mu         sync.Mutex
	pauseUntil time.Time

	requests, throttled, paused, overloaded atomic.Int64
}

// NewTransport wraps base (http.DefaultTransport when nil).
func NewTransport(base http.RoundTripper, o Options) *Transport {
	if base == nil {
		base = http.DefaultTransport
	}
	if o.MaxPause <= 0 {
		o.MaxPause = 5 * time.Minute
	}
	if o.DefaultPause <= 0 {
		o.DefaultPause = 5 * time.Second
	}
	t := &Transport{base: base, opts: o, log: o.Logger, now: time.Now}
	if t.log == nil {
		t.log = slog.Default()
	}
	if o.RequestsPerSecond > 0 {
		burst := o.Burst
		if burst <= 0 {
			burst = int(o.RequestsPerSecond)
			if float64(burst) < o.RequestsPerSecond {
				burst++
			}
			if burst < 1 {
				burst = 1
			}
		}
		t.lim = rate.NewLimiter(rate.Limit(o.RequestsPerSecond), burst)
	}
	if o.MaxInFlight > 0 {
		t.sem = make(chan struct{}, o.MaxInFlight)
	}
	return t
}

// Stats returns the counters so far.
func (t *Transport) Stats() Stats {
	return Stats{
		Requests:   t.requests.Load(),
		Throttled:  t.throttled.Load(),
		Paused:     t.paused.Load(),
		Overloaded: t.overloaded.Load(),
	}
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	if err := t.waitPause(ctx); err != nil {
		return nil, err
	}
	if t.lim != nil {
		if r := t.lim.Reserve(); !r.OK() {
			return nil, context.DeadlineExceeded
		} else if d := r.Delay(); d > 0 {
			t.throttled.Add(1)
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				r.Cancel()
				return nil, ctx.Err()
			}
		}
	}
	if t.sem != nil {
		select {
		case t.sem <- struct{}{}:
		default:
			t.throttled.Add(1)
			select {
			case t.sem <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		defer func() { <-t.sem }()
	}
	// A Retry-After that arrived while this request waited applies to it.
	if err := t.waitPause(ctx); err != nil {
		return nil, err
	}
	t.requests.Add(1)
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		t.notice(req, resp)
	}
	return resp, err
}

// waitPause blocks while a Retry-After is in force.
func (t *Transport) waitPause(ctx context.Context) error {
	counted := false
	for {
		t.mu.Lock()
		d := t.pauseUntil.Sub(t.now())
		t.mu.Unlock()
		if d <= 0 {
			return nil
		}
		if !counted {
			t.paused.Add(1)
			counted = true
		}
		timer := time.NewTimer(d)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

// notice starts a pause for an overloaded response.
func (t *Transport) notice(req *http.Request, resp *http.Response) {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable {
		return
	}
	d, ok := retryAfter(resp.Header.Get("Retry-After"), t.now())
	if !ok {
		if resp.StatusCode != http.StatusTooManyRequests {
			return
		}
		d = t.opts.DefaultPause
	}
	t.overloaded.Add(1)
	if d > t.opts.MaxPause {
		d = t.opts.MaxPause
	}
	if d <= 0 {
		return
	}
	until := t.now().Add(d)
	t.mu.Lock()
	if until.After(t.pauseUntil) {
		t.pauseUntil = until
	}
	t.mu.Unlock()
	t.log.Warn("service overloaded; holding requests", "status", resp.StatusCode, "url", req.URL.Redacted(), "pause", d.String())
}

// retryAfter parses a Retry-After value: delta-seconds or an HTTP-date.
func retryAfter(v string, now time.Time) (time.Duration, bool) {
	if v == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return 0, false
		}
		return time.Duration(n) * time.Second, true
	}
	if at, err := http.ParseTime(v); err == nil {
		return at.Sub(now), true
	}
	return 0, false
}
