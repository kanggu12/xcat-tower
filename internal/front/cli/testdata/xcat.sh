#!/bin/sh
# An xCAT for tests, made of files: every one of its commands is a link to this script.
#
#   osimages/NAME  attribute=value, a line for each
#   nodes/NAME     the same
#   tables/NAME    as tabdump writes it
#   say/COMMAND    is run first, when it is there: a test can have a command fail or wait
#   log            what has changed anything
set -eu
command=${0##*/}
at=${XCATROOT:?}
! [ -e "$at/say/$command" ] || . "$at/say/$command"

# show TYPE NAME ATTRIBUTES: what lsdef writes about one object.
show() {
  printf 'Object name: %s\n' "$2"
  if [ -z "$3" ]; then sed 's/^/    /' "$at/$1/$2"; return; fi
  for a in $(printf '%s\n' "$3" | tr , '\n' | sort); do
    printf '    %s=%s\n' "$a" "$(sed -n "s|^$a=||p" "$at/$1/$2")"
  done
}

case $command in
lsdef)
  kind=osimages
  [ "$2" = osimage ] || kind=nodes
  if [ "$4" = -o ]; then
    [ -e "$at/$kind/$5" ] || { echo "Error: Could not find an object named '$5' of type 'osimage'." >&2; exit 1; }
    show "$kind" "$5" ""
    exit
  fi
  for f in "$at/$kind"/*; do show "$kind" "${f##*/}" "$5"; done ;;
nodels) if [ $# -gt 0 ]; then echo "$1"; else ls "$at/nodes"; fi ;;
tabdump) cat "$at/tables/$1" ;;
lsxcatd) echo "Version 2.20.1 (git commit x, built y)" ;;
xdsh)
  for n in $(echo "$1" | tr , ' '); do echo "$n: ssh: connect to host $n port 22: No route to host" >&2; done
  exit 1 ;;
rpower) for n in $(echo "$1" | tr , ' '); do echo "$n: off"; done ;;
rmimage)
  dir=$(sed -n 's/^rootimgdir=//p' "$at/osimages/$1")
  echo "rmimage $1" >> "$at/log"
  echo "Removing directory $dir/rootimg"
  rm -r "${dir:?}/rootimg" "${dir:?}/kernel" "$dir"/rootimg.* ;;
rmdef)
  echo "rmdef $4" >> "$at/log"
  rm "$at/osimages/${4:?}" ;;
*) echo "$command: not in this xCAT" >&2; exit 127 ;;
esac
