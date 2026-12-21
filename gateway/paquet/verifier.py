# SPDX-License-Identifier: AGPL-3.0-or-later
"""Vérifie un fluid-ng-gateway construit, indépendamment du constructeur.

Usage : python3 -I gateway/paquet/verifier.py <fluid-ng-gateway.deb>

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre ;
- binaire conforme à source.json, statique, à la version du paquet, ni setuid ni modifiable par un
  autre que root ; ses chemins par défaut (configuration, état, journal d'audit) sont ceux de l'unité
  et des scripts ;
- rien des scripts n'écrit sous /opt : zmfixperms y rend des arbres à zimbra ;
- contrat de module : aucun script de maintenance n'active ou ne démarre l'unité, aucun ne rend quoi
  que ce soit à zimbra ; tout passage par zimbra est borné et sans le terminal de root ;
- unité sous son propre utilisateur, durcie, sans capacité, sur le socket de systemd, ne joignant que
  la boucle locale, sans accès à /opt/zimbra, n'écrivant que son répertoire d'état (0700) et son
  journal d'audit, que l'outil du journal remet en ajout seul avant chaque démarrage ;
- socket Unix au groupe zimbra seul ; celui du webmail au groupe fluid-ng-front, passé au service sous
  le nom front, que la santé ne demande que sous l'utilisateur du webmail ;
- route : /mcp seulement, vers ce socket, l'adresse du client par $fluidng_client_addr, limitée par
  adresse, 1 Mio, sans tampon sur disque ; la zone de la limite dans le contexte http, sur une clé
  tirée de cette adresse seule : une IPv6 par sa /64, une IPv4 (même écrite en IPv6) et une forme
  que nginx n'écrit pas par elles-mêmes, ce que limit_key() rejoue sur des adresses tirées au sort ;
- rotation du journal : renommage sans copie ni compression, recréé pour le service, l'attribut
  d'ajout seul rendu par l'outil du journal ;
- install refuse quand le port 7073 n'est pas fermé au réseau, et la santé se demande sous
  l'utilisateur du service ;
- copyright : l'AGPL, la licence de chaque module lié et celle de Go.
"""
import hashlib
import json
import re
import sys
import tarfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((HERE / "source.json").read_text(encoding="utf-8"))
ALLOWED_PREFIXES = ("usr/lib/fluid-ng-gateway/", "usr/sbin/fluid-ng-gateway", "usr/share/doc/fluid-ng-gateway/",
                    "usr/lib/systemd/system/fluid-ng-gateway.", "usr/lib/systemd/system/fluid-ng-gateway-front.socket",
                    "usr/lib/systemd/system/fluid-ng-gateway-admin.socket")
BINARY = "usr/sbin/fluid-ng-gateway"
CONFIG = "usr/sbin/fluid-ng-gateway-config"
UNIT = "usr/lib/systemd/system/fluid-ng-gateway.service"
UNIT_SOCKET = "usr/lib/systemd/system/fluid-ng-gateway.socket"
UNIT_FRONT = "usr/lib/systemd/system/fluid-ng-gateway-front.socket"
UNIT_ADMIN = "usr/lib/systemd/system/fluid-ng-gateway-admin.socket"
ROUTE = "usr/lib/fluid-ng-gateway/fluid-ng-gateway.https.conf"
GLOBAL = "usr/lib/fluid-ng-gateway/fluid-ng-gateway.global.conf"
JOURNAL_TOOL = "usr/lib/fluid-ng-gateway/fluid-ng-gateway-journal"
ROTATION = "usr/lib/fluid-ng-gateway/logrotate"
COPYRIGHT = "usr/share/doc/fluid-ng-gateway/copyright"
THIRD_PARTY = "usr/share/doc/fluid-ng-gateway/THIRD_PARTY.md"
README = "usr/share/doc/fluid-ng-gateway/README.fluid-ng"
SOCKET = "/run/fluid-ng-gateway/mcp.sock"
FRONT_SOCKET = "/run/fluid-ng-gateway/front.sock"
ADMIN_SOCKET = "/run/fluid-ng-gateway/admin.sock"
CONF = "/etc/fluid-ng-gateway/gateway.json"
STATE = "/var/lib/fluid-ng-gateway"
AUDIT_DIR = "/var/log/fluid-ng/gateway"
AUDIT = AUDIT_DIR + "/audit.jsonl"
DEPENDS = "fluid-ng-nginx-d, curl, e2fsprogs, iproute2, logrotate"
HARDENING = ("NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
             "ProtectProc=invisible", "ProcSubset=pid", "ProtectKernelTunables=yes", "ProtectKernelModules=yes",
             "ProtectKernelLogs=yes", "ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes",
             "RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "LockPersonality=yes",
             "MemoryDenyWriteExecute=yes", "SystemCallArchitectures=native", "SystemCallFilter=@system-service",
             "UMask=0077", "CapabilityBoundingSet=", "AmbientCapabilities=", "IPAddressDeny=any", "IPAddressAllow=localhost",
             "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX", "InaccessiblePaths=/opt/zimbra",
             "StateDirectory=fluid-ng-gateway", "StateDirectoryMode=0700", f"ReadWritePaths={AUDIT_DIR}",
             "MemoryMax=512M", "TasksMax=256", "OOMScoreAdjust=500")
