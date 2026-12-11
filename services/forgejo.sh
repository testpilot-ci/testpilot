#!/usr/bin/env bash
# Gets jobs from Forgejo 15 or later, such as Codeberg. It needs curl and jq.
# Settings are SERVICE_URL, SERVICE_TOKEN and SERVICE_SCOPE, which is one of
# orgs/NAME, repos/OWNER/REPO, user or admin.
set -euo pipefail
: "${SERVICE_TOKEN:?set SERVICE_TOKEN to a Forgejo access token}"
url=${SERVICE_URL:?set SERVICE_URL to the address of Forgejo}
url=${url%/}
runners=$url/api/v1/${SERVICE_SCOPE:?set SERVICE_SCOPE, such as orgs/NAME}/actions/runners

header="Authorization: token $SERVICE_TOKEN"$'\n'"Content-Type: application/json"
. "$(dirname "$0")/lib.sh"

case ${1:-} in
  start)
    # The guest's start-forgejo takes this line apart.
    call -f "$runners" -d "$(jq -n --arg name "$TESTPILOT_NAME" '{name: $name, ephemeral: true}')" |
      jq -er --arg url "$url" --arg labels "${TESTPILOT_LABELS//,/ }" '"\(.id) \(.uuid) \(.token) \($url) \($labels)"' ;;
  stop)
    # Forgejo would delete a runner in the middle of a job, so ask first.
    runner=$runners/${TESTPILOT_KEY%% *}
    out=$(call -w '\n%{http_code}' "$runner")
    status=${out##*$'\n'}
    [ "$status" = 404 ] && exit 0
    [ "$status" = 200 ] || { echo "Forgejo answered $status" >&2; exit 1; }
    if [ -z "${TESTPILOT_GONE:-}" ] && jq -e '.status == "active"' <<<"${out%$'\n'*}" >/dev/null; then echo "the runner is busy" >&2; exit 1; fi
    call -f -X DELETE "$runner" ;;
  check)
    status=$(call -o /dev/null -w '%{http_code}' "$runners")
    # Forgejo says not found for a wrong name, and for Actions turned off.
    [ "$status" != 404 ] || { echo "Forgejo has no runners for $SERVICE_SCOPE. Check the name, and that Actions is turned on there" >&2; exit 1; }
    [ "$status" = 200 ] || { echo "Forgejo answered $status" >&2; exit 1; }
    echo "Forgejo lets us manage runners for $SERVICE_SCOPE." ;;
  *) echo "usage: forgejo.sh start|stop|check" >&2; exit 2 ;;
esac
