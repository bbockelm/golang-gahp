# golang-gahp

Go building blocks for GAHP (Grid ASCII Helper Protocol) servers and clients,
the text protocol HTCondor's gridmanager uses to drive helper processes.

| Package  | What it is |
|----------|------------|
| `wire`   | Argument escaping and line parsing, matching the gridmanager's `escapeGahpString` / `read_argv`. |
| `server` | Generic GAHP server: greeting, `COMMANDS`, `VERSION`, `QUIT`, `RESULTS`, `ASYNC_MODE_ON/OFF`, sync and async command dispatch, the `R` notification. |
| `client` | GAHP client: starts or attaches to a server, handshakes, issues sync and async commands, collects results. |
| `blah`   | The blahp dialect (`BLAH_JOB_SUBMIT`, `BLAH_JOB_STATUS`, `BLAH_JOB_CANCEL`, `BLAH_PING`, ...). Implement `blah.Backend` and serve it with `blah.NewServer` to stand in for `blahpd` behind `grid_resource = batch <lrms>`. |

A minimal batch GAHP:

```go
srv := blah.NewServer(myBackend, blah.Options{})
err := srv.Serve(ctx, os.Stdin, os.Stdout)
```

## Conformance

The blah dialect is checked against the real thing, in a separate module
under [`test/`](test/README.md):

- `test/blahpd` runs the stock `blahpd` and golang-gahp side by side over a
  fake batch system and compares their replies and their reading of job
  ads, including randomized cases; the deliberate differences (mostly
  blahpd bugs) are listed there.
- `test/condor` runs golang-gahp under the real `condor_gridmanager` and
  checks that hostile hold reasons, exit codes and signals reach the job
  exactly.

CI runs both against the HTCondor 25.x packages and fails if either is
skipped. Locally, `hack/test-blahpd.sh` runs the first in the
`htcondor/mini` image.

## License

Apache License 2.0. See [LICENSE](LICENSE).
