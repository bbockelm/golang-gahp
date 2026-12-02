package blahpd_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/blah"
	"github.com/bbockelm/golang-gahp/wire"
)

// blahpdPath returns the blahpd to compare against, or skips. CI installs
// HTCondor, which ships /usr/bin/blahpd; locally, hack/test-blahpd.sh runs
// this test inside the htcondor/mini image.
func blahpdPath(t *testing.T) string {
	t.Helper()
	p := os.Getenv("GAHP_BLAHPD")
	if p == "" {
		p = "/usr/bin/blahpd"
	}
	if _, err := os.Stat(p); err != nil {
		t.Skipf("SKIP: no blahpd at %s (set GAHP_BLAHPD, or run hack/test-blahpd.sh)", p)
	}
	return p
}

// lrms is a fake batch system shared by both servers: blahpd runs the
// fakelrms_*.sh scripts, the Go server runs fakeBackend, and both answer
// from the same control files.
type lrms struct {
	t    *testing.T
	root string // blah.config, libexec/, ctl/, capture/, tmp/
}

func newLRMS(t *testing.T) *lrms {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"libexec", "ctl", "capture", "tmp", "iwd"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scripts, err := filepath.Glob("testdata/libexec/*.sh")
	if err != nil || len(scripts) == 0 {
		t.Fatalf("no fake scripts: %v", err)
	}
	for _, s := range scripts {
		data, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "libexec", filepath.Base(s)), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := "supported_lrms=fakelrms\n" +
		"blah_libexec_directory=" + filepath.Join(root, "libexec") + "\n" +
		"blah_temp_dir=" + filepath.Join(root, "tmp") + "\n"
	if err := os.WriteFile(filepath.Join(root, "blah.config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return &lrms{t: t, root: root}
}

// answer sets what the fake script for cmd (submit, status, cancel, ping)
// prints and how it exits.
func (l *lrms) answer(cmd, stdout, stderr string, rc int) {
	l.t.Helper()
	for name, v := range map[string]string{
		cmd + ".stdout": stdout,
		cmd + ".stderr": stderr,
		cmd + ".rc":     strconv.Itoa(rc),
	} {
		if err := os.WriteFile(filepath.Join(l.root, "ctl", name), []byte(v), 0o644); err != nil {
			l.t.Fatal(err)
		}
	}
}

func (l *lrms) ctl(cmd string) (stdout, stderr string, rc int) {
	read := func(n string) string {
		b, _ := os.ReadFile(filepath.Join(l.root, "ctl", cmd+"."+n))
		return string(b)
	}
	rc, _ = strconv.Atoi(strings.TrimSpace(read("rc")))
	return read("stdout"), read("stderr"), rc
}

// captured returns a file the last fake script invocation wrote, split on
// NULs when nul is set.
func (l *lrms) captured(cmd, name string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(l.root, "capture", cmd, name))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func nulSplit(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(s, "\x00"), "\x00")
}

// peer is one GAHP server under test, read and written as raw lines.
type peer struct {
	name  string
	t     *testing.T
	w     io.WriteCloser
	lines chan string
	done  func()
}

func startPeer(t *testing.T, name string, r io.Reader, w io.WriteCloser, done func()) *peer {
	p := &peer{name: name, t: t, w: w, lines: make(chan string, 1024), done: done}
	go func() {
		rd := wire.NewReader(r)
		for {
			line, err := rd.ReadLine()
			if line != "" || err == nil {
				p.lines <- line
			}
			if err != nil {
				close(p.lines)
				return
			}
		}
	}()
	t.Cleanup(p.close)
	return p
}

var closeOnce sync.Map

func (p *peer) close() {
	if _, loaded := closeOnce.LoadOrStore(p, true); loaded {
		return
	}
	p.w.Close()
	p.done()
}

// startBlahpd runs the real blahpd against l.
func startBlahpd(t *testing.T, l *lrms) *peer {
	t.Helper()
	cmd := exec.Command(blahpdPath(t))
	cmd.Env = append(os.Environ(), "BLAHPD_CONFIG_LOCATION="+filepath.Join(l.root, "blah.config"))
	cmd.Dir = filepath.Join(l.root, "iwd")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = &prefixWriter{t: t, prefix: "blahpd stderr: "}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return startPeer(t, "blahpd", out, in, func() {
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
}

// startGo runs golang-gahp's blah server over pipes with fakeBackend.
func startGo(t *testing.T, l *lrms) *peer {
	t.Helper()
	return startGoWith(t, l, &fakeBackend{l: l})
}

func startGoWith(t *testing.T, l *lrms, b *fakeBackend) *peer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	s := blah.NewServer(b, blah.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	served := make(chan struct{})
	go func() {
		_ = s.Serve(ctx, inR, outW)
		outW.Close()
		close(served)
	}()
	return startPeer(t, "golang-gahp", outR, inW, func() {
		cancel()
		inR.Close()
		<-served
	})
}

type prefixWriter struct {
	t      *testing.T
	prefix string
}

func (w *prefixWriter) Write(b []byte) (int, error) {
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if l != "" {
			w.t.Log(w.prefix + l)
		}
	}
	return len(b), nil
}

// send writes one request line the way the gridmanager does (CRLF).
func (p *peer) send(raw string) {
	p.t.Helper()
	if _, err := io.WriteString(p.w, raw+"\r\n"); err != nil {
		p.t.Fatalf("%s: write: %v", p.name, err)
	}
}

// next returns the next raw reply line (escapes intact, unescaped CRs kept).
func (p *peer) next() string {
	p.t.Helper()
	select {
	case l, ok := <-p.lines:
		if !ok {
			p.t.Fatalf("%s: connection closed", p.name)
		}
		return l
	case <-time.After(20 * time.Second):
		p.t.Fatalf("%s: no reply in 20s", p.name)
	}
	return ""
}

// results polls RESULTS (sync mode) until at least one result arrives and
// returns the raw result lines.
func (p *peer) results() []string {
	p.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		p.send("RESULTS")
		head := wire.Split(p.next())
		if len(head) != 2 || head[0] != "S" {
			p.t.Fatalf("%s: RESULTS answered %q", p.name, head)
		}
		n, err := strconv.Atoi(head[1])
		if err != nil {
			p.t.Fatalf("%s: RESULTS count %q", p.name, head[1])
		}
		if n > 0 {
			out := make([]string, n)
			for i := range out {
				out[i] = p.next()
			}
			return out
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("%s: no results in 20s", p.name)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// call sends an asynchronous command and returns its single result line.
func (p *peer) call(raw string) string {
	p.t.Helper()
	p.send(raw)
	if ack := p.next(); strings.TrimRight(ack, "\r") != "S" {
		p.t.Fatalf("%s: %q acknowledged with %q", p.name, raw, ack)
	}
	res := p.results()
	if len(res) != 1 {
		p.t.Fatalf("%s: %q gave %d results: %q", p.name, raw, len(res), res)
	}
	return res[0]
}

// greeting consumes the version line.
func (p *peer) greeting() string {
	p.t.Helper()
	return p.next()
}

// parseAd parses a status ad as the gridmanager would see it.
func parseAd(s string) (*classad.ClassAd, error) { return classad.Parse(s) }
