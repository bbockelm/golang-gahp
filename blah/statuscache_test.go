package blah

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PelicanPlatform/classad/classad"
)

// bulkBackend counts calls. StatusMany answers every id it knows; ids in
// skip are left out; failBulk makes StatusMany fail; block, when set,
// holds StatusMany until closed.
type bulkBackend struct {
	mu       sync.Mutex
	known    map[string]int64 // id -> JobStatus
	skip     map[string]bool
	failBulk bool
	block    chan struct{}
	bulk     [][]string
	single   []string
	cancels  []string
}

func newBulk(ids ...string) *bulkBackend {
	b := &bulkBackend{known: map[string]int64{}, skip: map[string]bool{}}
	for _, id := range ids {
		b.known[id] = StatusRunning
	}
	return b
}

func ad(id string, st int64) *classad.ClassAd {
	a := classad.New()
	a.InsertAttrString("BatchJobId", id)
	a.InsertAttr("JobStatus", st)
	return a
}

func (b *bulkBackend) Submit(context.Context, *classad.ClassAd) (string, error) { return "", nil }
func (b *bulkBackend) Ping(context.Context, string) error                       { return nil }

func (b *bulkBackend) Cancel(_ context.Context, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancels = append(b.cancels, id)
	return nil
}

func (b *bulkBackend) Status(_ context.Context, id string) (*classad.ClassAd, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.single = append(b.single, id)
	st, ok := b.known[id]
	if !ok {
		return nil, Errorf(2, "no such job %s", id)
	}
	return ad(id, st), nil
}

func (b *bulkBackend) StatusMany(ctx context.Context, ids []string) (map[string]*classad.ClassAd, error) {
	b.mu.Lock()
	block := b.block
	b.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := append([]string(nil), ids...)
	sort.Strings(cp)
	b.bulk = append(b.bulk, cp)
	if b.failBulk {
		return nil, errors.New("search endpoint is down")
	}
	out := map[string]*classad.ClassAd{}
	for _, id := range ids {
		if st, ok := b.known[id]; ok && !b.skip[id] {
			out[id] = ad(id, st)
		}
	}
	return out, nil
}

func (b *bulkBackend) counts() (bulk, single int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.bulk), len(b.single)
}

// fakeClock is a settable clock for the cache.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func testCache(b *bulkBackend) (*statusCache, *fakeClock) {
	clk := &fakeClock{t: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	c := newStatusCache(b, b, 30*time.Second, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.gather = 50 * time.Millisecond
	c.now = clk.now
	return c, clk
}

func st(t *testing.T, a *classad.ClassAd) int64 {
	t.Helper()
	n, ok := a.EvaluateAttrInt("JobStatus")
	if !ok {
		t.Fatalf("no JobStatus in %s", a)
	}
	return n
}

// The gridmanager's first poll of many jobs costs one bulk call, and polls
// within the TTL cost none.
func TestStatusCacheOneBulkCall(t *testing.T) {
	ids := make([]string, 50)
	for i := range ids {
		ids[i] = fmt.Sprintf("x/%d", i)
	}
	b := newBulk(ids...)
	c, clk := testCache(b)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := c.status(context.Background(), id)
			if err != nil || st(t, a) != StatusRunning {
				t.Errorf("%s: %v %v", id, a, err)
			}
		}()
	}
	wg.Wait()
	if bulk, single := b.counts(); bulk != 1 || single != 0 {
		t.Fatalf("first poll: %d bulk, %d single calls; want 1, 0", bulk, single)
	}
	if len(b.bulk[0]) != len(ids) {
		t.Fatalf("the bulk call covered %d of %d jobs", len(b.bulk[0]), len(ids))
	}

	clk.add(20 * time.Second)
	for _, id := range ids {
		c.status(context.Background(), id)
	}
	if bulk, single := b.counts(); bulk != 1 || single != 0 {
		t.Fatalf("within the TTL: %d bulk, %d single calls", bulk, single)
	}

	clk.add(15 * time.Second) // 35s: stale
	b.mu.Lock()
	b.known["x/0"] = StatusCompleted
	b.mu.Unlock()
	for _, id := range ids {
		c.status(context.Background(), id)
	}
	if bulk, _ := b.counts(); bulk != 2 {
		t.Fatalf("after the TTL: %d bulk calls, want 2", bulk)
	}
	if a, _ := c.status(context.Background(), "x/0"); st(t, a) != StatusCompleted {
		t.Fatal("the refresh did not update the cache")
	}
}

// A job first polled after a refresh joins the next one; jobs arriving
// together share it.
func TestStatusCacheNewIDsBatch(t *testing.T) {
	b := newBulk("a", "b", "c")
	c, _ := testCache(b)
	c.status(context.Background(), "a")
	var wg sync.WaitGroup
	for _, id := range []string{"b", "c"} {
		wg.Add(1)
		go func() { defer wg.Done(); c.status(context.Background(), id) }()
	}
	wg.Wait()
	bulk, single := b.counts()
	if single != 0 || bulk != 2 {
		t.Fatalf("%d bulk, %d single; want 2, 0", bulk, single)
	}
	if got := strings.Join(b.bulk[1], ","); got != "a,b,c" {
		t.Fatalf("second refresh covered %s", got)
	}
}

