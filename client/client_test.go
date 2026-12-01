package client

import (
	"context"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/bbockelm/golang-gahp/server"
)

// A caller that gives up on a slow command must not leave its late reply to
// be read as the answer to the next command.
func TestLateReplyIsDiscarded(t *testing.T) {
	release := make(chan struct{})
	srv := server.New("$GahpVersion: test $")
	srv.RegisterSync("SLOW", 0, func([]string) []string { <-release; return []string{"S", "slow-reply"} })
	srv.RegisterSync("FAST", 0, func([]string) []string { return []string{"S", "fast-reply"} })
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _ = srv.Serve(context.Background(), inR, outW); outW.Close() }()

	c, err := New(context.Background(), outR, inW, Options{PollInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	if _, err := c.Command(ctx, "SLOW"); err == nil {
		t.Fatal("SLOW returned before its reply")
	}
	cancel()
	close(release)
	got, err := c.Command(context.Background(), "FAST")
	if err != nil || !reflect.DeepEqual(got, []string{"S", "fast-reply"}) {
		t.Fatalf("FAST got %q %v", got, err)
	}
	_ = c.Close()
}
