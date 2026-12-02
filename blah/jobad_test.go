package blah

import (
	"reflect"
	"testing"

	"github.com/PelicanPlatform/classad/classad"
)

func TestArguments(t *testing.T) {
	ad, _ := classad.Parse(`[Arguments = "a 'b c' 'it''s'"; Args = "ignored"]`)
	got, err := Arguments(ad)
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b c", "it's"}) {
		t.Fatalf("%q %v", got, err)
	}
	ad = classad.New()
	ad.InsertAttrString("Args", "x  y\u00a0z")
	got, _ = Arguments(ad)
	if !reflect.DeepEqual(got, []string{"x", "y\u00a0z"}) {
		t.Fatalf("%q", got)
	}
	ad, _ = classad.Parse(`[Arguments = "'open"]`)
	if _, err := Arguments(ad); err == nil {
		t.Fatal("want error")
	}
}

func TestEnvironment(t *testing.T) {
	ad, _ := classad.Parse(`[Environment = "A=1 B='two words' C="]`)
	got, err := Environment(ad)
	want := []EnvVar{{"A", "1"}, {"B", "two words"}, {"C", ""}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%q %v", got, err)
	}
	ad, _ = classad.Parse(`[Env = "A=1;B=2"]`)
	got, _ = Environment(ad)
	if !reflect.DeepEqual(got, []EnvVar{{"A", "1"}, {"B", "2"}}) {
		t.Fatalf("%q", got)
	}
	ad, _ = classad.Parse(`[Env = "A=1|B=2"; EnvDelim = "|"]`)
	got, _ = Environment(ad)
	if !reflect.DeepEqual(got, []EnvVar{{"A", "1"}, {"B", "2"}}) {
		t.Fatalf("%q", got)
	}
}

func TestRemaps(t *testing.T) {
	got := Remaps(`out.txt = results/out.txt; a\;b=c ;bad; x\=y = z`)
	want := map[string]string{"out.txt": "results/out.txt", "a;b": "c", "x=y": "z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestStringList(t *testing.T) {
	if got := StringList("a, b,c  d"); !reflect.DeepEqual(got, []string{"a", "b", "c", "d"}) {
		t.Fatalf("%q", got)
	}
}

func TestResolveLeavesURLs(t *testing.T) {
	for p, want := range map[string]string{
		"a/b":                   "/iwd/a/b",
		"/abs":                  "/abs",
		"https://example.org/x": "https://example.org/x",
		"osdf:///ospool/ap40/x": "osdf:///ospool/ap40/x",
		"chtc+https://h/x":      "chtc+https://h/x",
		"1http://h/x":           "/iwd/1http:/h/x", // a scheme starts with a letter
		"http://":               "/iwd/http:",      // nothing after ://
		"dir/with://inside":     "/iwd/dir/with:/inside",
	} {
		if got := Resolve("/iwd", p); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", p, got, want)
		}
	}
}

// V1 Env as Env::MergeFromV1Raw reads it: entries end at the delimiter or
// a newline, and only leading whitespace is stripped.
func TestEnvironmentV1(t *testing.T) {
	ad, err := classad.Parse(`[ Env = " A=1 ;B=x y\nC=3;;D=" ]`)
	if err != nil {
		t.Fatal(err)
	}
	env, err := Environment(ad)
	if err != nil {
		t.Fatal(err)
	}
	want := []EnvVar{{"A", "1 "}, {"B", "x y"}, {"C", "3"}, {"D", ""}}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("got %q, want %q", env, want)
	}
}
