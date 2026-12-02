// Package blah implements the BLAH dialect of GAHP spoken by the blahp
// (HTCondor's "batch" GAHP), so that a Go program can stand in for blahpd
// behind HTCondor's gridmanager (grid_resource = batch <lrms>) or
// HTCondor-CE without any change on the HTCondor side.
//
// The command set, argument counts, result-line shapes and wording follow
// src/blahp/src/server.c in the HTCondor tree, and the result shapes the
// gridmanager asserts on in src/condor_gridmanager/gahp-client.cpp:
//
//	BLAH_JOB_SUBMIT <reqid> <ad>        -> <reqid> <rc> <err> <jobid|N/A>
//	BLAH_JOB_STATUS <reqid> <jobid>     -> <reqid> <rc> <err> <status> <ad|N/A>
//	BLAH_JOB_CANCEL <reqid> <jobid>     -> <reqid> <rc> <err>
//	BLAH_PING       <reqid> <lrms>      -> <reqid> <rc> <err>
//	BLAH_JOB_HOLD / BLAH_JOB_RESUME     -> <reqid> <rc> <err>
//	BLAH_JOB_REFRESH_PROXY <reqid> <jobid> <proxy> -> <reqid> <rc> <err>
//
// A Backend supplies the batch-system behavior; this package supplies the
// protocol.
package blah

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/server"
)

// HTCondor JobStatus values reported in BLAH_JOB_STATUS.
const (
	StatusIdle      = 1
	StatusRunning   = 2
	StatusRemoved   = 3
	StatusCompleted = 4
	StatusHeld      = 5
)

