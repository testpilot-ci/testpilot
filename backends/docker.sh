#!/usr/bin/env bash
# Runs one job in a throwaway Linux container.
# Settings are IMAGE, CPUS (2), MEMORY (4g), FIRST_CPU (0), NETWORK (testpilot),
# DOCKER_ARGS, and SHARE, a folder that jobs find at /share.
set -euo pipefail
. "$(dirname "$0")/lib.sh"
: "${IMAGE:?set IMAGE to a runner image, such as testpilot/runner-linux}"

trap 'docker rm -f "$TESTPILOT_NAME" >/dev/null 2>&1 || true' EXIT
trap 'exit 143' TERM INT

# Each slot has cores of its own, or shares them all if there are too few.
cpus=${CPUS:-2}
args=(--cpus "$cpus")
mine=$(cores "$cpus") && args=(--cpuset-cpus "$mine")
[ -z "${SHARE:-}" ] || args+=(-v "$SHARE:/share")

echo "::testpilot:: IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null)"

# shellcheck disable=SC2086
docker run --rm --name "$TESTPILOT_NAME" \
  --network "${NETWORK:-testpilot}" \
  --init "${args[@]}" --memory "${MEMORY:-4g}" --pids-limit 8192 \
  -e TESTPILOT_KEY ${DOCKER_ARGS:-} "$IMAGE" &
wait $!