ROTATION_OPTIONS = ("monthly", "dateext", "dateformat -%Y%m%d-%s", "missingok", "notifempty", "nocompress", "nocopytruncate",
                    "create 0660 root fluid-ng-gateway")


def control(path):
    name, raw = deb.lire_membre(path, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(name, raw), mode="r:") as t:
        return {m.name.removeprefix("./"): t.extractfile(m).read().decode() for m in t if m.isfile()}


def data(path):
    """Yields (name without ./, member, content or None) from data.tar."""
    name, raw = deb.lire_membre(path, "data.tar")
    with tarfile.open(fileobj=deb.decompresseur(name, raw), mode="r|") as t:
        for m in t:
            yield m.name.removeprefix("./").rstrip("/"), m, t.extractfile(m).read() if m.isfile() else None


def static(binary):
    """No PT_INTERP segment in the ELF: no loader, so nothing linked dynamically."""
    if binary[:5] != b"\x7fELF\x02" or int.from_bytes(binary[18:20], "little") != 62:
        return False
    table = int.from_bytes(binary[32:40], "little")
    size, count = int.from_bytes(binary[54:56], "little"), int.from_bytes(binary[56:58], "little")
    return all(int.from_bytes(binary[table + i * size:table + i * size + 4], "little") != 3 for i in range(count))


def active_lines(text):
    return [l for l in text.splitlines() if l.strip() and not l.lstrip().startswith("#")]


def ntop6(a):
    """An IPv6 address as nginx writes it (ngx_inet6_ntop): lowercase, no leading zero, the first
    longest run of two zero groups or more as "::"."""
    w = [int.from_bytes(a.packed[i:i + 2], "big") for i in range(0, 16, 2)]
    best, bestlen, n = -1, 0, 0
    for i in range(9):
        if i < 8 and w[i] == 0:
            n += 1
            continue
        if n > bestlen:
            best, bestlen = i - n, n
        n = 0
    if bestlen < 2:
        return ":".join(f"{x:x}" for x in w)
    return ":".join(f"{x:x}" for x in w[:best]) + "::" + ":".join(f"{x:x}" for x in w[best + bestlen:])


