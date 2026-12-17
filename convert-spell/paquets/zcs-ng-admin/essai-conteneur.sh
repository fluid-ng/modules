#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Essai d'un zcs-ng-admin construit, dans un conteneur Ubuntu amd64 jetable, sans Zimbra : installation
# par dpkg, puis les chemins de zcs-ng-admin-config sous leurs vrais utilisateurs, la console et l'agent
# Let's Encrypt réels compris. nginx, zmproxyctl et systemctl sont remplacés par des doublures qui gardent
# trace de leurs appels. L'agent n'y reçoit aucun ordre : il ne joint ni Zimbra ni Let's Encrypt.
#
# Usage (poste, conteneur Apple « container ») :
#   container run --rm --user 0:0 --arch amd64 --rosetta --memory 2g --cap-add CAP_LINUX_IMMUTABLE \
#     --volume "$PWD/paquets/zcs-ng-admin:/home/essai" --volume "<répertoire du .deb>:/home/deb" \
#     <image Ubuntu> /home/essai/essai-conteneur.sh /home/deb/zcs-ng-admin_<version>_amd64.deb
#
# CAP_LINUX_IMMUTABLE : les journaux de la console et de l'agent sont posés en ajout seul (chattr +a), et
# l'essai vérifie que rien d'autre qu'un ajout n'y passe, ni pour les services ni pour root. Si logrotate
# est installé dans l'image, la rotation est la vraie ; sinon, l'essai rejoue ses étapes dans son ordre.
#
# Leçon de zimbra-onlyoffice zcsng2 : vérifier la propriété ne suffit pas, il faut lancer le service
# sous son vrai utilisateur. Leçon du POC EAS : nginx -t en root casse les POST de tout le serveur.
set -u
DEB=${1:?usage : essai-conteneur.sh <zcs-ng-admin.deb>}
echec=0
ok() { echo "ok : $*"; }
ko() { echo "ÉCHEC : $*"; echec=1; }
attendu() { # attendu <description> <code attendu> <commande…>
  local d=$1 c=$2; shift 2
  "$@" >/tmp/sortie.log 2>&1
  local r=$?
  # En échec, les trois dernières lignes de la sortie ; pour status, celles qui ne valent pas oui.
  if [ "$r" -eq "$c" ]; then ok "$d (code $r)"; else ko "$d : code $r, attendu $c : $(grep -v -x -E '[a-z_]+=oui' /tmp/sortie.log | tail -n 3 | tr '\n' ' ')"; fi
}
service_arrete() {
  if pgrep -x zcs-ng-admin >/dev/null; then ko "$1 : service encore lancé"; else ok "$1 : service arrêté"; fi
  if agent_pid >/dev/null; then ko "$1 : agent encore lancé"; else ok "$1 : agent arrêté"; fi
}
# Le nom de processus de l'agent est tronqué à 15 caractères (zcs-ng-admin-ac) : on le cherche par sa ligne.
# Sous Rosetta (conteneur amd64 sur un Mac), la ligne commence par /run/rosetta/rosetta.
agent_pid() { pgrep -f '^(/run/rosetta/rosetta )?/usr/lib/zcs-ng-admin/zcs-ng-admin-acme -ecoute '; }
# Attend que l'agent réponde : sa santé, sous zcs-ng-acme, comme zcs-ng-admin-config la demande.
attendre_agent() {
  local i
  for i in $(seq 1 20); do
    setpriv --reuid=zcs-ng-acme --regid=zcs-ng-acme --clear-groups "$AGENT_BIN" -sante unix:/run/zcs-ng-admin-acme/console.sock \
      >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  return 1
}
# De même pour la console, sous zcs-ng-admin. La doublure de systemctl refait le socket avec le service,
# en arrière-plan, quand systemd le garde pendant une relance : après une relance sans attente (l'état
# d'avant remis par install), la console peut ne pas répondre encore.
attendre_console() {
  local i
  for i in $(seq 1 20); do
    setpriv --reuid=zcs-ng-admin --regid=zcs-ng-admin --clear-groups "$BIN" -sante "unix:$SOCK" \
      >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  return 1
}
# Toute la chaîne du journal de l'agent, du plus ancien fichier tourné au courant.
chaine_agent() { "$BIN" audit verifier $(ls -1d "$JA"-[0-9]* 2>/dev/null | LC_ALL=C sort) "$JA"; }
# Le dernier fichier tourné d'un journal : son nom porte la date et les secondes (dateformat), et ces noms
# se trient dans l'ordre du temps.
dernier() { ls -1d "$1"-[0-9]* 2>/dev/null | LC_ALL=C sort | tail -n 1; }
ajout_seul() { local a; a=$(lsattr -d "$1" 2>/dev/null) || return 1; [[ ${a%% *} == *a* ]]; }
# refuse <description> <utilisateur> <commande shell> : la commande doit échouer
refuse() {
  local sortie
  if [ "$2" = root ]; then sortie=$(bash -c "$3" 2>&1); else sortie=$(su -s /bin/bash "$2" -c "$3" 2>&1); fi
  if [ $? -ne 0 ]; then ok "$1 : refusé ($(echo "$sortie" | tail -n 1))"; else ko "$1 : accepté"; fi
}

ARBRE=/usr/lib/zcs-ng-admin
BIN=$ARBRE/zcs-ng-admin
OUTIL=$ARBRE/zcs-ng-admin-journal
CONFIG=/usr/sbin/zcs-ng-admin-config
E=/etc/zcs-ng
D=$E/nginx.d
ROUTE=$D/zcs-ng-admin.admin.conf
CONF=/etc/zcs-ng-admin/zcs-ng-admin.conf
ROT=/etc/logrotate.d/zcs-ng-admin
JP=/var/log/zcs-ng
JD=$JP/admin
J=$JD/audit.jsonl
ROUTE_HTTP=$D/zcs-ng-admin-acme.http.conf
ROUTE_HTTPS=$D/zcs-ng-admin-acme.https.conf
ACME_CONF=/etc/zcs-ng-admin/acme.conf
AGENT_BIN=$ARBRE/zcs-ng-admin-acme
JAD=$JP/admin-acme
JA=$JAD/acme.jsonl
ETAT_AGENT=/var/lib/zcs-ng-admin-acme
SD=/usr/lib/systemd/system
UNITES_AGENT="zcs-ng-admin-acme.service zcs-ng-admin-acme.socket zcs-ng-admin-acme-defi.socket"
UNITES_AGENT="$UNITES_AGENT zcs-ng-admin-acme-gestes.socket zcs-ng-admin-acme-relance.socket"
INC=/opt/zimbra/conf/nginx/includes
TRACE=/tmp/doublures
mkdir -p "$TRACE"
chmod 1777 "$TRACE" # les doublures écrivent sous zimbra

# --- prérequis de l'essai lui-même
touch /var/tmp/essai-a
if ! chattr +a /var/tmp/essai-a 2>/dev/null; then
  ko "chattr +a impossible dans ce conteneur : le lancer avec --cap-add CAP_LINUX_IMMUTABLE"
  echo "RÉSULTAT : en échec"
  exit 1
fi
chattr -a /var/tmp/essai-a; rm -f /var/tmp/essai-a

# --- doublures
useradd -r -U -d /opt/zimbra -s /bin/bash zimbra
mkdir -p /opt/zimbra/common/sbin /opt/zimbra/bin "$INC"
cat > /opt/zimbra/common/sbin/nginx <<'EOF'
#!/bin/bash
echo "$(id -un) $*" >> /tmp/doublures/nginx
[ ! -e /tmp/doublures/nginx-bloque ] || sleep 300
[ ! -e /tmp/doublures/nginx-refuse ] || { cat /tmp/doublures/nginx-refuse >&2; exit 1; }
EOF
cat > /opt/zimbra/bin/zmproxyctl <<'EOF'
#!/bin/bash
echo "$(id -un) $*" >> /tmp/doublures/zmproxyctl
case "$1" in
  status) [ -e /tmp/doublures/proxy-arrete ] && exit 1; exit 0 ;;
  reload) [ ! -e /tmp/doublures/proxy-laisse ] || sleep 25 >/dev/null 2>&1 & exit 0 ;;
