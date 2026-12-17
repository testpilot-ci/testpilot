#!/usr/bin/env bash
# Gets jobs from Bitbucket Cloud. It needs curl and jq.
# Settings are SERVICE_TOKEN, an API token of an Atlassian account, and
# SERVICE_SCOPE, which is workspaces/NAME or repositories/WORKSPACE/REPO.
set -euo pipefail
: "${SERVICE_TOKEN:?set SERVICE_TOKEN to an API token of an Atlassian account}"
url=${SERVICE_URL:-https://api.bitbucket.org}
scope=${SERVICE_SCOPE:?set SERVICE_SCOPE, such as workspaces/NAME}
[[ $scope =~ ^(workspaces|repositories/[A-Za-z0-9_.-]+)/[A-Za-z0-9_.-]+$ ]] ||
  { echo "SERVICE_SCOPE must be workspaces/NAME or repositories/WORKSPACE/REPO" >&2; exit 2; }
api=${url%/}/2.0/$scope
runners=$api/pipelines-config/runners
header="Authorization: Bearer $SERVICE_TOKEN"$'\n'"Content-Type: application/json"
. "$(dirname "$0")/lib.sh"

# ask makes a request and prints the answer. An answer that is an error
# fails, with 4 if what was asked for is not there, and says why.
ask() {
  local out status
  out=$(call -w '\n%{http_code}' "$@") || return
  status=${out##*$'\n'} out=${out%$'\n'*}
  case $status in 2??) printf '%s\n' "$out"; return ;; esac
  echo "Bitbucket answered $status. $(jq -r '[.error.message // .message // empty, (.error.detail.required // empty | "The token needs " + join(" and ") + ".")] | join(" ")' <<<"$out" 2>/dev/null)" >&2
  [ "$status" != 404 ] || return 4
  return 1
}

# named prints the ID and the name of each runner whose name is $1 and then
# what matches $2. It reads 1,000 runners at most, ten times what Atlassian
# says a workspace supports.
named() {
  local page found
  for page in {1..10}; do
    found=$(ask "$runners?pagelen=100&page=$page" | jq -er --arg start "$1" --arg rest "$2" \
      '.values | length, (.[] | select((.name | startswith($start)) and (.name[($start | length):] | test($rest))) | "\(.uuid[1:-1]) \(.name)")') || return
    tail -n +2 <<<"$found"
    [ "$(head -n 1 <<<"$found")" = 100 ] || break
  done
}

# away keeps new steps from the runner in TESTPILOT_KEY, and the step it has
# goes on. Only a runner's labels do that. So it is left with the label of
# another kind of runner, which no step for a machine of ours asks for.
away() { ask -X PUT "$runners/%7B${TESTPILOT_KEY%% *}%7D" -d "$(jq -n --arg name "$TESTPILOT_NAME" '{name: $name, labels: ["linux.arm64"]}')" >/dev/null; }

case ${1:-} in
  start)
    # Bitbucket takes lowercase letters, digits and dots in a label, and ten
    # labels of our own. It adds self.hosted, and keeps the ones that start
    # like linux for itself, so linux.shell, its name for a runner without
    # Docker, stands in for them.
    labels=$(jq -cn --arg labels "$TESTPILOT_LABELS" '[$labels | ascii_downcase | splits(",") | gsub("[^a-z0-9]+"; ".") |
      ltrimstr(".") | rtrimstr(".") | select(test("^($|self\\.hosted$|linux|macos|windows|bitbucket|atlassian)") | not)] | unique')
    [ "$(jq length <<<"$labels")" -le 10 ] || { echo "Bitbucket takes ten labels of your own, and these are more. $labels" >&2; exit 2; }
    # The runner must be told the IDs of the workspace and the repository,
    # which never change. And a slot may have left runners behind, when its
    # host went down or a delete failed. Their keys still work, and Bitbucket
    # goes on giving steps to one it last saw online. A slot holds no runner
    # when it starts one, so any with its name, which ends in the slot's
    # number and a few letters of chance, is such a leftover. Both are seen
    # to once each time the pool starts, and the IDs are kept.
    memo=${TMPDIR:-/tmp}/testpilot-bitbucket-${TESTPILOT_NAME%-*}
    pool="$PPID $(ps -o lstart= -p "$PPID")"
    # macOS's ps ends its line with spaces, which read would leave out.
    { [ -O "$memo" ] && { IFS= read -r was; read -r ids; } <"$memo"; } || was=
    if [ "$was" != "$pool" ]; then
      ids=$(ask "$api" | jq -er '[.workspace.uuid, .uuid] | map(values | .[1:-1]) | join(" ") | select(. != "")')
      left=$(named "${TESTPILOT_NAME%-*}-" '^[a-z0-9]+$')
      while read -r id _; do
        [ -z "$id" ] || ask -X DELETE "$runners/%7B$id%7D" >/dev/null || [ $? = 4 ]
      done <<<"$left"
      printf '%s\n' "$pool" "$ids" >"$memo"
    fi
    kind=linux.shell
    # A pool whose LABELS has windows or macos has Bitbucket's runner of that
    # system, whose label is Bitbucket's own, and so has one of start-bitbucket.ps1.
    case ",$(tr 'A-Z ' 'a-z,' <<<"${LABELS:-}")," in *,windows,*) kind=windows ;; *,macos,*) kind=macos ;; esac
    case ${GUEST_CMD:-} in *start-bitbucket.ps1*) kind=windows ;; esac
    # The guest's start-bitbucket takes this line apart.
    ask "$runners" -d "$(jq -n --arg name "$TESTPILOT_NAME" --arg kind "$kind" --argjson labels "$labels" '{name: $name, labels: ([$kind] + $labels)}')" |
      jq -er --arg ids "$ids" '[.uuid[1:-1], .oauth_client.id, .oauth_client.secret, $ids] | select(all(. != null and . != "")) | join(" ")' ;;
  stop)
    runner=$runners/%7B${TESTPILOT_KEY%% *}%7D
    if [ -z "${TESTPILOT_GONE:-}" ]; then
      # Bitbucket would delete a runner in the middle of a step, and the step
      # would never end. So steps are kept from it first, and then it is
      # asked what it is doing.
      away || { [ $? = 4 ] && exit 0; exit 1; }
      ask "$runner" | jq -e '.state | has("status") and (has("step") | not)' >/dev/null ||
        { echo "the runner is busy, or Bitbucket did not say that it is idle" >&2; exit 1; }
    fi
    ask -X DELETE "$runner" >/dev/null || [ $? = 4 ] ;;
  check)
    # Making a runner and deleting it needs no more permission than the rest.
    ask "$api" >/dev/null
    id=$(ask "$runners" -d '{"name": "testpilot-check", "labels": ["linux.shell"]}' | jq -er '.uuid[1:-1]')
    ask -X DELETE "$runners/%7B$id%7D" >/dev/null
    echo "Bitbucket lets us manage runners for $scope." ;;
  left)
    names=$(named "$TESTPILOT_HOST." '^[^.]+-[0-9]+-[a-z0-9]+$' | cut -d' ' -f2-)
    [ -n "$names" ] || exit 0
    printf '%s\n' "Bitbucket still lists these runners with this host's name, and their keys still work." \
      "Delete them under Runners, in the Pipelines settings of $scope." "$(head -n 20 <<<"$names")"
    n=$(wc -l <<<"$names")
    [ "$n" -le 20 ] || echo "and $((n - 20)) more" ;;
  # Bitbucket fails a step when no runner with its labels is online.
  online) ;;
  pause) away ;;
  *) echo "usage: bitbucket.sh start|stop|check|left|online|pause" >&2; exit 2 ;;
esac
