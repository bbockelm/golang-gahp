package blah

import (
	"fmt"
	"path"
	"strings"

	"github.com/PelicanPlatform/classad/classad"
)

// Helpers for reading the gridmanager's submit ad. Attribute names are the
// HTCondor job-ad names (condor_attributes.h).

// Arguments returns the job's argument vector, from the V2 Arguments
// attribute when present and the V1 Args attribute otherwise.
func Arguments(ad *classad.ClassAd) ([]string, error) {
	if raw, ok := ad.EvaluateAttrString("Arguments"); ok {
		return SplitArgsV2(raw)
	}
	if raw, ok := ad.EvaluateAttrString("Args"); ok {
		// V1: split on the whitespace HTCondor recognizes, and only that.
		return strings.FieldsFunc(raw, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\r' || r == '\n'
		}), nil
	}
	return nil, nil
}

// EnvVar is one environment assignment.
type EnvVar struct {
	Name, Value string
}

// Environment returns the job's environment, from the V2 Environment
// attribute when present and the V1 Env attribute (delimited by EnvDelim,
// default ';') otherwise. Order is preserved; a later duplicate wins when
// applied in order.
func Environment(ad *classad.ClassAd) ([]EnvVar, error) {
	var toks []string
	if raw, ok := ad.EvaluateAttrString("Environment"); ok {
		var err error
		if toks, err = SplitArgsV2(raw); err != nil {
			return nil, fmt.Errorf("Environment: %w", err)
		}
	} else if raw, ok := ad.EvaluateAttrString("Env"); ok {
		delim, _ := ad.EvaluateAttrString("EnvDelim")
		if delim == "" {
			delim = ";"
		}
		// As Env::MergeFromV1Raw: entries end at the delimiter or a
		// newline, and only leading whitespace is stripped.
		for _, t := range strings.FieldsFunc(raw, func(r rune) bool { return r == rune(delim[0]) || r == '\n' }) {
			if t = strings.TrimLeft(t, " \t\n\r"); t != "" {
				toks = append(toks, t)
			}
		}
	}
	var env []EnvVar
	for _, t := range toks {
		name, value, ok := strings.Cut(t, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("bad environment entry %q", t)
		}
		env = append(env, EnvVar{Name: name, Value: value})
	}
	return env, nil
}

// SplitArgsV2 splits an HTCondor V2 raw argument string: whitespace
// separates arguments, single quotes group one, and a doubled single quote
// inside a group is a literal quote.
func SplitArgsV2(raw string) ([]string, error) {
	var (
		args   []string
		buf    strings.Builder
		parsed bool
	)
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '\'':
			parsed = true
			i++
			closed := false
			for i < len(raw) {
				if raw[i] != '\'' {
					buf.WriteByte(raw[i])
					i++
					continue
				}
				if i+1 < len(raw) && raw[i+1] == '\'' {
					buf.WriteByte('\'')
					i += 2
					continue
				}
				closed = true
				break
			}
			if !closed {
				return nil, fmt.Errorf("unbalanced quote in %q", raw)
			}
		case ' ', '\t', '\n', '\r':
			if parsed {
				parsed = false
				args = append(args, buf.String())
				buf.Reset()
			}
		default:
			parsed = true
			buf.WriteByte(raw[i])
		}
	}
	if parsed {
		args = append(args, buf.String())
	}
	return args, nil
}

// StringList splits an HTCondor comma (or whitespace) separated list, such
// as TransferInput or TransferOutput.
func StringList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
}

// Remaps parses TransferOutputRemaps ("src = dst; src2 = dst2"). A
// backslash escapes the next character, so a name may contain ';' or '='.
func Remaps(s string) map[string]string {
	out := map[string]string{}
	var src, cur strings.Builder
	inDst := false
	flush := func() {
		if inDst {
			a, b := strings.TrimSpace(src.String()), strings.TrimSpace(cur.String())
			if a != "" && b != "" {
				out[a] = b
			}
		}
		src.Reset()
		cur.Reset()
		inDst = false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case c == ';':
			flush()
		case c == '=' && !inDst:
			src.WriteString(cur.String())
			cur.Reset()
			inDst = true
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// Resolve joins p onto iwd unless p is already absolute or is a URL
// (scheme://...), which is returned unchanged.
func Resolve(iwd, p string) string {
	if p == "" || path.IsAbs(p) || IsURL(p) {
		return p
	}
	return path.Join(iwd, p)
}

// IsURL reports whether p looks like scheme://..., as HTCondor's
// IsUrl does: a scheme of letters, digits, '+', '-' or '.', starting with
// a letter, then "://" and at least one more byte.
func IsURL(p string) bool {
	i := strings.Index(p, "://")
	if i <= 0 || len(p) == i+3 {
		return false
	}
	for j := 0; j < i; j++ {
		c := p[j]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case j > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}
	return true
}
