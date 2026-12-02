#!/bin/bash
# fakelrms_hold.sh: records its arguments and answers from the control
# directory (see fakelrms_submit.sh).
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/capture/hold"
printf '%s\0' "$@" > "$root/capture/hold/argv"
ctl="$root/ctl"
cat "$ctl/hold.stdout" 2>/dev/null
cat "$ctl/hold.stderr" >&2 2>/dev/null
exit "$(cat "$ctl/hold.rc" 2>/dev/null || echo 0)"
