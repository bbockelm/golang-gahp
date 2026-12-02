#!/bin/bash
# fakelrms_resume.sh: records its arguments and answers from the control
# directory (see fakelrms_submit.sh).
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/capture/resume"
printf '%s\0' "$@" > "$root/capture/resume/argv"
ctl="$root/ctl"
cat "$ctl/resume.stdout" 2>/dev/null
cat "$ctl/resume.stderr" >&2 2>/dev/null
exit "$(cat "$ctl/resume.rc" 2>/dev/null || echo 0)"
