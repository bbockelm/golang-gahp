// Package condor_test runs golang-gahp's blah server under the real
// condor_gridmanager, in a miniature HTCondor pool (golang-htcondor's test
// harness), and checks that what a backend reports - hold reasons, exit
// codes, signals - reaches the job exactly, for hostile strings. It skips
// when HTCondor is not installed.
package condor_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/PelicanPlatform/classad/classad"
	htcondor "github.com/htcondor/golang-htcondor"

	"github.com/bbockelm/golang-gahp/blah"
)

type status struct {
	JobStatus         int
	HoldReason        []byte // nil: no attribute; empty: ""
	HoldReasonCode    int    `json:",omitempty"`
	HoldReasonSubCode int    `json:",omitempty"`
	ExitCode          *int   `json:",omitempty"`
	ExitBySignal      *bool  `json:",omitempty"`
	ExitSignal        *int   `json:",omitempty"`
	ExitReason        []byte
}

type scenario struct {
	SubmitFails   bool `json:",omitempty"`
	SubmitErr     []byte
	SubmitErrCode int `json:",omitempty"`
	Statuses      []status
}

// hostile strings a backend might put in an error or a hold reason.
var hostile = map[string]string{
	"spaces":    "  leading and trailing  ",
	"quotes":    `say "hi" and 'bye'`,
	"backslash": `C:\dir\ end\\ x\`,
	"tab":       "a\tb",
	"newlines":  "line1\nline2\r\nline3\n",
	"cr":        "a\rb",
	"utf8":      "é ✓ 日本語",
	"invalid":   "bad \xff\xfe bytes",
	"long":      strings.Repeat("0123456789", 500),
	"longutf8":  "é" + strings.Repeat("日本", 400),
	"null":      "NULL",
	"empty":     "",
	"dollar":    "$(HOME) $$(x) $ENV(PATH)",
}

func intp(i int) *int    { return &i }
func boolp(b bool) *bool { return &b }

func scenarios() map[string]scenario {
	sc := map[string]scenario{}
	running := status{JobStatus: blah.StatusRunning}
	for k, s := range hostile {
		sc["submit-"+k] = scenario{SubmitFails: true, SubmitErr: []byte(s), SubmitErrCode: 1}
		sc["hold-"+k] = scenario{Statuses: []status{running, {
			JobStatus: blah.StatusHeld, HoldReason: []byte(s), HoldReasonCode: 42, HoldReasonSubCode: 7,
		}}}
	}
	sc["exit-3"] = scenario{Statuses: []status{running, {JobStatus: blah.StatusCompleted, ExitCode: intp(3), ExitBySignal: boolp(false)}}}
	sc["exit-0"] = scenario{Statuses: []status{running, {JobStatus: blah.StatusCompleted, ExitCode: intp(0), ExitBySignal: boolp(false)}}}
	sc["exit-reason-newline"] = scenario{Statuses: []status{running, {JobStatus: blah.StatusCompleted, ExitCode: intp(1), ExitBySignal: boolp(false), ExitReason: []byte("one\ntwo\r\nthree")}}}
	sc["signal-9"] = scenario{Statuses: []status{running, {JobStatus: blah.StatusCompleted, ExitBySignal: boolp(true), ExitSignal: intp(9), ExitReason: []byte("killed: \"OOM\" \\ x")}}}
	return sc
}

// gridmanagerHoldReason is what the gridmanager makes of a submit error:
// golang-gahp's errText, then GM_HOLD's 1024-byte buffer (strncpy of 1023
// bytes), and "NULL" read as no message at all (blah_job_submit compares
// the error argument against NULLSTRING).
func gridmanagerHoldReason(msg string) string {
	s := strings.ReplaceAll(msg, "\r", "")
	s = strings.TrimSuffix(s, "\n")
	s = strings.NewReplacer("\n", " ", "\t", " ").Replace(s)
	if s == "" {
		s = "Unknown error"
	}
	s = blah.Truncate(s, blah.MaxErrorText)
	if strings.EqualFold(s, "NULL") {
		return "Unspecified gridmanager error"
	}
	if len(s) > 1023 {
		s = s[:1023]
	}
	return s
}

// gridmanagerStatusString is golang-gahp's adjustment of a status-ad string
// (forGridmanager in blah.go): CR and LF are flattened, since the schedd
// refuses them.
func gridmanagerStatusString(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.TrimSuffix(s, "\n")
	return strings.ReplaceAll(s, "\n", " ")
}

// moduleRoot is the test module's directory.
func moduleRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(file))
}

type pool struct {
	t   *testing.T
	h   *htcondor.CondorTestHarness
	dir string
}

func newPool(t *testing.T) *pool {
	t.Helper()
	if _, err := exec.LookPath("condor_gridmanager"); err != nil {
		t.Skip("SKIP: condor_gridmanager not found in PATH")
	}
	bin := t.TempDir()
	cmd := exec.Command("go", "build", "-o", filepath.Join(bin, "testgahp"), "./condor/testgahp")
	cmd.Dir = moduleRoot()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	data, err := json.Marshal(scenarios())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "testgahp.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	h := htcondor.SetupCondorHarnessWithConfig(t, fmt.Sprintf(`
DAEMON_LIST = MASTER, COLLECTOR, SCHEDD
# grid_resource = batch scripted runs the test GAHP.
SCRIPTED_GAHP = %s
GRIDMANAGER_JOB_PROBE_INTERVAL = 1
GRIDMANAGER_JOB_PROBE_RATE = 100
GRIDMANAGER_RESOURCE_PROBE_INTERVAL = 5
GRIDMANAGER_DEBUG = D_FULLDEBUG
`, filepath.Join(bin, "testgahp")))
	p := &pool{t: t, h: h, dir: t.TempDir()}
	t.Cleanup(func() {
		if t.Failed() {
			p.dumpLogs()
		}
	})
	return p
}

func (p *pool) run(name string, args ...string) string {
	p.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(), "CONDOR_CONFIG="+p.h.GetConfigFile())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		p.t.Fatalf("%s %s: %v\n%s%s", name, strings.Join(args, " "), err, out, stderr.String())
	}
	return string(out)
}

func (p *pool) dumpLogs() {
	files, _ := filepath.Glob(filepath.Join(p.h.GetLogDir(), "Gridmanager*"))
	for _, f := range files {
		data, _ := os.ReadFile(f)
		if len(data) > 30000 {
			data = data[len(data)-30000:]
		}
		p.t.Logf("==== %s ====\n%s", filepath.Base(f), data)
	}
}

// str reads a string attribute's exact bytes: condor_q -af prints the
// value itself, then a newline. (-af:r would print old-ClassAd syntax, in
// which a backslash is literal except before a quote.)
func (p *pool) str(id, name string) string {
	p.t.Helper()
	return strings.TrimSuffix(p.run("condor_q", id, "-af", name), "\n")
}

// attr reads one attribute of a job exactly: condor_q prints the unparsed
// expression, which is parsed back as a ClassAd literal.
func (p *pool) attr(id, name string) (classad.Value, bool) {
	p.t.Helper()
	raw := strings.TrimRight(p.run("condor_q", id, "-af:r", name), "\n")
	ad, err := classad.Parse("[ x = " + raw + " ]")
	if err != nil || ad == nil {
		p.t.Errorf("%s %s: cannot parse %q: %v", id, name, raw, err)
		return classad.Value{}, false
	}
	v := ad.EvaluateAttr("x")
	return v, !v.IsUndefined()
}

// protocolComplaints are the gridmanager's log lines for a GAHP that broke
// the protocol (gahp-client.cpp); ASSERT and EXCEPT failures log "ERROR".
var protocolComplaints = regexp.MustCompile(`Bad RESULTS line|'RESULTS' failed|Bad .* Request|Assertion ERROR|EXCEPT|unresponsive|Failed to read GAHP server version|Failed to query GAHP server commands|\(unprefixed\)|ERROR "`)

func TestGridmanagerReadsHostileStrings(t *testing.T) {
	p := newPool(t)
	sc := scenarios()
	names := make([]string, 0, len(sc))
	for n := range sc {
		names = append(names, n)
	}
	sort.Strings(names)
	sub := fmt.Sprintf(`universe = grid
grid_resource = batch scripted
executable = /bin/true
transfer_executable = false
log = %s
leave_in_queue = JobStatus == 4
+remote_Scenario = "$(Scenario)"
queue Scenario from (
%s
)
`, filepath.Join(p.dir, "job.log"), strings.Join(names, "\n"))
	if err := os.WriteFile(filepath.Join(p.dir, "job.sub"), []byte(sub), 0o644); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`submitted to cluster (\d+)`).FindStringSubmatch(p.run("condor_submit", "job.sub"))
	if m == nil {
		t.Fatal("condor_submit gave no cluster")
	}
	cluster := m[1]
	procOf := map[string]string{}
	for i, n := range names {
		procOf[n] = fmt.Sprintf("%s.%d", cluster, i)
	}

	// Wait until every job is held or completed.
	deadline := time.Now().Add(3 * time.Minute)
	for {
		out := p.run("condor_q", cluster, "-af", "ProcId", "JobStatus")
		done := 0
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			f := strings.Fields(l)
			if len(f) == 2 && (f[1] == "4" || f[1] == "5") {
				done++
			}
		}
		if done == len(names) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d jobs finished:\n%s", done, len(names), out)
		}
		time.Sleep(time.Second)
	}

	for _, n := range names {
		id := procOf[n]
		s := sc[n]
		switch {
		case strings.HasPrefix(n, "submit-"):
			want := gridmanagerHoldReason(string(s.SubmitErr))
			got := p.str(id, "HoldReason")
			if got != want {
				t.Errorf("%s: HoldReason\n got %q\nwant %q", n, got, want)
			}
			if utf8.Valid(s.SubmitErr) && !utf8.ValidString(got) {
				t.Errorf("%s: HoldReason is not valid UTF-8: %q", n, got)
			}
		case strings.HasPrefix(n, "hold-"):
			last := s.Statuses[len(s.Statuses)-1]
			want := gridmanagerStatusString(string(last.HoldReason))
			if got := p.str(id, "HoldReason"); got != want {
				t.Errorf("%s: HoldReason\n got %q\nwant %q", n, got, want)
			}
			for attr, want := range map[string]int64{"HoldReasonCode": 42, "HoldReasonSubCode": 7} {
				v, _ := p.attr(id, attr)
				if got, _ := v.IntValue(); got != want {
					t.Errorf("%s: %s = %v, want %d", n, attr, v, want)
				}
			}
		default:
			last := s.Statuses[len(s.Statuses)-1]
			if v, _ := p.attr(id, "JobStatus"); v.String() != "4" {
				t.Errorf("%s: JobStatus %v", n, v)
			}
			bySig, _ := p.attr(id, "ExitBySignal")
			if b, _ := bySig.BoolValue(); b != *last.ExitBySignal {
				t.Errorf("%s: ExitBySignal %v", n, bySig)
			}
			if last.ExitCode != nil {
				if v, _ := p.attr(id, "ExitCode"); v.String() != fmt.Sprint(*last.ExitCode) {
					t.Errorf("%s: ExitCode %v, want %d", n, v, *last.ExitCode)
				}
			}
			if last.ExitSignal != nil {
				if v, _ := p.attr(id, "ExitSignal"); v.String() != fmt.Sprint(*last.ExitSignal) {
					t.Errorf("%s: ExitSignal %v, want %d", n, v, *last.ExitSignal)
				}
			}
			if last.ExitReason != nil {
				want := gridmanagerStatusString(string(last.ExitReason))
				if got := p.str(id, "ExitReason"); got != want {
					t.Errorf("%s: ExitReason %q, want %q", n, got, want)
				}
			}
		}
	}

	// The user log's termination events agree.
	logData, _ := os.ReadFile(filepath.Join(p.dir, "job.log"))
	for n, want := range map[string]string{
		"exit-3":   "Normal termination (return value 3)",
		"exit-0":   "Normal termination (return value 0)",
		"signal-9": "Abnormal termination (signal 9)",
	} {
		re := regexp.MustCompile(`(?s)005 \(0*` + strings.Replace(regexp.QuoteMeta(procOf[n]), `\.`, `\.0*`, 1) + `\.\d+\)[^\n]*\n\s+\(\d\) ` + regexp.QuoteMeta(want))
		if !re.Match(logData) {
			t.Errorf("%s: no terminate event %q in the user log", n, want)
		}
	}

	files, _ := filepath.Glob(filepath.Join(p.h.GetLogDir(), "Gridmanager*"))
	if len(files) == 0 {
		t.Fatal("no gridmanager log")
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		for _, line := range protocolComplaints.FindAllString(string(data), -1) {
			t.Errorf("%s: gridmanager complained: %s", filepath.Base(f), line)
		}
	}
}
