#!/bin/sh
# The runner calls this as a job starts. It saves which job this machine is
# running, for testpilot's run log.
f=${TESTPILOT_JOB_FILE:-/tmp/testpilot-job}
for k in REPOSITORY WORKFLOW JOB RUN_ID RUN_ATTEMPT SHA REF ACTOR EVENT_NAME SERVER_URL; do
  printf '::testpilot:: %s=%s\n' "$k" "$(printenv "GITHUB_$k")"
done > "$f.tmp" && mv "$f.tmp" "$f"
