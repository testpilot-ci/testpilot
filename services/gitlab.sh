#!/usr/bin/env bash
# Gets jobs from GitLab, at gitlab.com or a server of your own. It needs curl
# and jq.
# Settings are SERVICE_URL, SERVICE_TOKEN and SERVICE_SCOPE, which is one of
# groups/ID, projects/ID or instance.
set -euo pipefail
: "${SERVICE_TOKEN:?set SERVICE_TOKEN to a GitLab access token}"
url=${SERVICE_URL:-https://gitlab.com}
url=${url%/}
api=$url/api/v4
scope=${SERVICE_SCOPE:?set SERVICE_SCOPE, such as groups/ID}
case $scope in
  groups/*) owner=(-d runner_type=group_type -d "group_id=${scope#*/}") ;;
  projects/*) owner=(-d runner_type=project_type -d "project_id=${scope#*/}") ;;
  instance) owner=(-d runner_type=instance_type) ;;
  *) echo "SERVICE_SCOPE must be groups/ID, projects/ID or instance" >&2; exit 2 ;;
esac

# The token goes through a file descriptor so that it never shows up in ps.
call() { curl -sS --max-time 30 -H @<(echo "PRIVATE-TOKEN: $SERVICE_TOKEN") "$@"; }
create() { call -f "$api/user/runners" "${owner[@]}" "$@"; }

case ${1:-} in
  start)
    # The guest's start-gitlab takes this line apart.
    create -d run_untagged=false --data-urlencode "description=$TESTPILOT_NAME" --data-urlencode "tag_list=$TESTPILOT_LABELS" |
      jq -er --arg url "$url" '"\(.id) \(.token) \($url)"' ;;
  stop)
    runner=$api/runners/${TESTPILOT_KEY%% *}
    # GitLab would delete a runner in the middle of a job. So pause it, which
    # keeps new jobs away, and give a request already on its way time to land.
    # Whatever the runner says about itself after that stays true.
    status=$(call -o /dev/null -w '%{http_code}' -X PUT -d paused=true "$runner")
    [ "$status" = 404 ] && exit 0
    [ "$status" = 200 ] || { echo "GitLab answered $status" >&2; exit 1; }
    if [ -z "${TESTPILOT_GONE:-}" ]; then
      sleep 3
      state=$(call -f "$runner" | jq -er .job_execution_status)
      [ "$state" = idle ] || { echo "the runner is busy" >&2; exit 1; }
    fi
    call -f -X DELETE "$runner" ;;
  check)
    # Making a runner and deleting it needs no more permission than the rest.
    id=$(create -d paused=true | jq -er .id)
    call -f -X DELETE "$api/runners/$id"
    echo "GitLab lets us manage runners for $scope." ;;
  *) echo "usage: gitlab.sh start|stop|check" >&2; exit 2 ;;
esac
