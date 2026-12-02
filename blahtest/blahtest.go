// Package blahtest holds checks that a blah.Backend keeps the contracts
// the gridmanager relies on. Backends call them from their own tests,
// against their mock of the remote service.
package blahtest

import (
	"context"
	"testing"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/blah"
)

// SubmitIsIdempotent checks blah.SubmitKey's contract: submitting the same
// ad again (the gridmanager repeating a submit whose reply it lost, after
// it or the GAHP crashed) returns the first job's id rather than creating
// a second job, and once that job is cancelled, the same ad (a hold and
// release) makes a new job.
//
// ad must carry a JobDirectory and be submittable by b. The cancelled job
// is left to the backend; the second job is cancelled at cleanup.
func SubmitIsIdempotent(t testing.TB, b blah.Backend, ad *classad.ClassAd) {
	t.Helper()
	if _, _, ok := blah.SubmitKey(ad); !ok {
		t.Fatal("blahtest.SubmitIsIdempotent: the ad has no JobDirectory")
	}
	ctx := context.Background()
	first, err := b.Submit(ctx, fresh(t, ad))
	if err != nil {
		t.Fatalf("first submit: %v", err)
	}
	again, err := b.Submit(ctx, fresh(t, ad))
	if err != nil {
		t.Fatalf("repeated submit: %v", err)
	}
	if again != first {
		t.Fatalf("a repeated submit of the same job created %s; want the first job, %s", again, first)
	}
	if err := b.Cancel(ctx, first); err != nil {
		t.Fatalf("cancel %s: %v", first, err)
	}
	after, err := b.Submit(ctx, fresh(t, ad))
	if err != nil {
		t.Fatalf("submit after cancel: %v", err)
	}
	t.Cleanup(func() { _ = b.Cancel(context.Background(), after) })
	if after == first {
		t.Fatalf("a submit after the job was cancelled adopted the cancelled job %s", first)
	}
}

// fresh copies ad, so a backend that modifies its argument cannot change
// what the next submit sends.
func fresh(t testing.TB, ad *classad.ClassAd) *classad.ClassAd {
	t.Helper()
	c, err := classad.Parse(ad.String())
	if err != nil {
		t.Fatalf("copying the ad: %v", err)
	}
	return c
}
