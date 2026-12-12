#!/usr/bin/env bash
# Runs one job in a throwaway Linux container.
# Settings are IMAGE, CPUS (4), MEMORY in MB (8192), FIRST_CPU (0), NETWORK
# (testpilot), DOCKER_ARGS, SHARE, a folder that jobs find at /share, and
# KEEP, how many containers with failed jobs to keep.
set -euo pipefail
. "$(dirname "$0")/lib.sh"
: "${IMAGE:?set IMAGE to a runner image, such as testpilot/runner-linux}"
kept=testpilot/kept:$TESTPILOT_NAME

# Each slot has cores of its own, if there are enough.
cpus=${CPUS:-4}
args=(--network "${NETWORK:-testpilot}" --init --memory "${MEMORY:-8192}m" --pids-limit 8192 --log-driver none)
if mine=$(cores "$cpus" "${1:-}"); then args+=(--cpuset-cpus "$mine"); else args+=(--cpus "$cpus"); fi
[ -z "${SHARE:-}" ] || args+=(-v "$SHARE:/share")

# testpilot open wants a shell in a container that was kept.
if [ "${1:-}" = open ]; then
  # shellcheck disable=SC2086
  exec docker run --rm -it "${args[@]}" ${DOCKER_ARGS:-} --entrypoint bash "$kept"
fi

trap 'docker rm -f "$TESTPILOT_NAME" >/dev/null 2>&1 || true' EXIT
trap 'exit 143' TERM INT

# testpilot try runs a command in a new container.
if [ "${1:-}" = try ]; then
  # shellcheck disable=SC2086
  docker run --name "$TESTPILOT_NAME" -i "${args[@]}" ${DOCKER_ARGS:-} --entrypoint sh "$IMAGE" -c "$2" <&0 &
  wait $!
  exit
fi

echo "::testpilot:: IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null)"

# A runner stopped by force leaves its container behind, which could still
# take a job. So a pool's container bears the pool's name and the mark of the
# backend that made it, and when the pool starts, those of this pool whose
# backend is gone are removed. One of testpilot try or open has no mark.
if [ -n "${TESTPILOT_SWEEP:-}" ]; then
  docker ps -a --filter "label=testpilot.pool=$POOL" --format '{{.Names}} {{.Label "testpilot.made"}}' |
    while read -r old made; do
      ! left "$made" || ! docker rm -f "$old" >/dev/null || echo "removed the container $old, which an earlier run of this pool left behind"
    done
fi

# shellcheck disable=SC2086
docker run --name "$TESTPILOT_NAME" --label "testpilot.pool=$POOL" --label "testpilot.made=$(mark)" "${args[@]}" -e TESTPILOT_KEY ${DOCKER_ARGS:-} "$IMAGE" | passing &
rc=0
wait $! || rc=$?
[ "$rc" = 99 ] || exit "$rc"

# The job failed. Keep its container as an image, without the key or the
# mark, and drop the oldest.
if [ "${KEEP:-0}" -gt 0 ]; then
  docker commit --change "LABEL testpilot.pool=$POOL" --change 'LABEL testpilot.made=' --change 'ENV TESTPILOT_KEY=' "$TESTPILOT_NAME" "$kept" >/dev/null
  echo "::testpilot:: KEPT=yes"
  docker images --filter "label=testpilot.pool=$POOL" --format '{{.Repository}}:{{.Tag}}' testpilot/kept |
    tail -n "+$((KEEP + 1))" | while read -r old; do docker rmi "$old" >/dev/null || true; done
fi
