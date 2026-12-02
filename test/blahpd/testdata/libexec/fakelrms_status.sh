#!/bin/bash
# fakelrms_status.sh: records its arguments and answers from the control
# directory (see fakelrms_submit.sh).
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/capture/status"
printf '%s\0' "$@" > "$root/capture/status/argv"
ctl="$root/ctl"
cat "$ctl/status.stdout" 2>/dev/null
cat "$ctl/status.stderr" >&2 2>/dev/null
exit "$(cat "$ctl/status.rc" 2>/dev/null || echo 0)"
