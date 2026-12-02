// Package server implements the generic half of a GAHP server: the version
// greeting, command dispatch, the built-in COMMANDS / VERSION / QUIT /
// RESULTS / ASYNC_MODE_ON / ASYNC_MODE_OFF commands, and the result queue
// that asynchronous commands report into.
//
// A GAHP command is either synchronous, answered on the spot with a line that
// starts with "S" (success), "E" (error) or "F" (failure), or asynchronous. An
// asynchronous command carries a request id as its first argument, is
// acknowledged at once with "S", and reports later through a result line that
// starts with that id. The client collects result lines with RESULTS. In
// async mode the server writes a lone "R" when results become available,
// and, like the blahp, at most one "R" between RESULTS calls.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bbockelm/golang-gahp/wire"
)

// SyncHandler answers a synchronous command. args[0] is the command name.
// The returned slice is the complete response line, unescaped; its first
// element should be "S", "E" or "F".
type SyncHandler func(args []string) []string

// AsyncHandler runs an asynchronous command. args[0] is the command name and
// args[1] the request id. It returns the result lines to queue, each a
// complete unescaped line whose first element is normally the request id.
// The context is cancelled when the server shuts down.
type AsyncHandler func(ctx context.Context, args []string) [][]string

type command struct {
	name    string
	nparams int // parameters after the command name; -1 = any
	sync    SyncHandler
	async   AsyncHandler
	hidden  bool
}

// Server is a GAHP server. Configure it, register commands, then call Serve.
type Server struct {
	// Version is the greeting line, conventionally "$GahpVersion: ... $".
	// It is written verbatim, so pre-escape any spaces inside it.
	Version string

	// LineEnding terminates every line the server writes. The blahp uses
	// "\r\n"; most other GAHPs use "\n". Default "\n".
	LineEnding string

	// MaxConcurrent bounds asynchronous commands in flight. A command that
	// would exceed it is refused with ThreadsLimitReply. Zero means 500.
	MaxConcurrent int

	// UnknownCommandReply answers a command that is not registered.
	// Default: E Unknown command (the blahp's wording).
	UnknownCommandReply []string

	// ThreadsLimitReply refuses an async command when MaxConcurrent is
	// reached. Default: F Threads limit reached (the blahp's wording).
	ThreadsLimitReply []string

	// WrongArgCountReply builds the reply for a command with the wrong
	// number of parameters. Default: the blahp's
	// "E expected N parameters, M found".
	WrongArgCountReply func(expected, found int) []string

	// SplitRequest splits a request line (without its newline) into
	// arguments. Default: wire.Split, the gridmanager's own reading of a
	// line. Dialects whose reference server reads requests differently
	// replace it.
	SplitRequest func(line string) []string

	// CommandTimeout bounds each asynchronous command: its context is
	// cancelled after this long, so a backend call that hangs releases
	// its MaxConcurrent slot. Zero means no limit.
	CommandTimeout time.Duration

	Logger *slog.Logger

	cmds map[string]*command

	writeMu sync.Mutex
	out     io.Writer

	resMu       sync.Mutex
	results     [][]string
	asyncMode   bool
	asyncNotify bool

	sem chan struct{}
	wg  sync.WaitGroup
}

// New returns a Server with the built-in commands registered.
func New(version string) *Server {
	s := &Server{Version: version, cmds: map[string]*command{}}
	s.RegisterSync("COMMANDS", 0, s.cmdCommands)
	s.RegisterSync("VERSION", 0, nil) // handled inline: Version is pre-escaped
	s.RegisterSync("RESULTS", 0, nil) // handled inline, needs the write lock
	s.RegisterSync("QUIT", 0, nil)    // handled inline, ends Serve
	s.RegisterSync("ASYNC_MODE_ON", 0, func([]string) []string {
		s.setAsync(true)
		return []string{"S", "Async mode on"}
	})
	s.RegisterSync("ASYNC_MODE_OFF", 0, func([]string) []string {
		s.setAsync(false)
		return []string{"S", "Async mode off"}
	})
	return s
}

// RegisterSync adds a synchronous command taking nparams parameters
// (-1 accepts any number).
func (s *Server) RegisterSync(name string, nparams int, h SyncHandler) {
	s.cmds[strings.ToUpper(name)] = &command{name: name, nparams: nparams, sync: h}
}

// RegisterAsync adds an asynchronous command. nparams counts the request id.
func (s *Server) RegisterAsync(name string, nparams int, h AsyncHandler) {
	s.cmds[strings.ToUpper(name)] = &command{name: name, nparams: nparams, async: h}
}

// Hide keeps a registered command out of the COMMANDS listing while still
// answering it.
func (s *Server) Hide(name string) {
	if c, ok := s.cmds[strings.ToUpper(name)]; ok {
		c.hidden = true
	}
}

// Commands lists the advertised command names, sorted.
func (s *Server) Commands() []string {
	var names []string
	for _, c := range s.cmds {
		if !c.hidden {
			names = append(names, c.name)
		}
	}
	sort.Strings(names)
	return names
}

func (s *Server) cmdCommands([]string) []string {
	return append([]string{"S"}, s.Commands()...)
}

func (s *Server) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (s *Server) eol() string {
	if s.LineEnding == "" {
		return "\n"
	}
	return s.LineEnding
}

func (s *Server) encode(args []string) string {
	return wire.Join(args...) + s.eol()
}

// writeRaw writes pre-encoded text under the write lock.
func (s *Server) writeRaw(text string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := io.WriteString(s.out, text)
	return err
}

