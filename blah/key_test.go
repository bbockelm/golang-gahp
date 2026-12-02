package blah

import (
	"strings"
	"testing"

	"github.com/PelicanPlatform/classad/classad"
)

func TestSubmitKey(t *testing.T) {
	ad, _ := classad.Parse(`[JobDirectory = "home_bl_cm.example.org_schedd1.example.org_12.0_1796154994"]`)
	key, hash, ok := SubmitKey(ad)
	if !ok || key != "home_bl_cm.example.org_schedd1.example.org_12.0_1796154994" {
		t.Fatalf("key %q ok %v", key, ok)
	}
	if len(hash) != 40 || strings.ToLower(hash) != hash {
		t.Fatalf("hash %q", hash)
	}
	other, _ := classad.Parse(`[JobDirectory = "home_bl_cm.example.org_schedd2.example.org_12.0_1796154994"]`)
	if _, h2, _ := SubmitKey(other); h2 == hash {
		t.Fatal("different schedds gave the same hash")
	}
	if _, h3, _ := SubmitKey(ad); h3 != hash {
		t.Fatal("hash is not stable")
	}
	for _, s := range []string{`[]`, `[JobDirectory = ""]`, `[JobDirectory = 3]`} {
		a, _ := classad.Parse(s)
		if _, _, ok := SubmitKey(a); ok {
			t.Errorf("%s gave a key", s)
		}
	}
}

func TestIdentityWarnings(t *testing.T) {
	cfg := func(kv ...string) func(string) (string, bool) {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(n string) (string, bool) { v, ok := m[n]; return v, ok }
	}
	cases := []struct {
		cfg  func(string) (string, bool)
		want []string
	}{
		{cfg("COLLECTOR_HOST", "cm.example.org:9618"), nil},
		{cfg("COLLECTOR_HOST", "cm1.example.org, localhost"), nil},
		{cfg("COLLECTOR_HOST", "<192.0.2.7:9618?sock=collector>"), nil},
		{cfg(), []string{"COLLECTOR_HOST is not set"}},
		{cfg("COLLECTOR_HOST", " "), []string{"COLLECTOR_HOST is not set"}},
		{cfg("COLLECTOR_HOST", "localhost:9618"), []string{"COLLECTOR_HOST is localhost:9618"}},
		{cfg("COLLECTOR_HOST", "127.0.0.1"), []string{"COLLECTOR_HOST is 127.0.0.1"}},
		{cfg("COLLECTOR_HOST", "[::1]:9618"), []string{"COLLECTOR_HOST is [::1]:9618"}},
		{cfg("COLLECTOR_HOST", "<127.0.0.1:9618?addrs=127.0.0.1-9618>"), []string{"COLLECTOR_HOST is <127.0.0.1"}},
		{cfg("COLLECTOR_HOST", "cm.example.org", "GLOBAL_JOB_ID_WITH_TIME", "False"), []string{"GLOBAL_JOB_ID_WITH_TIME is false"}},
		{cfg("COLLECTOR_HOST", "cm.example.org", "GLOBAL_JOB_ID_WITH_TIME", "true"), nil},
	}
	for i, c := range cases {
		got := IdentityWarnings(c.cfg)
		if len(got) != len(c.want) {
			t.Errorf("case %d: got %q want %q", i, got, c.want)
			continue
		}
		for j := range got {
			if !strings.HasPrefix(got[j], c.want[j]) {
				t.Errorf("case %d: got %q want prefix %q", i, got[j], c.want[j])
			}
		}
	}
}
