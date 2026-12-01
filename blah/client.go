package blah

import (
	"context"
	"fmt"
	"strconv"

	"github.com/PelicanPlatform/classad/classad"

	"github.com/bbockelm/golang-gahp/client"
	"github.com/bbockelm/golang-gahp/wire"
)

// Client issues BLAH commands through a GAHP client, parsing result lines
// with the same argument-count checks the gridmanager applies.
type Client struct {
	*client.Client
}

func result(line []string, want int, cmd string) (int, string, error) {
	if len(line) != want {
		return 0, "", fmt.Errorf("%s: result has %d fields, want %d: %q", cmd, len(line), want, line)
	}
	rc, err := strconv.Atoi(line[0])
	if err != nil {
		return 0, "", fmt.Errorf("%s: bad result code %q", cmd, line[0])
	}
	msg := line[1]
	if msg == wire.Null {
		msg = ""
	}
	return rc, msg, nil
}

func asErr(rc int, msg string) error {
	if rc == 0 {
		return nil
	}
	return &Error{Code: rc, Msg: msg}
}

// Submit sends BLAH_JOB_SUBMIT.
func (c *Client) Submit(ctx context.Context, ad *classad.ClassAd) (string, error) {
	line, err := c.Async(ctx, "BLAH_JOB_SUBMIT", ad.String())
	if err != nil {
		return "", err
	}
	rc, msg, err := result(line, 3, "BLAH_JOB_SUBMIT")
	if err != nil {
		return "", err
	}
	if err := asErr(rc, msg); err != nil {
		return "", err
	}
	return line[2], nil
}

// Status sends BLAH_JOB_STATUS and returns the status ad, with JobStatus
// set from the status field as the gridmanager does.
func (c *Client) Status(ctx context.Context, jobID string) (*classad.ClassAd, error) {
	line, err := c.Async(ctx, "BLAH_JOB_STATUS", jobID)
	if err != nil {
		return nil, err
	}
	rc, msg, err := result(line, 4, "BLAH_JOB_STATUS")
	if err != nil {
		return nil, err
	}
	if err := asErr(rc, msg); err != nil {
		return nil, err
	}
	ad, err := classad.Parse(line[3])
	if err != nil {
		return nil, fmt.Errorf("BLAH_JOB_STATUS: bad ad: %w", err)
	}
	st, err := strconv.Atoi(line[2])
	if err != nil {
		return nil, fmt.Errorf("BLAH_JOB_STATUS: bad status %q", line[2])
	}
	ad.InsertAttr("JobStatus", int64(st))
	return ad, nil
}

func (c *Client) simple(ctx context.Context, cmd string, params ...string) error {
	line, err := c.Async(ctx, cmd, params...)
	if err != nil {
		return err
	}
	rc, msg, err := result(line, 2, cmd)
	if err != nil {
		return err
	}
	return asErr(rc, msg)
}

// Cancel sends BLAH_JOB_CANCEL.
func (c *Client) Cancel(ctx context.Context, jobID string) error {
	return c.simple(ctx, "BLAH_JOB_CANCEL", jobID)
}

// Ping sends BLAH_PING.
func (c *Client) Ping(ctx context.Context, lrms string) error {
	return c.simple(ctx, "BLAH_PING", lrms)
}

// Hold sends BLAH_JOB_HOLD.
func (c *Client) Hold(ctx context.Context, jobID string) error {
	return c.simple(ctx, "BLAH_JOB_HOLD", jobID)
}

// Resume sends BLAH_JOB_RESUME.
func (c *Client) Resume(ctx context.Context, jobID string) error {
	return c.simple(ctx, "BLAH_JOB_RESUME", jobID)
}

// RefreshProxy sends BLAH_JOB_REFRESH_PROXY.
func (c *Client) RefreshProxy(ctx context.Context, jobID, proxyPath string) error {
	return c.simple(ctx, "BLAH_JOB_REFRESH_PROXY", jobID, proxyPath)
}