def limit_key(text):
    """Checks the zone's key: the map from $fluidng_client_addr, its rules tried in order as nginx tries
    them, on addresses drawn at random as nginx writes them. Two IPv6 addresses have one key exactly
    when they share their /64; an IPv4 address inside IPv6 (::ffff:0:0/96, 64:ff9b::/96), an IPv4
    address and a form nginx does not write are keyed by themselves. Returns the errors."""
    import ipaddress
    import random
    errors = []
    lines = [l.strip() for l in active_lines(text)]
    try:
        start = lines.index("map $fluidng_client_addr $fluidng_gateway_key {")
        end = lines.index("}", start)
    except ValueError:
        return ["zone : pas de map $fluidng_client_addr $fluidng_gateway_key { … }"]
    rules, default = [], None
    for line in lines[start + 1:end]:
        m = re.fullmatch(r'"~([^"]+)"\s+("?)((?:\$fluidng_client_addr|\$[1-9]|[0:])(?:[:]?(?:\$[1-9]|0))*)\2;', line)
        if m:
            rules.append((re.compile(m.group(1)), m.group(3)))
        elif line == "default $fluidng_client_addr;":
            default = line
        else:
            errors.append(f"zone : ligne de la map non reconnue : {line}")
    zones = [l for l in lines[:start] + lines[end + 1:]]
    if default is None:
        errors.append("zone : la map n'a pas default $fluidng_client_addr")
    if len(zones) != 1 or not re.fullmatch(r"limit_req_zone \$fluidng_gateway_key zone=fluid_ng_gateway:\d+m rate=\d+r/s;", zones[0]):
        errors.append(f"zone : une ligne limit_req_zone sur $fluidng_gateway_key attendue, vu {zones}")
    if errors:
        return errors

    def key(addr):
        for rx, value in rules:
            m = rx.search(addr)
            if m:
                out = value.replace("$fluidng_client_addr", addr)
                for i in range(9, 0, -1):
                    out = out.replace(f"${i}", m.group(i) if i <= rx.groups else "")
                return out
        return addr

    special = [ipaddress.ip_network("::ffff:0:0/96"), ipaddress.ip_network("64:ff9b::/96")]
    rng = random.Random(64)
    words = [0, 0, 0, 0, 1, 0xffff, 0xdb8, 0x2001, 7, 0x64, 0xff9b]
    addrs = [ipaddress.IPv6Address(b"".join((rng.choice(words) if rng.random() < 0.8 else rng.randrange(65536))
                                            .to_bytes(2, "big") for _ in range(8))) for _ in range(20000)]
    addrs += [ipaddress.IPv6Address(a) for a in ("::", "::1", "1::", "::1:2:3:4:5", "1::2:3:4:5:6", "::1:2:3:4:5:6",
                                                 "1:2:3::", "::ffff:0:0", "64:ff9b::1", "64:ff9b::1:0:0:1")]
    nets_of, keys_of = {}, {}
    for a in addrs:
        text6 = ntop6(a)
        k = key(text6)
        if any(a in n for n in special):
            if k != text6:
                errors.append(f"zone : {text6}, une IPv4 dans IPv6, prend la clé {k}")
            continue
        net = ipaddress.ip_network(f"{a}/64", strict=False)
        nets_of.setdefault(k, set()).add(net)
        keys_of.setdefault(net, set()).add(k)
    errors += [f"zone : la clé {k} sert à {len(n)} /64" for k, n in nets_of.items() if len(n) != 1][:3]
    errors += [f"zone : la /64 {n} a {len(k)} clés" for n, k in keys_of.items() if len(k) != 1][:3]
    for other in ("192.0.2.1", "::ffff:1.2.3.4", "64:ff9b::1.2.3.4", "::1.2.3.4", "2001:DB8::1", "2001:0db8::1",
                  "[2001:db8::1]", ""):
        if key(other) != other:
            errors.append(f"zone : {other!r} prend la clé {key(other)!r}, pas la sienne")
    return errors


