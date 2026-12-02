package blah

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/PelicanPlatform/classad/classad"
)

// SubmitKey returns the idempotency key of a BLAH_JOB_SUBMIT ad and a
// fixed-length hash of it.
//
// The key is the ad's JobDirectory, which the gridmanager derives from the
// job's sandbox id: home_bl_<first COLLECTOR_HOST>_<schedd name>_<cluster>.<proc>_<submit time>
// (INFNBatchJob::CreateSandboxId). The gridmanager saves the sandbox id in
// the schedd (GridJobId) before it sends the submit, so a submit repeated
// after the gridmanager or the GAHP crashed carries the same key, and keys
// from different schedds and pools differ even when the jobs share one
// remote identity (a GlideinWMS factory).
//
// The hash is the first 20 bytes of the key's SHA-256 in lowercase hex:
// 40 characters, which fit a Kubernetes label value or a tag.
//
// Backend.Submit should use it this way:
//   - store the hash where the remote system can search for it, and the
//     full key beside it;
//   - before creating a job, look for a live remote job with the same hash
//     and, if its stored key equals this one, return that job's id instead
//     of creating another;
//   - never adopt a job that is finished, cancelled or being deleted: on a
//     hold and release the gridmanager cancels the old job, then submits
//     again with the same key.
//
// ok is false when the ad has no JobDirectory (an older gridmanager, or a
// hand-written ad); the backend then cannot detect a repeated submit.
func SubmitKey(ad *classad.ClassAd) (key, hash string, ok bool) {
	key, _ = ad.EvaluateAttrString("JobDirectory")
	if key == "" {
		return "", "", false
	}
	sum := sha256.Sum256([]byte(key))
	return key, hex.EncodeToString(sum[:20]), true
}

// IdentityWarnings reports HTCondor settings under which SubmitKey's key
// may repeat on another access point, so that two access points sharing a
// remote identity could adopt each other's jobs. lookup returns a
// configuration value, macros expanded, and whether it is set. GAHPs log
// these at startup.
func IdentityWarnings(lookup func(name string) (string, bool)) []string {
	var out []string
	ch, ok := lookup("COLLECTOR_HOST")
	first := strings.TrimSpace(ch)
	if i := strings.IndexAny(first, ", \t"); i >= 0 {
		first = first[:i]
	}
	if !ok || first == "" {
		out = append(out, "COLLECTOR_HOST is not set: the gridmanager names remote jobs NoPool_<schedd name>_..., which another access point with the same schedd name repeats")
	} else if isLoopback(first) {
		out = append(out, fmt.Sprintf("COLLECTOR_HOST is %s: remote job names start with it, so another access point with the same schedd name repeats them", first))
	}
	if v, ok := lookup("GLOBAL_JOB_ID_WITH_TIME"); ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "false", "no", "0", "off", "f", "n":
			out = append(out, "GLOBAL_JOB_ID_WITH_TIME is false: remote job names lose the submit time, so a cluster id reused after the job queue is reset repeats an old job's name")
		}
	}
	return out
}

// isLoopback reports whether a COLLECTOR_HOST entry (host, host:port,
// [v6]:port, or a sinful string) names this machine only.
func isLoopback(entry string) bool {
	h := strings.TrimPrefix(entry, "<")
	h = strings.TrimSuffix(h, ">")
	if i := strings.IndexByte(h, '?'); i >= 0 {
		h = h[:i]
	}
	if strings.HasPrefix(h, "[") {
		if i := strings.IndexByte(h, ']'); i >= 0 {
			h = h[1:i]
		}
	} else if strings.Count(h, ":") == 1 {
		h = h[:strings.IndexByte(h, ':')]
	}
	h = strings.ToLower(h)
	return h == "localhost" || strings.HasPrefix(h, "localhost.") || strings.HasPrefix(h, "127.") || h == "::1"
}
