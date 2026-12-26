# SPDX-License-Identifier: AGPL-3.0-or-later
"""Checks a built fluid-ng-front, independently of the builder.

Usage: python3 -I front/paquet/verifier.py <fluid-ng-front.deb>

Checks:
- md5sums matches the content, entries root:root, parents before children, nothing out of scope;
- binary matches source.json, static, at the commit of source.json, neither setuid nor writable by
  anyone but root;
- no script writes under /opt: zmfixperms gives trees there back to zimbra;
- module contract: no maintenance script enables or starts the unit, none gives anything back to
  zimbra; every passage through zimbra is bounded and without root's terminal;
- unit under its own user, hardened, without capability, without write access, on systemd's socket,
  behind nginx (-proxy unix), in HTTPS (-https), its session key apart, reaching only the loopback
  as long as the install complement says no more;
- Unix socket for the zimbra group only; the console's for the fluid-ng-admin group only, named "health",
  for the same service, enabled by install only if that group exists;
- route: /ng and /ng/ only, to that socket, the client's address through $fluidng_client_addr;
- options: all commented out in the template, with the script's default values, Document
  Server and image proxy off; health check and "Code source" link under the service's
  user;
- copyright: the AGPL, the license of each linked module and Go's.
"""
import hashlib
import json
import re
import sys
import tarfile
from pathlib import Path

