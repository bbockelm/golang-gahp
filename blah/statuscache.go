package blah

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/PelicanPlatform/classad/classad"
)

// BulkStatuser is implemented by backends that can report many jobs in one
// call to the remote system (a list or search query). With it,
// BLAH_JOB_STATUS is answered from a cache that one call refreshes for
// every job the gridmanager is polling, instead of one remote call per job
// per poll.
//
// StatusMany returns status ads keyed by job id. An id it leaves out, or
// every id when it returns an error, falls back to Backend.Status.
type BulkStatuser interface {
	StatusMany(ctx context.Context, ids []string) (map[string]*classad.ClassAd, error)
}

// Defaults for Options.StatusCacheTTL and Options.StatusMinInterval.
const (
	DefaultStatusCacheTTL    = 30 * time.Second
	DefaultStatusMinInterval = 2 * time.Second
)

type cacheEntry struct {
	ad      *classad.ClassAd
	fetched time.Time
	asked   time.Time
	// missedAt: when a refresh covering this id did not return it; for
	// one TTL after that the id is asked about singly, then in bulk again.
	missedAt time.Time
}

// statusCache serves BLAH_JOB_STATUS for a BulkStatuser.
type statusCache struct {
	bulk BulkStatuser
	one  Backend
	log  *slog.Logger

	ttl         time.Duration // an ad younger than this is served from cache
	minInterval time.Duration // refreshes start at most this often
	gather      time.Duration // a refresh waits this long to batch concurrent ids
	idle        time.Duration // an id not asked about for this long is dropped
	timeout     time.Duration // bound on one StatusMany call
	now         func() time.Time

	mu        sync.Mutex
	entries   map[string]*cacheEntry
	inflight  chan struct{} // closed when the refresh in flight ends
	lastStart time.Time
}

func newStatusCache(b Backend, bulk BulkStatuser, ttl, minInterval time.Duration, log *slog.Logger) *statusCache {
	idle := 10 * ttl
	if idle < 5*time.Minute {
		idle = 5 * time.Minute
	}
	return &statusCache{
		bulk:        bulk,
		one:         b,
		log:         log,
		ttl:         ttl,
		minInterval: minInterval,
		gather:      20 * time.Millisecond,
		idle:        idle,
		timeout:     2 * time.Minute,
		now:         time.Now,
		entries:     map[string]*cacheEntry{},
	}
}

func (c *statusCache) fresh(e *cacheEntry) bool {
	return e.ad != nil && c.now().Sub(e.fetched) < c.ttl
}

func (c *statusCache) missed(e *cacheEntry) bool {
	return !e.missedAt.IsZero() && c.now().Sub(e.missedAt) < c.ttl
}

// status returns id's status ad from the cache, refreshing it in bulk when
// stale, or from the backend's own Status when the bulk call cannot.
func (c *statusCache) status(ctx context.Context, id string) (*classad.ClassAd, error) {
	for {
		c.mu.Lock()
		e := c.entries[id]
		if e == nil {
			e = &cacheEntry{}
			c.entries[id] = e
		}
		e.asked = c.now()
		switch {
		case c.fresh(e):
			ad := e.ad
			c.mu.Unlock()
			return ad, nil
		case c.missed(e):
			c.mu.Unlock()
			return c.single(ctx, id)
		case c.inflight != nil:
			// Wait for it; if it did not cover this id, the next pass
			// starts another.
			ch := c.inflight
			c.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			if wait := c.lastStart.Add(c.minInterval).Sub(c.now()); wait > 0 {
				// Too soon after the last refresh: let more new ids gather.
				c.mu.Unlock()
				t := time.NewTimer(wait)
				select {
				case <-t.C:
				case <-ctx.Done():
					t.Stop()
					return nil, ctx.Err()
				}
				continue
			}
			c.inflight = make(chan struct{})
			c.lastStart = c.now()
			c.mu.Unlock()
			go c.refresh()
		}
	}
}

// refresh queries every tracked id in one StatusMany call.
func (c *statusCache) refresh() {
	time.Sleep(c.gather) // let concurrent first requests join this batch
	c.mu.Lock()
	cutoff := c.now().Add(-c.idle)
	ids := make([]string, 0, len(c.entries))
	for id, e := range c.entries {
		if e.asked.Before(cutoff) {
			delete(c.entries, id)
			continue
		}
		e.missedAt = time.Time{}
		ids = append(ids, id)
	}
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	res, err := c.bulk.StatusMany(ctx, ids)
	cancel()
	if err != nil {
		c.log.Warn("bulk status failed; falling back to per-job status", "jobs", len(ids), "err", err)
	}

	c.mu.Lock()
	at := c.now()
	for _, id := range ids {
		e := c.entries[id]
		if e == nil {
			continue // cancelled meanwhile
		}
		if ad := res[id]; err == nil && ad != nil {
			e.ad, e.fetched, e.missedAt = ad, at, time.Time{}
		} else {
			e.missedAt = at
		}
	}
	close(c.inflight)
	c.inflight = nil
	c.mu.Unlock()
}

// single asks the backend about one job and caches the answer.
func (c *statusCache) single(ctx context.Context, id string) (*classad.ClassAd, error) {
	ad, err := c.one.Status(ctx, id)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if e := c.entries[id]; e != nil {
		e.ad, e.fetched = ad, c.now()
	}
	c.mu.Unlock()
	return ad, nil
}

// forget stops tracking a job (it was cancelled).
func (c *statusCache) forget(id string) {
	c.mu.Lock()
	delete(c.entries, id)
	c.mu.Unlock()
}
