# golang-gahp

Go building blocks for GAHP (Grid ASCII Helper Protocol) servers and clients,
the text protocol HTCondor's gridmanager uses to drive helper processes.

| Package  | What it is |
|----------|------------|
| `wire`   | Argument escaping and line parsing, matching the gridmanager's `escapeGahpString` / `read_argv`. |
| `server` | Generic GAHP server: greeting, `COMMANDS`, `VERSION`, `QUIT`, `RESULTS`, `ASYNC_MODE_ON/OFF`, sync and async command dispatch, the `R` notification. |
| `client` | GAHP client: starts or attaches to a server, handshakes, issues sync and async commands, collects results. |
| `blah`   | The blahp dialect (`BLAH_JOB_SUBMIT`, `BLAH_JOB_STATUS`, `BLAH_JOB_CANCEL`, `BLAH_PING`, ...). Implement `blah.Backend` and serve it with `blah.NewServer` to stand in for `blahpd` behind `grid_resource = batch <lrms>`. |
| `ratelimit` | An `http.RoundTripper` for backends that call a web API: a request rate, a bound on requests in flight, and a pause for every request after a `429` or `503` with `Retry-After`. |
| `blahtest` | Checks a backend runs from its own tests, such as `SubmitIsIdempotent`. |

A minimal batch GAHP:

```go
srv := blah.NewServer(myBackend, blah.Options{})
err := srv.Serve(ctx, os.Stdin, os.Stdout)
```

## Being a good client of the remote service

The gridmanager talks to a GAHP one job at a time, and may repeat a
submit whose reply it lost. These pieces keep that from becoming one
remote call per job per poll, or a second remote job:

- **Repeated submits.** `blah.SubmitKey(ad)` returns the job's key (its
  `JobDirectory`: pool, schedd name, job id and submit time, saved by the
  gridmanager before it submits) and a 40-character hash of it. A backend
  tags its remote jobs with the hash and the full key, and when a live job
  with the same key exists, returns it instead of creating another.
  `blahtest.SubmitIsIdempotent` checks this against the backend's mock.
  `blah.IdentityWarnings` lists settings under which the key can repeat on
  another access point (no `COLLECTOR_HOST`, a loopback one, or
  `GLOBAL_JOB_ID_WITH_TIME = false`); GAHPs log them at startup.
- **Bulk status.** A backend that also implements
  `blah.BulkStatuser` (`StatusMany`) has `BLAH_JOB_STATUS` answered from a
  cache: one `StatusMany` call refreshes every job being polled, at most
  one runs at a time, and refreshes are `Options.StatusMinInterval` (2s)
  apart. An answer younger than `Options.StatusCacheTTL` (30s) is served
  from the cache. Jobs a refresh leaves out, or all of them when it fails,
  fall back to `Status`.
- **Request rate.** `ratelimit.NewTransport` wraps the backend's HTTP
  client. The limits apply per GAHP process, which is per user per schedd:
  they are not a site-wide cap.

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
