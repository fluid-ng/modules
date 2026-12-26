#!/bin/sh
# Host-side guard of the builds: refuse to start an archive build or an assembly when the working disk has less than
# MIN_GB free (default 25), and say the free space and the three biggest directories. Run it at the head of the launcher,
# before anything is created under the working disk (construire-zcs.sh runs inside the container: too late there).
#   outils/garde-place.sh [disk-directory]      exit 0: go ahead; exit 1: refused (the message says why)
d="${1:-/srv/travail}"
# The directory may not exist yet (a build output): the guard reads the disk of its nearest existing parent.
while [ ! -d "$d" ] && [ "$d" != "/" ] && [ "$d" != "." ]; do d=$(dirname "$d"); done
min="${GARDE_PLACE_MIN_GB:-25}"
free=$(df -Pk "$d" | awk 'NR==2 {print int($4 / 1048576)}')
case "$min" in ""|*[!0-9]*) echo "garde-place : minimum non numérique ($min)" >&2; exit 1 ;; esac
case "$free" in ''|*[!0-9]*) echo "garde-place : place libre illisible sous $d" >&2; exit 1 ;; esac
if [ "$free" -lt "$min" ]; then
  echo "garde-place : $free Go libres sous $d, moins de $min Go : la construction ne part pas." >&2
  echo "garde-place : plus gros dossiers : $(du -sk "$d"/* 2>/dev/null | sort -rn | head -n 3 | awk '{printf "%s %d Go, ", $2, $1 / 1048576}')" >&2
  exit 1
fi
echo "garde-place : $free Go libres sous $d (minimum $min Go)"
