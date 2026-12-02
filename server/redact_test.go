package server

import (
	"reflect"
	"testing"
)

func TestRedactAds(t *testing.T) {
	args := []string{"BLAH_JOB_SUBMIT", "7", `[Environment = "TOKEN=secret"]`}
	got := redactAds(args)
	want := []string{"BLAH_JOB_SUBMIT", "7", "<ClassAd, 30 bytes>"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("redactAds = %q, want %q", got, want)
	}
	if args[2] != `[Environment = "TOKEN=secret"]` {
		t.Error("redactAds changed its argument")
	}
}
