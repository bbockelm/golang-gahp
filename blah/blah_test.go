package blah

import (
	"bufio"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/client"
	"github.com/bbockelm/golang-gahp/server"
)

type fakeBackend struct {
	mu        sync.Mutex
	submitted []*classad.ClassAd
	release   chan struct{} // when non-nil, Submit waits on it
}

func (f *fakeBackend) Submit(ctx context.Context, ad *classad.ClassAd) (string, error) {
	if f.release != nil {
		<-f.release
	}
	if cmd, _ := ad.EvaluateAttrString("Cmd"); cmd == "/fail" {
		return "", Errorf(7, "cannot run %s", cmd)
	}
	if cmd, _ := ad.EvaluateAttrString("Cmd"); cmd == "/huge" {
		return "", errors.New(strings.Repeat("x", 1<<20))
	}
	if cmd, _ := ad.EvaluateAttrString("Cmd"); cmd == "/panic" {
		panic("boom")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitted = append(f.submitted, ad)
	return "fake/1", nil
}

func (f *fakeBackend) Status(ctx context.Context, id string) (*classad.ClassAd, error) {
	if id != "fake/1" {
		return nil, Errorf(2, "Malformed jobId %s", id)
	}
	ad := classad.New()
	ad.InsertAttrString("BatchJobId", "1")
	ad.InsertAttr("JobStatus", StatusCompleted)
	ad.InsertAttr("ExitCode", 3)
	return ad, nil
}

func (f *fakeBackend) Cancel(ctx context.Context, id string) error {
	return errors.New("line one\nline two")
}

func (f *fakeBackend) Ping(ctx context.Context, lrms string) error { return nil }

// session drives a server through a pipe and reads its raw output.
type session struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Reader
	err chan error
}

func newSession(t *testing.T, s *server.Server) *session {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ss := &session{t: t, in: inW, out: bufio.NewReader(outR), err: make(chan error, 1)}
	go func() { ss.err <- s.Serve(context.Background(), inR, outW); outW.Close() }()
	return ss
}

func (s *session) send(line string) {
	if _, err := io.WriteString(s.in, line+"\n"); err != nil {
		s.t.Fatal(err)
	}
}

func (s *session) expect(want string) {
	s.t.Helper()
	got, err := s.out.ReadString('\n')
	if err != nil {
		s.t.Fatalf("reading, want %q: %v", want, err)
	}
	if got != want+"\r\n" {
		s.t.Fatalf("got %q, want %q", got, want+"\r\n")
	}
}

// TestTranscript pins the bytes the blahp writes, line by line, for the
// commands the gridmanager uses.
func TestTranscript(t *testing.T) {
	be := &fakeBackend{}
	s := newSession(t, NewServer(be, Options{}))
	s.expect(Version)

	s.send("COMMANDS")
	s.expect("S ASYNC_MODE_OFF ASYNC_MODE_ON BLAH_JOB_CANCEL BLAH_JOB_STATUS BLAH_JOB_SUBMIT BLAH_PING COMMANDS QUIT RESULTS VERSION")

	s.send("VERSION")
	s.expect(`S $GahpVersion: 1.8.0 Mar 31 2008 INFN\ blahpd\ (poly,new_esc_format) $`)

	s.send("CONDOR_VERSION $CondorVersion:\\ 25.0.0\\ $")
	s.expect(`E Unknown\ command`)

	s.send("BLAH_PING 2")
	s.expect(`E expected\ 2\ parameters,\ 1\ found`)

	s.send("ASYNC_MODE_ON")
	s.expect(`S Async\ mode\ on`)

	s.send(`BLAH_PING 2 tapis`)
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`2 0 No\ error`)

	s.send(`BLAH_JOB_SUBMIT 3 [\ Cmd\ =\ "/bin/echo";\ gridtype\ =\ "fake";\ Iwd\ =\ "/tmp/a\ b"\ ]`)
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`3 0 No\ error fake/1`)
	if got, _ := be.submitted[0].EvaluateAttrString("Iwd"); got != "/tmp/a b" {
		t.Fatalf("Iwd = %q", got)
	}

	s.send(`BLAH_JOB_SUBMIT 4 [\ Cmd\ =\ "/fail";\ gridtype\ =\ "fake"\ ]`)
	s.expect("S")
	s.expect("R")
	s.send(`BLAH_JOB_SUBMIT 5 [\ Cmd\ =\ "/bin/true"\ ]`)
	s.expect("S")
	// No second R until RESULTS drains the queue.
	time.Sleep(50 * time.Millisecond)
	s.send("RESULTS")
	s.expect("S 2")
	l1, _ := s.out.ReadString('\n')
	l2, _ := s.out.ReadString('\n')
	got := map[string]bool{l1: true, l2: true}
	for _, want := range []string{
		"4 7 cannot\\ run\\ /fail N/A\r\n",
		"5 1 Missing\\ gridtype\\ in\\ submission\\ classAd N/A\r\n",
	} {
		if !got[want] {
			t.Fatalf("missing %q in %q %q", want, l1, l2)
		}
	}

	s.send(`BLAH_JOB_STATUS 6 fake/1`)
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`6 0 No\ Error 4 [BatchJobId\ =\ "1";\ ExitCode\ =\ 3;\ JobStatus\ =\ 4]`)

	s.send(`BLAH_JOB_STATUS 7 bogus`)
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`7 2 Malformed\ jobId\ bogus 0 N/A`)

	s.send(`BLAH_JOB_CANCEL 8 fake/1`)
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`8 1 line\ one\ line\ two`)

	s.send(`BLAH_JOB_SUBMIT 9 [\ Cmd\ =\ "/panic";\ gridtype\ =\ "fake"\ ]`)
	s.expect("S")
	s.expect("R")
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`9 1 internal\ error:\ boom N/A`)

	s.send("RESULTS")
	s.expect("S 0")

	s.send("QUIT")
	s.expect(`S Server\ exiting`)
	if err := <-s.err; err != server.ErrQuit {
		t.Fatalf("Serve returned %v", err)
	}
}

