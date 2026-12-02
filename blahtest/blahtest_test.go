package blahtest

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/blah"
)

// memBackend keeps the contract: jobs are found by key, and cancelled
// jobs are never adopted. naive skips the lookup.
type memBackend struct {
	mu    sync.Mutex
	n     int
	live  map[string]string // key -> id
	naive bool
}

func (m *memBackend) Submit(_ context.Context, ad *classad.ClassAd) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, _, _ := blah.SubmitKey(ad)
	if id, ok := m.live[key]; ok && !m.naive {
		return id, nil
	}
	m.n++
	id := fmt.Sprintf("mem/%d", m.n)
	m.live[key] = id
	return id, nil
}

func (m *memBackend) Cancel(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.live {
		if v == id {
			delete(m.live, k)
		}
	}
	return nil
}

func (m *memBackend) Status(context.Context, string) (*classad.ClassAd, error) { return nil, nil }
func (m *memBackend) Ping(context.Context, string) error                       { return nil }

func TestSubmitIsIdempotent(t *testing.T) {
	ad, _ := classad.Parse(`[JobDirectory = "home_bl_cm_schedd_1.0_99"; Cmd = "/bin/true"]`)
	SubmitIsIdempotent(t, &memBackend{live: map[string]string{}}, ad)
}

// recorder is a testing.TB whose failures are recorded, not reported.
type recorder struct {
	testing.TB
	failed bool
	msg    string
}

func (r *recorder) Helper() {}
func (r *recorder) Fatalf(format string, args ...any) {
	r.failed, r.msg = true, fmt.Sprintf(format, args...)
	runtime.Goexit()
}
func (r *recorder) Fatal(args ...any) {
	r.failed, r.msg = true, fmt.Sprint(args...)
	runtime.Goexit()
}
func (r *recorder) Cleanup(func()) {}

// The check fails a backend that creates a second job.
func TestSubmitIsIdempotentCatchesDuplicates(t *testing.T) {
	ad, _ := classad.Parse(`[JobDirectory = "home_bl_cm_schedd_1.0_99"; Cmd = "/bin/true"]`)
	r := &recorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		SubmitIsIdempotent(r, &memBackend{live: map[string]string{}, naive: true}, ad)
	}()
	<-done
	if !r.failed || !strings.Contains(r.msg, "repeated submit") {
		t.Fatalf("a backend that submitted twice was not caught (%q)", r.msg)
	}
}
