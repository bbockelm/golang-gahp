package blahpd_test

import (
	"fmt"
	"path"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/wire"
)

// submitOpts are the options blahpd passes the LRMS submit script, read
// with the scripts' own getopts string (bls_parse_submit_options).
const submitOptString = "a:i:o:e:c:s:v:V:dw:q:n:N:z:h:g:G:M:P:S:r:p:l:x:u:j:T:I:O:R:C:D:m:A:t:"

// blahpJob is what the real LRMS scripts would make of a submission.
type blahpJob struct {
	opts    map[string]string // option letter -> value
	jobArgv []string          // the job's argv after the job script's shell parse
	envV2   []string          // NAME=VALUE from -V, as the scripts eval it
	envV1   []string          // NAME=VALUE from -v's export lines
	inputs  []string          // -I file
	outputs []string          // -O file
	remaps  []string          // -R file
}

func parseOpts(argv []string) (map[string]string, []string) {
	takes := map[byte]bool{}
	for i := 0; i < len(submitOptString); i++ {
		if i+1 < len(submitOptString) && submitOptString[i+1] == ':' {
			takes[submitOptString[i]] = true
		}
	}
	opts := map[string]string{}
	i := 0
	for ; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			i++
			break
		}
		if len(a) != 2 || a[0] != '-' {
			break
		}
		if takes[a[1]] && i+1 < len(argv) {
			opts[a[1:]] = argv[i+1]
			i++
		} else {
			opts[a[1:]] = ""
		}
	}
	return opts, argv[i:]
}

