#!/bin/bash
# Runs the blahpd differential test (test/blahpd) inside the htcondor/mini
# image, which ships the real blahpd. The test binary is cross-compiled on
# the host, so the image needs no Go. Extra arguments go to the test binary,
# e.g. -test.run TestRandom -test.v. GAHP_BLAHPD_* variables are passed
# through (GAHP_BLAHPD_RANDOM=100000 for a long randomized run).
set -euo pipefail
cd "$(dirname "$0")/../test"
image=${BLAHPD_IMAGE:-htcondor/mini:latest}
arch=$(docker version --format '{{.Server.Arch}}')
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$out/blahpd.test" ./blahpd
envs=()
for v in $(compgen -e | grep '^GAHP_BLAHPD_' || true); do envs+=(-e "$v"); done
docker run --rm -i --entrypoint /bin/bash ${envs[@]+"${envs[@]}"} \
	-v "$PWD/blahpd:/pkg:ro" -v "$out:/bin2:ro" -w /pkg \
	"$image" -c 'exec /bin2/blahpd.test "$@"' blahpd.test "$@"