// Error carries a blahp result code. Codes the blahp itself uses: 1 generic
// failure, 2 malformed job id, 3 error running the batch command, 7 bad Cmd.
// A Backend may return any error; one that is not an *Error reports code 1.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// Errorf builds an *Error.
func Errorf(code int, format string, args ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func codeOf(err error) int {
	var be *Error
	if errors.As(err, &be) && be.Code != 0 {
		return be.Code
	}
	return 1
}

// Backend is a batch system behind the blahp protocol.
type Backend interface {
	// Submit submits the job described by ad and returns its job id. The
	// ad is the gridmanager's submit ad (see INFNBatchJob::buildSubmitAd):
	// Cmd, Args/Arguments, Env/Environment, In, Out, Err, Iwd,
	// TransferInput, TransferOutput, TransferOutputRemaps, gridtype,
	// Queue, RequestMemory, NodeNumber, BatchProject, BatchRuntime,
	// GPUNumber, ..., plus every REMOTE_<attr> of the job as <attr>.
	Submit(ctx context.Context, ad *classad.ClassAd) (jobID string, err error)

	// Status returns the job's status ad. It must contain JobStatus (one
	// of the Status* constants); the blahp also reports BatchJobId,
	// ExitCode, ExitReason, WorkerNode, RemoteUserCpu, RemoteSysCpu,
	// ImageSize and similar. The gridmanager treats JobStatus 4 as "done,
	// outputs in place" when the GAHP is local, so a backend that stages
	// output must finish staging before it reports 4.
	Status(ctx context.Context, jobID string) (*classad.ClassAd, error)

	// Cancel removes the job from the batch system.
	Cancel(ctx context.Context, jobID string) error

	// Ping checks that the batch system lrms is reachable.
	Ping(ctx context.Context, lrms string) error
}

// Holder is implemented by backends that can hold and release jobs.
type Holder interface {
	Hold(ctx context.Context, jobID string) error
	Resume(ctx context.Context, jobID string) error
}

// ProxyRefresher is implemented by backends that accept a renewed
// credential file for a running job.
type ProxyRefresher interface {
	RefreshProxy(ctx context.Context, jobID, proxyPath string) error
}

// Version is the greeting the blahp prints. The gridmanager does not parse
// it, but tools and logs recognize it, so the default mimics blahpd's.
const Version = `$GahpVersion: 1.8.0 Mar 31 2008 INFN\ blahpd\ (poly,new_esc_format) $`

// Options configure NewServer.
type Options struct {
	// Version overrides the greeting.
	Version string
	// MaxConcurrent bounds commands in flight (blahp: max_threaded_cmds).
	MaxConcurrent int
	Logger        *slog.Logger

	// StatusCacheTTL applies when the backend implements BulkStatuser: a
	// status younger than this is answered from cache, and a stale one
	// refreshes every polled job in one StatusMany call. 0 means
	// DefaultStatusCacheTTL; negative disables the cache.
	StatusCacheTTL time.Duration
	// CommandTimeout bounds each command (its context is cancelled after
	// it). The gridmanager gives up on a command after
	// GRIDMANAGER_GAHP_CALL_TIMEOUT (300 s), so a later answer is unused.
	// 0 means DefaultCommandTimeout; negative means no limit.
	CommandTimeout time.Duration
	// StatusMinInterval spaces bulk refreshes, so that jobs first polled
	// one after another share a refresh. 0 means DefaultStatusMinInterval.
	StatusMinInterval time.Duration
}

// DefaultCommandTimeout is Options.CommandTimeout's default: a little
// over the gridmanager's own 300 s call timeout.
const DefaultCommandTimeout = 330 * time.Second

const noError = "No error"

// statusNoError is BLAH_JOB_STATUS's success text; blahpd capitalizes it
// there and only there.
const statusNoError = "No Error"
const na = "N/A"

// NewServer returns a GAHP server that speaks the blahp dialect to b.
func NewServer(b Backend, opts Options) *server.Server {
	v := opts.Version
	if v == "" {
		v = Version
	}
	s := server.New(v)
	s.LineEnding = "\r\n"
	s.SplitRequest = SplitRequest
	s.MaxConcurrent = opts.MaxConcurrent
	switch {
	case opts.CommandTimeout == 0:
		s.CommandTimeout = DefaultCommandTimeout
	case opts.CommandTimeout > 0:
		s.CommandTimeout = opts.CommandTimeout
	}
	s.Logger = opts.Logger
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}

	status := b.Status
	var cache *statusCache
	if bulk, ok := b.(BulkStatuser); ok && opts.StatusCacheTTL >= 0 {
		ttl, minInterval := opts.StatusCacheTTL, opts.StatusMinInterval
		if ttl == 0 {
			ttl = DefaultStatusCacheTTL
		}
		if minInterval <= 0 {
			minInterval = DefaultStatusMinInterval
		}
		cache = newStatusCache(b, bulk, ttl, minInterval, log)
		status = cache.status
	}

	// guard turns a panic into a well-formed failure line: the gridmanager
	// ASSERTs on the argument count of every result.
	guard := func(name string, fail func(reqID, msg string) []string, h func(ctx context.Context, args []string) []string) server.AsyncHandler {
		return func(ctx context.Context, args []string) (out [][]string) {
			defer func() {
				if r := recover(); r != nil {
					log.Error("blah handler panicked", "cmd", name, "panic", r)
					out = [][]string{fail(args[1], fmt.Sprintf("internal error: %v", r))}
				}
			}()
			return [][]string{h(ctx, args)}
		}
	}
	fail3 := func(reqID, msg string) []string { return []string{reqID, "1", msg} }

	s.RegisterAsync("BLAH_JOB_SUBMIT", 2, guard("BLAH_JOB_SUBMIT",
		func(reqID, msg string) []string { return []string{reqID, "1", msg, na} },
		func(ctx context.Context, args []string) []string {
			reqID := args[1]
			ad, err := classad.Parse(args[2])
			if err != nil || ad == nil {
				return []string{reqID, "1", "Error parsing classad", na}
			}
			if _, ok := ad.EvaluateAttrString("gridtype"); !ok {
				return []string{reqID, "1", "Missing gridtype in submission classAd", na}
			}
			id, err := b.Submit(ctx, ad)
			if err != nil {
				log.Warn("submit failed", "err", err)
				return []string{reqID, fmt.Sprint(codeOf(err)), errText(err), na}
			}
			return []string{reqID, "0", noError, id}
		}))

	s.RegisterAsync("BLAH_JOB_STATUS", 2, guard("BLAH_JOB_STATUS",
		func(reqID, msg string) []string { return []string{reqID, "1", msg, "0", na} },
		func(ctx context.Context, args []string) []string {
			reqID := args[1]
			ad, err := status(ctx, args[2])
			if err != nil {
				return []string{reqID, fmt.Sprint(codeOf(err)), errText(err), "0", na}
			}
			st, ok := ad.EvaluateAttrInt("JobStatus")
			if !ok {
				return []string{reqID, "1", "status ad has no JobStatus", "0", na}
			}
			return []string{reqID, "0", statusNoError, fmt.Sprint(st), forGridmanager(ad).String()}
		}))

	s.RegisterAsync("BLAH_JOB_CANCEL", 2, guard("BLAH_JOB_CANCEL", fail3,
		func(ctx context.Context, args []string) []string {
			err := b.Cancel(ctx, args[2])
			if err == nil && cache != nil {
				cache.forget(args[2])
			}
			return simple(args[1], err)
		}))

	s.RegisterAsync("BLAH_PING", 2, guard("BLAH_PING", fail3,
		func(ctx context.Context, args []string) []string {
			return simple(args[1], b.Ping(ctx, args[2]))
		}))

	if h, ok := b.(Holder); ok {
		s.RegisterAsync("BLAH_JOB_HOLD", 2, guard("BLAH_JOB_HOLD", fail3,
			func(ctx context.Context, args []string) []string {
				return simple(args[1], h.Hold(ctx, args[2]))
			}))
		s.RegisterAsync("BLAH_JOB_RESUME", 2, guard("BLAH_JOB_RESUME", fail3,
			func(ctx context.Context, args []string) []string {
				return simple(args[1], h.Resume(ctx, args[2]))
			}))
	}
	if p, ok := b.(ProxyRefresher); ok {
		s.RegisterAsync("BLAH_JOB_REFRESH_PROXY", 3, guard("BLAH_JOB_REFRESH_PROXY", fail3,
			func(ctx context.Context, args []string) []string {
				return simple(args[1], p.RefreshProxy(ctx, args[2], args[3]))
			}))
	}
	return s
}

