#!/bin/bash
# fakelrms_ping.sh: records its arguments and answers from the control
# directory (see fakelrms_submit.sh).
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/capture/ping"
printf '%s\0' "$@" > "$root/capture/ping/argv"
ctl="$root/ctl"
cat "$ctl/ping.stdout" 2>/dev/null
cat "$ctl/ping.stderr" >&2 2>/dev/null
exit "$(cat "$ctl/ping.rc" 2>/dev/null || echo 0)"
