#!/bin/sh
# An xCAT for tests, made of files: every one of its commands is a link to this script.
#
#   osimages/NAME  attribute=value, a line for each
#   nodes/NAME     the same
#   tables/NAME    as tabdump writes it
#   run/NODE       what a node runs: image, boot and since. Without it, the node is off
#   hung/NODE      it is on, and does not answer
#   slurm/NODE     its state in Slurm, and the reason in a second line
#   jobs           as squeue writes it
#   say/COMMAND    is run first, when it is there: a test can have a command fail or wait
#   log            what has changed anything
set -eu
command=${0##*/}
at=${XCATROOT:-${0%/*}/..} # Slurm's commands are not told where xCAT is.
! [ -e "$at/say/$command" ] || . "$at/say/$command"

# show TYPE NAME ATTRIBUTES: what lsdef writes about one object.
show() {
  printf 'Object name: %s\n' "$2"
  if [ -z "$3" ]; then sed 's/^/    /' "$at/$1/$2"; return; fi
  for a in $(printf '%s\n' "$3" | tr , '\n' | sort); do
    printf '    %s=%s\n' "$a" "$(sed -n "s|^$a=||p" "$at/$1/$2")"
  done
}

# each NODES: the nodes of a noderange, which has commas and nothing else here.
each() { printf '%s\n' "$1" | tr , '\n'; }

# set_to FILE NAME VALUE: writes an attribute, over the one from before.
set_to() {
  { sed "/^$2=/d" "$at/$1"; echo "$2=$3"; } > "$at/$1.new.$$"
  mv "$at/$1.new.$$" "$at/$1"
}

# start NODE: it boots what its boot file says.
start() {
  image=$(sed -n 's|^imgfetch -n kernel .*/osimage/\(.*\)/kernel$|\1|p' "$at/../tftpboot/xcat/xnba/nodes/$1")
  printf 'image=%s\nboot=%s\nsince=%s\n' "$image" "$(cat /proc/sys/kernel/random/uuid)" "$(date +%s)" > "$at/run/$1"
  # Slurm has a node that restarts while it is drained as down, too, and for the same reason.
  ! [ -e "$at/slurm/$1" ] || sed -i 's/^IDLE+DRAIN$/DOWN+DRAIN/' "$at/slurm/$1"
  set_to "nodes/$1" status booted
  # No node starts twice within a second, as it can here. xCAT would say the same time then.
  now=$(date '+%m-%d-%Y %H:%M:%S')
  ! grep -qxF "statustime=$now" "$at/nodes/$1" || now=$(date -d '+1 second' '+%m-%d-%Y %H:%M:%S')
  set_to "nodes/$1" statustime "$now"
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
  if [ -n "${6:-}" ]; then
    for n in $(each "${7:-$6}"); do show "$kind" "$n" "$5"; done
    exit
  fi
  for f in "$at/$kind"/*; do show "$kind" "${f##*/}" "$5"; done ;;
nodels) if [ $# -gt 0 ]; then each "$1"; else ls "$at/nodes"; fi ;;
tabdump) cat "$at/tables/$1" ;;
lsxcatd) echo "Version 2.20.1 (git commit x, built y)" ;;
xdsh)
  silent=0
  for n in $(each "$1"); do
    if ! [ -e "$at/run/$n" ] || [ -e "$at/hung/$n" ]; then
      echo "$n: ssh: connect to host $n port 22: No route to host" >&2
      silent=$((silent + 1))
      continue
    fi
    image='' boot='' since=''
    . "$at/run/$n"
    case $6 in
    *xt-image*)
      printf "$n: %s\n" xt-image "IMAGENAME='$image'" "IMAGEUUID='id-$image'" "" xt-boot "$boot" xt-up "$(($(date +%s) - since)).00 1.00" \
        xt-args "imgurl=http://10.0.0.1:80/$image quiet" xt-root "rootfs / tmpfs rw 0 0" xt-efi xt-slurmd slurmd xt-end ;;
    *poweroff*)
      echo "poweroff $n" >> "$at/log"
      rm "$at/run/$n"
      printf "$n: %s\n" "" "xt-exit 0" ;;
    *) printf "$n: %s\n" "" "xt-exit 0" ;;
    esac
  done
  exit "$silent" ;;
rpower)
  [ "$2" = stat ] || echo "rpower $1 $2" >> "$at/log"
  for n in $(each "$1"); do
    case $2 in
    stat) if [ -e "$at/run/$n" ]; then echo "$n: on"; else echo "$n: off"; fi ;;
    boot) start "$n"; echo "$n: on reset" ;;
    on) [ -e "$at/run/$n" ] || start "$n"; echo "$n: on" ;;
    off) rm -f "$at/run/$n"; echo "$n: off" ;;
    esac
  done ;;
rsetboot) for n in $(each "$1"); do echo "$n: Network"; done ;;
nodeset)
  echo "nodeset $1 $2" >> "$at/log"
  image=${2#osimage=}
  dir=$(sed -n 's/^rootimgdir=//p' "$at/osimages/$image")
  if [ "${3:-}" != --noupdateinitrd ]; then
    mkdir -p "$at/../tftpboot/xcat/osimage/$image"
    cp -p "$dir/kernel" "$dir/initrd-stateless.gz" "$at/../tftpboot/xcat/osimage/$image"
  fi
  mkdir -p "$at/../tftpboot/xcat/xnba/nodes"
  for n in $(each "$1"); do
    echo "imgfetch -n kernel http://\${next-server}/tftpboot/xcat/osimage/$image/kernel" > "$at/../tftpboot/xcat/xnba/nodes/$n"
    set_to "nodes/$n" provmethod "$image"
    echo "$n: netboot os-x86_64-$image"
  done ;;
scontrol)
  case "$*" in
  "show config") printf 'PrivateData             = none\nSlurmUser               = slurm(64030)\n' ;;
  *"show nodes"*)
    for f in "$at"/slurm/*; do
      { read -r state; read -r why || :; } < "$f"
      echo "NodeName=${f##*/} Arch=x86_64 State=$state ThreadsPerCore=1${why:+ Reason=$why [root@2026-12-24T12:53:44]}"
    done ;;
  *)
    echo "scontrol $3 $4" >> "$at/log"
    for n in $(each "${3#NodeName=}"); do
      case $4 in
      State=DRAIN)
        read -r state < "$at/slurm/$n"
        printf '%s+DRAIN\n%s\n' "${state%+DRAIN}" "${5#Reason=}" > "$at/slurm/$n" ;;
      *) echo IDLE > "$at/slurm/$n" ;;
      esac
    done ;;
  esac ;;
squeue) cat "$at/jobs" ;;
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
