#!/usr/bin/env bash
# Runs one job in a throwaway Linux container.
# Settings are IMAGE, CPUS (2), MEMORY (4g), FIRST_CPU (0), NETWORK (testpilot)
# and DOCKER_ARGS.
set -euo pipefail
: "${IMAGE:?set IMAGE to a runner image, such as testpilot/runner-linux}"

trap 'docker rm -f "$TESTPILOT_NAME" >/dev/null 2>&1 || true' EXIT
trap 'exit 143' TERM INT

# Each slot gets CPUS cores of its own, so that a job sees the right count in
# nproc and slots do not crowd each other. They come in order from the cores
# Testpilot may run on, starting at FIRST_CPU, and may have gaps in their
# numbers. On a host with too few cores the slots share them instead.
cpus=${CPUS:-2}
allowed=()
for range in $(taskset -cp $$ | sed 's/.*: //; s/,/ /g'); do
  for cpu in $(seq "${range%-*}" "${range#*-}"); do
    if (( cpu >= ${FIRST_CPU:-0} )); then allowed+=("$cpu"); fi
  done
done
mine=("${allowed[@]:TESTPILOT_SLOT * cpus:cpus}")
pin=(--cpus "$cpus")
(( ${#mine[@]} == cpus )) && pin=(--cpuset-cpus "$(IFS=,; echo "${mine[*]}")")

echo "::testpilot:: IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null)"

# shellcheck disable=SC2086
docker run --rm --name "$TESTPILOT_NAME" \
  --network "${NETWORK:-testpilot}" \
  --init "${pin[@]}" --memory "${MEMORY:-4g}" --pids-limit 8192 \
  -e TESTPILOT_KEY ${DOCKER_ARGS:-} "$IMAGE" &
wait $!
