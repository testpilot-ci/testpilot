#!/usr/bin/env bash
# The setup scripts source this for fetch, which they download with.
#
#   fetch FILE URL...
#
# puts what URL has in FILE, or prints it when FILE is -, only once it is
# whole. A try ends when it cannot connect in 20 seconds or gets less than a
# kB a second for a minute, and the next try takes the next URL when there
# are several of the same file. Only where the caller checks the file's sum
# afterwards, and says so with FETCH_CHECKED=yes, does a try go on from
# where the last stopped, as a file that changed between two tries would
# otherwise be joined from both. Where the caller knows the file's sum, it
# may give it as FETCH_SUM, and a part that has it is taken as whole. A
# fetch that takes over a minute says how it goes once a minute, and no
# file may be over 2 GB. What no other try can mend ends it at once, once
# each URL has been asked, which is an address that is not there, a full
# disk or a file over the most. Else one that has not come in FETCH_MOST
# seconds, 900 unless set, ends the script with a line that says from where
# and how fast it came. A try of a checked file is a third of that at most,
# so that a server that never ends one is left in time to try again. A try
# of one that is not checked starts from nothing, and so is given all the
# time that is left. Of several addresses, no try has more than its share
# of the time.
# A caller that has a fetch of its own keeps it.
[ "$(type -t fetch)" = function ] || fetch() {
  local out=$1 most=${FETCH_MOST:-900} part err said start left limit url
  local try=0 rc=1 pid watch got took host when was now resume= had span
  local bits have none=0 wrong= share
  case $most in
  '' | 0* | *[!0-9]*)
    echo "FETCH_MOST is $most, and must be a whole number of seconds" \
      "above 0" >&2
    return 1
    ;;
  esac
  shift
  local urls=("$@") say=$((most / 15)) pause=$((most / 180))
  [ "$say" -gt 0 ] || say=1
  [ "$say" -le 60 ] || say=60
  [ "$pause" -gt 0 ] || pause=1
  share=$((most / ${#urls[@]}))
  [ "$share" -gt 0 ] || share=1
  [ "${FETCH_CHECKED:-}" != yes ] || resume="-C -"
  # The shell that fetches, which a pipe makes one of its own. Bash 3.2,
  # which macOS has, does not say, and its whole script is taken.
  local me=${BASHPID:-$$}
  part=$(mktemp) err=$(mktemp) said=$(mktemp) start=$(date +%s)
  echo "$start 0" >"$said"
  while left=$((start + most - $(date +%s))) && [ "$left" -gt 0 ]; do
    # A pipe's shell may outlive the script, which bash 3.2 does not tell.
    kill -0 $$ 2>/dev/null || break
    [ "$try" = 0 ] || sleep "$pause"
    url=${urls[try % ${#urls[@]}]} try=$((try + 1)) limit=$((most / 3))
    [ "$limit" -le "$left" ] && [ -n "$resume" ] || limit=$left
    # Of several addresses, none has more than its share of the time, so
    # that one that only drips leaves the next its turn.
    [ "$limit" -le "$share" ] || limit=$share
    [ -n "$resume" ] || : >"$part"
    had=$(($(wc -c <"$part")))
    # $resume is two words or none.
    command curl -fsSL $resume --connect-timeout 20 --speed-limit 1024 --speed-time 60 --max-time "$limit" --max-filesize 2000000000 -o "$part" "$url" 2>"$err" &
    pid=$!
    # The watcher says how the fetch goes, once a minute at most, and ends a
    # try that outlasts its time. It outlives a stop of the script, by a
    # signal to it or to its group, and then ends the try and removes what
    # it had, so that nothing of a fetch is left behind. It ends with its
    # try, or when told by USR1.
    (
      trap '' INT HUP TERM PIPE
      trap 'exit 0' USR1
      t=0
      while :; do
        # A trap runs only once the command it waits on has ended, and wait
        # ends at once for one, so USR1 is heard at once.
        sleep 1 </dev/null >/dev/null 2>&1 &
        wait $! || true
        if ! kill -0 "$me" 2>/dev/null || ! kill -0 $$ 2>/dev/null; then
          kill "$pid" "$me" 2>/dev/null || true
          rm -f "$part" "$err" "$said"
          exit 0
        fi
        kill -0 "$pid" 2>/dev/null || exit 0
        t=$((t + 1))
        read -r when was <"$said" || true
        now=$(date +%s)
        if [ $((now - when)) -ge "$say" ]; then
          got=$(($(wc -c <"$part")))
          # A try that started from nothing has less than was said before.
          [ "$got" -ge "$was" ] || was=0
          echo "fetching $url, $got bytes so far," \
            "at $(((got - was) / (now - when))) bytes a second" >&2 || true
          echo "$now $got" >"$said"
        fi
        [ "$t" -lt $((limit + 5)) ] || kill "$pid" 2>/dev/null || true
      done
    ) &
    watch=$!
    rc=0
    wait "$pid" || rc=$?
    kill -USR1 "$watch" 2>/dev/null || true
    wait "$watch" 2>/dev/null || true
    # A watcher that saw the script stopped has removed the fetch's files.
    [ -e "$said" ] || return 1
    # Where the caller knows the file's sum, as FETCH_SUM in SHA-256 or
    # SHA-1, a part that has it is whole, however its try ended, as a host
    # may end each try badly, even one that handed all of the file. One
    # without it after curl ended well, as a part longer than the file is
    # after a 416, is started from nothing once, and then ends the fetch.
    if [ -n "${FETCH_SUM:-}" ]; then
      bits=256
      [ "${#FETCH_SUM}" != 40 ] || bits=1
      if command -v "sha${bits}sum" >/dev/null; then
        have=$("sha${bits}sum" <"$part")
      elif command -v shasum >/dev/null; then
        have=$(shasum -a "$bits" <"$part")
      else
        echo "fetch was given the sum of $url, and this machine has neither" \
          "sha${bits}sum nor shasum to check it" >&2
        rm -f "$part" "$err" "$said"
        return 1
      fi
      [ "${have%% *}" != "$FETCH_SUM" ] || { rc=0; break; }
      if [ "$rc" = 0 ]; then
        rc=1
        echo "a file without the sum it was given" >"$err"
        [ -z "$wrong" ] || break
        wrong=yes
        : >"$part"
        continue
      fi
    fi
    [ "$rc" != 0 ] || break
    # What no other try can mend ends it now. That is an address curl cannot
    # read, a file it cannot write, one over the most, and an answer of the
    # server's other than that it is busy or failing for now. Each address is
    # asked once first, as another may have what one does not.
    [ "$try" -lt "${#urls[@]}" ] || case $rc in
    2 | 3 | 23 | 63) break ;;
    22) grep -Eq 'error: (408|416|429|5[0-9][0-9])' "$err" || break ;;
    esac
    # Two tries in a row that went on from the middle and gained nothing are
    # followed by one from nothing, whatever the server said, as a server
    # that cannot go on, or has no more after a part that is whole, may
    # answer in any way. One alone keeps the part, as a host that stalled
    # for a try may go on after. Where the sum is known, it settles a whole
    # part, and the part is kept.
    if [ "$(($(wc -c <"$part")))" -gt "$had" ]; then
      none=0
    elif [ "$had" -gt 0 ] && [ -z "${FETCH_SUM:-}" ]; then
      none=$((none + 1))
      [ "$none" -lt 2 ] || { : >"$part"; none=0; }
    fi
    read -r when was <"$said" || true
    now=$(date +%s)
    if [ $((now - when)) -ge "$say" ]; then
      got=$(($(wc -c <"$part")))
      echo "fetching $url, $got bytes so far, and its last try ended with" \
        "$(tail -n 1 "$err" | grep . || echo "no word from curl")" >&2
      echo "$now $got" >"$said"
    fi
  done
  if [ "$rc" = 0 ]; then
    if [ "$out" = - ]; then cat "$part"; else cat "$part" >"$out"; fi
    rm -f "$part" "$err" "$said"
    return 0
  fi
  got=$(($(wc -c <"$part"))) took=$(($(date +%s) - start)) host=${url#*://}
  # It says truly how long it took, in whole seconds as date has them.
  case $took in
  0) span="in under a second" took=1 ;;
  1) span="in a second" ;;
  *) span="in $took seconds" ;;
  esac
  try="$try tries"
  [ "$try" != "1 tries" ] || try="one try"
  echo "$1 could not be fetched $span and $try, as ${host%%/*}" \
    "gave $got bytes of it at $((got / took)) bytes a second. The last try" \
    "ended with $(tail -n 1 "$err" | grep . ||
      echo "no word from curl, as it was stopped")" >&2
  rm -f "$part" "$err" "$said"
  return 1
}
