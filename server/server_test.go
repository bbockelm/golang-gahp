package server_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/bbockelm/golang-gahp/client"
	"github.com/bbockelm/golang-gahp/server"
)

// A command whose backend never returns is cancelled after CommandTimeout,
// so it answers and frees its slot.
func TestCommandTimeoutCancelsAHungCommand(t *testing.T) {
	srv := server.New("$GahpVersion: test $")
	srv.CommandTimeout = 100 * time.Millisecond
	srv.MaxConcurrent = 1
	srv.RegisterAsync("HANG", 1, func(ctx context.Context, args []string) [][]string {
		<-ctx.Done()
		return [][]string{{args[1], "1", ctx.Err().Error()}}
	})
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _ = srv.Serve(context.Background(), inR, outW); outW.Close() }()
	c, err := client.New(context.Background(), outR, inW, client.Options{PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 2; i++ { // the second needs the first's slot
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := c.Async(ctx, "HANG")
		cancel()
		if err != nil || len(res) < 2 || !strings.Contains(strings.Join(res, " "), "deadline exceeded") {
			t.Fatalf("HANG %d: %q %v", i, res, err)
		}
	}
}