def main():
    path = sys.argv[1]
    errors = []
    ctl = control(path)
    declared = {l[34:]: l[:32] for l in ctl["md5sums"].splitlines() if l}
    seen, dirs, contents, modes = {}, {""}, {}, {}
    for name, m, content in data(path):
        if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
            errors.append(f"propriétaire {m.uname}:{m.gname} : {name}")
        parent = name.rsplit("/", 1)[0] if "/" in name else ""
        if name and parent not in dirs:
            errors.append(f"parent non émis avant : {name}")
        if m.mode & 0o6000 or m.mode & 0o022:
            errors.append(f"mode {m.mode:o} : {name}")
        if m.isdir():
            dirs.add(name)
            continue
        if not m.isfile():
            errors.append(f"type inattendu : {name}")
            continue
        if not name.startswith(ALLOWED_PREFIXES):
            errors.append(f"hors périmètre : {name}")
        seen[name] = hashlib.md5(content).hexdigest()
        contents[name] = content
        modes[name] = m.mode & 0o7777
    if seen != declared:
        errors.append(f"md5sums non conforme : {sorted(set(seen) ^ set(declared))[:5]}")

    for name in (BINARY, CONFIG, UNIT, UNIT_SOCKET, UNIT_FRONT, UNIT_ADMIN, ROUTE, GLOBAL, JOURNAL_TOOL, ROTATION, COPYRIGHT, THIRD_PARTY, README):
        if name not in contents:
            errors.append(f"absent : {name}")
    if errors:
        return end(ctl, errors)
    # What install, the unit and logrotate run is executable, nothing else.
    for name, mode in sorted(modes.items()):
        expected = 0o755 if name in (BINARY, CONFIG, JOURNAL_TOOL) else 0o644
        if mode != expected:
            errors.append(f"mode {mode:o}, {expected:o} attendu : {name}")

    text = {n: contents[n].decode() for n in (CONFIG, UNIT, UNIT_SOCKET, UNIT_FRONT, UNIT_ADMIN, ROUTE, GLOBAL, JOURNAL_TOOL, ROTATION)}
    scripts = {CONFIG: text[CONFIG], JOURNAL_TOOL: text[JOURNAL_TOOL]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}

    binary = contents[BINARY]
    if hashlib.sha256(binary).hexdigest() != SOURCE["sha256_binaire"]:
        errors.append("binaire différent de source.json")
    if not static(binary):
        errors.append("binaire non statique, ou pas en x86-64")
    version = f"{SOURCE['version']}-{SOURCE['revision']}"
    if version.encode() not in binary:
        errors.append(f"binaire : la version {version} n'y est pas (-X main.version)")
    # The unit and the scripts give the binary no path: its defaults must be theirs.
    for default in (CONF, STATE, AUDIT):
        if default.encode() not in binary:
            errors.append(f"binaire : chemin par défaut {default} absent")

    # Contract: the package enables nothing, only fluid-ng-gateway-config install does.
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        errors.append("control : Pre-Depends: fluid-ng-migrer attendu")
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-gateway((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-gateway.service"),
        ("unite", "zcs-ng-gateway.socket"),
        ("unite", "zcs-ng-gateway-front.socket"),
        ("chemin", "/etc/zcs-ng-gateway"),
        ("chemin", "/var/lib/zcs-ng-gateway"),
        ("chemin-ajout-seul", "/var/log/zcs-ng/gateway")
    ])
    if elements != attendus:
        errors.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        errors.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-gateway\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-gateway"):
        if attendu not in brut_post:
            errors.append(f"postinst : « {attendu.strip()} » absent")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        errors.append("postinst : suite doit garder son code (voie=$?), et tout code autre que 0 et 1 faire échouer (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        errors.append("postinst : apres vient après daemon-reload, et avant suite")
    # Un abandon d'installation ou de mise à jour (abort-install, abort-upgrade) ne fait rien : la garde est la
    # première commande du postrm, avant tout retrait et avant le rechargement de systemd.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        errors.append("postrm : un abandon (abort-install, abort-upgrade) doit sortir sans rien faire, en tête du script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for line in active_lines(ctl.get(script, "")):
            if re.search(r"systemctl\b.*\b(enable|start|restart)\b", line):
                errors.append(f"{script} active ou démarre l'unité : « {line.strip()} »")
    for name, t in scripts.items():
        for line in active_lines(t):
            if re.search(r"\bchown\b.*\bzimbra\b", line):
                errors.append(f"{name} : « {line.strip()} » rend quelque chose à zimbra")
            if re.search(r"(>>?|\b(cp|mv|install|mkdir|touch|tee|ln)\b[^|;]*)\s*\"?/opt/", line):
                errors.append(f"{name} : écriture sous /opt : « {line.strip()} »")
            if "su - zimbra" in line and not (line.strip().startswith("timeout ") and "</dev/null" in line):
                errors.append(f"{name} : su sans délai ou avec le terminal : « {line.strip()} »")
    if text[CONFIG].count("su - zimbra") != 1:
        errors.append("fluid-ng-gateway-config : un seul passage par su - zimbra attendu")
    if "su " in text[JOURNAL_TOOL]:
        errors.append("fluid-ng-gateway-journal : aucun passage par un autre compte attendu")
    depends = next((l.split(":", 1)[1].strip() for l in ctl["control"].splitlines() if l.startswith("Depends:")), "")
    if depends != DEPENDS:
        errors.append(f"control : Depends « {depends} », « {DEPENDS} » attendu")

    unit = text[UNIT]
    unit_lines = set(unit.splitlines())
    for expected in ("User=fluid-ng-gateway", "Group=fluid-ng-gateway", "Requires=fluid-ng-gateway.socket",
                     "After=fluid-ng-gateway.socket fluid-ng-gateway-front.socket fluid-ng-gateway-admin.socket",
                     "ExecStart=/usr/sbin/fluid-ng-gateway serve", f"ExecStartPre=+/{JOURNAL_TOOL} prepare", *HARDENING):
        if expected not in unit_lines:
            errors.append(f"unité : « {expected} » absent")
    for forbidden in ("CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory", "Environment",
                      "EnvironmentFile", "ReadOnlyPaths", "BindPaths", "SupplementaryGroups", "DynamicUser"):
        if re.search(rf"^{forbidden}=", unit, re.M):
            errors.append(f"unité : {forbidden}= n'a pas lieu d'être")
    for key in ("ExecStart", "ExecStartPre", "ReadWritePaths", "IPAddressAllow", "IPAddressDeny", "StateDirectory",
                "CapabilityBoundingSet", "User", "Group"):
        if len(re.findall(rf"^{key}=", unit, re.M)) != 1:
            errors.append(f"unité : un seul {key}= attendu")
    if re.search(r"^AmbientCapabilities=.", unit, re.M):
        errors.append("unité : aucune capacité attendue")

    socket = text[UNIT_SOCKET]
    socket_lines = set(socket.splitlines())
    for expected in (f"ListenStream={SOCKET}", "SocketUser=fluid-ng-gateway", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if expected not in socket_lines:
            errors.append(f"socket : « {expected} » absent")
    if len(re.findall(r"^Listen", socket, re.M)) != 1 or re.search(r"^Accept=yes", socket, re.M):
        errors.append("socket : un seul point d'écoute, tenu par le service")
    # The webmail's: the service lets in the webmail's user alone, by the name it receives it under.
    front = text[UNIT_FRONT]
    front_lines = set(front.splitlines())
    for expected in (f"ListenStream={FRONT_SOCKET}", "FileDescriptorName=front", "Service=fluid-ng-gateway.service",
                     "SocketUser=fluid-ng-gateway", "SocketGroup=fluid-ng-front", "SocketMode=0660", "DirectoryMode=0755"):
        if expected not in front_lines:
            errors.append(f"socket du webmail : « {expected} » absent")
    if len(re.findall(r"^Listen", front, re.M)) != 1 or re.search(r"^Accept=yes", front, re.M):
        errors.append("socket du webmail : un seul point d'écoute, tenu par le service")

    # The console's: its group holds it, and the service lets in a global administrator's token alone, proved at its port.
    admin = text[UNIT_ADMIN]
    admin_lines = set(admin.splitlines())
    for expected in (f"ListenStream={ADMIN_SOCKET}", "FileDescriptorName=admin", "Service=fluid-ng-gateway.service",
                     "SocketUser=fluid-ng-gateway", "SocketGroup=fluid-ng-admin", "SocketMode=0660", "DirectoryMode=0755"):
        if expected not in admin_lines:
            errors.append(f"socket de la console : « {expected} » absent")
    if len(re.findall(r"^Listen", admin, re.M)) != 1 or re.search(r"^Accept=yes", admin, re.M):
        errors.append("socket de la console : un seul point d'écoute, tenu par le service")

    config = text[CONFIG]
    for expected in (f"SOCKET={SOCKET}", "SERVICE_USER=fluid-ng-gateway", f"CONF_DIR={CONF.rsplit('/', 1)[0]}", "CONF=$CONF_DIR/gateway.json",
                     f"AUDIT_DIR={AUDIT_DIR}", "AUDIT=$AUDIT_DIR/audit.jsonl", f"JOURNAL_TOOL=/{JOURNAL_TOOL}", "MTA_AUTH_PORT=7073",
                     '  check_7073 "$where" || exit 3', "UNIT_FRONT=fluid-ng-gateway-front.socket", f"FRONT_SOCKET={FRONT_SOCKET}",
                     "FRONT_USER=fluid-ng-front", "UNIT_ADMIN=fluid-ng-gateway-admin.socket", f"ADMIN_SOCKET={ADMIN_SOCKET}",
                     "ADMIN_GROUP=fluid-ng-admin", "ADMIN_PORT=7071"):
        if expected not in config.splitlines():
            errors.append(f"fluid-ng-gateway-config : « {expected} » absent")
    commands = re.sub(r"\\\n\s*", " ", config).splitlines()  # continued lines joined
    if not any(re.search(r"setpriv --reuid=\"?\$SERVICE_USER\"?", c) and "--unix-socket" in c for c in commands):
        errors.append("fluid-ng-gateway-config : la santé ne passe pas sous l'utilisateur du service")
    # Any other peer than the webmail's user raises an alert there: the health asks as that user.
    on_front = [c for c in commands if "$FRONT_SOCKET" in c and "--unix-socket" in c]
    if not on_front or any(not re.search(r"setpriv --reuid=\"?\$FRONT_USER\"? --regid=\"?\$FRONT_USER\"?", c) for c in on_front):
        errors.append("fluid-ng-gateway-config : la santé du socket du webmail ne passe pas sous l'utilisateur du webmail")
    # The console's socket is asked as the service's user, who owns it, never as root.
    on_admin = [c for c in commands if "$ADMIN_SOCKET" in c and "--unix-socket" in c]
    if not on_admin or any(not re.search(r"setpriv --reuid=\"?\$SERVICE_USER\"?", c) for c in on_admin):
        errors.append("fluid-ng-gateway-config : la santé du socket de la console ne passe pas sous l'utilisateur du service")
    # The journal tool runs before the configuration is written: install refuses before that if 7073 is open.
    order = [config.find(s) for s in ('check_7073 "$where" || exit 3', '"$JOURNAL_TOOL" prepare', 'printf \'{\\n  "soap"')]
    if -1 in order or order != sorted(order):
        errors.append("fluid-ng-gateway-config : l'ordre 7073, journal, configuration n'est pas tenu")

    journal = text[JOURNAL_TOOL]
    for expected in ("PARENT=/var/log/fluid-ng", "DIR=$PARENT/gateway", "LOG=$DIR/audit.jsonl", "GROUP=fluid-ng-gateway"):
        if expected not in journal.splitlines():
            errors.append(f"fluid-ng-gateway-journal : « {expected} » absent")

    route = text[ROUTE]
    locations = re.findall(r"^\s*location\s+([^{]+?)\s*\{", route, re.M)
    if locations != ["= /mcp"]:
        errors.append(f"route : location = /mcp seule attendue, vu {locations}")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route \
            or "$remote_addr" in route or "$http_x_forwarded_for" in route:
        errors.append("route : X-Forwarded-For doit valoir $fluidng_client_addr, et rien d'autre")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-Proto\s+https;", route, re.M):
        errors.append("route : X-Forwarded-Proto https attendu")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        errors.append("route : un seul proxy_pass, vers le socket de l'unité")
    for expected in (r"limit_req\s+zone=fluid_ng_gateway\b[^;]*;", r"client_max_body_size\s+1m;", r"proxy_request_buffering\s+off;",
                     r"proxy_buffering\s+off;"):
        if not re.search(rf"^\s*{expected}", route, re.M):
            errors.append(f"route : « {expected} » absent")
    errors += limit_key(text[GLOBAL])

    rotation = text[ROTATION]
    rotation_lines = {l.strip() for l in active_lines(rotation)}
    if f"{AUDIT} {{" not in rotation_lines:
        errors.append(f"rotation : {AUDIT} absent")
    for expected in ROTATION_OPTIONS:
        if expected not in rotation_lines:
            errors.append(f"rotation : « {expected} » absent")
    for forbidden in ("copytruncate", "compress", "delaycompress", "copy", "sharedscripts"):
        if forbidden in rotation_lines:
            errors.append(f"rotation : « {forbidden} » n'a pas lieu d'être")
    for hook, verb in (("firstaction", "before-rotation"), ("postrotate", "after-rotation"), ("lastaction", "end-rotation")):
        if not re.search(rf"^\s*{hook}\s*\n\s*/{re.escape(JOURNAL_TOOL)} {verb}\s*\n\s*endscript", rotation, re.M):
            errors.append(f"rotation : {hook} doit lancer « {JOURNAL_TOOL} {verb} »")

    rights = contents[COPYRIGHT].decode()
    for expected in ("GNU AFFERO GENERAL PUBLIC LICENSE", "golang.org/x/net", "golang.org/x/text", f"Go {SOURCE['go']}"):
        if expected not in rights:
            errors.append(f"copyright : « {expected} » absent")
    readme = contents[README].decode()
    if "joignable par l'utilisateur zimbra seul ; la frontière de confiance est celle de zimbra" not in readme.replace("\n  ", " "):
        errors.append("README : la limite du socket n'y est pas dite")
    if "seul l'utilisateur du webmail y est admis" not in readme.replace("\n  ", " "):
        errors.append("README : la limite du socket du webmail n'y est pas dite")
    if "Ces lectures comptent dans les limites que mailboxd tient par compte" not in readme.replace("\n  ", " "):
        errors.append("README : la limite par compte de mailboxd n'y est pas dite")
    return end(ctl, errors, len(seen))


def end(ctl, errors, files=0):
    print("control :\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfichiers : {files}")
    print("\nRÉSULTAT : " + ("conforme" if not errors else f"{len(errors)} anomalie(s)"))
    for e in errors[:30]:
        print("  ! " + e)
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
