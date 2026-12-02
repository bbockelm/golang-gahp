#!/bin/bash
# fakelrms_cancel.sh: records its arguments and answers from the control
# directory (see fakelrms_submit.sh).
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/capture/cancel"
printf '%s\0' "$@" > "$root/capture/cancel/argv"
ctl="$root/ctl"
cat "$ctl/cancel.stdout" 2>/dev/null
cat "$ctl/cancel.stderr" >&2 2>/dev/null
exit "$(cat "$ctl/cancel.rc" 2>/dev/null || echo 0)"
