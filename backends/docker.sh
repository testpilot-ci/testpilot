#!/usr/bin/env bash
# Runs one job in a throwaway Linux container.
# Settings are IMAGE, CPUS (2), MEMORY (4g), FIRST_CPU (0), NETWORK (testpilot)
# and DOCKER_ARGS.
set -euo pipefail
: "${IMAGE:?set IMAGE to a runner image, such as testpilot/runner-linux}"

trap 'docker rm -f "$TESTPILOT_NAME" >/dev/null 2>&1 || true' EXIT
trap 'exit 143' TERM INT

# Each slot gets CPUS cores of its own, counting from FIRST_CPU, so that a
# job sees the right count in nproc and slots do not crowd each other. On a
# host with too few cores the slots share them instead.
cpus=${CPUS:-2}
first=$(( ${FIRST_CPU:-0} + TESTPILOT_SLOT * cpus ))
pin=(--cpus "$cpus")
(( first + cpus <= $(nproc) )) && pin=(--cpuset-cpus "$first-$(( first + cpus - 1 ))")

echo "::testpilot:: IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null)"

# shellcheck disable=SC2086
docker run --rm --name "$TESTPILOT_NAME" \
  --network "${NETWORK:-testpilot}" \
  --init "${pin[@]}" --memory "${MEMORY:-4g}" --pids-limit 8192 \
  -e TESTPILOT_JIT ${DOCKER_ARGS:-} "$IMAGE" &
wait $!