func TestSyncModeHasNoR(t *testing.T) {
	s := newSession(t, NewServer(&fakeBackend{}, Options{}))
	s.expect(Version)
	s.send("BLAH_PING 1 x")
	s.expect("S")
	time.Sleep(50 * time.Millisecond)
	s.send("RESULTS")
	s.expect("S 1")
	s.expect(`1 0 No\ error`)
}

func TestThreadsLimit(t *testing.T) {
	be := &fakeBackend{release: make(chan struct{})}
	s := newSession(t, NewServer(be, Options{MaxConcurrent: 1}))
	s.expect(Version)
	s.send(`BLAH_JOB_SUBMIT 1 [gridtype="x";Cmd="/a"]`)
	s.expect("S")
	s.send(`BLAH_JOB_SUBMIT 2 [gridtype="x";Cmd="/a"]`)
	s.expect(`F Threads\ limit\ reached`)
	close(be.release)
}

func TestClientRoundTrip(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(&fakeBackend{}, Options{})
	go func() { _ = srv.Serve(context.Background(), inR, outW); outW.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gc, err := client.New(ctx, outR, inW, client.Options{PollInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{gc}
	if !strings.Contains(c.Version(), "blahpd") {
		t.Fatalf("version %q", c.Version())
	}

	ad, _ := classad.Parse(`[Cmd = "/bin/echo"; gridtype = "fake"]`)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := c.Submit(ctx, ad)
			if err != nil || id != "fake/1" {
				t.Errorf("submit: %q %v", id, err)
			}
		}()
	}
	wg.Wait()

	st, err := c.Status(ctx, "fake/1")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := st.EvaluateAttrInt("ExitCode"); v != 3 {
		t.Fatalf("ExitCode %d", v)
	}
	if err := c.Ping(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	var be *Error
	if err := c.Cancel(ctx, "fake/1"); !errors.As(err, &be) || be.Code != 1 {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := c.Status(ctx, "nope"); !errors.As(err, &be) || be.Code != 2 {
		t.Fatalf("status: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

// The gridmanager ASSERTs on an argument longer than its 500 KB buffer.
func TestErrorTextIsCapped(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(&fakeBackend{}, Options{})
	go func() { _ = srv.Serve(context.Background(), inR, outW); outW.Close() }()
	gc, err := client.New(context.Background(), outR, inW, client.Options{PollInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := classad.Parse(`[Cmd = "/huge"; gridtype = "fake"]`)
	_, err = (&Client{gc}).Submit(context.Background(), ad)
	var be *Error
	if !errors.As(err, &be) || len(be.Msg) > MaxErrorText {
		t.Fatalf("error length %d: %v", len(be.Msg), err)
	}
	_ = gc.Close()
}

// SplitRequest follows blahpd's parse_command on what the gridmanager
// sends (escapeGahpString) and on the malformed input blahpd tolerates.
func TestSplitRequest(t *testing.T) {
	for _, c := range []struct {
		line string
		want []string
	}{
		{`BLAH_PING 2 lrms`, []string{"BLAH_PING", "2", "lrms"}},
		{`BLAH_PING  2   lrms `, []string{"BLAH_PING", "2", "lrms"}}, // runs of spaces
		{"BLAH_PING 2 lrms\r", []string{"BLAH_PING", "2", "lrms"}},
		{`A a\ b c\\d`, []string{"A", "a b", `c\d`}},
		{`A \t\"x\"`, []string{"A", `\t\"x\"`}}, // other escapes keep the backslash
		{"A a\\\r\\\nb", []string{"A", "a\r\nb"}},
		{`A a\\ b`, []string{"A", `a\`, "b"}}, // blahpd joins these (a bug)
		{`A x\`, []string{"A", `x\`}},
		{"", nil},
		{"   ", nil},
	} {
		if got := SplitRequest(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("SplitRequest(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

func TestErrTextSanitizesLikeBlahpd(t *testing.T) {
	for in, want := range map[string]string{
		"failed\n":            "failed",
		"a\r\nb":              "a b",
		"tab\there":           "tab here",
		`back\slash "q"`:      `back\slash "q"`,
		"":                    "Unknown error",
		"two\n\n":             "two ",
		"multi\nline\ntext\n": "multi line text",
	} {
		if got := errText(errors.New(in)); got != want {
			t.Errorf("errText(%q) = %q, want %q", in, got, want)
		}
	}
}

// The schedd refuses attribute values containing CR or LF, so status-ad
// strings are flattened, without touching the backend's ad.
func TestStatusAdForGridmanager(t *testing.T) {
	ad := classad.New()
	ad.InsertAttr("JobStatus", StatusHeld)
	ad.InsertAttrString("HoldReason", "")
	ad.InsertAttr("HoldReasonCode", 42)
	ad.InsertAttrString("ExitReason", "one\ntwo\r\nthree\n")
	ad.InsertAttrString("Note", "tab\tkept")
	out := forGridmanager(ad)
	for name, want := range map[string]string{
		"HoldReason": "",
		"ExitReason": "one two three",
		"Note":       "tab\tkept",
	} {
		if got, _ := out.EvaluateAttrString(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if c, _ := out.EvaluateAttrInt("HoldReasonCode"); c != 42 {
		t.Errorf("HoldReasonCode = %d", c)
	}
	if got, _ := ad.EvaluateAttrString("ExitReason"); got != "one\ntwo\r\nthree\n" {
		t.Errorf("backend's ad modified: %q", got)
	}
}
