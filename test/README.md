# Conformance tests

This is a separate Go module, so golang-gahp's own dependencies stay small. It has two checks, and both need HTCondor. CI installs the HTCondor 25.x Ubuntu package and fails if either check is skipped.

## test/blahpd: differential test against the real blahpd

blahpd runs with a fake batch system. Its `fakelrms_*.sh` scripts record exactly what blahpd passes them, and they also apply the real LRMS scripts' own re-parsing:

- the second shell parse of `bls_arguments`;
- `eval` of `-V`;
- the `-v` export pipeline.

golang-gahp's blah server runs with a Go backend that answers from the same control files. The same request lines go to both servers, and the tests compare:

- **Protocol:** greeting, `VERSION`, `COMMANDS`, `QUIT`, `RESULTS`, async mode and `R` notifications, wrong argument counts, unknown commands, request tokenization, blank lines and bare CRs.
- **Results:** `BLAH_JOB_SUBMIT`, `BLAH_JOB_STATUS`, `BLAH_JOB_CANCEL` and `BLAH_PING`, on success and failure, with hostile text. Results are compared as the gridmanager reads them (`GahpServer::read_argv`); status ads are compared after parsing.
- **Job interpretation:** what blahpd handed the submit script, against what golang-gahp's helpers read from the same ad. This covers Cmd, In, Out, Err, Iwd, Queue, RequestMemory, BatchProject, BatchRuntime, NodeNumber, JobDirectory, ClientJobId, V1 and V2 Arguments, V1 and V2 Environment, TransferInput, TransferOutput and remaps.
- **Randomized:**
  - random text, including CR, LF, tab, backslash, quotes, non-ASCII and invalid UTF-8, goes through a failing script. Each server's reply must equal an exact model of its escaping, and the two must agree wherever no divergence below applies;
  - random Iwd values and input names go into an ad printed by golang classad and parsed by blahpd's C++ parser. Both servers must resolve the same paths.

To run it:

- CI, or any Linux host with `/usr/bin/blahpd`: `cd test && go test ./blahpd`. Set `GAHP_BLAHPD` to use a blahpd at another path.
- Elsewhere, with Docker: `hack/test-blahpd.sh` runs the test binary inside `htcondor/mini`.
- Longer randomized runs: `GAHP_BLAHPD_RANDOM=20000 hack/test-blahpd.sh -test.run TestRandom`. `GAHP_BLAHPD_SEED` replays a logged seed.

### Divergences

These are the deliberate differences from blahpd. Each one is defined in `blahpd/divergences_test.go`, and the test fails if a listed divergence is not demonstrated by some case.

| Id | blahpd | golang-gahp | Why |
|---|---|---|---|
| commands-subset | `COMMANDS` lists 19 commands, including `BLAH_GET_HOSTPORT`, `BLAH_JOB_SEND_PROXY_TO_WORKER_NODE`, `BLAH_SET_GLEXEC_*` and `BLAH_SET_SUDO_*` | Lists only what is implemented. Hold, resume and proxy refresh appear only when the backend provides them | The gridmanager checks `COMMANDS` before each call |
| argcount-literal-r | `E expected\ N\ parameters,\ M\ found\r` ends in a literal backslash-r, which the gridmanager reads as "foundr" | `... found` | blahpd bug (`"\\r"` for `"\r"`) |
| blank-line | An empty line gets `E Unknown command`; a line of only spaces crashes blahpd | Blank lines are ignored | The gridmanager never sends one |
| bare-cr | A CR ends a command | An unescaped CR is dropped | The gridmanager sends CR only in CRLF |
| escaped-backslash-before-space | `a\\ b` is one argument, `a\ b` | Two arguments, `a\` and `b`, as `escapeGahpString` meant | blahpd bug |
| unescaped-backslash-in-replies | Backslashes in messages and status ads are sent unescaped. The gridmanager drops them, and a status ad with a quote in a string no longer parses, so its HoldReason is lost | Escaped | blahpd bug |
| newline-in-message | An inner newline in a message becomes `-` | Becomes a space | Readability. Both drop CRs and a final newline, and turn tabs into spaces |
| job-id-unescaped | A submitted job id, and a bad job id in a cancel error, are sent unescaped. A space in one changes the argument count, which the gridmanager ASSERTs on | Escaped | blahpd bug |
| unquoted-options | Iwd, In, Out, Err, Queue and similar values go unquoted through `wordexp(3)`. A space in one ends option parsing | Values arrive intact | blahpd bug |
| wordexp-expansion | `$VAR` in Arguments or Environment is expanded on the submit host; `$(...)` fails the submit | Passed literally | HTCondor semantics |
| v2-whitespace | V2 Arguments split at each single space: a run of spaces gives empty arguments, and a tab does not separate | Split as HTCondor's `split_args` splits them | HTCondor semantics |
| metachar-escaping | `& ( )` reach the job with a backslash in front | Passed as written | blahpd bug |
| v1-shell-parse | V1 Args are word-split by the job's shell, which honours quotes | Split on whitespace only | HTCondor V1 has no quoting |
| url-inputs | A URL in TransferInput is prefixed with Iwd | `blah.Resolve` leaves it alone | The blahp has no URL support |

## test/condor: the real condor_gridmanager

`testgahp` is golang-gahp's blah server with a backend that plays back a scripted scenario for each job. A miniature pool, from golang-htcondor's harness, routes `grid_resource = batch scripted` to it. Each hostile string is used twice: once as a submit error and once as a status `HoldReason`. The strings cover:

- spaces, including leading and trailing;
- quotes, backslashes and tabs;
- CR and LF;
- non-ASCII and invalid UTF-8;
- 5,000-byte ASCII and multi-byte text;
- `NULL`, the empty string and `$(...)`.

The test checks that the job's `HoldReason`, `HoldReasonCode` and `HoldReasonSubCode`, `ExitCode`, `ExitBySignal`, `ExitSignal`, `ExitReason` and its user-log termination events are exactly what the backend reported, adjusted only as documented in `blah.go`. It also fails if the gridmanager log shows any GAHP protocol complaint.

To run it: `cd test && go test ./condor`, with HTCondor's `bin` and `sbin` directories on `PATH`.
