// Package wire implements the line encoding shared by every GAHP
// (Grid ASCII Helper Protocol) server and client.
//
// A GAHP line is a sequence of space-separated arguments terminated by a
// newline. Inside an argument, a backslash makes the next byte literal, so a
// space, backslash, carriage return or newline that belongs to an argument is
// written with a backslash in front of it. An unescaped carriage return is
// ignored anywhere on the line, which is what lets servers end lines with
// "\r\n". These rules are the ones HTCondor's gridmanager applies when it
// reads a GAHP's output (GahpServer::read_argv) and writes its requests
// (escapeGahpString).
package wire

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// Null is the token GAHPs use for an absent string value.
const Null = "NULL"

// Escape returns s encoded as a single GAHP argument.
func Escape(s string) string {
	if !strings.ContainsAny(s, " \\\r\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\\', '\r', '\n':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// EscapeOrNull escapes s, or returns Null when s is empty.
func EscapeOrNull(s string) string {
	if s == "" {
		return Null
	}
	return Escape(s)
}

// Join escapes each argument and joins them with single spaces.
func Join(args ...string) string {
	esc := make([]string, len(args))
	for i, a := range args {
		esc[i] = Escape(a)
	}
	return strings.Join(esc, " ")
}

// Split decodes one line (without its terminating newline) into arguments.
// Like the gridmanager's reader, it keeps empty arguments produced by
// consecutive spaces and drops unescaped carriage returns.
func Split(line string) []string {
	var args []string
	var cur strings.Builder
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '\r':
		case ' ':
			args = append(args, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	args = append(args, cur.String())
	return args
}

// ErrLineTooLong is returned when a line exceeds the reader's limit.
var ErrLineTooLong = errors.New("gahp: line too long")

// Reader reads GAHP lines. A line ends at the first unescaped newline, so an
// argument may carry an escaped newline.
type Reader struct {
	r   *bufio.Reader
	max int
}

// DefaultMaxLine bounds a single protocol line. Job ClassAds travel on one
// line, so this is generous.
const DefaultMaxLine = 64 << 20

// NewReader wraps r.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 64<<10), max: DefaultMaxLine}
}

// SetMaxLine changes the line-length limit.
func (r *Reader) SetMaxLine(n int) { r.max = n }

// ReadLine returns the next raw line, without its terminating newline but
// with escapes intact. At end of input with a partial line pending, it
// returns that line and io.EOF.
func (r *Reader) ReadLine() (string, error) {
	var b strings.Builder
	escaped := false
	for {
		c, err := r.r.ReadByte()
		if err != nil {
			if err == io.EOF && b.Len() > 0 {
				return b.String(), io.EOF
			}
			return "", err
		}
		if escaped {
			b.WriteByte(c)
			escaped = false
		} else if c == '\\' {
			b.WriteByte(c)
			escaped = true
		} else if c == '\n' {
			return b.String(), nil
		} else {
			b.WriteByte(c)
		}
		if b.Len() > r.max {
			return "", ErrLineTooLong
		}
	}
}

// ReadArgs reads the next line and splits it into arguments.
func (r *Reader) ReadArgs() ([]string, error) {
	line, err := r.ReadLine()
	if err != nil && !(err == io.EOF && line != "") {
		return nil, err
	}
	return Split(line), nil
}