// forGridmanager returns the status ad as the gridmanager can use it,
// without modifying the backend's ad:
// a string attribute holding a carriage return or newline is flattened as
// errText does. The gridmanager copies status attributes (HoldReason,
// ExitReason, ...) into the job, and the schedd refuses any value
// containing either (IsValidAttrValue), so the attribute would be lost.
func forGridmanager(ad *classad.ClassAd) *classad.ClassAd {
	out := classad.New()
	for _, name := range ad.GetAttributes() {
		if e, ok := ad.Lookup(name); ok {
			out.InsertExpr(name, e)
		}
		if v, ok := ad.EvaluateAttrString(name); ok && strings.ContainsAny(v, "\r\n") {
			v = strings.ReplaceAll(v, "\r", "")
			v = strings.TrimSuffix(v, "\n")
			out.InsertAttrString(name, strings.ReplaceAll(v, "\n", " "))
		}
	}
	return out
}

func simple(reqID string, err error) []string {
	if err != nil {
		return []string{reqID, fmt.Sprint(codeOf(err)), errText(err)}
	}
	return []string{reqID, "0", noError}
}

// MaxErrorText bounds an error message on a result line. The gridmanager
// copies a submit error into a 1024-byte HoldReason buffer, keeping 1023
// bytes; cutting here instead keeps whole UTF-8 characters and the "..."
// marker.
const MaxErrorText = 1023

// errText flattens an error for a result line as blahpd's escape_spaces
// does: carriage returns are dropped, a trailing newline is dropped, and a
// tab becomes a space. A newline inside the text becomes a space (blahpd
// writes '-'). The result is at most MaxErrorText bytes.
func errText(err error) string {
	s := strings.ReplaceAll(err.Error(), "\r", "")
	s = strings.TrimSuffix(s, "\n")
	s = strings.NewReplacer("\n", " ", "\t", " ").Replace(s)
	if s == "" {
		return "Unknown error"
	}
	return Truncate(s, MaxErrorText)
}

// SplitRequest splits a request line as blahpd does (parse_command and
// unescape_special_chars): arguments are separated by runs of spaces, so
// there are no empty arguments, and a backslash escapes only a space,
// backslash, carriage return or newline; before any other byte it is kept.
// Unlike blahpd, an escaped backslash at the end of an argument does not
// escape the space after it.
func SplitRequest(line string) []string {
	var (
		args []string
		cur  strings.Builder
		have bool
	)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line):
			switch n := line[i+1]; n {
			case ' ', '\\', '\r', '\n':
				cur.WriteByte(n)
			default:
				cur.WriteByte('\\')
				cur.WriteByte(n)
			}
			i++
			have = true
		case c == ' ':
			if have {
				args = append(args, cur.String())
				cur.Reset()
				have = false
			}
		case c == '\r':
			// The gridmanager ends lines with CRLF; blahpd treats a bare CR
			// as the end of a command. Here it is dropped.
		default:
			cur.WriteByte(c)
			have = true
		}
	}
	if have {
		args = append(args, cur.String())
	}
	return args
}

// Truncate shortens s to at most n bytes, marking the cut.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - 3
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
