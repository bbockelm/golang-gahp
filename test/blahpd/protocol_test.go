package blahpd_test

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bbockelm/golang-gahp/wire"
)

// pair starts blahpd and golang-gahp's blah server on one fake LRMS and
// consumes both greetings, checking they are identical.
func pair(t *testing.T) (*lrms, *peer, *peer) {
	t.Helper()
	l := newLRMS(t)
	bp, gp := startBlahpd(t, l), startGo(t, l)
	if b, g := bp.greeting(), gp.greeting(); b != g {
		t.Errorf("greeting: blahpd %q, golang-gahp %q", b, g)
	}
	return l, bp, gp
}

// gm is how the gridmanager reads a reply line (GahpServer::read_argv).
func gm(raw string) []string { return wire.Split(raw) }

// syncCase is a synchronous request. When div is set, the replies must
// differ, and each must be exactly the one given.
type syncCase struct {
	line         string
	div          string
	blahpd, ours string
}

func TestSyncCommands(t *testing.T) {
	_, bp, gp := pair(t)
	for _, c := range []syncCase{
		{line: "VERSION"},
		{line: "vErSiOn"},
		{line: "NO_SUCH_COMMAND"},
		{line: "BLAH_PING\t1 fakelrms"}, // a tab does not separate: unknown command
		{line: "ASYNC_MODE_OFF"},
		{line: "RESULTS"},
		{line: "VERSION extra", div: "argcount-literal-r",
			blahpd: `E expected\ 0\ parameters,\ 1\ found\r`,
			ours:   `E expected\ 0\ parameters,\ 1\ found` + "\r"},
		{line: "BLAH_PING 2", div: "argcount-literal-r",
			blahpd: `E expected\ 2\ parameters,\ 1\ found\r`,
			ours:   `E expected\ 2\ parameters,\ 1\ found` + "\r"},
		{line: "BLAH_JOB_SUBMIT 1 a b", div: "argcount-literal-r",
			blahpd: `E expected\ 2\ parameters,\ 3\ found\r`,
			ours:   `E expected\ 2\ parameters,\ 3\ found` + "\r"},
	} {
		bp.send(c.line)
		gp.send(c.line)
		b, g := bp.next(), gp.next()
		switch {
		case c.div == "" && b != g:
			t.Errorf("%q: blahpd %q, golang-gahp %q", c.line, b, g)
		case c.div != "":
			requireDivergence(t, c.div)
			if b != c.blahpd || g != c.ours {
				t.Errorf("%q (%s): blahpd %q (want %q), golang-gahp %q (want %q)", c.line, c.div, b, c.blahpd, g, c.ours)
			}
		}
	}

	// COMMANDS: ours lists a subset of blahpd's, including everything the
	// gridmanager uses for batch jobs.
	bp.send("COMMANDS")
	gp.send("COMMANDS")
	bc, gc := gm(bp.next()), gm(gp.next())
	if bc[0] != "S" || gc[0] != "S" {
		t.Fatalf("COMMANDS: %q / %q", bc, gc)
	}
	have := map[string]bool{}
	for _, c := range bc[1:] {
		have[c] = true
	}
	for _, c := range gc[1:] {
		if !have[c] {
			t.Errorf("COMMANDS: golang-gahp lists %s, which blahpd does not", c)
		}
	}
	for _, c := range []string{"ASYNC_MODE_ON", "ASYNC_MODE_OFF", "BLAH_JOB_CANCEL", "BLAH_JOB_STATUS", "BLAH_JOB_SUBMIT", "BLAH_PING", "COMMANDS", "QUIT", "RESULTS", "VERSION"} {
		if !contains(gc[1:], c) {
			t.Errorf("COMMANDS: golang-gahp does not list %s", c)
		}
	}
	if !sort.StringsAreSorted(gc[1:]) || !sort.StringsAreSorted(bc[1:]) {
		t.Errorf("COMMANDS not sorted: %q / %q", bc, gc)
	}
	if len(gc) < len(bc) {
		requireDivergence(t, "commands-subset")
	}

	bp.send("QUIT")
	gp.send("QUIT")
	if b, g := bp.next(), gp.next(); b != g {
		t.Errorf("QUIT: blahpd %q, golang-gahp %q", b, g)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Request tokenization: runs of spaces, trailing spaces and unknown escapes
// are read as blahpd reads them.
func TestRequestTokenization(t *testing.T) {
	l, bp, gp := pair(t)
	l.answer("ping", "0 No error\n", "", 0)
	for _, line := range []string{
		"BLAH_PING  3 fakelrms",
		"BLAH_PING 4 fakelrms ",
		"BLAH_PING   5   fakelrms   ",
		`BLAH_PING 6 fake\lrms`, // unknown escape: both keep the backslash
	} {
		b, g := bp.call(line), gp.call(line)
		if b != g {
			t.Errorf("%q: blahpd %q, golang-gahp %q", line, b, g)
		}
	}

	// escaped-backslash-before-space: blahpd sees one argument "a\ b".
	requireDivergence(t, "escaped-backslash-before-space")
	line := `BLAH_PING 7 a\\ b`
	bp.send(line)
	gp.send(line)
	if b := strings.TrimRight(bp.next(), "\r"); b != "S" {
		t.Errorf("%q: blahpd %q, want S (it joins the arguments)", line, b)
	} else {
		bp.results()
	}
	if g := gp.next(); g != `E expected\ 2\ parameters,\ 3\ found`+"\r" {
		t.Errorf("%q: golang-gahp %q", line, g)
	}
}

// Blank lines and bare CRs, each on a fresh pair: a line of spaces kills
// blahpd.
func TestBlankLinesAndBareCR(t *testing.T) {
	requireDivergence(t, "blank-line")
	requireDivergence(t, "bare-cr")

	_, bp, gp := pair(t)
	bp.send("")
	gp.send("")
	if b := bp.next(); b != `E Unknown\ command`+"\r" {
		t.Errorf("empty line: blahpd %q", b)
	}
	gp.send("VERSION")
	if g := gp.next(); !strings.HasPrefix(g, "S $GahpVersion") {
		t.Errorf("empty line: golang-gahp answered %q", g)
	}

	_, bp, gp = pair(t)
	bp.send("   ")
	gp.send("   ")
	select {
	case l, ok := <-bp.lines:
		if ok {
			t.Errorf("line of spaces: blahpd answered %q; it used to crash", l)
		}
	case <-time.After(5 * time.Second):
		t.Errorf("line of spaces: blahpd neither answered nor exited")
	}
	gp.send("VERSION")
	if g := gp.next(); !strings.HasPrefix(g, "S $GahpVersion") {
		t.Errorf("line of spaces: golang-gahp answered %q", g)
	}

	_, bp, gp = pair(t)
	bp.send("VERSION\rCOMMANDS")
	gp.send("VERSION\rCOMMANDS")
	if b1, b2 := bp.next(), bp.next(); !strings.HasPrefix(b1, "S $GahpVersion") || !strings.HasPrefix(b2, "S ASYNC_MODE_OFF") {
		t.Errorf("bare CR: blahpd %q %q", b1, b2)
	}
	if g := gp.next(); g != `E Unknown\ command`+"\r" {
		t.Errorf("bare CR: golang-gahp %q", g)
	}
}

// resultCase is an asynchronous command with canned script answers. The
// replies are compared as the gridmanager reads them; status ads are
// compared parsed. When div is set the readings must differ and each must
// equal the one given (nil: the whole line, compared parsed, must not
// match; use for status ads that do not parse).
type resultCase struct {
	name   string
	setup  func(l *lrms)
	req    string
	div    string
	blahpd []string
	ours   []string
}

const nasty = "a b  \"q\" 'sq' $HOME é ✓"

var resultCases = []resultCase{
	{name: "submit ok", req: `BLAH_JOB_SUBMIT 1 [Cmd="/bin/x";gridtype="fakelrms"]`,
		setup: func(l *lrms) { l.answer("submit", "noise\nBLAHP_JOBID_PREFIXfakelrms/77\n", "", 0) }},
	{name: "submit fails", req: `BLAH_JOB_SUBMIT 2 [Cmd="/bin/x";gridtype="fakelrms"]`,
		setup: func(l *lrms) { l.answer("submit", nasty+"\n", "err\tout\r\n", 3) }},
	{name: "submit without job id", req: `BLAH_JOB_SUBMIT 3 [Cmd="/bin/x";gridtype="fakelrms"]`,
		setup: func(l *lrms) { l.answer("submit", "nothing here\n", "", 0) }},
	{name: "submit without Cmd", req: `BLAH_JOB_SUBMIT 4 [gridtype="fakelrms"]`},
	{name: "submit without gridtype", req: `BLAH_JOB_SUBMIT 5 [Cmd="/bin/x"]`},
	{name: "submit bad ad", req: `BLAH_JOB_SUBMIT 6 [Cmd=`},
	{name: "submit id with space", req: `BLAH_JOB_SUBMIT 7 [Cmd="/bin/x";gridtype="fakelrms"]`,
		setup:  func(l *lrms) { l.answer("submit", "BLAHP_JOBID_PREFIXfakelrms/a b\n", "", 0) },
		div:    "job-id-unescaped",
		blahpd: []string{"7", "0", "No error", "fakelrms/a", "b"},
		ours:   []string{"7", "0", "No error", "fakelrms/a b"}},
	{name: "submit fails with backslash", req: `BLAH_JOB_SUBMIT 8 [Cmd="/bin/x";gridtype="fakelrms"]`,
		setup:  func(l *lrms) { l.answer("submit", `C:\dir`+"\n", "", 2) },
		div:    "unescaped-backslash-in-replies",
		blahpd: []string{"8", "2", "submission command failed (exit code = 2) (stdout:C:dir) (stderr:)", "N/A"},
		ours:   []string{"8", "2", `submission command failed (exit code = 2) (stdout:C:\dir) (stderr:)`, "N/A"}},
	{name: "submit fails with newlines", req: `BLAH_JOB_SUBMIT 9 [Cmd="/bin/x";gridtype="fakelrms"]`,
		setup:  func(l *lrms) { l.answer("submit", "one\ntwo\n", "", 2) },
		div:    "newline-in-message",
		blahpd: []string{"9", "2", "submission command failed (exit code = 2) (stdout:one-two) (stderr:)", "N/A"},
		ours:   []string{"9", "2", "submission command failed (exit code = 2) (stdout:one two) (stderr:)", "N/A"}},
	{name: "ping ok", req: `BLAH_PING 10 fakelrms`,
		setup: func(l *lrms) { l.answer("ping", "0 No error\n", "", 0) }},
	{name: "ping code", req: `BLAH_PING 11 fakelrms`,
		setup: func(l *lrms) { l.answer("ping", "5 "+nasty+"\n", "", 0) }},
	{name: "ping script fails", req: `BLAH_PING 12 fakelrms`,
		setup: func(l *lrms) { l.answer("ping", nasty, "bad\n", 4) }},
	{name: "cancel ok", req: `BLAH_JOB_CANCEL 13 fakelrms/1`,
		setup: func(l *lrms) { l.answer("cancel", " 0 No\\ error\n", "", 0) }},
	{name: "cancel script fails", req: `BLAH_JOB_CANCEL 14 fakelrms/1`,
		setup: func(l *lrms) { l.answer("cancel", nasty, "\t", 6) }},
	{name: "cancel malformed id", req: `BLAH_JOB_CANCEL 15 noslash`},
	{name: "cancel malformed id with space", req: `BLAH_JOB_CANCEL 16 no\ slash`,
		div:    "job-id-unescaped",
		blahpd: []string{"16", "2", "Malformed jobId no", "slash or out of memory"},
		ours:   []string{"16", "2", "Malformed jobId no slash or out of memory"}},
	{name: "status ok", req: `BLAH_JOB_STATUS 17 fakelrms/1`,
		setup: func(l *lrms) {
			l.answer("status", `0[BatchJobId="1"; JobStatus=4; ExitCode=3; ExitBySignal=false; WorkerNode="wn 1"]`+"\n", "", 0)
		}},
	{name: "status not found", req: `BLAH_JOB_STATUS 18 fakelrms/1`,
		setup: func(l *lrms) { l.answer("status", "1\n", "", 0) }},
	{name: "status script fails", req: `BLAH_JOB_STATUS 19 fakelrms/1`,
		setup: func(l *lrms) { l.answer("status", "", nasty+"\n", 2) }},
	{name: "status malformed id", req: `BLAH_JOB_STATUS 20 noslash`},
	{name: "status hold with quotes", req: `BLAH_JOB_STATUS 21 fakelrms/1`,
		setup: func(l *lrms) {
			l.answer("status", `0[BatchJobId="1"; JobStatus=5; HoldReason="say \"hi\" to C:\\dir"; HoldReasonCode=3]`+"\n", "", 0)
		},
		div: "unescaped-backslash-in-replies"},
}

func TestResults(t *testing.T) {
	l, bp, gp := pair(t)
	for _, c := range resultCases {
		t.Run(c.name, func(t *testing.T) {
			bp.t, gp.t = t, t
			if c.setup != nil {
				c.setup(l)
			}
			b, g := gm(bp.call(c.req)), gm(gp.call(c.req))
			if c.div != "" {
				requireDivergence(t, c.div)
			}
			isStatus := strings.HasPrefix(c.req, "BLAH_JOB_STATUS")
			switch {
			case c.div != "" && c.blahpd != nil:
				if !reflect.DeepEqual(b, c.blahpd) || !reflect.DeepEqual(g, c.ours) {
					t.Errorf("(%s) blahpd %q (want %q)\ngolang-gahp %q (want %q)", c.div, b, c.blahpd, g, c.ours)
				}
			case c.div != "":
				// A status ad the gridmanager cannot parse from blahpd.
				if len(b) != 5 || len(g) != 5 || adOf(b[4]) != nil || adOf(g[4]) == nil {
					t.Errorf("(%s) blahpd %q, golang-gahp %q", c.div, b, g)
				} else if hr := adOf(g[4])["holdreason"]; hr != `"say \"hi\" to C:\\dir"` {
					t.Errorf("golang-gahp HoldReason %s", hr)
				}
			case isStatus && len(b) == 5 && len(g) == 5 && b[4] != "N/A":
				if !reflect.DeepEqual(b[:4], g[:4]) || !reflect.DeepEqual(adOf(b[4]), adOf(g[4])) || adOf(g[4]) == nil {
					t.Errorf("blahpd %q\ngolang-gahp %q", b, g)
				}
			default:
				if !reflect.DeepEqual(b, g) {
					t.Errorf("blahpd %q\ngolang-gahp %q", b, g)
				}
			}
		})
	}
}

// Async mode: one R per batch of results, re-armed by RESULTS.
func TestAsyncMode(t *testing.T) {
	l, bp, gp := pair(t)
	l.answer("ping", "0 No error\n", "", 0)
	transcript := func(p *peer) []string {
		var out []string
		rec := func(s string) { out = append(out, strings.TrimRight(s, "\r")) }
		p.send("ASYNC_MODE_ON")
		rec(p.next())
		p.send("ASYNC_MODE_ON") // again: no change, no second R owed
		rec(p.next())
		p.send("BLAH_PING 1 fakelrms")
		rec(p.next()) // S
		rec(p.next()) // R
		p.send("BLAH_PING 2 fakelrms")
		rec(p.next()) // S
		// One R per flush: ping 2's result, whenever it lands, owes none.
		time.Sleep(500 * time.Millisecond)
		select {
		case extra := <-p.lines:
			rec("unexpected: " + extra)
		default:
		}
		// Collect both results however they are split across flushes. A
		// RESULTS issued before ping 2 finished returns one, and ping 2
		// then sends a fresh R (the flush re-armed it), which asks for the
		// next RESULTS. Draining fully re-arms R for ping 3 below.
		var res []string
		for len(res) < 2 {
			p.send("RESULTS")
			line := p.next()
			for strings.TrimRight(line, "\r") == "R" {
				line = p.next()
			}
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimRight(line, "\r"), "S "))
			if err != nil {
				rec("bad RESULTS reply: " + line)
				break
			}
			for range n {
				res = append(res, p.next())
			}
			if len(res) < 2 {
				if r := strings.TrimRight(p.next(), "\r"); r != "R" {
					rec("expected R for the late result, got: " + r)
					break
				}
			}
		}
		sort.Strings(res)
		for _, r := range res {
			rec(r)
		}
		p.send("BLAH_PING 3 fakelrms")
		rec(p.next()) // S
		rec(p.next()) // R again
		p.send("ASYNC_MODE_OFF")
		rec(p.next())
		return out
	}
	b, g := transcript(bp), transcript(gp)
	if !reflect.DeepEqual(b, g) {
		t.Errorf("blahpd:\n  %s\ngolang-gahp:\n  %s", strings.Join(b, "\n  "), strings.Join(g, "\n  "))
	}
	if fmt.Sprint(b[3]) != "R" {
		t.Errorf("no R notification: %q", b)
	}
}
