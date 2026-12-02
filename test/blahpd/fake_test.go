package blahpd_test

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/blah"
	"github.com/bbockelm/golang-gahp/wire"
)

// fakeBackend is the Go counterpart of the fakelrms_*.sh scripts. It
// answers from the same control files and composes the same message text
// blahpd composes around a script's output (server.c), so that the only
// differences left are in how the two servers frame and escape replies.
type fakeBackend struct {
	l *lrms

	mu   sync.Mutex
	last *parsedJob
}

// parsedJob is what golang-gahp's helpers read from a submit ad.
type parsedJob struct {
	Cmd             string
	Args            []string
	ArgsErr         error
	Env             []blah.EnvVar
	EnvErr          error
	In, Out, Err    string
	Iwd             string
	Inputs          []string // resolved against Iwd, as the blahp writes -I
	Outputs         []string
	Remaps          map[string]string
	Queue           string
	RequestMemory   string
	BatchProject    string
	BatchRuntime    string
	NodeNumber      string
	JobDirectory    string
	ClientJobId     string
	ExtraSubmitArgs string
}

func attrText(ad *classad.ClassAd, name string) string {
	if s, ok := ad.EvaluateAttrString(name); ok {
		return s
	}
	if n, ok := ad.EvaluateAttrInt(name); ok {
		return strconv.FormatInt(n, 10)
	}
	return ""
}

func parseJob(ad *classad.ClassAd) *parsedJob {
	j := &parsedJob{
		Cmd: attrText(ad, "Cmd"), In: attrText(ad, "In"), Out: attrText(ad, "Out"),
		Err: attrText(ad, "Err"), Iwd: attrText(ad, "Iwd"), Queue: attrText(ad, "Queue"),
		RequestMemory: attrText(ad, "RequestMemory"), BatchProject: attrText(ad, "BatchProject"),
		BatchRuntime: attrText(ad, "BatchRuntime"), NodeNumber: attrText(ad, "NodeNumber"),
		JobDirectory: attrText(ad, "JobDirectory"), ClientJobId: attrText(ad, "ClientJobId"),
		ExtraSubmitArgs: attrText(ad, "BatchExtraSubmitArgs"),
	}
	j.Args, j.ArgsErr = blah.Arguments(ad)
	j.Env, j.EnvErr = blah.Environment(ad)
	if s, ok := ad.EvaluateAttrString("TransferInput"); ok {
		for _, f := range blah.StringList(s) {
			j.Inputs = append(j.Inputs, blah.Resolve(j.Iwd, f))
		}
	}
	if s, ok := ad.EvaluateAttrString("TransferOutput"); ok {
		j.Outputs = blah.StringList(s)
	}
	if s, ok := ad.EvaluateAttrString("TransferOutputRemaps"); ok {
		j.Remaps = blah.Remaps(s)
	}
	return j
}

func (f *fakeBackend) lastJob() *parsedJob {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func (f *fakeBackend) Submit(ctx context.Context, ad *classad.ClassAd) (string, error) {
	f.mu.Lock()
	f.last = parseJob(ad)
	f.mu.Unlock()
	if _, ok := ad.EvaluateAttrString("Cmd"); !ok {
		return "", blah.Errorf(7, "Cannot parse Cmd attribute in classad")
	}
	out, errOut, rc := f.l.ctlTrim("submit")
	if rc != 0 {
		return "", blah.Errorf(rc, "submission command failed (exit code = %d) (stdout:%s) (stderr:%s)", rc, out, errOut)
	}
	for _, line := range strings.Split(out, "\n") {
		if id, ok := strings.CutPrefix(line, "BLAHP_JOBID_PREFIX"); ok {
			return id, nil
		}
	}
	return "", blah.Errorf(8, "no jobId in submission script's output (stdout:%s) (stderr:%s)", out, errOut)
}

func (f *fakeBackend) Status(ctx context.Context, id string) (*classad.ClassAd, error) {
	if !strings.Contains(id, "/") {
		return nil, blah.Errorf(255, "Malformed jobId or out of memory")
	}
	_, errOut, rc := f.l.ctlTrim("status")
	out, _, _ := f.l.ctl("status")
	if rc != 0 {
		return nil, blah.Errorf(255, "status command failed: %s", errOut)
	}
	line, _, _ := strings.Cut(out, "\n")
	if strings.HasPrefix(line, "1") || len(line) < 2 {
		return nil, blah.Errorf(1, "Error parsing classad or job not found")
	}
	ad, err := classad.Parse(line[1:])
	if err != nil || ad == nil {
		return nil, blah.Errorf(1, "Error allocating memory")
	}
	return ad, nil
}

func (f *fakeBackend) Cancel(ctx context.Context, id string) error {
	if !strings.Contains(id, "/") {
		return blah.Errorf(2, "Malformed jobId %s or out of memory", id)
	}
	out, errOut, rc := f.l.ctlTrim("cancel")
	if rc != 0 {
		return blah.Errorf(rc, "Cancellation command failed (stdout:%s) (stderr:%s)", out, errOut)
	}
	// The script prints " <code> <message>" (escaped), as blahpd expects.
	line, _, _ := strings.Cut(out, "\n")
	f2 := wire.Split(strings.TrimPrefix(line, " "))
	if len(f2) >= 1 && f2[0] != "0" {
		code, _ := strconv.Atoi(f2[0])
		return blah.Errorf(code, "%s", strings.Join(f2[1:], " "))
	}
	return nil
}

func (f *fakeBackend) Ping(ctx context.Context, lrms string) error {
	out, errOut, rc := f.l.ctlTrim("ping")
	if rc != 0 {
		return blah.Errorf(rc, "Ping command failed (stdout:%s) (stderr:%s)", out, errOut)
	}
	code, msg, _ := strings.Cut(strings.TrimRight(out, "\n"), " ")
	if n, _ := strconv.Atoi(code); n != 0 {
		return blah.Errorf(n, "%s", strings.TrimLeft(msg, " \t"))
	}
	return nil
}

// ctlTrim is ctl with one trailing newline removed from each output, as
// blahpd's escape_spaces does to a script's stdout and stderr before it
// builds a message around them.
func (l *lrms) ctlTrim(cmd string) (stdout, stderr string, rc int) {
	stdout, stderr, rc = l.ctl(cmd)
	return strings.TrimSuffix(stdout, "\n"), strings.TrimSuffix(stderr, "\n"), rc
}