func (s *Server) setAsync(on bool) {
	s.resMu.Lock()
	defer s.resMu.Unlock()
	if s.asyncMode == on {
		return
	}
	s.asyncMode = on
	s.asyncNotify = on
}

// Enqueue adds result lines to the queue and, in async mode, writes the "R"
// notification if one is owed. Handlers normally return their results
// instead; Enqueue is for results produced outside a handler.
func (s *Server) Enqueue(lines ...[]string) {
	if len(lines) == 0 {
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.resMu.Lock()
	s.results = append(s.results, lines...)
	notify := s.asyncMode && s.asyncNotify
	if notify {
		s.asyncNotify = false
	}
	s.resMu.Unlock()
	if notify {
		if _, err := io.WriteString(s.out, "R"+s.eol()); err != nil {
			s.logger().Warn("writing R notification", "err", err)
		}
	}
}

// results answers RESULTS. The count line and every result line go out in
// one write so that no "R" can land between them.
func (s *Server) cmdResults() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.resMu.Lock()
	lines := s.results
	s.results = nil
	if len(lines) > 0 {
		s.asyncNotify = s.asyncMode
	}
	s.resMu.Unlock()
	var b strings.Builder
	b.WriteString(s.encode([]string{"S", fmt.Sprint(len(lines))}))
	for _, l := range lines {
		b.WriteString(s.encode(l))
	}
	_, err := io.WriteString(s.out, b.String())
	return err
}

// ErrQuit is returned by Serve after a QUIT command.
var ErrQuit = errors.New("gahp: quit")

// Serve writes the greeting, then reads and dispatches commands from in until
// QUIT (returns ErrQuit), end of input (returns io.EOF), or ctx is done.
// Asynchronous handlers still running when Serve returns see their context
// cancelled; Serve waits for them before returning.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	s.out = out
	max := s.MaxConcurrent
	if max <= 0 {
		max = 500
	}
	s.sem = make(chan struct{}, max)

	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		s.wg.Wait()
	}()

	if err := s.writeRaw(s.Version + s.eol()); err != nil {
		return err
	}

	lines := make(chan []string)
	readErr := make(chan error, 1)
	go func() {
		r := wire.NewReader(in)
		split := s.SplitRequest
		if split == nil {
			split = wire.Split
		}
		for {
			line, err := r.ReadLine()
			var args []string
			if err == nil || (err == io.EOF && line != "") {
				args = split(line)
			}
			if args != nil {
				select {
				case lines <- args:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			return err
		case args := <-lines:
			if err := s.dispatch(ctx, args); err != nil {
				return err
			}
		}
	}
}

func (s *Server) dispatch(ctx context.Context, args []string) error {
	log := s.logger()
	if len(args) == 0 || (len(args) == 1 && args[0] == "") {
		return nil
	}
	log.Debug("gahp request", "args", redactAds(args))
	name := strings.ToUpper(args[0])
	c, ok := s.cmds[name]
	if !ok {
		reply := s.UnknownCommandReply
		if reply == nil {
			reply = []string{"E", "Unknown command"}
		}
		return s.writeRaw(s.encode(reply))
	}
	if c.nparams >= 0 && len(args)-1 != c.nparams {
		var reply []string
		if s.WrongArgCountReply != nil {
			reply = s.WrongArgCountReply(c.nparams, len(args)-1)
		} else {
			reply = []string{"E", fmt.Sprintf("expected %d parameters, %d found", c.nparams, len(args)-1)}
		}
		return s.writeRaw(s.encode(reply))
	}
	switch name {
	case "RESULTS":
		return s.cmdResults()
	case "VERSION":
		// Like the greeting, the version goes out verbatim.
		return s.writeRaw("S " + s.Version + s.eol())
	case "QUIT":
		if err := s.writeRaw(s.encode([]string{"S", "Server exiting"})); err != nil {
			return err
		}
		return ErrQuit
	}
	if c.sync != nil {
		return s.writeRaw(s.encode(c.sync(args)))
	}
	select {
	case s.sem <- struct{}{}:
	default:
		reply := s.ThreadsLimitReply
		if reply == nil {
			reply = []string{"F", "Threads limit reached"}
		}
		return s.writeRaw(s.encode(reply))
	}
	if err := s.writeRaw(s.encode([]string{"S"})); err != nil {
		<-s.sem
		return err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { <-s.sem }()
		defer func() {
			// No result line is queued: its shape is command-specific,
			// and a malformed one can abort the client (the gridmanager
			// ASSERTs on argument counts). Dialects recover themselves
			// and report a well-formed failure; this is the backstop.
			if r := recover(); r != nil {
				log.Error("async handler panicked", "cmd", name, "panic", r)
			}
		}()
		cctx := ctx
		if s.CommandTimeout > 0 {
			var cancel context.CancelFunc
			cctx, cancel = context.WithTimeout(ctx, s.CommandTimeout)
			defer cancel()
		}
		res := c.async(cctx, args)
		log.Debug("gahp result", "cmd", name, "lines", res)
		s.Enqueue(res...)
	}()
	return nil
}

// redactAds replaces arguments that are ClassAds (a submit ad carries the
// job's environment, which may hold secrets) with their size, for logs.
func redactAds(args []string) []string {
	out := append([]string(nil), args...)
	for i, a := range out {
		if strings.HasPrefix(strings.TrimSpace(a), "[") {
			out[i] = fmt.Sprintf("<ClassAd, %d bytes>", len(a))
		}
	}
	return out
}
