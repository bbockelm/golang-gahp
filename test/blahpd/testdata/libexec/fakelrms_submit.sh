#!/bin/bash
# fakelrms_submit.sh: a batch-system script for blahpd that records what
# blahpd passed it and answers from the control directory. The option
# string is bls_parse_submit_options' (blah_common_submit_functions.sh), so
# options are read exactly as the real LRMS scripts read them.
root=$(cd "$(dirname "$0")/.." && pwd)
cap="$root/capture/submit"
rm -rf "$cap"
mkdir -p "$cap"
printf '%s\0' "$@" > "$cap/argv"
pwd > "$cap/cwd"

while getopts "a:i:o:e:c:s:v:V:dw:q:n:N:z:h:g:G:M:P:S:r:p:l:x:u:j:T:I:O:R:C:D:m:A:t:" arg; do
	case "$arg" in
	v) envir="$OPTARG" ;;
	V) environment="$OPTARG" ;;
	I) cp "$OPTARG" "$cap/I" ;;
	O) cp "$OPTARG" "$cap/O" ;;
	R) cp "$OPTARG" "$cap/R" ;;
	C) cp "$OPTARG" "$cap/C" ;;
	*) ;;
	esac
done
shift $((OPTIND - 1))

# The real scripts keep "bls_arguments=$*" and write
# "$command $bls_arguments" into the job script, which a shell parses
# again on the worker; eval is that second parse.
bls_arguments=$*
printf '%s' "$bls_arguments" > "$cap/bls_arguments"
( eval "set -- $bls_arguments" && if [ $# -gt 0 ]; then printf '%s\0' "$@"; fi ) > "$cap/job_argv" 2> "$cap/job_argv.err"

# -V: the scripts run eval "env_array=($bls_opt_environment)".
if [ -n "$environment" ]; then
	( eval "env_array=($environment)" && if [ ${#env_array[@]} -gt 0 ]; then printf '%s\0' "${env_array[@]}"; fi ) > "$cap/env_v2" 2> "$cap/env_v2.err"
fi
# -v: the scripts turn it into export lines with this pipeline.
if [ -n "$envir" ]; then
	echo ';'$envir | sed -e 's/;[^=]*;/;/g' -e 's/;[^=]*$//g' | sed -e 's/;\([^=]*\)=\([^;]*\)/;export \1=\"\2\"/g' | awk 'BEGIN { RS = ";" } ; { print $0 }' > "$cap/env_v1"
fi

ctl="$root/ctl"
cat "$ctl/submit.stdout" 2>/dev/null
cat "$ctl/submit.stderr" >&2 2>/dev/null
exit "$(cat "$ctl/submit.rc" 2>/dev/null || echo 0)"
