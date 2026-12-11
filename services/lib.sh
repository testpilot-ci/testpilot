# Shared by the service scripts. Each sets header to the lines that carry its
# token, and makes its requests with call.

# call makes a request. The token goes through a file descriptor so that it
# never shows up in ps. A service that has had too many requests answers 429,
# and call then prints the line that tells Testpilot so, with the seconds to
# stay away if Retry-After gives them. Testpilot does the waiting.
call() {
  local head code=0
  # The answer's headers are kept, and its body goes where it would have.
  { head=$(curl -sS --max-time 30 -D /dev/fd/3 -H @<(echo "$header") "$@" 3>&1 >&4) || code=$?; } 4>&1
  if grep -q '^HTTP/[^ ]* 429' <<<"$head"; then
    echo "::testpilot:: WAIT=$(sed -n 's/^[Rr]etry-[Aa]fter: *\([0-9]*\).*/\1/p' <<<"$head" | tail -n 1)" >&2
  fi
  return "$code"
}
