#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Ce que le CI de zcs-ng-admin doit passer, dans l'ordre : la copie de ce répertoire, essais du code,
# failles connues, deux constructions identiques, vérificateur, puis essai du paquet sur chaque Ubuntu suivie.
#
# Usage : paquets/zcs-ng-admin/ci.sh <arbre zcs-ng-front> <répertoire de sortie>
# LANCER remplace la commande de conteneur (par défaut, conteneur Apple sous Rosetta). L'essai pose
# chattr +a : le conteneur doit avoir CAP_LINUX_IMMUTABLE, et /var sur ext4, xfs ou btrfs.
set -euo pipefail
ARBRE=$(cd "${1:?usage : ci.sh <arbre zcs-ng-front> <répertoire de sortie>}" && pwd)
SORTIE=${2:?usage : ci.sh <arbre zcs-ng-front> <répertoire de sortie>}
ICI=$(cd "$(dirname "$0")" && pwd)
CONTENEURS=$ICI/../../outils/conteneur
LANCER=${LANCER:-container run --rm --user 0:0 --arch amd64 --rosetta --memory 2g --cap-add CAP_LINUX_IMMUTABLE}
# Publié le 2026-11-17 (proxy.golang.org) : plus de 8 jours. go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
GOVULNCHECK=v1.10.0

# Ce répertoire vient de paquets/zcs-ng-admin de zcs-ng-front, tel quel, source.json à part : construire.py prend
# racine/ et debian/ ici. Une copie restée en arrière donnerait, sans autre erreur, un paquet privé des changements
# de son commit : d'abord, les deux copies comparées, contenu et droits d'exécution.
COPIE=$ARBRE/paquets/zcs-ng-admin
ecart=$(diff -rq -x source.json "$ICI" "$COPIE" 2>&1) || true
executables() { (cd "$1" && find . -type f -perm -0100 ! -name source.json | LC_ALL=C sort); }
if [ -z "$ecart" ] && [ "$(executables "$ICI")" != "$(executables "$COPIE")" ]; then
  ecart="droits d'exécution différents"
fi
if [ -n "$ecart" ]; then
  printf '%s diffère de %s :\n%s\n' "$ICI" "$COPIE" "$ecart" >&2
  exit 1
fi

# Essais sans réseau, comme la construction : les modules de vendor/, jamais le cache du poste.
if [ ! -f "$ARBRE/vendor/modules.txt" ]; then
  echo "$ARBRE : vendor/modules.txt absent" >&2
  exit 1
fi
export GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-mod=vendor
(cd "$ARBRE" && go test -count=1 ./... && go test -count=1 -race ./internal/console/ ./internal/zimbra/ ./cmd/admin/ \
  ./internal/acme/ ./cmd/admin-acme/)
# Seule étape en ligne : la base des failles connues.
version=$(govulncheck -version | sed -n 's/^Scanner: govulncheck@//p')
if [ "$version" != "$GOVULNCHECK" ]; then
  echo "govulncheck $version, attendu $GOVULNCHECK" >&2
  exit 1
fi
(cd "$ARBRE" && govulncheck ./cmd/admin ./cmd/admin-acme ./cmd/admin-acme-gestes)

mkdir -p "$SORTIE/a" "$SORTIE/b"
python3 -I "$ICI/construire.py" "$ARBRE" "$SORTIE/a" >/dev/null
python3 -I "$ICI/construire.py" "$ARBRE" "$SORTIE/b" >/dev/null
DEB=$(basename "$SORTIE"/a/*.deb)
cmp "$SORTIE/a/$DEB" "$SORTIE/b/$DEB"
echo "reproductible : $DEB"
python3 -I "$ICI/verifier.py" "$SORTIE/a/$DEB" | tail -n 1

# Mêmes images, épinglées par digest, que la construction de Zimbra.
for f in "$CONTENEURS/Containerfile" "$CONTENEURS/Containerfile.noble"; do
  image=$(sed -n 's/^FROM //p' "$f" | head -n 1)
  echo "essai sur $image"
  $LANCER --volume "$ICI:/home/essai" --volume "$SORTIE/a:/home/deb" "$image" \
    /home/essai/essai-conteneur.sh "/home/deb/$DEB" | tail -n 1
done
