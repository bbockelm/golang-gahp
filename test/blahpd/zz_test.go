package blahpd_test

import (
	"flag"
	"testing"
)

// TestZZDivergencesAreExercised runs after every other test in the package
// (go test runs tests in file order, and this file sorts last). With -run,
// not every case ran, so it does nothing.
func TestZZDivergencesAreExercised(t *testing.T) {
	if f := flag.Lookup("test.run"); f != nil && f.Value.String() != "" {
		t.Skip("-run given; not every case ran")
	}
	blahpdPath(t)
	checkDivergencesUsed(t)
}
