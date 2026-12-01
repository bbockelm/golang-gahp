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
		return strings.Fields(raw), nil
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
		for _, t := range strings.Split(raw, delim[:1]) {
			if t = strings.TrimSpace(t); t != "" {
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
// backslash escapes the next character, as in HTCondor's remap syntax.
func Remaps(s string) map[string]string {
	out := map[string]string{}
	var entries []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case c == ';':
			entries = append(entries, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	entries = append(entries, cur.String())
	for _, e := range entries {
		src, dst, ok := strings.Cut(e, "=")
		src, dst = strings.TrimSpace(src), strings.TrimSpace(dst)
		if ok && src != "" && dst != "" {
			out[src] = dst
		}
	}
	return out
}

// Resolve joins p onto iwd unless p is already absolute.
func Resolve(iwd, p string) string {
	if p == "" || path.IsAbs(p) {
		return p
	}
	return path.Join(iwd, p)
}
