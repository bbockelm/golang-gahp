package blahpd_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/blah"
	"github.com/bbockelm/golang-gahp/wire"
)

// iterations is the number of random cases per generator: 150 by default
// (a few seconds), GAHP_BLAHPD_RANDOM for a longer run.
func iterations() int {
	if n, err := strconv.Atoi(os.Getenv("GAHP_BLAHPD_RANDOM")); err == nil && n > 0 {
		return n
	}
	return 150
}

func seeded(t *testing.T) *rand.Rand {
	seed := uint64(time.Now().UnixNano())
	if s, err := strconv.ParseUint(os.Getenv("GAHP_BLAHPD_SEED"), 10, 64); err == nil {
		seed = s
	}
	t.Logf("GAHP_BLAHPD_SEED=%d", seed)
	return rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
}

var runes = []string{
	" ", "  ", "\t", "\r", "\n", `\`, `\\`, `"`, "'", "$", "`", ";", "|", "&", "(", ")", "<", ">",
	"=", ",", "*", "?", "[", "]", "{", "}", "~", "#", "%", "é", "✓", "日本", "\x80", "\xff",
}

func randText(r *rand.Rand, n int, alphabet []string) string {
	var b strings.Builder
	for range r.IntN(n + 1) {
		if r.IntN(3) == 0 {
			b.WriteString(alphabet[r.IntN(len(alphabet))])
		} else {
			b.WriteByte(byte('a' + r.IntN(26)))
		}
	}
	return b.String()
}

// blahpdEscape is blahpd's escape_spaces (blah_utils.c).
func blahpdEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\r':
		case '\n':
			if i+1 < len(s) {
				b.WriteByte('-')
			}
		case '\t', ' ':
			b.WriteString(`\ `)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// goErrText is golang-gahp's errText (blah.go), before wire escaping.
func goErrText(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.TrimSuffix(s, "\n")
	s = strings.NewReplacer("\n", " ", "\t", " ").Replace(s)
	if s == "" {
		return "Unknown error"
	}
	return blah.Truncate(s, blah.MaxErrorText)
}

// TestRandomMessages sends random text through a failing cancel script.
// Each server's reply must be exactly what its escaping model predicts, as
// the gridmanager reads it, and the two must agree wherever no documented
// divergence applies (no backslash, no inner newline).
func TestRandomMessages(t *testing.T) {
	r := seeded(t)
	l, bp, gp := pair(t)
	for i := range iterations() {
		out := randText(r, 40, runes)
		errOut := randText(r, 10, runes)
		l.answer("cancel", out, errOut, 1+r.IntN(200))
		_, _, rc := l.ctl("cancel")
		req := fmt.Sprintf("BLAH_JOB_CANCEL %d fakelrms/1", i+1)
		b, g := gm(bp.call(req)), gm(gp.call(req))

		trim := func(s string) string { return strings.TrimSuffix(s, "\n") }
		bRaw := fmt.Sprintf(`%d %d Cancellation\ command\ failed\ (stdout:%s)\ (stderr:%s)`, i+1, rc, blahpdEscape(out), blahpdEscape(errOut))
		gMsg := goErrText(fmt.Sprintf("Cancellation command failed (stdout:%s) (stderr:%s)", trim(out), trim(errOut)))
		wantB := gm(bRaw)
		wantG := []string{strconv.Itoa(i + 1), strconv.Itoa(rc), gMsg}
		if !reflect.DeepEqual(b, wantB) {
			t.Fatalf("blahpd model wrong for stdout %q stderr %q:\n got %q\nwant %q", out, errOut, b, wantB)
		}
		if !reflect.DeepEqual(g, wantG) {
			t.Fatalf("golang-gahp for stdout %q stderr %q:\n got %q\nwant %q", out, errOut, g, wantG)
		}
		inner := func(s string) bool { return strings.Contains(trim(strings.ReplaceAll(s, "\r", "")), "\n") }
		if !strings.Contains(out+errOut, `\`) && !inner(out) && !inner(errOut) && !reflect.DeepEqual(b, g) {
			t.Fatalf("stdout %q stderr %q: blahpd %q, golang-gahp %q", out, errOut, b, g)
		}
	}
	requireDivergence(t, "unescaped-backslash-in-replies")
	requireDivergence(t, "newline-in-message")
}

// TestRandomAdRoundTrip puts random Iwd and input names into a submit ad
// printed by golang classad, sends it as the gridmanager would, and checks
// that blahpd's C++ parser and golang-gahp read the same paths: blahpd
// writes them to the -I file without passing them through a shell.
func TestRandomAdRoundTrip(t *testing.T) {
	r := seeded(t)
	l := newLRMS(t)
	l.answer("submit", "BLAHP_JOBID_PREFIXfakelrms/1\n", "", 0)
	gb := &fakeBackend{l: l}
	bp, gp := startBlahpd(t, l), startGoWith(t, l, gb)
	bp.greeting()
	gp.greeting()
	// Names: no whitespace or commas (list separators), no "://".
	nameRunes := []string{`\`, `"`, "'", "$", "`", ";", "|", "&", "(", ")", "=", "*", "?", "~", "#", "%", "é", "✓", "日本", "/", ".", "-", "_"}
	for i := range iterations() {
		// Iwd goes on blahpd's script command line unquoted
		// (unquoted-options), so only shell-inert bytes; the names carry
		// the hostile ones.
		iwd := "/" + randText(r, 20, []string{"é", "✓", "日本", ".", "-", "_", "/", "+", "@", ":"})
		var names []string
		for range 1 + r.IntN(3) {
			n := randText(r, 12, nameRunes)
			if n == "" || strings.Contains(n, "://") {
				n = "f"
			}
			names = append(names, n)
		}
		ad := classad.New()
		ad.InsertAttrString("Cmd", "/bin/x")
		ad.InsertAttrString("gridtype", "fakelrms")
		ad.InsertAttrString("Iwd", iwd)
		ad.InsertAttrString("TransferInput", strings.Join(names, ","))
		req := fmt.Sprintf("BLAH_JOB_SUBMIT %d %s", i+1, wire.Escape(ad.String()))
		b, g := bp.call(req), gp.call(req)
		if gm(b)[1] != "0" || gm(g)[1] != "0" {
			t.Fatalf("submit failed for Iwd %q inputs %q: blahpd %q, golang-gahp %q", iwd, names, b, g)
		}
		bIn := lines(l.captured("submit", "I"))
		gIn := gb.lastJob().Inputs
		clean := func(ps []string) []string {
			var out []string
			for _, p := range ps {
				out = append(out, path.Clean(p))
			}
			return out
		}
		if !reflect.DeepEqual(clean(bIn), clean(gIn)) {
			t.Fatalf("Iwd %q inputs %q:\nblahpd      %q\ngolang-gahp %q", iwd, names, bIn, gIn)
		}
	}
}
