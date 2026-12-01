package wire

import (
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestEscapeRoundTrip(t *testing.T) {
	cases := []string{"", "plain", "has space", `back\slash`, "cr\rlf\n", `[ Cmd = "/bin/echo"; Args = "a b" ]`, `trailing\`}
	for _, c := range cases {
		got := Split(Escape(c))
		if len(got) != 1 || got[0] != c {
			t.Errorf("round trip %q: got %q", c, got)
		}
	}
}

func TestSplitMatchesGridmanager(t *testing.T) {
	// read_argv keeps empty arguments and drops unescaped CRs.
	got := Split("S  a\\ b\r")
	want := []string{"S", "", "a b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestJoin(t *testing.T) {
	if got := Join("BLAH_PING", "7", "a b"); got != `BLAH_PING 7 a\ b` {
		t.Fatalf("got %q", got)
	}
}

func TestReaderEscapedNewline(t *testing.T) {
	r := NewReader(strings.NewReader("A b\\\nc\r\nD\n"))
	args, err := r.ReadArgs()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"A", "b\nc"}) {
		t.Fatalf("got %q", args)
	}
	args, err = r.ReadArgs()
	if err != nil || !reflect.DeepEqual(args, []string{"D"}) {
		t.Fatalf("got %q %v", args, err)
	}
	if _, err = r.ReadArgs(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestReaderPartialLineAtEOF(t *testing.T) {
	r := NewReader(strings.NewReader("QUIT"))
	args, err := r.ReadArgs()
	if err != nil || !reflect.DeepEqual(args, []string{"QUIT"}) {
		t.Fatalf("got %q %v", args, err)
	}
}

func TestReaderLimit(t *testing.T) {
	r := NewReader(strings.NewReader(strings.Repeat("x", 100) + "\n"))
	r.SetMaxLine(10)
	if _, err := r.ReadLine(); err != ErrLineTooLong {
		t.Fatalf("want ErrLineTooLong, got %v", err)
	}
}

func FuzzSplitEscape(f *testing.F) {
	f.Add("a b\\c")
	f.Fuzz(func(t *testing.T, s string) {
		got := Split(Escape(s))
		// Unescaped CRs are dropped by the reader, but Escape escapes them,
		// so the round trip must be exact.
		if len(got) != 1 || got[0] != s {
			t.Fatalf("round trip %q: %q", s, got)
		}
	})
}
