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

The blah dialect's wire output is pinned byte-for-byte against the blahp's
(`blah/blah_test.go`, `TestTranscript`).

## License

Apache License 2.0. See [LICENSE](LICENSE).
