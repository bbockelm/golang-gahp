// Package client is a GAHP client: it starts (or attaches to) a GAHP server,
// performs the startup handshake, and issues synchronous and asynchronous
// commands, collecting asynchronous results with RESULTS the way HTCondor's
// gridmanager does.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/htcondor/golang-gahp/wire"
)

// Client talks to one GAHP server. It is safe for concurrent use.
type Client struct {
	w   io.Writer
	log *slog.Logger

	// syncMu serializes request/response exchanges: a GAHP answers
	// synchronous commands in order, one at a time.
	syncMu  sync.Mutex
	// discard counts replies still owed to callers that gave up (their
	// context ended). They are read and dropped before the next command,
	// so a late reply is never taken as the answer to a later request.
	// Guarded by syncMu.
	discard int
	replies chan []string
	notify  chan struct{}
	readErr error
	done    chan struct{}

	version  string
	commands []string

	pendMu  sync.Mutex
	pending map[string]chan []string
	nextID  int

	pollInterval time.Duration
	cmd          *exec.Cmd
}

// Options configure a Client.
type Options struct {
	// PollInterval is how often to call RESULTS when the server does not
	// support async mode, and a backstop when it does. Default 5s.
	PollInterval time.Duration
	Logger       *slog.Logger
}

// New attaches to a server already connected through r (its output) and w
// (its input), and performs the handshake: greeting, COMMANDS, and
// ASYNC_MODE_ON when offered.
func New(ctx context.Context, r io.Reader, w io.Writer, opts Options) (*Client, error) {
	c := &Client{
		w:            w,
		log:          opts.Logger,
		replies:      make(chan []string, 1),
		notify:       make(chan struct{}, 1),
		done:         make(chan struct{}),
		pending:      map[string]chan []string{},
		nextID:       1,
		pollInterval: opts.PollInterval,
	}
	if c.log == nil {
		c.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if c.pollInterval <= 0 {
		c.pollInterval = 5 * time.Second
	}
	rd := wire.NewReader(r)
	greeting, err := rd.ReadLine()
	if err != nil {
		return nil, fmt.Errorf("reading GAHP greeting: %w", err)
	}
	c.version = strings.TrimRight(greeting, "\r")
	if !strings.HasPrefix(c.version, "$") {
		return nil, fmt.Errorf("unexpected GAHP greeting %q", c.version)
	}
	go c.readLoop(rd)

	res, err := c.Command(ctx, "COMMANDS")
	if err != nil {
		return nil, err
	}
	if len(res) == 0 || res[0] != "S" {
		return nil, fmt.Errorf("COMMANDS failed: %q", res)
	}
	c.commands = res[1:]
	if c.Supports("ASYNC_MODE_ON") {
		if res, err := c.Command(ctx, "ASYNC_MODE_ON"); err != nil {
			return nil, err
		} else if len(res) == 0 || res[0] != "S" {
			return nil, fmt.Errorf("ASYNC_MODE_ON failed: %q", res)
		}
	}
	go c.pollLoop()
	return c, nil
}

// Start runs the GAHP binary at path with args and attaches to it. The
// server's stderr is inherited unless stderr is non-nil.
func Start(ctx context.Context, path string, args []string, stderr io.Writer, opts Options) (*Client, error) {
	cmd := exec.Command(path, args...)
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c, err := New(ctx, stdout, stdin, opts)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	c.cmd = cmd
	return c, nil
}

// Version is the server's greeting line.
func (c *Client) Version() string { return c.version }

// Commands lists the commands the server advertised.
func (c *Client) Commands() []string { return c.commands }

// Supports reports whether the server advertised cmd.
func (c *Client) Supports(cmd string) bool {
	for _, x := range c.commands {
		if strings.EqualFold(x, cmd) {
			return true
		}
	}
	return false
}

func (c *Client) readLoop(rd *wire.Reader) {
	defer close(c.done)
	for {
		args, err := rd.ReadArgs()
		if err != nil {
			c.readErr = err
			return
		}
		if len(args) == 1 && args[0] == "R" {
			select {
			case c.notify <- struct{}{}:
			default:
			}
			continue
		}
		select {
		case c.replies <- args:
		case <-time.After(time.Minute):
			c.log.Warn("dropping unsolicited GAHP line", "args", args)
		}
	}
}

// ErrClosed is returned once the server's output has ended.
var ErrClosed = errors.New("gahp: server closed")

func (c *Client) readReply(ctx context.Context) ([]string, error) {
	select {
	case r := <-c.replies:
		return r, nil
	case <-c.done:
		// A reply read just before end of input is still buffered.
		select {
		case r := <-c.replies:
			return r, nil
		default:
		}
		if c.readErr != nil && c.readErr != io.EOF {
			return nil, c.readErr
		}
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Command sends a synchronous command and returns the response line.
func (c *Client) Command(ctx context.Context, args ...string) ([]string, error) {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	return c.commandLocked(ctx, args...)
}

func (c *Client) commandLocked(ctx context.Context, args ...string) ([]string, error) {
	for c.discard > 0 {
		r, err := c.readReply(ctx)
		if err != nil {
			return nil, err
		}
		c.log.Debug("gahp <- (discarded late reply)", "args", r)
		c.discard--
	}
	c.log.Debug("gahp ->", "args", args)
	if _, err := io.WriteString(c.w, wire.Join(args...)+"\n"); err != nil {
		return nil, err
	}
	r, err := c.readReply(ctx)
	if err != nil && ctx.Err() != nil {
		c.discard++
	}
	c.log.Debug("gahp <-", "args", r, "err", err)
	return r, err
}

// Results issues RESULTS and dispatches every line to the waiting request.
func (c *Client) Results(ctx context.Context) error {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	head, err := c.commandLocked(ctx, "RESULTS")
	if err != nil {
		return err
	}
	if len(head) < 2 || head[0] != "S" {
		return fmt.Errorf("RESULTS failed: %q", head)
	}
	n, err := strconv.Atoi(head[1])
	if err != nil || n < 0 {
		return fmt.Errorf("RESULTS: bad count %q", head[1])
	}
	for i := 0; i < n; i++ {
		line, err := c.readReply(ctx)
		if err != nil {
			if ctx.Err() != nil {
				c.discard += n - i
			}
			return err
		}
		c.deliver(line)
	}
	return nil
}

func (c *Client) deliver(line []string) {
	if len(line) == 0 {
		return
	}
	c.pendMu.Lock()
	ch, ok := c.pending[line[0]]
	if ok {
		delete(c.pending, line[0])
	}
	c.pendMu.Unlock()
	if !ok {
		c.log.Warn("GAHP result for unknown request", "line", line)
		return
	}
	ch <- line
}

func (c *Client) pollLoop() {
	t := time.NewTicker(c.pollInterval)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			c.failPending()
			return
		case <-c.notify:
		case <-t.C:
			c.pendMu.Lock()
			n := len(c.pending)
			c.pendMu.Unlock()
			if n == 0 {
				continue
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := c.Results(ctx); err != nil {
			c.log.Warn("GAHP RESULTS failed", "err", err)
		}
		cancel()
	}
}

func (c *Client) failPending() {
	c.pendMu.Lock()
	defer c.pendMu.Unlock()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

// Async sends an asynchronous command: it allocates a request id, inserts it
// as the first parameter, and waits for the result line. The returned slice
// is the result line without the request id.
func (c *Client) Async(ctx context.Context, cmd string, params ...string) ([]string, error) {
	c.pendMu.Lock()
	id := strconv.Itoa(c.nextID)
	c.nextID++
	ch := make(chan []string, 1)
	c.pending[id] = ch
	c.pendMu.Unlock()
	forget := func() {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
	}

	args := append([]string{cmd, id}, params...)
	ack, err := c.Command(ctx, args...)
	if err != nil {
		forget()
		return nil, err
	}
	if len(ack) == 0 || ack[0] != "S" {
		forget()
		return nil, fmt.Errorf("%s refused: %s", cmd, strings.Join(ack, " "))
	}
	select {
	case line, ok := <-ch:
		if !ok {
			return nil, ErrClosed
		}
		return line[1:], nil
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

// Close sends QUIT, closes the server's input, and waits for it to exit if
// the client started it.
func (c *Client) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := c.Command(ctx, "QUIT")
	if wc, ok := c.w.(io.Closer); ok {
		_ = wc.Close()
	}
	if c.cmd != nil {
		werr := c.cmd.Wait()
		if err == nil {
			err = werr
		}
	}
	return err
}
