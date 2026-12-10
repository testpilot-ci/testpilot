#!/usr/bin/env bash
# Gets jobs from any service that answers three web requests, described in
# testpilot help services. It needs curl.
# Settings are SERVICE_URL and SERVICE_TOKEN.
set -euo pipefail
url=${SERVICE_URL:?set SERVICE_URL to the address of the service}
url=${url%/}/runners

# The token goes through a file descriptor so that it never shows up in ps.
call() { curl -sS --max-time 30 -H @<(echo "Authorization: Bearer ${SERVICE_TOKEN:-}") "$@"; }

case ${1:-} in
  start) call -f --data-urlencode "name=$TESTPILOT_NAME" --data-urlencode "labels=$TESTPILOT_LABELS" "$url" ;;
  stop)
    status=$(call -o /dev/null -w '%{http_code}' -X DELETE "$url/$TESTPILOT_NAME")
    case $status in 2??|404) ;; *) echo "the service answered $status" >&2; exit 1 ;; esac ;;
  check) call -f -o /dev/null "$url"; echo "The service at $url answers." ;;
  *) echo "usage: http.sh start|stop|check" >&2; exit 2 ;;
esac
