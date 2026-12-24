#!/bin/sh
# Takes this node through the steps of the profile PROFILE when it boots.
#
# It was made by "xcat-tower profile export PROFILE" from the settings of the site. Change it
# there, and make it again. It belongs into /install/postscripts on the management node, and
# its name to the end of the postbootscripts of the nodes or of their osimage.
set -u

out=$(mktemp /run/xcat-tower.XXXXXX) || exit 1
trap 'rm -f "$out"' EXIT
calm=''

# last: what was said last, which is what an error is about as a rule.
last() { grep '[^[:space:]]' "$out" | tail -n 1; }

# wait_once: nodes that boot together do not all come for the same things at once.
wait_once() {
  [ -z "$calm" ] || return 0
  calm=yes
  [ SPREAD -eq 0 ] || sleep "$(($(printf %s "${NODE:-$(uname -n)}" | cksum | cut -d ' ' -f 1) % SPREAD))"
}

# act LINE SECONDS: does something, unless somebody does just now. What it says goes to a
# file: a daemon that it starts could keep a pipe open for as long as it runs.
act() {
  if command -v flock >/dev/null; then
    timeout -k 5 "$2" flock --close -E 124 -w "$2" LOCK sh -c "$1" </dev/null >"$out" 2>&1
  else
    timeout -k 5 "$2" sh -c "$1" </dev/null >"$out" 2>&1
  fi
}

# step NAME SECONDS TIMES CHECK LINE: where the check does not pass, the line is run, at most
# so many times, and the check has to pass after that. A check that does not end says nothing.
step() {
  asking=ASKING tries=0 did='' until=$(($(date +%s) + $2))
  [ "$2" -ge "$asking" ] || asking=$2
  while :; do
    timeout -k 5 "$asking" sh -c "$4" </dev/null >"$out" 2>&1
    code=$?
    case $code in
    0) echo "xcat-tower: $1 passes"; return ;;
    124 | 137) is='its check does not end' ;;
    *) is=$(last); is=${is:-its check ends with $code} ;;
    esac
    late=''
    [ "$(date +%s)" -le "$until" ] || late=yes
    if [ "$code" -ne 124 ] && [ "$code" -ne 137 ] && [ -n "$5" ] && [ "$tries" -lt "$3" ] && { [ "$tries" -eq 0 ] || [ -n "$late" ]; }; then
      wait_once
      act "$5" "$2"
      code=$?
      sed "s|^|xcat-tower: $1: |" "$out"
      tries=$((tries + 1)) did='' until=$(($(date +%s) + $2))
      if [ "$code" -ne 0 ]; then # Nothing will come of that. It is tried again soon.
        did=$(last) until=$(($(date +%s) + REST))
        did=${did:-it ended with $code}
      fi
      continue
    fi
    if [ -n "$late" ]; then
      echo "xcat-tower: $1 has failed: ${did:-$is}" >&2
      exit 1
    fi
    sleep BETWEEN
  done
}

# STEPS