ICI = Path(__file__).resolve().parent
sys.path.insert(0, str(ICI.parents[1] / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((ICI / "source.json").read_text(encoding="utf-8"))
PREFIXES_ADMIS = ("usr/lib/fluid-ng-front/", "usr/sbin/fluid-ng-front-config", "usr/share/doc/fluid-ng-front/", "usr/lib/systemd/system/")
BINAIRE = "usr/lib/fluid-ng-front/fluid-ng-front"
CONFIG = "usr/sbin/fluid-ng-front-config"
UNITE = "usr/lib/systemd/system/fluid-ng-front.service"
UNITE_SOCKET = "usr/lib/systemd/system/fluid-ng-front.socket"
UNITE_SANTE = "usr/lib/systemd/system/fluid-ng-front-health.socket"
SOCKET_SANTE = "/run/fluid-ng-front/health.sock"
ROUTE = "usr/lib/fluid-ng-front/fluid-ng-front.https.conf.in"
OPTIONS = "usr/lib/fluid-ng-front/options.conf"
COPYRIGHT = "usr/share/doc/fluid-ng-front/copyright"
TIERS = "usr/share/doc/fluid-ng-front/THIRD_PARTY.md"
LISEZMOI = "usr/share/doc/fluid-ng-front/README.fluid-ng"
SOCKET = "/run/fluid-ng-front/front.sock"
CONF = "/etc/fluid-ng-front/fluid-ng-front.conf"
CLE = "/etc/fluid-ng-front/session.key"
DURCISSEMENT = ("NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
                "ProtectProc=invisible", "ProcSubset=pid", "ProtectKernelTunables=yes", "ProtectKernelModules=yes",
                "ProtectKernelLogs=yes", "ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes",
                "RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "LockPersonality=yes",
                "MemoryDenyWriteExecute=yes", "SystemCallArchitectures=native", "SystemCallFilter=@system-service",
                "UMask=0077", "CapabilityBoundingSet=", "AmbientCapabilities=", "IPAddressDeny=any", "IPAddressAllow=localhost",
                "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX", "MemoryMax=2G", "TasksMax=512", "OOMScoreAdjust=500")
OPTIONS_PRUDENTES = {"FRONT_OFFICE": "", "FRONT_OFFICE_FRONT": "", "FRONT_OFFICE_SECRET": "", "FRONT_OFFICE_CLE": "", "FRONT_OFFICE_DIAL": "",
                     "FRONT_IMAGES_PROXY": "false", "FRONT_CONVERT": "auto", "FRONT_CONVERT_MAX": "6",
                     "FRONT_PASSERELLE": "auto", "FRONT_CLIENTS": "auto"}


def controle(chemin):
    nom, brut = deb.lire_membre(chemin, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(nom, brut), mode="r:") as t:
        return {m.name.removeprefix("./"): t.extractfile(m).read().decode() for m in t if m.isfile()}


def donnees(chemin):
    """Iterates over (name without ./, member, content or None) of data.tar."""
    nom, brut = deb.lire_membre(chemin, "data.tar")
    with tarfile.open(fileobj=deb.decompresseur(nom, brut), mode="r|") as t:
        for m in t:
            yield m.name.removeprefix("./").rstrip("/"), m, t.extractfile(m).read() if m.isfile() else None


def statique(binaire):
    """No PT_INTERP segment in the ELF: no loader, so nothing dynamically linked."""
    if binaire[:5] != b"\x7fELF\x02" or int.from_bytes(binaire[18:20], "little") != 62:
        return False
    table = int.from_bytes(binaire[32:40], "little")
    taille, nombre = int.from_bytes(binaire[54:56], "little"), int.from_bytes(binaire[56:58], "little")
    return all(int.from_bytes(binaire[table + i * taille:table + i * taille + 4], "little") != 3 for i in range(nombre))


def lignes_actives(texte):
    return [l for l in texte.splitlines() if l.strip() and not l.lstrip().startswith("#")]


def main():
    chemin = sys.argv[1]
    erreurs = []
    ctl = controle(chemin)
    declares = {l[34:]: l[:32] for l in ctl["md5sums"].splitlines() if l}
    vus, reps, contenus = {}, {""}, {}
    for nom, m, contenu in donnees(chemin):
        if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
            erreurs.append(f"owner {m.uname}:{m.gname}: {nom}")
        parent = nom.rsplit("/", 1)[0] if "/" in nom else ""
        if nom and parent not in reps:
            erreurs.append(f"parent not emitted before: {nom}")
        if m.mode & 0o6000 or m.mode & 0o022:
            erreurs.append(f"mode {m.mode:o}: {nom}")
        if m.isdir():
            reps.add(nom)
            continue
        if not m.isfile():
            erreurs.append(f"unexpected type: {nom}")
            continue
        if not nom.startswith(PREFIXES_ADMIS):
            erreurs.append(f"out of scope: {nom}")
        vus[nom] = hashlib.md5(contenu).hexdigest()
        contenus[nom] = contenu
    if vus != declares:
        erreurs.append(f"md5sums does not match: {sorted(set(vus) ^ set(declares))[:5]}")

    for nom in (BINAIRE, CONFIG, UNITE, UNITE_SOCKET, UNITE_SANTE, ROUTE, OPTIONS, COPYRIGHT, TIERS, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"missing: {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    texte = {n: contenus[n].decode() for n in (CONFIG, UNITE, UNITE_SOCKET, UNITE_SANTE, ROUTE, OPTIONS)}
    scripts = {CONFIG: texte[CONFIG]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binary differs from source.json")
    if not statique(binaire):
        erreurs.append("binary not static, or not x86-64")
    # The "Code source" link names this commit: -X main.commit, the build not keeping git.
    if SOURCE["commit"].encode() not in binaire:
        erreurs.append("binary: the commit of source.json is not in it (-X main.commit)")
    # The help shows the version of source.json: -X main.version.
    if SOURCE["version"].encode() not in binaire:
        erreurs.append("binary: the version of source.json is not in it (-X main.version)")

    # Contract: the package enables nothing, only fluid-ng-front-config install does.
    # The migrator: Pre-Depends, preinst with the elements from before, postinst with apres then suite.
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-front((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension|renommer) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-front.service"),
        ("unite", "zcs-ng-front.socket"),
        ("unite", "zcs-ng-front-sante.socket"),
        ("chemin", "/etc/zcs-ng-front"),
        ("renommer", "/etc/zcs-ng-front/zcs-ng-front.conf"),
        ("renommer", "/etc/systemd/system/zcs-ng-front.service.d/zcs-ng-front-config.conf")
    ])
    if elements != attendus:
        erreurs.append(f"preinst: elements {elements}, expected {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst: the call must be under install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-front\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-front"):
        if attendu not in brut_post:
            erreurs.append(f"postinst: '{attendu.strip()}' missing")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst: suite must keep its code (voie=$?), and any code other than 0 and 1 must fail (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        erreurs.append("postinst: apres comes after daemon-reload, and before suite")
    # The internal renames: the table is the migrator's (Pre-Depends on a version that has it); the preinst notes
    # before the move of the old names is checked, the postinst takes the old links away after apres, before suite, and
    # stops the old units after the configuration, without ever failing the installation.
    if "Pre-Depends: fluid-ng-migrer (>= 0.1.3)\n" not in ctl["control"] + "\n":
        erreurs.append("control: Pre-Depends: fluid-ng-migrer (>= 0.1.3) expected (the version that has interne-*)")
    if "/usr/lib/fluid-ng/fluid-ng-migrer interne-avant fluid-ng-front /usr/lib/fluid-ng/noms-internes.tsv\n" not in brut_pre:
        erreurs.append("preinst: interne-avant fluid-ng-front /usr/lib/fluid-ng/noms-internes.tsv missing")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer interne-apres fluid-ng-front /usr/lib/fluid-ng/noms-internes.tsv\n",
                    "/usr/lib/fluid-ng/fluid-ng-migrer interne-fin fluid-ng-front /usr/lib/fluid-ng/noms-internes.tsv \\\n"):
        if attendu not in brut_post:
            erreurs.append(f"postinst: '{attendu.strip()}' missing")
    i_ia = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer interne-apres")
    # the call (its line goes on with a backslash), not the messages that name the command
    i_if = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer interne-fin fluid-ng-front /usr/lib/fluid-ng/noms-internes.tsv \\\n")
    i_ins = brut_post.find("fluid-ng-front-config install", i_suite)
    if not 0 <= i_apres < i_ia < i_suite < i_ins < i_if:
        erreurs.append("postinst: the order apres, interne-apres, suite, the configuration, interne-fin is required")
    if "|| echo \"fluid-ng-front: old units not stopped" not in brut_post:
        erreurs.append("postinst: interne-fin must not fail the installation (|| echo ...)")
    # interne-fin only follows a configuration that succeeded: a failure sets fin=non, and the call is under [ "$fin" = oui ].
    if "fin=non" not in brut_post or 'if [ "$fin" = oui ]; then' not in brut_post or brut_post.find("fin=non") > i_if:
        erreurs.append("postinst: interne-fin must only run after a configuration that succeeded (fin=non on a failure)")
    # An aborted installation or update (abort-install, abort-upgrade) does nothing: the guard is the
    # first command of postrm, before any removal and before systemd's reload.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        erreurs.append("postrm: an abort (abort-install, abort-upgrade) must exit doing nothing, at the head of the script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for ligne in lignes_actives(ctl.get(script, "")):
            if re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} enables or starts the unit: '{ligne.strip()}'")
    for nom, t in scripts.items():
        for ligne in lignes_actives(t):
            if re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom}: '{ligne.strip()}' gives something back to zimbra")
            if re.search(r"(>>?|\b(cp|mv|install|mkdir|touch|tee|ln)\b[^|;]*)\s*\"?/opt/", ligne):
                erreurs.append(f"{nom}: write under /opt: '{ligne.strip()}'")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom}: su without a timeout or with the terminal: '{ligne.strip()}'")
    if texte[CONFIG].count("su - zimbra") != 1:
        erreurs.append("fluid-ng-front-config: a single passage through su - zimbra expected")
    depends = next((l.split(":", 1)[1].strip() for l in ctl["control"].splitlines() if l.startswith("Depends:")), "")
    if depends != "fluid-ng-nginx-d":
        erreurs.append(f"control: Depends '{depends}', fluid-ng-nginx-d expected (the proxy capability that reads nginx.d of fluid-ng and defines $fluidng_client_addr)")

    unite = texte[UNITE]
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-front", "Group=fluid-ng-front", "Requires=fluid-ng-front.socket", f"EnvironmentFile={CONF}", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unit: '{attendu}' missing")
    # No write access: no state, cache, runtime or logs directory, no open path.
    for interdit in ("StateDirectory", "CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory",
                     "ReadWritePaths", "ExecStartPre", "Environment"):
        if re.search(rf"^{interdit}=", unite, re.M):
            erreurs.append(f"unit: {interdit}= has no business being there")
    if len(re.findall(r"^EnvironmentFile=", unite, re.M)) != 1:
        erreurs.append("unit: a single EnvironmentFile=, the one install writes")
    if len(re.findall(r"^CapabilityBoundingSet=", unite, re.M)) != 1 or re.search(r"^AmbientCapabilities=.", unite, re.M):
        erreurs.append("unit: no capability expected")
    debut = re.findall(r"^ExecStart=(.*)$", unite, re.M)
    commande = (debut[0] + " ") if len(debut) == 1 else ""
    noms_options = re.findall(r"\b(FRONT_[A-Z_]+)\b", re.search(r"^NOMS_OPTIONS=\(([^)]*)\)", texte[CONFIG], re.M | re.S).group(1)) \
        if re.search(r"^NOMS_OPTIONS=\(", texte[CONFIG], re.M) else []
    for attendu in ("-listen systemd ", "-proxy unix ", "-https ", f"-session-key {CLE} ", "-zimbra ${FRONT_ZIMBRA} ",
                    "-zimbra-ca ${FRONT_ZIMBRA_CA} ", *(f"${{{n}}} " for n in noms_options)):
        if attendu not in commande:
            erreurs.append(f"unit: '{attendu.strip()}' missing from ExecStart")
    if not noms_options:
        erreurs.append("fluid-ng-front-config: NOMS_OPTIONS missing")
    if "-demo" in commande or "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unit: -demo or wrong user")
    # A local TCP port is taken as soon as the service lets go of it, and a trusted TCP proxy believes any
    # local process.
    if re.search(r"-listen\s+(?!systemd\b)\S+|-proxy\s+(?!unix\s)\S+", unite):
        erreurs.append("unit: listener or trusted proxy other than systemd's socket")

    socket = texte[UNITE_SOCKET]
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "SocketUser=fluid-ng-front", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket: a single listening point expected")
    if "FileDescriptorName=health" in lignes_socket:
        erreurs.append("socket: the main one must not bear the name of the console's")

    # The console: its health only, for the fluid-ng-admin group only, for this same service.
    sante = texte[UNITE_SANTE]
    lignes_sante = set(sante.splitlines())
    for attendu in (f"ListenStream={SOCKET_SANTE}", "FileDescriptorName=health", "Service=fluid-ng-front.service", "SocketUser=fluid-ng-front",
                    "SocketGroup=fluid-ng-admin", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_sante:
            erreurs.append(f"console socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", sante, re.M)) != 1 or re.search(r"^Accept=yes", sante, re.M):
        erreurs.append("console socket: a single listening point, held by the service")

    config = texte[CONFIG]
    for attendu in (f"SOCKET={SOCKET}", "UTILISATEUR=fluid-ng-front", f"CONF_DIR={CONF.rsplit('/', 1)[0]}", "CLE=$CONF_DIR/session.key",
                    "COMPLEMENT=$COMPLEMENT_DIR/fluid-ng-front-config.conf", f"SOCKET_SANTE={SOCKET_SANTE}", "GROUPE_ADMIN=fluid-ng-admin",
                    "UNITE_SANTE=fluid-ng-front-health.socket", 'console_prevue() { getent group "$GROUPE_ADMIN" >/dev/null; }',
                    "SOCKET_PASSERELLE=/run/fluid-ng-gateway/front.sock", "COMPTE_PASSERELLE=fluid-ng-gateway"):
        if attendu not in config.splitlines():
            erreurs.append(f"fluid-ng-front-config: '{attendu}' missing")
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # continued lines glued back together
    if not any(re.search(r"setpriv --reuid=\"?\$UTILISATEUR\"?", c) for c in commandes):
        erreurs.append("fluid-ng-front-config: nothing runs under the service's user")
    # The flag alone, not a name that contains it (fluid-ng-front-health.socket).
    for drapeau in ("-health", "-show-source", "-verify-clients"):
        lignes = [c for c in commandes if re.search(rf"(?<![\w-]){drapeau}(?![\w-])", c) and not c.lstrip().startswith("#")]
        if not lignes or any("en_service" not in c for c in lignes):
            erreurs.append(f"fluid-ng-front-config: {drapeau} outside the service's user")
    # The script's default values are those the template says, prudent ones. The last one closes the
    # array: ")" is never in a value.
    defauts = dict(re.findall(r"\[(FRONT_[A-Z_]+)\]=\"?([^\"\s\])]*)\"?", re.search(r"options_par_defaut\(\) \{(.*?)\n\}", config, re.S).group(1)))
    modele = dict(re.findall(r"^#(FRONT_[A-Z_]+)=(\S*)$", texte[OPTIONS], re.M))
    if set(defauts) != set(noms_options) or set(modele) != set(noms_options):
        erreurs.append(f"options: script {sorted(defauts)}, template {sorted(modele)}, unit {sorted(noms_options)}")
    for nom, valeur in defauts.items():
        if modele.get(nom) != valeur:
            erreurs.append(f"options: {nom} is '{valeur}' in the script, '{modele.get(nom)}' in the template")
    for nom, valeur in OPTIONS_PRUDENTES.items():
        if defauts.get(nom) != valeur:
            erreurs.append(f"options: {nom} default must be '{valeur}'")
    if lignes_actives(texte[OPTIONS]):
        erreurs.append("options: the template has only comments, the default values")

    route = texte[ROUTE]
    emplacements = re.findall(r"^\s*location\s+([^{]+?)\s*\{", route, re.M)
    if emplacements != ["= /ng", "^~ /ng/", "= /.well-known/client-autoconfig.xml", "= /mail/config-v1.1.xml",
                        "= /.well-known/autoconfig/mail/config-v1.1.xml"]:
        erreurs.append(f"route: location = /ng, ^~ /ng/ and the three autoconfiguration addresses expected, saw {emplacements}")
    # The mail autoconfiguration block: between its markers, which fluid-ng-front-config drops without imap and smtp; the
    # domain from the Host alone, nothing a client writes (emailaddress, the query, the URI) in the answer, no access log.
    bloc = re.search(r"^#AUTOCONFIG-DEBUT\n(.*)^#AUTOCONFIG-FIN\n", route, re.M | re.S)
    if not bloc or route.count("#AUTOCONFIG-") != 2:
        erreurs.append("route: the autoconfiguration block must sit between #AUTOCONFIG-DEBUT and #AUTOCONFIG-FIN, once")
    else:
        code = "\n".join(l for l in bloc.group(1).split("\n") if not l.lstrip().startswith("#"))
        if len(re.findall(r"^\s*access_log\s+off;", code, re.M)) != 3 or len(re.findall(r"^\s*default_type\s+text/xml;", code, re.M)) != 3:
            erreurs.append("route: each autoconfiguration address needs access_log off and default_type text/xml")
        for interdit in ("$arg_", "$args", "$query_string", "$request_uri", "$uri", "$http_", "$request"):
            if interdit in code:
                erreurs.append(f"route: the autoconfiguration block must not read {interdit}: nothing a client writes enters the file")
        if "proxy_pass" in code or "$host" not in code:
            erreurs.append("route: the autoconfiguration block answers by itself, from the Host")
        for marque in ("@AC_IMAP_HOST@", "@AC_IMAP_PORT@", "@AC_IMAP_TLS@", "@AC_SMTP_HOST@", "@AC_SMTP_PORT@", "@AC_SMTP_TLS@"):
            if code.count(marque) != 3:
                erreurs.append(f"route: {marque} expected once per address")
        if "<socketType>SSL<" in code or "<socketType>STARTTLS<" in code:
            erreurs.append("route: the socketType follows the port (@AC_IMAP_TLS@, @AC_SMTP_TLS@), never written in")
        if code.count('version="1.2"') != 1 or code.count('version="1.1"') != 2:
            erreurs.append("route: version 1.2 on the draft's address, 1.1 on the two deprecated ones")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route:
        erreurs.append("route: X-Forwarded-For must be $fluidng_client_addr")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-Proto\s+https;", route, re.M):
        erreurs.append("route: X-Forwarded-Proto https expected")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        erreurs.append("route: a single proxy_pass, to the unit's socket")
    if not re.search(r"^\s*client_max_body_size\s+@IMPORT_MAX@m;", route, re.M):
        erreurs.append("route: client_max_body_size must follow FRONT_IMPORT_MAX")

    droits = contenus[COPYRIGHT].decode()
    for attendu in ("GNU AFFERO GENERAL PUBLIC LICENSE", "github.com/microcosm-cc/bluemonday", "golang.org/x/net",
                    "rsc.io/qr", "github.com/yuin/goldmark", f"Go {SOURCE['go']}"):
        if attendu not in droits:
            erreurs.append(f"copyright: '{attendu}' missing")
    return fin(ctl, erreurs, len(vus))


def fin(ctl, erreurs, fichiers=0):
    print("control:\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfiles: {fichiers}")
    print("\nRESULT: " + ("pass" if not erreurs else f"fail, {len(erreurs)} fault(s)"))
    for e in erreurs[:30]:
        print("  ! " + e)
    sys.exit(1 if erreurs else 0)


if __name__ == "__main__":
    main()
