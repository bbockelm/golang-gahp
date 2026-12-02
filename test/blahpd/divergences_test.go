package blahpd_test

import (
	"sort"
	"sync"
	"testing"
)

// divergence is a deliberate difference between golang-gahp's blah
// dialect and blahpd. Every case that shows a difference must name one of
// these, and every one of these must be shown by some case (see
// TestDivergencesAreExercised), so the list stays exactly what the tests
// demonstrate. README.md in this directory carries the same table.
type divergence struct {
	blahpd, ours, why string
}

var divergences = map[string]divergence{
	"commands-subset": {
		blahpd: "COMMANDS lists 19 commands, including BLAH_GET_HOSTPORT, BLAH_JOB_SEND_PROXY_TO_WORKER_NODE, BLAH_SET_GLEXEC_* and BLAH_SET_SUDO_*",
		ours:   "COMMANDS lists the commands implemented: the core six plus BLAH_JOB_HOLD/RESUME and BLAH_JOB_REFRESH_PROXY only when the backend implements them",
		why:    "the gridmanager checks COMMANDS before every call, so an unlisted command is simply not used",
	},
	"argcount-literal-r": {
		blahpd: `"E expected\ 2\ parameters,\ 1\ found\r" ending in a literal backslash and r, which the gridmanager reads as "foundr"`,
		ours:   `"E expected\ 2\ parameters,\ 1\ found"`,
		why:    `a blahpd bug: its format string has "\\r" where "\r" was meant`,
	},
	"blank-line": {
		blahpd: `an empty line is answered "E Unknown command"; a line of only spaces crashes blahpd (a NULL command name reaches find_command)`,
		ours:   "blank lines are ignored",
		why:    "the gridmanager never sends one",
	},
	"bare-cr": {
		blahpd: "a carriage return ends a command, so VERSION<CR>COMMANDS is two commands",
		ours:   "an unescaped carriage return is dropped, as the gridmanager does when reading replies",
		why:    "the gridmanager only sends CR as part of CRLF",
	},
	"escaped-backslash-before-space": {
		blahpd: `a\\ b is one argument "a\ b": an argument ending in an escaped backslash joins the next one`,
		ours:   `a\\ b is two arguments, "a\" and "b", which is what escapeGahpString meant`,
		why:    "a blahpd bug (parse_command checks only the last byte of a token)",
	},
	"unescaped-backslash-in-replies": {
		blahpd: "escape_spaces escapes spaces only, so backslashes in messages and status ads go out bare; the gridmanager drops them, and a status ad whose string holds a quote or backslash no longer parses",
		ours:   "backslashes are escaped, so the gridmanager reads the text and the ad exactly",
		why:    "a blahpd bug; with it, a HoldReason containing a quote is lost",
	},
	"newline-in-message": {
		blahpd: "a newline inside a message becomes '-'",
		ours:   "a newline inside a message becomes a space",
		why:    "readability; both drop carriage returns and a final newline, and turn tabs into spaces",
	},
	"job-id-unescaped": {
		blahpd: "the job id in a submit result, and a bad job id in a cancel error, go out unescaped, so a space in one changes the argument count the gridmanager ASSERTs on",
		ours:   "job ids are escaped",
		why:    "a blahpd bug",
	},
	"unquoted-options": {
		blahpd: "Iwd, In, Out, Err, Queue, JobDirectory, ClientJobId and BatchProject go on the script's command line unquoted, through wordexp(3): a space in one ends option parsing and turns the rest into job arguments",
		ours:   "attribute values reach the backend intact",
		why:    "a blahpd bug",
	},
	"v2-whitespace": {
		blahpd: "V2 Arguments split at each single space: a run of spaces makes empty arguments, and a tab does not separate",
		ours:   "V2 Arguments split as HTCondor's split_args does: runs of space, tab, CR and LF separate",
		why:    "HTCondor V2 argument semantics (condor_arglist.cpp)",
	},
	"metachar-escaping": {
		blahpd: "ConvertArgs backslash-escapes & ( ) inside double quotes, where the shell keeps the backslash, so the job sees e\\&f and \\(g\\)",
		ours:   "arguments are passed as written",
		why:    "a blahpd bug",
	},
	"wordexp-expansion": {
		blahpd: "the submit command line goes through wordexp(3), so $VAR in Arguments or Environment is expanded at submit time, on the submit host, and $(...) fails the submit",
		ours:   "arguments and environment values are passed literally, as HTCondor defines them",
		why:    "HTCondor semantics; expansion is the job's business",
	},
	"v1-shell-parse": {
		blahpd: "V1 Args reach the job as one string that the job script's shell word-splits, honoring quotes",
		ours:   "V1 Args are split on whitespace only; V1 has no quoting",
		why:    "HTCondor V1 argument semantics",
	},
	"url-inputs": {
		blahpd: "a URL in TransferInput is prefixed with Iwd like a relative path",
		ours:   "blah.Resolve leaves a URL unchanged, for the backend to fetch",
		why:    "the blahp has no URL support; a GAHP backend may",
	},
}

var (
	usedMu sync.Mutex
	used   = map[string]bool{}
)

// requireDivergence records that a case relies on divergence id.
func requireDivergence(t *testing.T, id string) {
	t.Helper()
	if _, ok := divergences[id]; !ok {
		t.Fatalf("unknown divergence %q", id)
	}
	usedMu.Lock()
	used[id] = true
	usedMu.Unlock()
}

// checkDivergencesUsed fails if a listed divergence is shown by no case.
// It runs from zz_test.go, after every other test.
func checkDivergencesUsed(t *testing.T) {
	var unused []string
	for id := range divergences {
		if !used[id] {
			unused = append(unused, id)
		}
	}
	sort.Strings(unused)
	if len(unused) > 0 {
		t.Errorf("divergences no case demonstrates: %v", unused)
	}
}
