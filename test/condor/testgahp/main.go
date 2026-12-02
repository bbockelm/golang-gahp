// Command testgahp is a blah-dialect GAHP for tests: golang-gahp's blah
// server with a backend that plays back scripted answers. The script is
// the JSON file <executable>.json, a map from scenario name to Scenario;
// a job picks its scenario with +remote_Scenario = "<name>".
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/blah"
)

// Status is one BLAH_JOB_STATUS answer. Byte slices carry text that need
// not be valid UTF-8; they are not omitempty, so that nil (no attribute)
// and empty ("") stay distinct.
type Status struct {
	JobStatus         int
	HoldReason        []byte // nil: no attribute; empty: ""
	HoldReasonCode    int    `json:",omitempty"`
	HoldReasonSubCode int    `json:",omitempty"`
	ExitCode          *int   `json:",omitempty"`
	ExitBySignal      *bool  `json:",omitempty"`
	ExitSignal        *int   `json:",omitempty"`
	ExitReason        []byte
}

// Scenario scripts one job: a submit error, or a sequence of statuses (the
// last one repeats).
type Scenario struct {
	SubmitFails   bool `json:",omitempty"`
	SubmitErr     []byte
	SubmitErrCode int `json:",omitempty"`
	Statuses      []Status
}

type backend struct {
	scenarios map[string]Scenario
	mu        sync.Mutex
	calls     map[string]int
	n         int
}

func (b *backend) Submit(ctx context.Context, ad *classad.ClassAd) (string, error) {
	name, _ := ad.EvaluateAttrString("Scenario")
	sc, ok := b.scenarios[name]
	if !ok {
		return "", fmt.Errorf("no scenario %q", name)
	}
	if sc.SubmitFails {
		return "", blah.Errorf(sc.SubmitErrCode, "%s", sc.SubmitErr)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	return fmt.Sprintf("scripted/%s/%d", name, b.n), nil
}

func (b *backend) Status(ctx context.Context, id string) (*classad.ClassAd, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return nil, blah.Errorf(2, "Malformed jobId %s", id)
	}
	sc := b.scenarios[parts[1]]
	b.mu.Lock()
	i := b.calls[id]
	b.calls[id]++
	b.mu.Unlock()
	if i >= len(sc.Statuses) {
		i = len(sc.Statuses) - 1
	}
	st := sc.Statuses[i]
	ad := classad.New()
	ad.InsertAttrString("BatchJobId", parts[2])
	ad.InsertAttr("JobStatus", int64(st.JobStatus))
	if st.HoldReason != nil {
		ad.InsertAttrString("HoldReason", string(st.HoldReason))
	}
	if st.HoldReasonCode != 0 {
		ad.InsertAttr("HoldReasonCode", int64(st.HoldReasonCode))
		ad.InsertAttr("HoldReasonSubCode", int64(st.HoldReasonSubCode))
	}
	if st.ExitCode != nil {
		ad.InsertAttr("ExitCode", int64(*st.ExitCode))
	}
	if st.ExitBySignal != nil {
		ad.InsertAttrBool("ExitBySignal", *st.ExitBySignal)
	}
	if st.ExitSignal != nil {
		ad.InsertAttr("ExitSignal", int64(*st.ExitSignal))
	}
	if st.ExitReason != nil {
		ad.InsertAttrString("ExitReason", string(st.ExitReason))
	}
	return ad, nil
}

func (b *backend) Cancel(ctx context.Context, id string) error { return nil }
func (b *backend) Ping(ctx context.Context, lrms string) error { return nil }

func main() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data, err := os.ReadFile(exe + ".json")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	b := &backend{calls: map[string]int{}}
	if err := json.Unmarshal(data, &b.scenarios); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	err = blah.NewServer(b, blah.Options{Logger: log}).Serve(context.Background(), os.Stdin, os.Stdout)
	if err != nil && err.Error() != "gahp: quit" {
		log.Warn("serve", "err", err)
	}
}
