# SPDX-License-Identifier: AGPL-3.0-or-later
"""Checks a built fluid-ng-gateway, independently of the builder.

Usage: python3 -I gateway/paquet/verifier.py <fluid-ng-gateway.deb>

Checks:
- md5sums matches the content, entries are root:root, parents before children, nothing outside the
  allowed paths;
- binary matches source.json, static, at the package's version, neither setuid nor writable by anyone
  but root; its default paths (configuration, state, audit log) are those of the unit
  and the scripts;
- none of the scripts writes under /opt: zmfixperms would hand trees there to zimbra;
- module contract: no maintainer script enables or starts the unit, none hands anything
  over to zimbra; every pass through zimbra is bounded and without root's terminal;
- unit under its own user, hardened, without capabilities, on the systemd socket, reaching only
  the loopback, with no access to /opt/zimbra, writing only its state directory (0700) and its
  audit log, which the log tool puts back to append-only before each start;
- Unix socket for the zimbra group alone; the webmail's for the fluid-ng-front group, passed to the service under
  the name front, which the health check asks only as the webmail's user;
- route: /mcp only, to this socket, the client's address through $fluidng_client_addr, limited per
  address, 1 MiB, no buffering on disk; the limit's zone in the http context, on a key
  drawn from that address alone: an IPv6 by its /64, an IPv4 (even written as IPv6) and a form
  that nginx does not write by themselves, which limit_key() replays on addresses drawn at random;
- log rotation: rename without copy or compression, recreated for the service, the append-only
  attribute put back by the log tool;
- install refuses when port 7073 is not closed to the network, and the health check is asked as
  the service's user;
- copyright: the AGPL, the licence of each linked module and Go's.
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
        return ["zone: no map $fluidng_client_addr $fluidng_gateway_key { ... }"]
    rules, default = [], None
    for line in lines[start + 1:end]:
        m = re.fullmatch(r'"~([^"]+)"\s+("?)((?:\$fluidng_client_addr|\$[1-9]|[0:])(?:[:]?(?:\$[1-9]|0))*)\2;', line)
        if m:
            rules.append((re.compile(m.group(1)), m.group(3)))
        elif line == "default $fluidng_client_addr;":
            default = line
        else:
            errors.append(f"zone: map line not recognised: {line}")
    zones = [l for l in lines[:start] + lines[end + 1:]]
    if default is None:
        errors.append("zone: the map has no default $fluidng_client_addr")
    if len(zones) != 1 or not re.fullmatch(r"limit_req_zone \$fluidng_gateway_key zone=fluid_ng_gateway:\d+m rate=\d+r/s;", zones[0]):
        errors.append(f"zone: one limit_req_zone line on $fluidng_gateway_key expected, saw {zones}")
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
                errors.append(f"zone: {text6}, an IPv4 inside IPv6, takes the key {k}")
            continue
        net = ipaddress.ip_network(f"{a}/64", strict=False)
        nets_of.setdefault(k, set()).add(net)
        keys_of.setdefault(net, set()).add(k)
    errors += [f"zone: the key {k} serves {len(n)} /64" for k, n in nets_of.items() if len(n) != 1][:3]
    errors += [f"zone: the /64 {n} has {len(k)} keys" for n, k in keys_of.items() if len(k) != 1][:3]
    for other in ("192.0.2.1", "::ffff:1.2.3.4", "64:ff9b::1.2.3.4", "::1.2.3.4", "2001:DB8::1", "2001:0db8::1",
                  "[2001:db8::1]", ""):
        if key(other) != other:
            errors.append(f"zone: {other!r} takes the key {key(other)!r}, not its own")
    return errors


def main():
    path = sys.argv[1]
    errors = []
    ctl = control(path)
    declared = {l[34:]: l[:32] for l in ctl["md5sums"].splitlines() if l}
    seen, dirs, contents, modes = {}, {""}, {}, {}
    for name, m, content in data(path):
        if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
            errors.append(f"owner {m.uname}:{m.gname}: {name}")
        parent = name.rsplit("/", 1)[0] if "/" in name else ""
        if name and parent not in dirs:
            errors.append(f"parent not emitted before: {name}")
        if m.mode & 0o6000 or m.mode & 0o022:
            errors.append(f"mode {m.mode:o}: {name}")
        if m.isdir():
            dirs.add(name)
            continue
        if not m.isfile():
            errors.append(f"unexpected type: {name}")
            continue
        if not name.startswith(ALLOWED_PREFIXES):
            errors.append(f"outside the allowed paths: {name}")
        seen[name] = hashlib.md5(content).hexdigest()
        contents[name] = content
        modes[name] = m.mode & 0o7777
    if seen != declared:
        errors.append(f"md5sums does not match: {sorted(set(seen) ^ set(declared))[:5]}")

    for name in (BINARY, CONFIG, UNIT, UNIT_SOCKET, UNIT_FRONT, UNIT_ADMIN, ROUTE, GLOBAL, JOURNAL_TOOL, ROTATION, COPYRIGHT, THIRD_PARTY, README):
        if name not in contents:
            errors.append(f"missing: {name}")
    if errors:
        return end(ctl, errors)
    # What install, the unit and logrotate run is executable, nothing else.
    for name, mode in sorted(modes.items()):
        expected = 0o755 if name in (BINARY, CONFIG, JOURNAL_TOOL) else 0o644
        if mode != expected:
            errors.append(f"mode {mode:o}, {expected:o} expected: {name}")

    text = {n: contents[n].decode() for n in (CONFIG, UNIT, UNIT_SOCKET, UNIT_FRONT, UNIT_ADMIN, ROUTE, GLOBAL, JOURNAL_TOOL, ROTATION)}
    scripts = {CONFIG: text[CONFIG], JOURNAL_TOOL: text[JOURNAL_TOOL]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}

    binary = contents[BINARY]
    if hashlib.sha256(binary).hexdigest() != SOURCE["sha256_binaire"]:
        errors.append("binary differs from source.json")
    if not static(binary):
        errors.append("binary not static, or not x86-64")
    version = f"{SOURCE['version']}-{SOURCE['revision']}"
    if version.encode() not in binary:
        errors.append(f"binary: the version {version} is not in it (-X main.version)")
    # The unit and the scripts give the binary no path: its defaults must be theirs.
    for default in (CONF, STATE, AUDIT):
        if default.encode() not in binary:
            errors.append(f"binary: default path {default} missing")

    # Contract: the package enables nothing, only fluid-ng-gateway-config install does.
    # The migrator: Pre-Depends, preinst with the earlier items, postinst with apres then suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        errors.append("control: Pre-Depends: fluid-ng-migrer expected")
    # the console Breaks the old gateway (one alone is refused with --no-remove or a hold), never the other way round: apt answers a
    # Breaks that nothing can satisfy by removing the package that breaks, and a gateway must never remove the console (tested in a container).
    if any(l.startswith("Breaks:") and "fluid-ng-admin" in l for l in ctl["control"].splitlines()):
        errors.append("control: no Breaks on fluid-ng-admin (a gateway installed alone would remove the console)")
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
        errors.append(f"preinst: items {elements}, expected {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        errors.append("preinst: the call must be under install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-gateway\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-gateway"):
        if attendu not in brut_post:
            errors.append(f"postinst: '{attendu.strip()}' missing")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        errors.append("postinst: suite must keep its code (voie=$?), and any code other than 0 and 1 must fail (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        errors.append("postinst: apres comes after daemon-reload, and before suite")
    # An aborted install or upgrade (abort-install, abort-upgrade) does nothing: the guard is the
    # first command of the postrm, before any removal and before the systemd reload.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        errors.append("postrm: an abort (abort-install, abort-upgrade) must exit doing nothing, at the top of the script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for line in active_lines(ctl.get(script, "")):
            if re.search(r"systemctl\b.*\b(enable|start|restart)\b", line):
                errors.append(f"{script} enables or starts the unit: '{line.strip()}'")
    for name, t in scripts.items():
        for line in active_lines(t):
            if re.search(r"\bchown\b.*\bzimbra\b", line):
                errors.append(f"{name}: '{line.strip()}' hands something over to zimbra")
            if re.search(r"(>>?|\b(cp|mv|install|mkdir|touch|tee|ln)\b[^|;]*)\s*\"?/opt/", line):
                errors.append(f"{name}: write under /opt: '{line.strip()}'")
            if "su - zimbra" in line and not (line.strip().startswith("timeout ") and "</dev/null" in line):
                errors.append(f"{name}: su without a timeout or with the terminal: '{line.strip()}'")
    if text[CONFIG].count("su - zimbra") != 1:
        errors.append("fluid-ng-gateway-config: a single pass through su - zimbra expected")
    if "su " in text[JOURNAL_TOOL]:
        errors.append("fluid-ng-gateway-journal: no pass through another account expected")
    depends = next((l.split(":", 1)[1].strip() for l in ctl["control"].splitlines() if l.startswith("Depends:")), "")
    if depends != DEPENDS:
        errors.append(f"control: Depends '{depends}', '{DEPENDS}' expected")

    unit = text[UNIT]
    unit_lines = set(unit.splitlines())
    for expected in ("User=fluid-ng-gateway", "Group=fluid-ng-gateway", "Requires=fluid-ng-gateway.socket",
                     "After=fluid-ng-gateway.socket fluid-ng-gateway-front.socket fluid-ng-gateway-admin.socket",
                     "ExecStart=/usr/sbin/fluid-ng-gateway serve", f"ExecStartPre=+/{JOURNAL_TOOL} prepare", *HARDENING):
        if expected not in unit_lines:
            errors.append(f"unit: '{expected}' missing")
    for forbidden in ("CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory", "Environment",
                      "EnvironmentFile", "ReadOnlyPaths", "BindPaths", "SupplementaryGroups", "DynamicUser"):
        if re.search(rf"^{forbidden}=", unit, re.M):
            errors.append(f"unit: {forbidden}= has no place here")
    for key in ("ExecStart", "ExecStartPre", "ReadWritePaths", "IPAddressAllow", "IPAddressDeny", "StateDirectory",
                "CapabilityBoundingSet", "User", "Group"):
        if len(re.findall(rf"^{key}=", unit, re.M)) != 1:
            errors.append(f"unit: a single {key}= expected")
    if re.search(r"^AmbientCapabilities=.", unit, re.M):
        errors.append("unit: no capability expected")

    socket = text[UNIT_SOCKET]
    socket_lines = set(socket.splitlines())
    for expected in (f"ListenStream={SOCKET}", "SocketUser=fluid-ng-gateway", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if expected not in socket_lines:
            errors.append(f"socket: '{expected}' missing")
    if len(re.findall(r"^Listen", socket, re.M)) != 1 or re.search(r"^Accept=yes", socket, re.M):
        errors.append("socket: a single listening point, held by the service")
    # The webmail's: the service lets in the webmail's user alone, by the name it receives it under.
    front = text[UNIT_FRONT]
    front_lines = set(front.splitlines())
    for expected in (f"ListenStream={FRONT_SOCKET}", "FileDescriptorName=front", "Service=fluid-ng-gateway.service",
                     "SocketUser=fluid-ng-gateway", "SocketGroup=fluid-ng-front", "SocketMode=0660", "DirectoryMode=0755"):
        if expected not in front_lines:
            errors.append(f"webmail socket: '{expected}' missing")
    if len(re.findall(r"^Listen", front, re.M)) != 1 or re.search(r"^Accept=yes", front, re.M):
        errors.append("webmail socket: a single listening point, held by the service")

    # The console's: its group holds it, and the service lets in a global administrator's token alone, proved at its port.
    admin = text[UNIT_ADMIN]
    admin_lines = set(admin.splitlines())
    for expected in (f"ListenStream={ADMIN_SOCKET}", "FileDescriptorName=admin", "Service=fluid-ng-gateway.service",
                     "SocketUser=fluid-ng-gateway", "SocketGroup=fluid-ng-admin", "SocketMode=0660", "DirectoryMode=0755"):
        if expected not in admin_lines:
            errors.append(f"console socket: '{expected}' missing")
    if len(re.findall(r"^Listen", admin, re.M)) != 1 or re.search(r"^Accept=yes", admin, re.M):
        errors.append("console socket: a single listening point, held by the service")

    config = text[CONFIG]
    for expected in (f"SOCKET={SOCKET}", "SERVICE_USER=fluid-ng-gateway", f"CONF_DIR={CONF.rsplit('/', 1)[0]}", "CONF=$CONF_DIR/gateway.json",
                     f"AUDIT_DIR={AUDIT_DIR}", "AUDIT=$AUDIT_DIR/audit.jsonl", f"JOURNAL_TOOL=/{JOURNAL_TOOL}", "MTA_AUTH_PORT=7073",
                     '  check_7073 "$where" || exit 3', "UNIT_FRONT=fluid-ng-gateway-front.socket", f"FRONT_SOCKET={FRONT_SOCKET}",
                     "FRONT_USER=fluid-ng-front", "UNIT_ADMIN=fluid-ng-gateway-admin.socket", f"ADMIN_SOCKET={ADMIN_SOCKET}",
                     "ADMIN_GROUP=fluid-ng-admin", "ADMIN_PORT=7071"):
        if expected not in config.splitlines():
            errors.append(f"fluid-ng-gateway-config: '{expected}' missing")
    commands = re.sub(r"\\\n\s*", " ", config).splitlines()  # continued lines joined
    if not any(re.search(r"setpriv --reuid=\"?\$SERVICE_USER\"?", c) and "--unix-socket" in c for c in commands):
        errors.append("fluid-ng-gateway-config: the health check does not run as the service's user")
    # Any other peer than the webmail's user raises an alert there: the health asks as that user.
    on_front = [c for c in commands if "$FRONT_SOCKET" in c and "--unix-socket" in c]
    if not on_front or any(not re.search(r"setpriv --reuid=\"?\$FRONT_USER\"? --regid=\"?\$FRONT_USER\"?", c) for c in on_front):
        errors.append("fluid-ng-gateway-config: the health check of the webmail socket does not run as the webmail's user")
    # The console's socket is asked as the service's user, who owns it, never as root.
    on_admin = [c for c in commands if "$ADMIN_SOCKET" in c and "--unix-socket" in c]
    if not on_admin or any(not re.search(r"setpriv --reuid=\"?\$SERVICE_USER\"?", c) for c in on_admin):
        errors.append("fluid-ng-gateway-config: the health check of the console socket does not run as the service's user")
    # The journal tool runs before the configuration is written: install refuses before that if 7073 is open.
    order = [config.find(s) for s in ('check_7073 "$where" || exit 3', '"$JOURNAL_TOOL" prepare', 'printf \'{\\n  "soap"')]
    if -1 in order or order != sorted(order):
        errors.append("fluid-ng-gateway-config: the order 7073, log, configuration is not kept")

    journal = text[JOURNAL_TOOL]
    for expected in ("PARENT=/var/log/fluid-ng", "DIR=$PARENT/gateway", "LOG=$DIR/audit.jsonl", "GROUP=fluid-ng-gateway"):
        if expected not in journal.splitlines():
            errors.append(f"fluid-ng-gateway-journal: '{expected}' missing")

    route = text[ROUTE]
    locations = re.findall(r"^\s*location\s+([^{]+?)\s*\{", route, re.M)
    if locations != ["= /mcp"]:
        errors.append(f"route: location = /mcp alone expected, saw {locations}")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route \
            or "$remote_addr" in route or "$http_x_forwarded_for" in route:
        errors.append("route: X-Forwarded-For must be $fluidng_client_addr, and nothing else")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-Proto\s+https;", route, re.M):
        errors.append("route: X-Forwarded-Proto https expected")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        errors.append("route: a single proxy_pass, to the unit's socket")
    for expected in (r"limit_req\s+zone=fluid_ng_gateway\b[^;]*;", r"client_max_body_size\s+1m;", r"proxy_request_buffering\s+off;",
                     r"proxy_buffering\s+off;"):
        if not re.search(rf"^\s*{expected}", route, re.M):
            errors.append(f"route: '{expected}' missing")
    errors += limit_key(text[GLOBAL])

    rotation = text[ROTATION]
    rotation_lines = {l.strip() for l in active_lines(rotation)}
    if f"{AUDIT} {{" not in rotation_lines:
        errors.append(f"rotation: {AUDIT} missing")
    for expected in ROTATION_OPTIONS:
        if expected not in rotation_lines:
            errors.append(f"rotation: '{expected}' missing")
    for forbidden in ("copytruncate", "compress", "delaycompress", "copy", "sharedscripts"):
        if forbidden in rotation_lines:
            errors.append(f"rotation: '{forbidden}' has no place here")
    for hook, verb in (("firstaction", "before-rotation"), ("postrotate", "after-rotation"), ("lastaction", "end-rotation")):
        if not re.search(rf"^\s*{hook}\s*\n\s*/{re.escape(JOURNAL_TOOL)} {verb}\s*\n\s*endscript", rotation, re.M):
            errors.append(f"rotation: {hook} must run '{JOURNAL_TOOL} {verb}'")

    rights = contents[COPYRIGHT].decode()
    for expected in ("GNU AFFERO GENERAL PUBLIC LICENSE", "golang.org/x/net", "golang.org/x/text", f"Go {SOURCE['go']}"):
        if expected not in rights:
            errors.append(f"copyright: \"{expected}\" missing")
    readme = contents[README].decode()
    if "reachable by the zimbra user alone; the trust boundary is zimbra's" not in readme.replace("\n  ", " "):
        errors.append("README: the socket's limit is not stated")
    if "only the webmail's user is admitted" not in readme.replace("\n  ", " "):
        errors.append("README: the webmail socket's limit is not stated")
    if "These reads count in the limits that mailboxd holds per account" not in readme.replace("\n  ", " "):
        errors.append("README: mailboxd's per-account limit is not stated")
    return end(ctl, errors, len(seen))


def end(ctl, errors, files=0):
    print("control:\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfiles: {files}")
    print("\nRESULT: " + ("pass" if not errors else f"fail, {len(errors)} fault(s)"))
    for e in errors[:30]:
        print("  ! " + e)
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