func lines(s string, ok bool) []string {
	if !ok {
		return nil
	}
	var out []string
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// exportLine parses `export NAME="VALUE"` from the -v pipeline.
func exportLines(ls []string) []string {
	var out []string
	for _, l := range ls {
		l = strings.TrimSpace(l)
		rest, ok := strings.CutPrefix(l, "export ")
		if !ok {
			continue
		}
		name, val, _ := strings.Cut(rest, "=")
		out = append(out, name+"="+strings.Trim(val, `"`))
	}
	return out
}

func (l *lrms) blahpJob() *blahpJob {
	argv, ok := l.captured("submit", "argv")
	if !ok {
		return nil
	}
	j := &blahpJob{}
	j.opts, _ = parseOpts(nulSplit(argv))
	if s, ok := l.captured("submit", "job_argv"); ok {
		j.jobArgv = nulSplit(s)
	}
	if s, ok := l.captured("submit", "env_v2"); ok {
		j.envV2 = nulSplit(s)
	}
	j.envV1 = exportLines(lines(l.captured("submit", "env_v1")))
	j.inputs = lines(l.captured("submit", "I"))
	j.outputs = lines(l.captured("submit", "O"))
	j.remaps = lines(l.captured("submit", "R"))
	return j
}

// jobCase is a submit ad and the divergences it is expected to show.
type jobCase struct {
	name  string
	attrs map[string]string // attribute -> ClassAd expression text
	// diverge lists the fields that differ on purpose, each with the
	// divergence id that explains it.
	diverge map[string]string
}

func (c jobCase) ad() string {
	keys := make([]string, 0, len(c.attrs))
	for k := range c.attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []string{`Cmd = "/bin/job"`, `gridtype = "fakelrms"`}
	for _, k := range keys {
		parts = append(parts, k+" = "+c.attrs[k])
	}
	return "[ " + strings.Join(parts, "; ") + " ]"
}

// gmEscape is the gridmanager's escapeGahpString.
func gmEscape(s string) string { return wire.Escape(s) }

// compareJob returns field -> "blahpd=..., golang-gahp=..." for every field
// on which the two interpretations differ.
func compareJob(b *blahpJob, g *parsedJob) map[string]string {
	diff := map[string]string{}
	check := func(field string, bv, gv any) {
		if !reflect.DeepEqual(bv, gv) {
			diff[field] = fmt.Sprintf("blahpd=%q golang-gahp=%q", bv, gv)
		}
	}
	for opt, field := range map[string]string{
		"c": "Cmd", "i": "In", "o": "Out", "e": "Err", "w": "Iwd", "q": "Queue",
		"m": "RequestMemory", "A": "BatchProject", "t": "BatchRuntime", "n": "NodeNumber",
		"D": "JobDirectory", "j": "ClientJobId", "a": "BatchExtraSubmitArgs",
	} {
		gv := reflect.ValueOf(*g).FieldByName(field)
		if field == "BatchExtraSubmitArgs" {
			gv = reflect.ValueOf(g.ExtraSubmitArgs)
		}
		check(field, b.opts[opt], gv.String())
	}
	args := g.Args
	if args == nil {
		args = []string{}
	}
	check("Arguments", b.jobArgv, args)
	var genv []string
	for _, e := range g.Env {
		genv = append(genv, e.Name+"="+e.Value)
	}
	benv := b.envV2
	if benv == nil {
		benv = b.envV1
	}
	check("Environment", benv, genv)
	clean := func(ps []string) []string {
		var out []string
		for _, p := range ps {
			out = append(out, path.Clean(p))
		}
		return out
	}
	check("TransferInput", clean(b.inputs), clean(g.Inputs))
	check("TransferOutput", b.outputs, g.Outputs)
	// -R holds one line per output: its remapped name, or the output itself.
	var gremap []string
	if len(b.remaps) > 0 || len(g.Remaps) > 0 {
		for _, o := range g.Outputs {
			if r, ok := g.Remaps[o]; ok {
				gremap = append(gremap, r)
			} else {
				gremap = append(gremap, o)
			}
		}
	}
	check("TransferOutputRemaps", b.remaps, gremap)
	return diff
}

var jobCases = []jobCase{
	{name: "plain", attrs: map[string]string{
		"Arguments": `"a b c"`, "Iwd": `"/scratch/job"`, "In": `"in.txt"`, "Out": `"out.txt"`,
		"Err": `"err.txt"`, "Queue": `"normal"`, "RequestMemory": `2048`, "BatchProject": `"proj"`,
		"BatchRuntime": `3600`, "NodeNumber": `2`, "JobDirectory": `"/spool/1.0"`, "ClientJobId": `"1.0"`,
	}},
	{name: "space in Iwd", attrs: map[string]string{"Iwd": `"/scratch/job dir"`, "Arguments": `"x"`, "Queue": `"q"`},
		diverge: map[string]string{"*": "unquoted-options"}},
	{name: "v2 single quotes", attrs: map[string]string{"Arguments": `"'b c' 'it''s' '' x"`}},
	{name: "v2 double quotes and backslash", attrs: map[string]string{"Arguments": `"say\"hi\" a\\b"`}},
	{name: "v2 repeated spaces", attrs: map[string]string{"Arguments": `"a  b"`},
		diverge: map[string]string{"Arguments": "v2-whitespace"}},
	{name: "v2 tab", attrs: map[string]string{"Arguments": `"x\ty"`},
		diverge: map[string]string{"Arguments": "v2-whitespace"}},
	{name: "v2 shell metacharacters", attrs: map[string]string{"Arguments": `"a;b c|d <h> {i}"`}},
	{name: "v2 escaped metacharacters", attrs: map[string]string{"Arguments": `"e&f (g)"`},
		diverge: map[string]string{"Arguments": "metachar-escaping"}},
	{name: "v2 dollar", attrs: map[string]string{"Arguments": `"$HOME ${HOME}x"`},
		diverge: map[string]string{"Arguments": "wordexp-expansion"}},
	{name: "v2 non-ascii", attrs: map[string]string{"Arguments": `"é ü"`}},
	{name: "v1 args", attrs: map[string]string{"Args": `"a b  c\td"`}},
	{name: "v1 args with quotes", attrs: map[string]string{"Args": `"x 'y z'"`},
		diverge: map[string]string{"Arguments": "v1-shell-parse"}},
	{name: "v2 environment", attrs: map[string]string{"Environment": `"A=1 B='x y' C= D='it''s'"`}},
	{name: "v2 environment dollar", attrs: map[string]string{"Environment": `"P=$HOME"`},
		diverge: map[string]string{"Environment": "wordexp-expansion"}},
	{name: "v1 env", attrs: map[string]string{"Env": `"A=1;B=x y"`}},
	{name: "transfer", attrs: map[string]string{
		"Iwd": `"/home/u"`, "TransferInput": `"a,dir/b,/abs/c"`, "TransferOutput": `"o1,dir/o2,o3"`,
		"TransferOutputRemaps": `"o1=r1;dir/o2=/abs/r2"`,
	}},
	{name: "url input", attrs: map[string]string{"Iwd": `"/home/u"`, "TransferInput": `"a,https://example.org/x/y"`},
		diverge: map[string]string{"TransferInput": "url-inputs"}},
}

func TestJobInterpretation(t *testing.T) {
	l := newLRMS(t)
	l.answer("submit", "BLAHP_JOBID_PREFIXfakelrms/1\n", "", 0)
	bp := startBlahpd(t, l)
	gb := &fakeBackend{l: l}
	gp := startGoWith(t, l, gb)
	bp.greeting()
	gp.greeting()
	for i, c := range jobCases {
		t.Run(c.name, func(t *testing.T) {
			bp.t, gp.t = t, t
			req := fmt.Sprintf("BLAH_JOB_SUBMIT %d %s", i+1, gmEscape(c.ad()))
			br, gr := bp.call(req), gp.call(req)
			if br != gr {
				t.Errorf("submit result: blahpd %q, golang-gahp %q", br, gr)
			}
			b := l.blahpJob()
			if b == nil {
				t.Fatal("blahpd did not run the submit script")
			}
			diff := compareJob(b, gb.lastJob())
			if why, ok := c.diverge["*"]; ok {
				requireDivergence(t, why)
				if len(diff) == 0 {
					t.Errorf("expected divergence %q, but both agree", why)
				}
				t.Logf("%s (expected): %v", why, diff)
				return
			}
			for field, why := range c.diverge {
				if _, ok := diff[field]; !ok {
					t.Errorf("%s: expected divergence %q, but both agree", field, why)
				}
				requireDivergence(t, why)
				delete(diff, field)
			}
			for field, d := range diff {
				t.Errorf("%s differs: %s", field, d)
			}
		})
	}
}

// adOf parses a status ad as the gridmanager does after reading the line.
func adOf(s string) map[string]string {
	ad, err := classad.Parse(s)
	if err != nil || ad == nil {
		return nil
	}
	out := map[string]string{}
	for _, name := range ad.GetAttributes() {
		e, _ := ad.Lookup(name)
		out[strings.ToLower(name)] = e.String()
	}
	return out
}