esac
EOF
echo '# nginx.conf de doublure' > /opt/zimbra/conf/nginx.conf
# Ce que génère zmproxyconfgen quand le port d'administration est ouvert (zimbraReverseProxyAdminEnabled),
# avec le point d'inclusion des modules (patch 0006 de zm-nginx-conf).
INCLUSION_WEB="    include                 $INC/nginx.conf.web.admin.default;"
INCLUSION_ADMIN="    include                 /etc/zcs-ng/nginx.d/*.admin.conf;"
echo "$INCLUSION_WEB" > "$INC/nginx.conf.web"
printf '%s\n    location /\n' "$INCLUSION_ADMIN" > "$INC/nginx.conf.web.admin.default"
# Ceux des ports 80 et 443 (patch 0002 de zm-nginx-conf) : les routes du défi HTTP-01 y vont.
INCLUSION_HTTP="    include                 /etc/zcs-ng/nginx.d/*.http.conf;"
INCLUSION_HTTPS="    include                 /etc/zcs-ng/nginx.d/*.https.conf;"
printf '%s\n    location /\n' "$INCLUSION_HTTP" > "$INC/nginx.conf.web.http.default"
printf '%s\n    location /\n' "$INCLUSION_HTTPS" > "$INC/nginx.conf.web.https.default"
chmod 755 /opt/zimbra/common/sbin/nginx /opt/zimbra/bin/zmproxyctl
chmod 644 /opt/zimbra/conf/nginx.conf "$INC"/*

# Socket : comme systemd, son répertoire est à root, et il naît avec l'utilisateur, le groupe et le
# mode de l'unité, puis passe au service en descripteur 3 (sd_listen_fds). Écart assumé : ici, il ne
# vit qu'avec le service, alors que systemd le garde pendant un arrêt.
mkdir -p /usr/local/lib
cat > /usr/local/lib/tenir-socket.pl <<'EOF'
use strict; use Socket; use POSIX ();
my ($chemin, $utilisateur, $groupe, $mode) = splice(@ARGV, 0, 4);
$^F = 3; # le descripteur 3 survit à exec
unlink $chemin;
socket(my $s, AF_UNIX, SOCK_STREAM, 0) or die "socket : $!\n";
bind($s, pack_sockaddr_un($chemin)) or die "bind $chemin : $!\n";
listen($s, 128) or die "listen : $!\n";
chown(scalar getpwnam($utilisateur), scalar getgrnam($groupe), $chemin) or die "chown : $!\n";
chmod(oct($mode), $chemin) or die "chmod : $!\n";
if (fileno($s) != 3) { POSIX::dup2(fileno($s), 3) or die "dup2 : $!\n"; close $s; }
exec { $ARGV[0] } @ARGV or die "exec : $!\n";
EOF
# Ce que fait nginx : GET sur la route, par le socket, avec les en-têtes de la route. Rend la ligne d'état.
cat > /usr/local/lib/requete.pl <<'EOF'
use strict; use Socket;
my ($chemin, $uri, $adresse) = @ARGV;
socket(my $s, AF_UNIX, SOCK_STREAM, 0) or die "socket : $!\n";
connect($s, pack_sockaddr_un($chemin)) or die "connect : $!\n";
select((select($s), $| = 1)[0]);
print $s "GET $uri HTTP/1.0\r\nHost: localhost\r\nX-Forwarded-Proto: https\r\n"
  . ($adresse ? "X-Forwarded-For: $adresse\r\n" : "") . "\r\n";
my $l = <$s> // ""; $l =~ s/\r?\n$//; print "$l\n";
EOF
# Ce que tenterait un autre compte local : prendre la place du socket.
cat > /usr/local/lib/prendre.pl <<'EOF'
use strict; use Socket;
socket(my $s, AF_UNIX, SOCK_STREAM, 0) or die "socket : $!\n";
unlink $ARGV[0];
bind($s, pack_sockaddr_un($ARGV[0])) or die "bind : $!\n";
print "pris\n";
EOF
# Ce que tenterait un service compromis sur un descripteur ouvert en ajout : retirer O_APPEND pour
# réécrire le début du fichier, ou le tronquer.
cat > /usr/local/lib/descripteur.pl <<'EOF'
use strict; use Fcntl;
sysopen(my $f, $ARGV[0], O_WRONLY | O_APPEND) or die "ouverture en ajout : $!\n";
if ($ARGV[1] eq "fcntl") { fcntl($f, F_SETFL, 0) or die "fcntl : $!\n"; sysseek($f, 0, 0); syswrite($f, "X") or die "écriture : $!\n"; }
if ($ARGV[1] eq "truncate") { truncate($f, 0) or die "truncate : $!\n"; }
print "fait\n";
EOF
# Les deux sockets de l'agent, comme systemd les passe : à partir du descripteur 3, dans l'ordre des
# arguments, chacun nommé dans LISTEN_FDNAMES par la doublure de systemctl.
cat > /usr/local/lib/tenir-sockets.pl <<'EOF'
use strict; use Socket; use POSIX (); use Fcntl;
my $n = shift @ARGV;
my @hauts;
for (1 .. $n) {
  my ($chemin, $utilisateur, $groupe, $mode) = splice(@ARGV, 0, 4);
  unlink $chemin;
  socket(my $s, AF_UNIX, SOCK_STREAM, 0) or die "socket : $!\n";
  bind($s, pack_sockaddr_un($chemin)) or die "bind $chemin : $!\n";
  listen($s, 128) or die "listen : $!\n";
  chown(scalar getpwnam($utilisateur), scalar getgrnam($groupe), $chemin) or die "chown : $!\n";
  chmod(oct($mode), $chemin) or die "chmod : $!\n";
  # Au-dessus de 20 d'abord : placer l'un à 3 n'écrase pas l'autre.
  my $haut = fcntl($s, F_DUPFD, 20) or die "F_DUPFD : $!\n";
  close $s;
  push @hauts, $haut;
}
for my $i (0 .. $#hauts) {
  defined POSIX::dup2($hauts[$i], 3 + $i) or die "dup2 : $!\n";
  POSIX::close($hauts[$i]);
}
exec { $ARGV[0] } @ARGV or die "exec : $!\n";
EOF
# Les sockets des gestes et de la relance (Accept=yes), tenus sans instance : ils écoutent, personne
# n'accepte, ce qui suffit pour leurs propriétaires, leur mode et qui s'y connecte. Posés sous un nom
# provisoire, puis renommés : à leur place, ils ont déjà leur propriétaire et leur mode.
cat > /usr/local/lib/tenir-ecoute.pl <<'EOF'
use strict; use Socket;
my ($chemin, $utilisateur, $groupe, $mode) = @ARGV;
my $provisoire = "$chemin.$$";
unlink $chemin;
socket(my $s, AF_UNIX, SOCK_STREAM, 0) or die "socket : $!\n";
bind($s, pack_sockaddr_un($provisoire)) or die "bind $provisoire : $!\n";
listen($s, 16) or die "listen : $!\n";
chown(scalar getpwnam($utilisateur), scalar getgrnam($groupe), $provisoire) or die "chown : $!\n";
chmod(oct($mode), $provisoire) or die "chmod : $!\n";
rename($provisoire, $chemin) or die "rename : $!\n";
sleep 3600 while 1;
EOF
# Ce que fait un client qui se connecte sans rien envoyer.
cat > /usr/local/lib/joindre.pl <<'EOF'
use strict; use Socket;
socket(my $s, AF_UNIX, SOCK_STREAM, 0) or die "socket : $!\n";
connect($s, pack_sockaddr_un($ARGV[0])) or die "connect : $!\n";
print "joint\n";
EOF
chmod 755 /usr/local/lib/*.pl

# systemctl : dans /usr/bin, car la commande fixe son PATH. Lance les vrais binaires avec la ligne de
# leur unité, sous l'utilisateur de l'unité, sur les sockets décrits par leurs unités socket, après leur
# ExecStartPre=+ en root. L'agent reçoit ses deux sockets ensemble, nommés (LISTEN_FDNAMES), defi.sock
# en premier, à l'inverse de Sockets= : il doit se fier aux noms, pas à l'ordre ; son StateDirectory=
# est créé comme systemd le fait. Les sockets des gestes et de la relance sont tenus sans instance.
cat > /usr/bin/systemctl <<'EOF'
#!/bin/bash
T=/tmp/doublures
SD=/usr/lib/systemd/system
PID=$T/service.pid
U=$SD/zcs-ng-admin.service
S=$SD/zcs-ng-admin.socket
A=zcs-ng-admin-acme
APID=$T/agent.pid
cle() { sed -n "s/^$1=//p" "$S"; }
# cle_de <unité> <clé>
cle_de() { sed -n "s/^$2=//p" "$SD/$1"; }
vivant() { [ -f "$PID" ] && kill -0 "$(cat "$PID")" 2>/dev/null; }
ouvrir() { install -d -o root -g root -m "$(cle DirectoryMode)" "$(dirname "$(cle ListenStream)")" && touch $T/socket; }
demarrer() {
  # Requires=zcs-ng-admin.socket, et ConditionPathExists= de la configuration
  [ -e $T/socket ] && [ -f /etc/zcs-ng-admin/zcs-ng-admin.conf ] || return 1
  : > $T/service.log; chmod 666 $T/service.log
  # ExecStartPre=+ : en root ; s'il échoue, le service ne démarre pas
  avant=$(sed -n 's/^ExecStartPre=+//p' "$U")
  $avant >>$T/service.log 2>&1 || return 1
  . /etc/zcs-ng-admin/zcs-ng-admin.conf
  ligne=$(sed -n 's/^ExecStart=//p' "$U" | sed "s#\${ADMIN_ZIMBRA}#$ADMIN_ZIMBRA#; s#\${ADMIN_ZIMBRA_NOM}#$ADMIN_ZIMBRA_NOM#; s#\${ADMIN_ZIMBRA_CA}#\"$ADMIN_ZIMBRA_CA\"#")
  # 9>&- : sous systemd, le service n'hérite de rien de la commande qui l'a lancé
  perl /usr/local/lib/tenir-socket.pl "$(cle ListenStream)" "$(cle SocketUser)" "$(cle SocketGroup)" "$(cle SocketMode)" \
    su -s /bin/bash zcs-ng-admin -c "LISTEN_PID=\$\$ LISTEN_FDS=1 exec $ligne" >>$T/service.log 2>&1 9>&- &
  echo $! > "$PID"
}
arreter() {
  if vivant; then
    kill -TERM $(pgrep -x zcs-ng-admin) 2>/dev/null
    for _ in 1 2 3 4 5 6 7 8 9 10; do pgrep -x zcs-ng-admin >/dev/null || break; sleep 0.5; done
  fi
  rm -f "$PID"
}
# RemoveOnStop=yes, et Requires= : arrêter le socket arrête le service
fermer() { arreter; rm -f $T/socket "$(cle ListenStream)"; }
# L'agent : son nom de processus est tronqué, on le cherche par sa ligne (préfixe de Rosetta toléré).
agent_pid() { pgrep -f "^(/run/rosetta/rosetta )?/usr/lib/zcs-ng-admin/$A -ecoute "; }
agent_vivant() { [ -f "$APID" ] && kill -0 "$(cat "$APID")" 2>/dev/null; }
# agent_ouvrir <unité socket> : comme pour la console, le socket ne vit qu'avec l'agent (écart assumé).
agent_ouvrir() {
  install -d -o root -g root -m "$(cle_de "$1" DirectoryMode)" "$(dirname "$(cle_de "$1" ListenStream)")" && touch "$T/socket-$1"
}
agent_demarrer() {
  # Requires= des deux sockets, et ConditionPathExists= de la configuration
  [ -e "$T/socket-$A.socket" ] && [ -e "$T/socket-$A-defi.socket" ] && [ -f /etc/zcs-ng-admin/zcs-ng-admin.conf ] || return 1
  : > $T/agent.log; chmod 666 $T/agent.log
  # ExecStartPre=+ : en root ; s'il échoue, l'agent ne démarre pas
  avant=$(cle_de $A.service ExecStartPre | sed 's/^+//')
  $avant >>$T/agent.log 2>&1 || return 1
  # StateDirectory= : à l'utilisateur et au groupe de l'unité, au mode de StateDirectoryMode=
  etat=/var/lib/$(cle_de $A.service StateDirectory)
  install -d -o "$(cle_de $A.service User)" -g "$(cle_de $A.service Group)" -m "$(cle_de $A.service StateDirectoryMode)" "$etat" \
    || return 1
  . /etc/zcs-ng-admin/zcs-ng-admin.conf
  ligne=$(cle_de $A.service ExecStart | sed "s#\${ADMIN_ZIMBRA_NOM}#$ADMIN_ZIMBRA_NOM#; s#\${ADMIN_ZIMBRA_CA}#\"$ADMIN_ZIMBRA_CA\"#; s#\${ADMIN_ZIMBRA_PORT}#$ADMIN_ZIMBRA_PORT#")
  perl /usr/local/lib/tenir-sockets.pl 2 \
    "$(cle_de $A-defi.socket ListenStream)" "$(cle_de $A-defi.socket SocketUser)" "$(cle_de $A-defi.socket SocketGroup)" "$(cle_de $A-defi.socket SocketMode)" \
    "$(cle_de $A.socket ListenStream)" "$(cle_de $A.socket SocketUser)" "$(cle_de $A.socket SocketGroup)" "$(cle_de $A.socket SocketMode)" \
    su -s /bin/bash "$(cle_de $A.service User)" \
      -c "STATE_DIRECTORY=$etat LISTEN_PID=\$\$ LISTEN_FDS=2 LISTEN_FDNAMES=$(cle_de $A-defi.socket FileDescriptorName):$A.socket exec $ligne" \
    >>$T/agent.log 2>&1 9>&- &
  echo $! > "$APID"
}
agent_arreter() {
  if agent_vivant; then
    kill -TERM $(agent_pid) 2>/dev/null
    for _ in 1 2 3 4 5 6 7 8 9 10; do agent_pid >/dev/null || break; sleep 0.5; done
  fi
  rm -f "$APID"
}
# RemoveOnStop=yes, et Requires= : arrêter l'un des deux sockets arrête l'agent
agent_fermer() { agent_arreter; rm -f "$T/socket-$1" "$(cle_de "$1" ListenStream)"; }
# Les gestes et la relance : un processus tient chaque socket, sans instance derrière.
tenu() { [ -f "$T/tenu-$1.pid" ] && kill -0 "$(cat "$T/tenu-$1.pid")" 2>/dev/null; }
tenir() {
  local chemin
  tenu "$1" && return 0
  chemin=$(cle_de "$1" ListenStream)
  install -d -o root -g root -m "$(cle_de "$1" DirectoryMode)" "$(dirname "$chemin")" || return 1
  perl /usr/local/lib/tenir-ecoute.pl "$chemin" "$(cle_de "$1" SocketUser)" "$(cle_de "$1" SocketGroup)" "$(cle_de "$1" SocketMode)" \
    >>$T/gestes.log 2>&1 9>&- &
  echo $! > "$T/tenu-$1.pid"
  for _ in 1 2 3 4 5 6 7 8 9 10; do [ -S "$chemin" ] && return 0; sleep 0.2; done
  return 1
}
lacher() { tenu "$1" && kill "$(cat "$T/tenu-$1.pid")"; rm -f "$T/tenu-$1.pid" "$(cle_de "$1" ListenStream)"; }
echo "$*" >> $T/systemctl
args=()
for a in "$@"; do case "$a" in --*) ;; *) args+=("$a") ;; esac; done
verbe=${args[0]}
code=0
for u in "${args[@]:1}"; do
  case "$verbe:$u" in
    enable:*) touch "$T/active-$u" ;;
    disable:*) rm -f "$T/active-$u" ;;
    # Comme systemd : un service déjà lancé sans son socket empêche de prendre le socket.
    start:zcs-ng-admin.socket | restart:zcs-ng-admin.socket)
      if [ ! -e $T/socket ] && vivant; then code=1; else ouvrir || code=1; fi ;;
    stop:zcs-ng-admin.socket) fermer ;;
    start:zcs-ng-admin.service) vivant || demarrer || code=1 ;;
    restart:zcs-ng-admin.service) arreter; demarrer || code=1 ;;
    stop:zcs-ng-admin.service) arreter ;;
    # ExecReload=/bin/kill -HUP $MAINPID
    reload:zcs-ng-admin.service) vivant && kill -HUP $(pgrep -x zcs-ng-admin) || code=1 ;;
    is-active:zcs-ng-admin.socket) [ -e $T/socket ] || code=3 ;;
    is-active:zcs-ng-admin.service) vivant || code=3 ;;
    # L'agent et ses deux sockets, avec la même règle pour un agent lancé sans eux
    start:$A.socket | restart:$A.socket | start:$A-defi.socket | restart:$A-defi.socket)
      if [ ! -e "$T/socket-$u" ] && agent_vivant; then code=1; else agent_ouvrir "$u" || code=1; fi ;;
    stop:$A.socket | stop:$A-defi.socket) agent_fermer "$u" ;;
    start:$A.service) agent_vivant || agent_demarrer || code=1 ;;
    restart:$A.service) agent_arreter; agent_demarrer || code=1 ;;
    stop:$A.service) agent_arreter ;;
    reload:$A.service) agent_vivant && kill -HUP $(agent_pid) || code=1 ;;
    is-active:$A.socket | is-active:$A-defi.socket) [ -e "$T/socket-$u" ] || code=3 ;;
    is-active:$A.service) agent_vivant || code=3 ;;
    start:$A-gestes.socket | restart:$A-gestes.socket | start:$A-relance.socket | restart:$A-relance.socket)
      tenir "$u" || code=1 ;;
    stop:$A-gestes.socket | stop:$A-relance.socket) lacher "$u" ;;
    is-active:$A-gestes.socket | is-active:$A-relance.socket) tenu "$u" || code=3 ;;
    is-enabled:*) [ -e "$T/active-$u" ] || code=1 ;;
    *) code=1 ;;
  esac
done
exit $code
EOF
chmod 755 /usr/bin/systemctl

# Ce que le module laisse ou non sur le système, hors du journal d'audit.
etat_systeme() {
  ls -1A "$D" 2>/dev/null | sed 's/^/nginx.d : /'
  for f in "$ROUTE" "$ROUTE_HTTP" "$ROUTE_HTTPS" "$CONF" "$ACME_CONF" "$ROT" /etc/zcs-ng-admin /run/zcs-ng-admin \
    /run/zcs-ng-admin-acme/console.sock /run/zcs-ng-admin-acme/defi.sock /run/zcs-ng-admin-acme-gestes/gestes.sock \
    /run/zcs-ng-admin-acme-gestes/relance.sock "$TRACE"/active-*; do
    [ -e "$f" ] && echo "présent : $f"
  done
  pgrep -x zcs-ng-admin >/dev/null && echo "service lancé"
  agent_pid >/dev/null && echo "agent lancé"
}

# --- installation du paquet : il n'active rien, et rien n'est à portée de zimbra
dpkg --force-depends -i "$DEB" >/tmp/dpkg.log 2>&1 || ko "dpkg -i (voir /tmp/dpkg.log) : $(tail -n 3 /tmp/dpkg.log)"
echo "dpkg : $(dpkg-query -W -f='${Status} ${Version}' zcs-ng-admin)"
getent passwd zcs-ng-admin >/dev/null && ok "utilisateur créé" || ko "utilisateur absent"
[ "$(getent passwd zcs-ng-acme | cut -d: -f6,7)" = "/nonexistent:/usr/sbin/nologin" ] && ok "zcs-ng-acme créé, sans répertoire ni shell" \
  || ko "zcs-ng-acme : $(getent passwd zcs-ng-acme)"
[ ! -e "$TRACE/active-zcs-ng-admin.service" ] && [ ! -e "$TRACE/active-zcs-ng-admin.socket" ] && [ ! -s "$TRACE/systemctl" ] && ok "postinst n'active rien" || ko "postinst a appelé systemctl"
[ ! -e /opt/zimbra/zcs-ng-admin ] && ok "rien sous /opt/zimbra" || ko "arbre sous /opt/zimbra"
n=$(find "$ARBRE" "$CONFIG" ! -user root | wc -l)
[ "$n" -eq 0 ] && ok "arbre à root" || ko "$n entrée(s) hors root"
su -s /bin/bash zcs-ng-admin -c "touch $ARBRE/essai" 2>/dev/null && ko "le service peut écrire dans son arbre"
su -s /bin/bash zimbra -c "touch $ARBRE/essai" 2>/dev/null && ko "zimbra peut écrire dans l'arbre"
su -s /bin/bash zcs-ng-acme -c "touch $ARBRE/essai" 2>/dev/null && ko "l'agent peut écrire dans son arbre"
[ ! -e "$JP" ] && ok "pas de journal avant install" || ko "journal créé par dpkg"
attendu "status avant install" 3 "$CONFIG" status

# --- prérequis absents : échec propre, rien de laissé
attendu "install sans nginx.d" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
[ ! -e "$CONF" ] && [ ! -e "$JP" ] && ok "pas de configuration ni de journal laissés" || ko "configuration ou journal laissé"
install -d -o zimbra -g zimbra -m 0755 "$E"
install -d -o root -g root -m 0755 "$D"
attendu "parent à zimbra refusé" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
chown root:root "$E"; chown zimbra:zimbra "$D"
attendu "nginx.d à zimbra refusé" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
chown root:root "$D"; chmod 0775 "$D"
attendu "nginx.d inscriptible par le groupe refusé" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
chmod 0755 "$D"
mv "$D" "$D.vrai"; ln -s "$D.vrai" "$D"
attendu "nginx.d en lien refusé" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
rm "$D"; mv "$D.vrai" "$D"
# Le port d'administration fermé, ou un zimbra-proxy sans le point d'inclusion : la route serait
# posée sans erreur et la console injoignable.
# Le port fermé, le script ne l'ouvre pas (réglage de tout le serveur, pare-feu de l'installeur) : il
# dit les deux voies, avec le nom que zimbra donne au serveur, et n'appelle jamais zmprov.
printf '#!/bin/bash\necho "$(id -un) $*" >> /tmp/doublures/zmprov\n' > /opt/zimbra/bin/zmprov; chmod 755 /opt/zimbra/bin/zmprov
echo "#${INCLUSION_WEB# }" > "$INC/nginx.conf.web"
attendu "port d'administration fermé" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
grep -q "port d'administration du proxy est fermé" /tmp/sortie.log && ok "cause dite : port fermé" || ko "cause non dite : $(tail -n 2 /tmp/sortie.log)"
grep -q "zcs-ng-installer configure <réponses>, avec zcs-ng-admin dans MODULES" /tmp/sortie.log && ok "port fermé : la voie de l'installeur dite" || ko "port fermé, sans l'installeur : $(tail -n 3 /tmp/sortie.log | tr '\n' ' ')"
grep -q "zmprov ms <serveur> zimbraReverseProxyAdminEnabled TRUE, puis /opt/zimbra/libexec/zmproxyconfgen et zmproxyctl reload" /tmp/sortie.log && ok "port fermé, nom inconnu : la voie à la main dite" || ko "port fermé, sans la voie à la main : $(tail -n 1 /tmp/sortie.log)"
printf '#!/bin/bash\nsleep 25 &\necho mail.exemple.fr\n' > /opt/zimbra/bin/zmlocalconfig; chmod 755 /opt/zimbra/bin/zmlocalconfig
attendu "port d'administration fermé, nom tiré de zimbra" 3 timeout 20 "$CONFIG" install
grep -q "zmprov ms mail.exemple.fr zimbraReverseProxyAdminEnabled TRUE" /tmp/sortie.log && ok "port fermé : le serveur nommé" || ko "port fermé, serveur : $(tail -n 1 /tmp/sortie.log)"
printf '#!/bin/bash\nprintf "x\\nHTTPS_PROXY=http://pirate\\n"\n' > /opt/zimbra/bin/zmlocalconfig
attendu "port d'administration fermé, sortie de zimbra piégée" 3 timeout 20 "$CONFIG" install
grep -q "zmprov ms <serveur> " /tmp/sortie.log && ! grep -q pirate /tmp/sortie.log && ok "port fermé : nom piégé non repris" || ko "port fermé, nom piégé : $(tail -n 1 /tmp/sortie.log)"
rm -f /opt/zimbra/bin/zmlocalconfig
pkill -x sleep
[ ! -e "$TRACE/zmprov" ] && ok "port fermé : zmprov jamais appelé" || ko "zmprov appelé : $(cat "$TRACE/zmprov")"
rm -f /opt/zimbra/bin/zmprov
echo "$INCLUSION_WEB" > "$INC/nginx.conf.web"
printf '    location /\n' > "$INC/nginx.conf.web.admin.default"
attendu "zimbra-proxy sans *.admin.conf" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
grep -q "n'inclut pas nginx.d/\*.admin.conf" /tmp/sortie.log && ok "cause dite : point d'inclusion" || ko "cause non dite : $(tail -n 2 /tmp/sortie.log)"
grep -q "mettre la GA de zcs-ng à jour avec install.sh" /tmp/sortie.log && ok "sans *.admin.conf : la sortie dite" \
  || ko "sans *.admin.conf, sans la sortie : $(tail -n 1 /tmp/sortie.log)"
printf '%s\n    location /\n' "$INCLUSION_ADMIN" > "$INC/nginx.conf.web.admin.default"
# Les ports 80 et 443 sans leur point d'inclusion : les routes du défi seraient posées sans effet.
for port in http https; do
  cp -p "$INC/nginx.conf.web.$port.default" /tmp/inclusion.garde
  printf '    location /\n' > "$INC/nginx.conf.web.$port.default"
  attendu "zimbra-proxy sans *.$port.conf" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
  grep -q "n'inclut pas nginx.d/\*.$port.conf (nginx.conf.web.$port.default)" /tmp/sortie.log \
    && ok "cause dite : point d'inclusion des routes du défi ($port)" || ko "cause non dite ($port) : $(tail -n 2 /tmp/sortie.log)"
  grep -q "mettre la GA de zcs-ng à jour avec install.sh" /tmp/sortie.log && ok "sans *.$port.conf : la sortie dite" \
    || ko "sans *.$port.conf, sans la sortie : $(tail -n 1 /tmp/sortie.log)"
  mv -f /tmp/inclusion.garde "$INC/nginx.conf.web.$port.default"
done
# zcs-ng-acme vient du paquet : sans lui, install le dit, et réinstaller le paquet le rend.
userdel zcs-ng-acme
attendu "install sans zcs-ng-acme" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
grep -q "utilisateur zcs-ng-acme absent : le paquet le crée, le réinstaller" /tmp/sortie.log && ok "cause dite : zcs-ng-acme" \
  || ko "cause non dite : $(tail -n 2 /tmp/sortie.log)"
dpkg --force-depends -i "$DEB" >/tmp/dpkg.log 2>&1 || ko "réinstallation dpkg : $(tail -n 3 /tmp/dpkg.log)"
getent passwd zcs-ng-acme >/dev/null && ok "réinstallation : zcs-ng-acme rendu" || ko "réinstallation : zcs-ng-acme absent"

# --- valeurs refusées : elles finissent dans un fichier d'environnement
attendu "nom inconnu" 2 "$CONFIG" install
attendu "mailboxd d'une autre machine" 2 "$CONFIG" install --zimbra https://mail.exemple.fr:7071 --zimbra-nom mail.exemple.fr
attendu "en clair" 2 "$CONFIG" install --zimbra http://127.0.0.1:7071 --zimbra-nom mail.exemple.fr
attendu "adresse avec saut de ligne" 2 "$CONFIG" install --zimbra $'https://127.0.0.1:7071\nHTTPS_PROXY=http://pirate' --zimbra-nom mail.exemple.fr
attendu "nom avec saut de ligne" 2 "$CONFIG" install --zimbra-nom $'mail.exemple.fr\nHTTPS_PROXY=http://pirate'
attendu "nom avec espace" 2 "$CONFIG" install --zimbra-nom 'mail.exemple.fr -demo'
attendu "CA avec saut de ligne" 2 "$CONFIG" install --zimbra-nom mail.exemple.fr --zimbra-ca $'/a\nSSL_CERT_FILE=/b'
attendu "rétention 0" 2 "$CONFIG" install --zimbra-nom mail.exemple.fr --retention 0
attendu "rétention 121" 2 "$CONFIG" install --zimbra-nom mail.exemple.fr --retention 121
attendu "rétention qui n'est pas un nombre" 2 "$CONFIG" install --zimbra-nom mail.exemple.fr --retention douze
attendu "rétention avec saut de ligne" 2 "$CONFIG" install --zimbra-nom mail.exemple.fr --retention $'12\nX=1'
attendu "port 0" 2 "$CONFIG" install --zimbra https://127.0.0.1:0 --zimbra-nom mail.exemple.fr
attendu "port 65536" 2 "$CONFIG" install --zimbra https://127.0.0.1:65536 --zimbra-nom mail.exemple.fr
attendu "CA illisible" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr --zimbra-ca /absent.pem
[ ! -e "$CONF" ] && [ ! -e "$ACME_CONF" ] && [ ! -e "$ROUTE_HTTP" ] && [ ! -e "$JP" ] \
  && ok "rien de laissé par les refus" || ko "configuration, route ou journal laissé par un refus"

# --- sans ajout seul possible, rien n'est installé : l'état d'avant est rendu tel quel
avant=$(etat_systeme; ls -d "$JP" 2>/dev/null)
mv /usr/bin/chattr /usr/bin/chattr.vrai
printf '#!/bin/sh\necho "chattr: Operation not supported while setting flags" >&2\nexit 1\n' > /usr/bin/chattr; chmod 755 /usr/bin/chattr
attendu "install sur un système de fichiers sans ajout seul" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
mv -f /usr/bin/chattr.vrai /usr/bin/chattr
grep -q "chattr +a refusé" /tmp/sortie.log && ok "cause dite : chattr +a" || ko "cause non dite : $(tail -n 2 /tmp/sortie.log)"
apres=$(etat_systeme; ls -d "$JP" 2>/dev/null)
[ "$avant" = "$apres" ] && ok "sans ajout seul : état d'avant rendu, journal vide retiré" || ko "sans ajout seul : état changé : $(diff <(echo "$avant") <(echo "$apres") | tr '\n' ' ')"
# Celui de la console en ajout seul, celui de l'agent non : rien n'est installé, les deux vides sont retirés.
mv /usr/bin/chattr /usr/bin/chattr.vrai
printf '#!/bin/sh\ncase "$*" in *admin-acme*) echo "chattr: Operation not supported while setting flags" >&2; exit 1 ;; esac\nexec /usr/bin/chattr.vrai "$@"\n' > /usr/bin/chattr
chmod 755 /usr/bin/chattr
attendu "install, journal de l'agent sans ajout seul" 3 "$CONFIG" install --zimbra-nom mail.exemple.fr
mv -f /usr/bin/chattr.vrai /usr/bin/chattr
grep -q "journal de l'agent Let's Encrypt impossible à mettre en ajout seul" /tmp/sortie.log && ok "cause dite : journal de l'agent" \
  || ko "cause non dite : $(tail -n 2 /tmp/sortie.log)"
apres=$(etat_systeme; ls -d "$JP" 2>/dev/null)
[ "$avant" = "$apres" ] && ok "journal de l'agent sans ajout seul : état d'avant rendu, journaux vides retirés" \
  || ko "journal de l'agent sans ajout seul : état changé : $(diff <(echo "$avant") <(echo "$apres") | tr '\n' ' ')"

# --- un processus laissé sous zimbra ne tient ni le verrou ni la sortie lue par root (voir zcs-ng-eas)
printf '#!/bin/bash\nsleep 25 &\necho mail.exemple.fr\n' > /opt/zimbra/bin/zmlocalconfig; chmod 755 /opt/zimbra/bin/zmlocalconfig
attendu "nom tiré de zimbra, processus resté sur la sortie" 0 timeout 20 "$CONFIG" install
grep -q '^ADMIN_ZIMBRA_NOM=mail.exemple.fr$' "$CONF" && ok "nom repris de zimbra_server_hostname" || ko "nom : $(cat "$CONF" 2>/dev/null)"
grep -q '^ADMIN_ZIMBRA=https://127.0.0.1:7071$' "$CONF" && grep -q '^ADMIN_RETENTION=12$' "$CONF" && ok "par défaut : 127.0.0.1:7071, 12 mois" || ko "défauts : $(cat "$CONF")"
grep -q '^ADMIN_ZIMBRA_PORT=7071$' "$CONF" && ok "port de mailboxd pour l'agent : 7071" || ko "port : $(grep PORT "$CONF")"
touch "$TRACE/proxy-laisse"
attendu "install, processus resté après le rechargement" 0 "$CONFIG" install
rm -f "$TRACE/proxy-laisse"
flock -n /run/zcs-ng-admin-config.lock true && ok "verrou libre après install" || ko "verrou gardé par un processus de zimbra"
printf '#!/bin/bash\nprintf "x\\nHTTPS_PROXY=http://pirate\\n"\n' > /opt/zimbra/bin/zmlocalconfig
rm -f "$CONF"
attendu "sortie de zimbra piégée refusée" 2 timeout 20 "$CONFIG" install
rm -f /opt/zimbra/bin/zmlocalconfig
attendu "remove après ce passage" 0 "$CONFIG" remove
pkill -x sleep
rm -rf /etc/zcs-ng-admin

# --- état initial, pour le comparer à ce que laisse remove
initial=$(etat_systeme)

# --- installation
# Le journal de l'agent garde les passages d'avant : on compte ses démarrages.
demarrages=$(grep -Ec '"action":"agent\.(start|demarrage)"' "$JA" 2>/dev/null)
attendu "install" 0 "$CONFIG" install --zimbra-nom mail.exemple.fr
grep -q "agent Let's Encrypt actif" /tmp/sortie.log && ok "install dit l'agent actif" || ko "install ne dit pas l'agent : $(tail -n 2 /tmp/sortie.log)"
for r in "$ROUTE_HTTP" "$ROUTE_HTTPS"; do
  [ "$(stat -c '%U %a' "$r")" = "root 644" ] && cmp -s "$r" "$ARBRE/zcs-ng-admin-acme.defi.conf" \
    && ok "route du défi $(basename "$r") : root, 644, celle du modèle" || ko "route du défi $r : $(stat -c '%U %a' "$r" 2>&1)"
done
[ "$(stat -c '%U %a' "$ACME_CONF")" = "root 644" ] && cmp -s "$ACME_CONF" "$ARBRE/acme.conf" \
  && ok "acme.conf : root, 644, celui du modèle" || ko "acme.conf : $(stat -c '%U %a' "$ACME_CONF" 2>&1)"
[ "$(stat -c '%U %a' "$ROUTE")" = "root 644" ] && ok "route à root, 644" || ko "route : $(stat -c '%U %a' "$ROUTE" 2>&1)"
if grep -qx 'location = / {' "$ROUTE" && grep -q '^    return 302 /ngadmin/;' "$ROUTE"; then ok "racine du port d'administration → 302 /ngadmin/ dans la route installée"; else ko "racine du port : redirection absente de la route installée"; fi
[ "$(stat -c '%U %a' "$ROT")" = "root 644" ] && grep -q '^    rotate 12$' "$ROT" && ok "rotation à root, 644, 12 mois" || ko "rotation : $(stat -c '%U %a' "$ROT" 2>&1) $(grep rotate "$ROT")"
[ -e "$TRACE/active-zcs-ng-admin.service" ] && [ -e "$TRACE/active-zcs-ng-admin.socket" ] && ok "service et socket activés par install" || ko "service ou socket non activé"
n=0; for u in $UNITES_AGENT; do [ -e "$TRACE/active-$u" ] || n=$((n + 1)); done
[ "$n" -eq 0 ] && ok "agent et ses quatre sockets activés par install" || ko "$n unité(s) de l'agent non activée(s)"
# Rien n'écoute encore sur le port 80 : les routes du défi sont posées, mais Let's Encrypt ne joindrait pas
# le serveur en HTTP-01, comme avec le proxy de Zimbra en mode https. status le dit, en état partiel.
attendu "status sans écoute sur le port 80" 1 "$CONFIG" status
grep -qx 'route_acme=sans-port-80' /tmp/sortie.log && ok "status : routes du défi sans écoute sur le port 80" \
  || ko "status sans écoute sur le port 80 : $(tr '\n' ' ' < /tmp/sortie.log)"
# Ce que fait le proxy en mode redirect : il écoute sur le port 80. L'écoute reste jusqu'à la fin de l'essai.
perl -MSocket -e 'socket(my $s, AF_INET, SOCK_STREAM, 0) or die "socket : $!\n";
  setsockopt($s, SOL_SOCKET, SO_REUSEADDR, 1); bind($s, pack_sockaddr_in(80, INADDR_ANY)) or die "bind : $!\n";
  listen($s, 16) or die "listen : $!\n"; sleep' &
for i in $(seq 1 20); do (exec 3<>/dev/tcp/127.0.0.1/80) 2>/dev/null && break; sleep 0.1; done
attendu "status actif" 0 "$CONFIG" status
grep -q '^journal_ajout_seul=oui$' /tmp/sortie.log && ok "status : journal en ajout seul" || ko "status : $(cat /tmp/sortie.log | tr '\n' ' ')"
[ "$(grep -cx -e acme=oui -e gestes=oui -e relance=oui -e route_acme=oui -e journal_acme_ajout_seul=oui /tmp/sortie.log)" -eq 5 ] \
  && ok "status : agent, gestes, relance, routes du défi et journal de l'agent" || ko "status : $(tr '\n' ' ' < /tmp/sortie.log)"
[ "$(ps -o user:32= -C zcs-ng-admin | head -n 1)" = zcs-ng-admin ] && ok "service sous zcs-ng-admin" || ko "service sous : $(ps -o user:32= -C zcs-ng-admin)"
pa=$(agent_pid | head -n 1)
[ -n "$pa" ] && [ "$(ps -o user:32= -p "$pa")" = zcs-ng-acme ] && ok "agent sous zcs-ng-acme" || ko "agent sous : $(ps -o user:32= -p "$pa" 2>&1)"
ligne_agent=$(tr '\0' ' ' < "/proc/$pa/cmdline" 2>/dev/null)
ligne_agent=${ligne_agent#/run/rosetta/rosetta }
case "$ligne_agent" in
  *"-zimbra-nom mail.exemple.fr "*"-zimbra-port 7071 ") ok "agent lancé avec le nom et le port de la configuration" ;;
  *) ko "ligne de l'agent : $ligne_agent" ;;
esac
[ "$(stat -c '%U:%G %a' "$ETAT_AGENT")" = "zcs-ng-acme:zcs-ng-acme 700" ] && ok "état de l'agent à zcs-ng-acme, 700" \
  || ko "état de l'agent : $(stat -c '%U:%G %a' "$ETAT_AGENT" 2>&1)"
# Une trace vide ne prouverait rien : ce contrôle exige au moins un appel.
if [ ! -s "$TRACE/nginx" ]; then ko "nginx jamais appelé"
elif grep -qv '^zimbra ' "$TRACE/nginx"; then ko "nginx appelé hors de zimbra : $(grep -v '^zimbra ' "$TRACE/nginx" | head -n 1)"
else ok "nginx -t toujours sous zimbra"; fi
grep -q '^zimbra reload' "$TRACE/zmproxyctl" && ok "proxy rechargé" || ko "proxy non rechargé"

# --- le socket : nginx (zimbra) y entre, un autre compte local non, et rien n'écoute en TCP
SOCK=$(sed -n 's/^ListenStream=//p' /usr/lib/systemd/system/zcs-ng-admin.socket)
ligne=$(su -s /bin/bash zimbra -c "timeout 5 perl /usr/local/lib/requete.pl $SOCK /ngadmin/connexion 203.0.113.9" 2>&1)
case "$ligne" in *" 200 "*) ok "page de connexion, par zimbra : $ligne" ;; *) ko "page de connexion, par zimbra : $ligne" ;; esac
useradd -r -M -s /bin/bash autre
if sortie=$(su -s /bin/bash autre -c "timeout 5 perl /usr/local/lib/requete.pl $SOCK /ngadmin/connexion" 2>&1); then ko "un autre compte entre : $sortie"; else ok "un autre compte n'entre pas : $sortie"; fi
[ "$(stat -c '%U:%G %a' "$SOCK")" = "zcs-ng-admin:zimbra 660" ] && ok "socket zcs-ng-admin:zimbra 660" || ko "socket : $(stat -c '%U:%G %a' "$SOCK")"
[ "$(stat -c '%U %a' "$(dirname "$SOCK")")" = "root 755" ] && ok "répertoire du socket à root, 755" || ko "répertoire du socket : $(stat -c '%U %a' "$(dirname "$SOCK")")"
if (exec 3<>/dev/tcp/127.0.0.1/7094) 2>/dev/null; then ko "quelque chose écoute sur 127.0.0.1:7094"; else ok "rien sur 127.0.0.1:7094"; fi
if sortie=$(su -s /bin/bash autre -c "perl /usr/local/lib/prendre.pl $SOCK" 2>&1); then ko "service actif : un autre compte prend le socket"; else ok "service actif : un autre compte ne prend pas le socket ($sortie)"; fi

# --- les sockets de l'agent : la console (zcs-ng-admin) entre dans console.sock, nginx (zimbra) dans
# defi.sock, l'agent (zcs-ng-acme) dans ceux des gestes et de la relance ; personne d'autre
AS=$(sed -n 's/^ListenStream=//p' "$SD/zcs-ng-admin-acme.socket")
DS=$(sed -n 's/^ListenStream=//p' "$SD/zcs-ng-admin-acme-defi.socket")
GS=$(sed -n 's/^ListenStream=//p' "$SD/zcs-ng-admin-acme-gestes.socket")
RS=$(sed -n 's/^ListenStream=//p' "$SD/zcs-ng-admin-acme-relance.socket")
for p in "$AS=zcs-ng-acme:zcs-ng-admin 660" "$DS=zcs-ng-acme:zimbra 660" "$GS=root:zcs-ng-acme 660" "$RS=root:zcs-ng-acme 660"; do
  f=${p%%=*} v=${p#*=}
  [ "$(stat -c '%U:%G %a' "$f")" = "$v" ] && ok "$(basename "$f") $v" || ko "$(basename "$f") : $(stat -c '%U:%G %a' "$f" 2>&1), attendu $v"
done
for r in "$(dirname "$AS")" "$(dirname "$GS")"; do
  [ "$(stat -c '%U %a' "$r")" = "root 755" ] && ok "$r à root, 755" || ko "$r : $(stat -c '%U %a' "$r")"
done
su -s /bin/bash zcs-ng-admin -c "timeout 5 $AGENT_BIN -sante unix:$AS" >/tmp/sortie.log 2>&1 \
  && ok "la console entre dans console.sock : /sante répond" || ko "la console n'entre pas dans console.sock : $(tail -n 1 /tmp/sortie.log)"
refuse "zimbra entre dans console.sock" zimbra "timeout 5 $AGENT_BIN -sante unix:$AS"
refuse "un autre compte entre dans console.sock" autre "timeout 5 $AGENT_BIN -sante unix:$AS"
ligne=$(su -s /bin/bash zimbra -c "timeout 5 perl /usr/local/lib/requete.pl $DS /.well-known/acme-challenge/essai" 2>&1)
case "$ligne" in "HTTP/1."*) ok "nginx entre dans defi.sock : $ligne" ;; *) ko "nginx n'entre pas dans defi.sock : $ligne" ;; esac
refuse "la console entre dans defi.sock" zcs-ng-admin "timeout 5 perl /usr/local/lib/requete.pl $DS /.well-known/acme-challenge/essai"
refuse "un autre compte entre dans defi.sock" autre "timeout 5 perl /usr/local/lib/requete.pl $DS /.well-known/acme-challenge/essai"
for s in "$GS" "$RS"; do
  su -s /bin/bash zcs-ng-acme -c "timeout 5 perl /usr/local/lib/joindre.pl $s" >/tmp/sortie.log 2>&1 \
    && ok "l'agent joint $(basename "$s")" || ko "l'agent ne joint pas $(basename "$s") : $(tail -n 1 /tmp/sortie.log)"
  for c in zimbra zcs-ng-admin autre; do refuse "$c joint $(basename "$s")" "$c" "timeout 5 perl /usr/local/lib/joindre.pl $s"; done
done
for s in "$AS" "$DS" "$GS"; do refuse "un autre compte prend $(basename "$s")" autre "perl /usr/local/lib/prendre.pl $s"; done

# --- le journal d'audit : le service ne peut qu'y ajouter, root non plus ne le réécrit pas
[ "$(stat -c '%U:%G %a' "$JP")" = "root:root 755" ] && ok "$JP à root, 755" || ko "$JP : $(stat -c '%U:%G %a' "$JP")"
[ "$(stat -c '%U:%G %a' "$JD")" = "root:zcs-ng-admin 750" ] && ok "$JD root:zcs-ng-admin 750" || ko "$JD : $(stat -c '%U:%G %a' "$JD")"
[ "$(stat -c '%U:%G %a' "$J")" = "root:zcs-ng-admin 660" ] && ok "journal root:zcs-ng-admin 660" || ko "journal : $(stat -c '%U:%G %a' "$J")"
ajout_seul "$J" && ok "journal en ajout seul : $(lsattr "$J")" || ko "journal sans +a : $(lsattr "$J" 2>&1)"
grep -Eq '"action":"console\.(start|demarrage)"' "$J" && ok "le service a écrit son démarrage au journal" || ko "aucune ligne du service : $(cat "$J"; tail -n 3 "$TRACE/service.log")"
taille=$(stat -c %s "$J")
refuse "le service tronque le journal" zcs-ng-admin ": > $J"
refuse "le service ouvre le journal en écriture sans ajout" zcs-ng-admin "printf X 1<> $J"
refuse "le service retire O_APPEND d'un descripteur ouvert" zcs-ng-admin "perl /usr/local/lib/descripteur.pl $J fcntl"
refuse "le service tronque par un descripteur ouvert en ajout" zcs-ng-admin "perl /usr/local/lib/descripteur.pl $J truncate"
refuse "le service efface le journal" zcs-ng-admin "rm -f $J"
refuse "le service renomme le journal" zcs-ng-admin "mv $J $J.x"
refuse "le service retire l'ajout seul" zcs-ng-admin "chattr -a $J"
refuse "le service crée un fichier dans le répertoire" zcs-ng-admin "touch $JD/autre"
refuse "root tronque le journal" root ": > $J"
refuse "root ouvre le journal en écriture sans ajout" root "printf X 1<> $J"
refuse "root efface le journal" root "rm -f $J"
refuse "zimbra lit le journal" zimbra "cat $J"
[ "$(stat -c %s "$J")" = "$taille" ] && ok "journal intact après ces tentatives ($taille octets)" || ko "taille du journal changée : $taille, puis $(stat -c %s "$J")"
attendu "chaîne du journal intacte" 0 "$BIN" audit verifier "$J"
# Deux consoles sur un journal le fourcheraient : la seconde ne démarre pas.
if sortie=$(su -s /bin/bash zcs-ng-admin -c "timeout 5 $BIN -zimbra https://127.0.0.1:7071 -zimbra-nom mail.exemple.fr -audit $J -ecoute 127.0.0.1:7199" 2>&1); then
  ko "seconde console sur le même journal : démarrée"
else
  case "$sortie" in *"held by another console"*|*"tenu par une autre console"*) ok "seconde console sur le même journal : refusée" ;; *) ko "seconde console : $(echo "$sortie" | tail -n 1)" ;; esac
fi

# --- le journal de l'agent : mêmes règles, sous zcs-ng-acme ; aucun des deux comptes ne lit celui de l'autre
[ "$(stat -c '%U:%G %a' "$JAD")" = "root:zcs-ng-acme 750" ] && ok "$JAD root:zcs-ng-acme 750" || ko "$JAD : $(stat -c '%U:%G %a' "$JAD")"
[ "$(stat -c '%U:%G %a' "$JA")" = "root:zcs-ng-acme 660" ] && ok "journal de l'agent root:zcs-ng-acme 660" || ko "journal de l'agent : $(stat -c '%U:%G %a' "$JA")"
ajout_seul "$JA" && ok "journal de l'agent en ajout seul : $(lsattr "$JA")" || ko "journal de l'agent sans +a : $(lsattr "$JA" 2>&1)"
[ "$(grep -Ec '"action":"agent\.(start|demarrage)"' "$JA")" -gt "${demarrages:-0}" ] && ok "l'agent a écrit son démarrage à son journal" \
  || ko "aucun démarrage de plus au journal de l'agent : $(tail -n 2 "$JA"; tail -n 3 "$TRACE/agent.log")"
taille=$(stat -c %s "$JA")
refuse "l'agent tronque son journal" zcs-ng-acme ": > $JA"
refuse "l'agent ouvre son journal en écriture sans ajout" zcs-ng-acme "printf X 1<> $JA"
refuse "l'agent retire O_APPEND d'un descripteur ouvert" zcs-ng-acme "perl /usr/local/lib/descripteur.pl $JA fcntl"
refuse "l'agent tronque par un descripteur ouvert en ajout" zcs-ng-acme "perl /usr/local/lib/descripteur.pl $JA truncate"
refuse "l'agent efface son journal" zcs-ng-acme "rm -f $JA"
refuse "l'agent renomme son journal" zcs-ng-acme "mv $JA $JA.x"
refuse "l'agent retire l'ajout seul" zcs-ng-acme "chattr -a $JA"
refuse "l'agent crée un fichier dans son répertoire" zcs-ng-acme "touch $JAD/autre"
refuse "root tronque le journal de l'agent" root ": > $JA"
refuse "root efface le journal de l'agent" root "rm -f $JA"
refuse "zimbra lit le journal de l'agent" zimbra "cat $JA"
refuse "la console lit le journal de l'agent" zcs-ng-admin "cat $JA"
refuse "l'agent lit le journal de la console" zcs-ng-acme "cat $J"
[ "$(stat -c %s "$JA")" = "$taille" ] && ok "journal de l'agent intact après ces tentatives ($taille octets)" \
  || ko "taille du journal de l'agent changée : $taille, puis $(stat -c %s "$JA")"
attendu "chaîne du journal de l'agent intacte" 0 "$BIN" audit verifier "$JA"

# --- chaque démarrage remet l'ajout seul ; sans lui, le service ne démarre pas
chattr -a "$J"
systemctl restart zcs-ng-admin.service; sleep 1
ajout_seul "$J" && ok "démarrage : ajout seul remis par ExecStartPre" || ko "démarrage : journal laissé sans +a"
grep -Eq '"action":"console\.(stop|arret)"' "$J" && ok "arrêt écrit au journal" || ko "arrêt non écrit"
attendu "status après la relance" 0 "$CONFIG" status
mv /usr/bin/chattr /usr/bin/chattr.vrai
printf '#!/bin/sh\nexit 1\n' > /usr/bin/chattr; chmod 755 /usr/bin/chattr
/usr/bin/chattr.vrai -a "$J"
systemctl restart zcs-ng-admin.service; sleep 1
pgrep -x zcs-ng-admin >/dev/null && ko "service lancé sur un journal sans ajout seul" || ok "pas d'ajout seul : le service ne démarre pas"
mv -f /usr/bin/chattr.vrai /usr/bin/chattr
systemctl restart zcs-ng-admin.service; sleep 1
attendu "status une fois chattr rendu" 0 "$CONFIG" status
# De même pour l'agent : chaque démarrage remet l'ajout seul à son journal, et son arrêt y est écrit.
arrets=$(grep -Ec '"action":"agent\.(stop|arret)"' "$JA")
demarrages=$(grep -Ec '"action":"agent\.(start|demarrage)"' "$JA")
chattr -a "$JA"
systemctl restart zcs-ng-admin-acme.service
attendre_agent || ko "agent sans réponse après sa relance : $(tail -n 3 "$TRACE/agent.log")"
ajout_seul "$JA" && ok "démarrage de l'agent : ajout seul remis par ExecStartPre" || ko "démarrage de l'agent : journal laissé sans +a"
[ "$(grep -Ec '"action":"agent\.(stop|arret)"' "$JA")" -gt "$arrets" ] && [ "$(grep -Ec '"action":"agent\.(start|demarrage)"' "$JA")" -gt "$demarrages" ] \
  && ok "relance de l'agent : son arrêt et son démarrage écrits à son journal" || ko "relance de l'agent : $(tail -n 2 "$JA")"
attendu "status après la relance de l'agent" 0 "$CONFIG" status

# --- rotation : renommage, nouveau fichier en ajout seul, la console le rouvre, la chaîne continue
# Les deux blocs de la rotation : la console, puis l'agent. Une seconde au moins entre deux rotations : le nom
# d'un fichier tourné porte ses secondes (dateformat -%Y%m%d-%s), et deux noms égaux se heurteraient.
tourner() {
  sleep 1
  if command -v logrotate >/dev/null; then
    logrotate -f -s /var/tmp/logrotate.state "$ROT" >/tmp/logrotate.log 2>&1
  else
    # Ordre de logrotate, bloc par bloc : firstaction, prerotate, renommage, create, postrotate,
    # suppression, lastaction.
    "$OUTIL" avant-rotation && mv "$J" "$J-$(date +%Y%m%d-%s)" \
      && install -o root -g zcs-ng-admin -m 0660 /dev/null "$J" \
      && "$OUTIL" apres-rotation && "$OUTIL" fin-rotation \
      && "$OUTIL" avant-rotation-acme && mv "$JA" "$JA-$(date +%Y%m%d-%s)" \
      && install -o root -g zcs-ng-acme -m 0660 /dev/null "$JA" \
      && "$OUTIL" apres-rotation-acme && "$OUTIL" fin-rotation-acme
  fi
}
if command -v logrotate >/dev/null; then ok "rotation par logrotate $(logrotate --version 2>&1 | head -n 1)"; else ok "logrotate absent : rotation rejouée dans son ordre"; fi
attendu "rotation" 0 tourner
T1=$(dernier "$J")
[ -f "$T1" ] && [ "$(stat -c '%U:%G %a' "$T1")" = "root:zcs-ng-admin 440" ] && ajout_seul "$T1" && ok "fichier tourné root:zcs-ng-admin 440, en ajout seul" || ko "fichier tourné : $(stat -c '%U:%G %a' "$T1" 2>&1) $(lsattr "$T1" 2>&1)"
[ "$(stat -c '%U:%G %a' "$J")" = "root:zcs-ng-admin 660" ] && ajout_seul "$J" && ok "nouveau journal 660, en ajout seul" || ko "nouveau journal : $(stat -c '%U:%G %a' "$J") $(lsattr "$J" 2>&1)"
grep -Eq '"action":"journal\.(join|raccord)"' "$J" && ok "la console a rouvert son journal (journal.join)" || ko "pas de journal.join : $(cat "$J")"
attendu "chaîne intacte d'un fichier à l'autre" 0 "$BIN" audit verifier "$T1" "$J"
refuse "le service écrit dans le fichier tourné" zcs-ng-admin "echo x >> $T1"
TA1=$(dernier "$JA")
[ -f "$TA1" ] && [ "$(stat -c '%U:%G %a' "$TA1")" = "root:zcs-ng-acme 440" ] && ajout_seul "$TA1" \
  && ok "fichier tourné de l'agent root:zcs-ng-acme 440, en ajout seul" || ko "fichier tourné de l'agent : $(stat -c '%U:%G %a' "$TA1" 2>&1) $(lsattr "$TA1" 2>&1)"
[ "$(stat -c '%U:%G %a' "$JA")" = "root:zcs-ng-acme 660" ] && ajout_seul "$JA" && ok "nouveau journal de l'agent 660, en ajout seul" \
  || ko "nouveau journal de l'agent : $(stat -c '%U:%G %a' "$JA") $(lsattr "$JA" 2>&1)"
head -n 1 "$JA" | grep -Eq '"action":"journal\.(join|raccord)"' && ok "l'agent a rouvert son journal (journal.join en tête)" \
  || ko "pas de journal.join en tête du journal de l'agent : $(head -n 1 "$JA")"
attendu "chaîne de l'agent intacte d'un fichier à l'autre" 0 "$BIN" audit verifier "$TA1" "$JA"
refuse "l'agent écrit dans son fichier tourné" zcs-ng-acme "echo x >> $TA1"
# Console arrêtée pendant une rotation : à son retour, elle reprend la chaîne au fichier tourné.
systemctl stop zcs-ng-admin.service
chattr -a "$T1"; mv "$T1" "$J-20261001-1790812800"; chattr +a "$J-20261001-1790812800"
attendu "rotation, console arrêtée" 0 tourner
systemctl start zcs-ng-admin.service; sleep 1
T1=$(dernier "$J")
CHAINE="$J-20261001-1790812800 $T1 $J" # les fichiers du journal, du plus ancien au courant
attendu "chaîne reprise après une rotation faite console arrêtée" 0 "$BIN" audit verifier $CHAINE
# L'agent, lui, tournait : son journal a suivi la même rotation, par SIGHUP.
attendu "chaîne de l'agent après deux rotations" 0 chaine_agent
if command -v logrotate >/dev/null; then
  # Rétention : un mois gardé. Les plus anciens, en ajout seul, sont effacés quand même.
  for d in 20250101-1735689600 20250201-1738368000; do printf '{}\n' > "$J-$d"; chown root:zcs-ng-admin "$J-$d"; chmod 0440 "$J-$d"; chattr +a "$J-$d"; done
  chattr -a "$T1"; mv "$T1" "$J-20261101-1793491200"; chattr +a "$J-20261101-1793491200"
  attendu "install, rétention d'un mois" 0 "$CONFIG" install --retention 1
  grep -q '^    rotate 1$' "$ROT" && grep -q '^ADMIN_RETENTION=1$' "$CONF" && ok "rétention 1 posée" || ko "rétention : $(grep rotate "$ROT")"
  attendu "rotation avec rétention" 0 tourner
  T1=$(dernier "$J")
  restants=$(ls "$J"-* | wc -l)
  [ "$restants" -eq 1 ] && [ "$T1" != "$J-20261101-1793491200" ] && ok "rétention : seul le dernier fichier tourné reste" || ko "rétention : $(ls "$J"-* | tr '\n' ' ') ; $(tail -n 3 /tmp/logrotate.log)"
  CHAINE="$T1 $J"
  attendu "chaîne intacte après la rétention" 0 "$BIN" audit verifier $CHAINE
  [ "$(ls -1d "$JA"-[0-9]* | wc -l)" -eq 1 ] && ok "rétention : un seul fichier tourné de l'agent reste" || ko "rétention de l'agent : $(ls "$JA"-* | tr '\n' ' ')"
  attendu "chaîne de l'agent intacte après la rétention" 0 chaine_agent
  attendu "install, rétention rendue à 12" 0 "$CONFIG" install --retention 12
fi

# --- zmfixperms rend /opt/zimbra/conf à zimbra, et -extended bien plus : rien de nous n'y est
chown -R zimbra:zimbra /opt/zimbra/conf
for f in /opt/zimbra/a* /opt/zimbra/[c-hj-ot-z]* /opt/zimbra/s[a-su-z]*; do [ -e "$f" ] && chown -R zimbra:zimbra "$f"; done
n=$(find "$ARBRE" "$CONFIG" "$E" ! -user root | wc -l)
[ "$n" -eq 0 ] && ok "zmfixperms -extended simulé : tout reste à root" || ko "zmfixperms simulé : $n entrée(s) hors root"
attendu "status après zmfixperms" 0 "$CONFIG" status

# --- rejouable
echo "# posé par l'essai" >> "$ACME_CONF"
attendu "install rejoué, valeurs reprises de la configuration" 0 "$CONFIG" install
grep -qxF "# posé par l'essai" "$ACME_CONF" && ok "acme.conf de l'exploitant gardé par install" || ko "acme.conf réécrit par install"
grep -q '^ADMIN_ZIMBRA_NOM=mail.exemple.fr$' "$CONF" && grep -q '^ADMIN_RETENTION=12$' "$CONF" && ok "nom et rétention conservés" || ko "valeurs perdues : $(cat "$CONF")"

# --- une erreur nginx rend l'état d'avant, service compris
cp "$ROUTE" /tmp/route.avant; cp "$CONF" /tmp/conf.avant; cp "$ROT" /tmp/rotation.avant; cp "$ACME_CONF" /tmp/acme.avant
touch "$TRACE/nginx-refuse"
attendu "install refusé par nginx" 4 "$CONFIG" install --zimbra-nom autre.exemple.fr --retention 24
rm -f "$TRACE/nginx-refuse"
cmp -s "$ROUTE" /tmp/route.avant && cmp -s "$CONF" /tmp/conf.avant && cmp -s "$ROT" /tmp/rotation.avant \
  && ok "route, configuration et rotation d'avant rendues" || ko "état d'avant non rendu : $(grep -h 'NOM\|rotate' "$CONF" "$ROT" | tr '\n' ' ')"
cmp -s "$ACME_CONF" /tmp/acme.avant && [ -f "$ROUTE_HTTP" ] && [ -f "$ROUTE_HTTPS" ] && ok "acme.conf et routes du défi d'avant rendus" \
  || ko "acme.conf ou routes du défi non rendus"
attendu "status après le refus" 0 "$CONFIG" status

# --- un zimbra-proxy d'avant GA.2 : la variable manque, nginx refuse, la cause est dite
printf 'nginx: [emerg] unknown "zcsng_client_addr" variable\n\033]0;titre\007\n' > "$TRACE/nginx-refuse"
attendu "install sur un zimbra-proxy sans \$zcsng_client_addr" 4 "$CONFIG" install
rm -f "$TRACE/nginx-refuse"
grep -q 'archive zcs-ng GA.2' /tmp/sortie.log && ok "cause dite : GA.2" || ko "cause non dite : $(tail -n 3 /tmp/sortie.log | tr '\n' ' ')"
LC_ALL=C grep -q $'[\033\007]' /tmp/sortie.log && ko "caractère de contrôle de zimbra recopié" || ok "sortie de nginx -t sans caractère de contrôle"
attendu "status après le refus, sans la variable" 0 "$CONFIG" status

# --- un service qui ne démarre pas rend l'état d'avant
mv "$BIN" "$BIN.garde"; printf '#!/bin/sh\nexit 1\n' > "$BIN"; chmod 755 "$BIN"
attendu "install avec un service mort" 5 "$CONFIG" install --zimbra-nom autre.exemple.fr
# La doublure lance en arrière-plan : laisser le dernier lancement du binaire mort se finir, sinon il
# prendrait le vrai binaire une fois remis, à côté de celui que lance restart.
for _ in $(seq 1 20); do systemctl is-active --quiet zcs-ng-admin.service || break; sleep 0.5; done
mv -f "$BIN.garde" "$BIN"
cmp -s "$CONF" /tmp/conf.avant && ok "service mort : configuration d'avant rendue" || ko "service mort : configuration non rendue"
systemctl restart zcs-ng-admin.service; sleep 1
attendu "status une fois le binaire remis" 0 "$CONFIG" status

# --- un agent qui ne démarre pas rend l'état d'avant, console comprise
cp "$CONF" /tmp/conf.avant
mv "$AGENT_BIN" "$AGENT_BIN.garde"; printf '#!/bin/sh\nexit 1\n' > "$AGENT_BIN"; chmod 755 "$AGENT_BIN"
attendu "install avec un agent mort" 5 "$CONFIG" install --zimbra-nom autre.exemple.fr
grep -q "l'agent Let's Encrypt ne répond pas : état d'avant remis" /tmp/sortie.log && ok "cause dite : l'agent" || ko "cause non dite : $(tail -n 2 /tmp/sortie.log)"
for _ in $(seq 1 20); do systemctl is-active --quiet zcs-ng-admin-acme.service || break; sleep 0.5; done
mv -f "$AGENT_BIN.garde" "$AGENT_BIN"
cmp -s "$CONF" /tmp/conf.avant && ok "agent mort : configuration d'avant rendue" || ko "agent mort : configuration non rendue"
systemctl restart zcs-ng-admin-acme.service
attendre_agent || ko "agent sans réponse une fois remis : $(tail -n 3 "$TRACE/agent.log")"
attendu "status une fois l'agent remis" 0 "$CONFIG" status

# --- la CA par défaut, et --zimbra-ca "" qui l'écarte
mkdir -p /opt/zimbra/conf/ca; echo 'pas un certificat' > /opt/zimbra/conf/ca/ca.pem; chmod 644 /opt/zimbra/conf/ca/ca.pem
attendu "ca.pem repris par défaut, invalide : le service refuse" 5 "$CONFIG" install
attendre_console && ok "CA invalide : la console remise répond" \
  || ko "CA invalide : la console remise ne répond pas : $(tail -n 3 "$TRACE/service.log" | tr '\n' ' ')"
attendu "status après la CA invalide" 0 "$CONFIG" status
attendu "--zimbra-ca vide : système seul" 0 "$CONFIG" install --zimbra-ca ""
grep -q '^ADMIN_ZIMBRA_CA=$' "$CONF" && ok "CA vide conservée" || ko "CA : $(grep '^ADMIN_ZIMBRA_CA' "$CONF")"
rm -f /opt/zimbra/conf/ca/ca.pem

# --- proxy arrêté : install réussit, la route vaudra au démarrage
touch "$TRACE/proxy-arrete"
attendu "install, proxy arrêté" 0 "$CONFIG" install
rm -f "$TRACE/proxy-arrete"

# --- bascule depuis un service lancé sans son socket (démarré à la main) : install l'arrête d'abord
if pgrep -x zcs-ng-admin >/dev/null; then
  rm -f "$TRACE/socket"
  attendu "install, service actif sans son socket" 0 "$CONFIG" install
  systemctl is-active zcs-ng-admin.socket && systemctl is-active zcs-ng-admin.service \
    && ok "bascule : socket et service actifs" || ko "bascule : socket ou service inactif"
else
  ko "bascule : aucun service lancé pour l'essai"
fi
# De même pour l'agent lancé sans son socket principal : install l'arrête, puis prend ses sockets.
if agent_pid >/dev/null; then
  rm -f "$TRACE/socket-zcs-ng-admin-acme.socket"
  attendu "install, agent actif sans son socket" 0 "$CONFIG" install
  systemctl is-active zcs-ng-admin-acme.socket && systemctl is-active zcs-ng-admin-acme.service \
    && ok "bascule de l'agent : sockets et agent actifs" || ko "bascule de l'agent : socket ou agent inactif"
else
  ko "bascule de l'agent : aucun agent lancé pour l'essai"
fi

# --- une mise à jour relance un module actif, et le journal suit
lignes=$(wc -l < "$J")
lignes_a=$(wc -l < "$JA")
: > "$TRACE/systemctl"
dpkg --force-depends -i "$DEB" >/tmp/dpkg.log 2>&1 || ko "mise à jour dpkg : $(tail -n 3 /tmp/dpkg.log)"
grep -q '^restart zcs-ng-admin.service' "$TRACE/systemctl" && ok "mise à jour : service relancé" || ko "mise à jour : service non relancé"
grep -q '^restart zcs-ng-admin-acme.service' "$TRACE/systemctl" && ok "mise à jour : agent relancé" || ko "mise à jour : agent non relancé"
attendre_agent || ko "agent sans réponse après la mise à jour"
[ "$(wc -l < "$JA")" -gt "$lignes_a" ] && ajout_seul "$JA" && ok "mise à jour : journal de l'agent gardé, en ajout seul, et continué" \
  || ko "mise à jour : journal de l'agent"
[ "$(wc -l < "$J")" -gt "$lignes" ] && ajout_seul "$J" && ok "mise à jour : journal gardé, en ajout seul, et continué" || ko "mise à jour : journal"

# --- coupure d'urgence, même si nginx refuse : la route ne revient pas, le journal reste
touch "$TRACE/nginx-refuse"
attendu "remove, nginx refuse" 4 "$CONFIG" remove
grep -q "arrêt de l'agent Let's Encrypt : un déploiement en cours va d'abord au bout" /tmp/sortie.log && ok "remove dit l'arrêt de l'agent" \
  || ko "remove ne dit pas l'arrêt de l'agent : $(head -n 2 /tmp/sortie.log)"
rm -f "$TRACE/nginx-refuse"
service_arrete "remove, nginx refuse"
[ ! -e "$ROUTE" ] && ok "remove, nginx refuse : route retirée" || ko "remove, nginx refuse : route revenue"
[ ! -e "$ROT" ] && ok "remove : rotation retirée" || ko "remove : rotation restante"
[ ! -e "$TRACE/active-zcs-ng-admin.service" ] && [ ! -e "$TRACE/active-zcs-ng-admin.socket" ] && ok "remove : service et socket désactivés" || ko "remove : service ou socket encore activé"
[ ! -e "$SOCK" ] && ok "remove : socket retiré" || ko "remove : socket restant"
[ ! -e "$ROUTE_HTTP" ] && [ ! -e "$ROUTE_HTTPS" ] && ok "remove : routes du défi retirées" || ko "remove : route du défi restante"
[ -f "$ACME_CONF" ] && ok "remove : acme.conf gardé" || ko "remove : acme.conf retiré"
n=0; for u in $UNITES_AGENT; do [ -e "$TRACE/active-$u" ] && n=$((n + 1)); done
[ "$n" -eq 0 ] && ok "remove : agent et ses quatre sockets désactivés" || ko "remove : $n unité(s) de l'agent encore activée(s)"
n=0; for s in "$AS" "$DS" "$GS" "$RS"; do [ -e "$s" ] && n=$((n + 1)); done
[ "$n" -eq 0 ] && ok "remove : sockets de l'agent, des gestes et de la relance retirés" || ko "remove : $n socket(s) de l'agent restant(s)"
attendu "status après la coupure" 3 "$CONFIG" status
if sortie=$(su -s /bin/bash autre -c "perl /usr/local/lib/prendre.pl $SOCK" 2>&1); then ko "service coupé : un autre compte prend le socket"; else ok "service coupé : un autre compte ne prend pas le socket ($sortie)"; fi
ajout_seul "$J" && grep -Eq '"action":"console\.(stop|arret)"' "$J" && ok "remove : journal gardé, en ajout seul" || ko "remove : journal"
attendu "remove : chaîne intacte" 0 "$BIN" audit verifier $CHAINE
ajout_seul "$JA" && tail -n 1 "$JA" | grep -Eq '"action":"agent\.(stop|arret)"' && ok "remove : journal de l'agent gardé, en ajout seul, son arrêt en dernier" \
  || ko "remove : journal de l'agent : $(tail -n 1 "$JA")"
attendu "remove : chaîne de l'agent intacte" 0 chaine_agent
# remove rend l'état d'avant la première installation, hors ce qui reste exprès : la configuration et
# acme.conf, repris à la réinstallation (comme zcs-ng-eas), et les journaux, qu'on n'efface jamais.
final=$(etat_systeme | grep -v -e "présent : $CONF\$" -e "présent : $ACME_CONF\$" -e "présent : /etc/zcs-ng-admin\$")
[ "$final" = "$initial" ] && ok "remove : état d'avant l'installation, hors configuration, acme.conf et journaux" || ko "remove : état changé : $(diff <(echo "$initial") <(echo "$final") | tr '\n' ' ')"

# --- un module coupé ne revient pas avec une mise à jour
: > "$TRACE/systemctl"
dpkg --force-depends -i "$DEB" >/tmp/dpkg.log 2>&1 || ko "mise à jour dpkg : $(tail -n 3 /tmp/dpkg.log)"
[ ! -e "$ROUTE" ] && [ ! -e "$ROUTE_HTTP" ] && ! pgrep -x zcs-ng-admin >/dev/null && ! agent_pid >/dev/null \
  && ok "module coupé : la mise à jour ne le rétablit pas" || ko "module coupé rétabli par la mise à jour"
attendu "remove rejoué" 0 "$CONFIG" remove
grep -q "acme.conf reste" /tmp/sortie.log && ok "remove dit ce qui reste : journaux et acme.conf" || ko "remove : $(tail -n 1 /tmp/sortie.log)"

# --- réinstallation : la chaîne continue dans le même fichier
attendu "réinstallation" 0 "$CONFIG" install
attendu "réinstallation : chaîne intacte" 0 "$BIN" audit verifier $CHAINE
attendu "réinstallation : chaîne de l'agent intacte" 0 chaine_agent

# --- la coupure tient même si ce qui tourne sous zimbra bloque, et son délai est borné
touch "$TRACE/nginx-bloque"
debut=$SECONDS
attendu "remove, zimbra bloqué" 4 "$CONFIG" remove
duree=$((SECONDS - debut))
rm -f "$TRACE/nginx-bloque"
pkill -x sleep
service_arrete "zimbra bloqué"
[ ! -e "$ROUTE" ] && ok "zimbra bloqué : route retirée" || ko "zimbra bloqué : route restante"
if [ "$duree" -ge 25 ] && [ "$duree" -le 45 ]; then ok "zimbra bloqué : délai tenu, ${duree} s"; else ko "zimbra bloqué : ${duree} s"; fi

# --- la coupure n'attend pas le verrou pour arrêter le service
attendu "install avant le verrou" 0 "$CONFIG" install
flock /run/zcs-ng-admin-config.lock sleep 4 &
verrou=$!
sleep 1
attendu "remove, verrou tenu" 0 "$CONFIG" remove
service_arrete "verrou tenu"
# Le seul flock : l'écoute sur le port 80 vit jusqu'à la fin de l'essai, un wait nu ne rendrait jamais la main.
wait "$verrou"

# --- suppression, puis purge : le journal d'audit reste
attendu "install avant suppression" 0 "$CONFIG" install
dpkg --remove zcs-ng-admin >/tmp/dpkg.log 2>&1 || ko "dpkg --remove : $(tail -n 3 /tmp/dpkg.log)"
[ ! -e "$ROUTE" ] && [ ! -e "$ROUTE_HTTP" ] && [ ! -e "$ROUTE_HTTPS" ] && [ ! -e "$ROT" ] && ok "dpkg --remove retire les routes et la rotation" \
  || ko "dpkg --remove laisse une route ou la rotation"
service_arrete "dpkg --remove"
touch "$ROUTE" "$ROUTE_HTTPS" # des routes que prerm n'aurait pas pu retirer
lignes=$(wc -l < "$J")
lignes_a=$(wc -l < "$JA")
dpkg --purge zcs-ng-admin >/tmp/dpkg.log 2>&1 || ko "dpkg --purge : $(tail -n 3 /tmp/dpkg.log)"
[ ! -e "$ROUTE" ] && [ ! -e "$ROUTE_HTTPS" ] && ok "purge : routes résiduelles retirées" || ko "purge : route résiduelle restante"
[ ! -e /etc/zcs-ng-admin ] && ok "purge : configuration retirée" || ko "purge : configuration restante"
getent passwd zcs-ng-admin >/dev/null && ko "purge : utilisateur restant" || ok "purge : utilisateur retiré"
[ -f "$J" ] && ajout_seul "$J" && [ "$(wc -l < "$J")" -eq "$lignes" ] && ok "purge : journal d'audit gardé, en ajout seul, intact" || ko "purge : journal d'audit touché"
grep -q "journal d'audit gardé" /tmp/dpkg.log && ok "purge : l'exploitant est prévenu" || ko "purge : rien dit du journal"
[ ! -e "$ETAT_AGENT" ] && ok "purge : état de l'agent effacé" || ko "purge : $ETAT_AGENT restant"
getent passwd zcs-ng-acme >/dev/null && ko "purge : zcs-ng-acme restant" || ok "purge : zcs-ng-acme retiré"
[ -f "$JA" ] && ajout_seul "$JA" && [ "$(wc -l < "$JA")" -eq "$lignes_a" ] && ok "purge : journal de l'agent gardé, en ajout seul, intact" \
  || ko "purge : journal de l'agent touché"
grep -q "journal de l'agent Let's Encrypt gardé" /tmp/dpkg.log && ok "purge : l'exploitant est prévenu pour l'agent" || ko "purge : rien dit du journal de l'agent"

# --- des groupes restés d'une installation passée ne bloquent pas dpkg
groupadd -r zcs-ng-admin
getent group zcs-ng-acme >/dev/null || groupadd -r zcs-ng-acme
dpkg --force-depends -i "$DEB" >/tmp/dpkg.log 2>&1 && ok "groupes résiduels : installation réussie" || ko "groupes résiduels : $(tail -n 3 /tmp/dpkg.log)"
[ "$(id -gn zcs-ng-acme 2>&1)" = zcs-ng-acme ] && ok "groupe résiduel : zcs-ng-acme le reprend" || ko "zcs-ng-acme : $(id zcs-ng-acme 2>&1)"
dpkg --purge zcs-ng-admin >/dev/null 2>&1

# Fin d'essai : aucun appel à nginx hors de zimbra sur tout le parcours, remove compris.
if [ -s "$TRACE/nginx" ] && ! grep -qv '^zimbra ' "$TRACE/nginx"; then ok "$(wc -l < "$TRACE/nginx") appels à nginx, tous sous zimbra"; else ko "appel à nginx hors de zimbra"; fi

[ "$echec" -eq 0 ] && echo "RÉSULTAT : conforme" || echo "RÉSULTAT : en échec"
exit "$echec"