func TestStatusCacheMinInterval(t *testing.T) {
	b := newBulk("a", "b")
	c, _ := testCache(b)
	c.minInterval = 400 * time.Millisecond
	c.now = time.Now
	c.status(context.Background(), "a")
	start := time.Now()
	c.status(context.Background(), "b") // new id right after a refresh
	if el := time.Since(start); el < 300*time.Millisecond {
		t.Fatalf("a second refresh started %v after the first; min interval 400ms", el)
	}
	if bulk, single := b.counts(); bulk != 2 || single != 0 {
		t.Fatalf("%d bulk, %d single", bulk, single)
	}
}

func TestStatusCacheFallbacks(t *testing.T) {
	b := newBulk("a", "b")
	b.skip["b"] = true
	c, clk := testCache(b)
	if a, err := c.status(context.Background(), "b"); err != nil || st(t, a) != StatusRunning {
		t.Fatalf("missing id: %v %v", a, err)
	}
	if _, single := b.counts(); single != 1 {
		t.Fatalf("%d single calls for an id the bulk call left out", single)
	}
	// A job the backend does not know: its error reaches the caller.
	if _, err := c.status(context.Background(), "nope"); err == nil {
		t.Fatal("unknown job gave no error")
	}

	// A failing bulk call: per-job status, and the bulk call is tried
	// again once the miss expires.
	b.mu.Lock()
	b.failBulk = true
	b.skip = map[string]bool{}
	b.mu.Unlock()
	clk.add(time.Minute)
	if a, err := c.status(context.Background(), "a"); err != nil || st(t, a) != StatusRunning {
		t.Fatalf("failed bulk: %v %v", a, err)
	}
	b.mu.Lock()
	b.failBulk = false
	b.mu.Unlock()
	bulkBefore, _ := b.counts()
	clk.add(time.Minute)
	c.status(context.Background(), "a")
	if bulk, _ := b.counts(); bulk != bulkBefore+1 {
		t.Fatalf("bulk status never retried after a failure (%d -> %d)", bulkBefore, bulk)
	}
}

func TestStatusCacheContextCancel(t *testing.T) {
	b := newBulk("a")
	b.block = make(chan struct{})
	defer close(b.block)
	c, _ := testCache(b)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.status(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Fatalf("waiting on a stuck refresh: %v after %v", err, time.Since(start))
	}
}

func TestStatusCacheForget(t *testing.T) {
	b := newBulk("a", "b")
	c, clk := testCache(b)
	c.status(context.Background(), "a")
	c.status(context.Background(), "b")
	c.forget("a")
	clk.add(time.Minute)
	c.status(context.Background(), "b")
	b.mu.Lock()
	last := b.bulk[len(b.bulk)-1]
	b.mu.Unlock()
	if strings.Join(last, ",") != "b" {
		t.Fatalf("a cancelled job is still refreshed: %v", last)
	}
}

// Through the protocol: statuses come from the cache, and a cancel stops
// tracking the job.
func TestServerUsesStatusCache(t *testing.T) {
	b := newBulk("x/1", "x/2")
	s := newSession(t, NewServer(b, Options{StatusMinInterval: time.Millisecond}))
	s.expect(Version)
	s.send("ASYNC_MODE_ON")
	s.expect(`S Async\ mode\ on`)
	for i, id := range []string{"x/1", "x/2", "x/1"} {
		s.send(fmt.Sprintf("BLAH_JOB_STATUS %d %s", i+1, id))
		s.expect("S")
		s.expect("R")
		s.send("RESULTS")
		s.expect("S 1")
		s.expect(fmt.Sprintf(`%d 0 No\ Error 2 [BatchJobId\ =\ "%s";\ JobStatus\ =\ 2]`, i+1, id))
	}
	if bulk, single := b.counts(); bulk != 2 || single != 0 {
		t.Fatalf("%d bulk, %d single calls; want 2 (x/1, then x/1+x/2), 0", bulk, single)
	}
	s.send("BLAH_JOB_CANCEL 9 x/1")
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`9 0 No\ error`)
	s.send("QUIT")
	s.expect(`S Server\ exiting`)

	// Without BulkStatuser, or with the cache disabled, Status is called.
	b2 := newBulk("x/1")
	s2 := newSession(t, NewServer(b2, Options{StatusCacheTTL: -1}))
	s2.expect(Version)
	s2.send("ASYNC_MODE_ON")
	s2.expect(`S Async\ mode\ on`)
	s2.send("BLAH_JOB_STATUS 1 x/1")
	s2.expect("S")
	s2.expect("R")
	s2.send("RESULTS")
	s2.expect("S 1")
	s2.expect(`1 0 No\ Error 2 [BatchJobId\ =\ "x/1";\ JobStatus\ =\ 2]`)
	if bulk, single := b2.counts(); bulk != 0 || single != 1 {
		t.Fatalf("disabled cache: %d bulk, %d single", bulk, single)
	}
}
