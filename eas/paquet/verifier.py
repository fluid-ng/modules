"""Checks a built fluid-ng-eas, independently of the builder.

Usage: python3 -I eas/paquet/verifier.py <fluid-ng-eas.deb>
        python3 -I eas/paquet/verifier.py --essai     (the check of the console's socket, on variants)

Checks:
- md5sums matches the content, entries are root:root, parents before children, nothing outside the
  allowed paths;
- binary matches source.json, static, neither setuid nor writable by anyone but root;
- nothing under /opt: zmfixperms would hand trees there to zimbra, and root would run its scripts;
- module contract: no maintainer script enables or starts the unit, and none hands anything
  over to zimbra (ZS-176);
- every pass through zimbra is bounded and without root's terminal; nginx -t has no other path;
- unit under its own user, hardened, on the systemd socket open to the zimbra group alone;
  route to this socket, nothing in clear; health check as the service's user;
- patents and licences present.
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
PREFIXES_ADMIS = ("usr/lib/fluid-ng-eas/", "usr/sbin/fluid-ng-eas-config", "usr/share/doc/fluid-ng-eas/", "usr/lib/systemd/system/")
BINAIRE = "usr/lib/fluid-ng-eas/fluid-ng-eas"
CONFIG = "usr/sbin/fluid-ng-eas-config"
UNITE = "usr/lib/systemd/system/fluid-ng-eas.service"
UNITE_SOCKET = "usr/lib/systemd/system/fluid-ng-eas.socket"
SOCKET = "/run/fluid-ng-eas/eas.sock"
# Second listener, for the administration console alone: owned by its own group, optional.
UNITE_SOCKET_ADMIN = "usr/lib/systemd/system/fluid-ng-eas-admin.socket"
SOCKET_ADMIN = "/run/fluid-ng-eas/admin.sock"
GROUPE_ADMIN = "fluid-ng-admin"
ROUTE = "usr/lib/fluid-ng-eas/fluid-ng-eas.https.conf"
# Hardening of the unit, on top of what exists.
DURCISSEMENT = ("NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
                "ProtectProc=invisible", "ProcSubset=pid", "ProtectKernelTunables=yes", "ProtectKernelModules=yes",
                "ProtectKernelLogs=yes", "ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes",
                "RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "LockPersonality=yes",
                "MemoryDenyWriteExecute=yes", "SystemCallArchitectures=native", "SystemCallFilter=@system-service",
                "UMask=0077")
COPYRIGHT = "usr/share/doc/fluid-ng-eas/copyright"
LISEZMOI = "usr/share/doc/fluid-ng-eas/README.fluid-ng"


def controle(chemin):
    nom, brut = deb.lire_membre(chemin, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(nom, brut), mode="r:") as t:
        return {m.name.removeprefix("./"): t.extractfile(m).read().decode() for m in t if m.isfile()}


def donnees(chemin):
    """Yields (name without ./, member, content or None) from data.tar."""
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


# The words by which a unit pulls another in, ties itself to it, orders itself after it or enables it with itself
# (systemd.unit(5), systemd.service(5); Upholds= from systemd 249).
TIRAGE = ("Sockets", "Wants", "Requires", "Requisite", "BindsTo", "PartOf", "Upholds", "After", "Also")


def ecarts_console(unite):
    """What the service's unit must not say of the console's socket. Sockets= names nginx's alone: a socket named
    there is pulled in by the service, and the console's, pulled in without the fluid-ng-admin group, failed
    (status=216/GROUP). The console's descriptor comes by that socket's own Service=. No other word names it
    either: Wants=, Requires=, Requisite=, BindsTo= and Upholds= would pull it in, PartOf= and After= tie or order
    the service to it, and Also= would enable it with the service."""
    texte = re.sub(r"\\\n", " ", unite)  # systemd's line continuations
    erreurs = []
    if [l.strip() for l in texte.splitlines() if re.match(r"\s*Sockets\s*=", l)] != ["Sockets=fluid-ng-eas.socket"]:
        erreurs.append("unit: \"Sockets=fluid-ng-eas.socket\" expected, alone")
    for mot in TIRAGE:
        if re.search(rf"^\s*{mot}\s*=[^\n]*\bfluid-ng-eas-admin\.socket", texte, re.M):
            erreurs.append(f"unit: {mot}= names the console's socket, which the service must neither pull in nor wait for")
    return erreurs


def essai():
    """ecarts_console on the package's own unit (nothing to say), then on variants of it, each of which it must
    refuse: each of the nine words naming the console's socket, and the forms systemd also reads."""
    unite = (ICI / "racine" / UNITE).read_text(encoding="utf-8")
    sockets = "Sockets=fluid-ng-eas.socket\n"
    if sockets not in unite or "[Unit]\n" not in unite or "[Install]\n" not in unite:
        print("FAIL: the package's unit does not have the form the test expects")
        sys.exit(1)
    cas = []
    for mot in TIRAGE:
        if mot == "Sockets":
            cas.append(("Sockets= with the two sockets",
                        unite.replace(sockets, "Sockets=fluid-ng-eas.socket fluid-ng-eas-admin.socket\n")))
        else:
            section = "[Install]\n" if mot == "Also" else "[Unit]\n"
            cas.append((f"{mot}=", unite.replace(section, f"{section}{mot}=fluid-ng-eas-admin.socket\n", 1)))
    cas += [
        ("Wants = with spaces and another unit",
         unite.replace("[Unit]\n", "[Unit]\n  Wants = network-online.target fluid-ng-eas-admin.socket\n", 1)),
        ("After= on a continued line",
         unite.replace("[Unit]\n", "[Unit]\nAfter=network-online.target \\\n  fluid-ng-eas-admin.socket\n", 1)),
        ("Sockets= missing", unite.replace(sockets, "")),
        ("Sockets= emptied then given again", unite.replace(sockets, "Sockets=\n" + sockets)),
        ("a second Sockets=", unite.replace(sockets, sockets + "Sockets=fluid-ng-eas-admin.socket\n")),
    ]
    echecs = 0
    trouve = ecarts_console(unite)
    if trouve:
        echecs += 1
        print("FAIL: the package's unit is refused: " + "; ".join(trouve))
    else:
        print("ok: the package's unit passes")
    for nom, variante in cas:
        trouve = ecarts_console(variante)
        if variante == unite or not trouve:
            echecs += 1
            print(f"FAIL: {nom}: {'variant not built' if variante == unite else 'accepted'}")
        else:
            print(f"ok: {nom}: refused ({trouve[0]})")
    print(f"\nTEST: {1 + len(cas)} cases, " + ("pass" if not echecs else f"{echecs} fail(s)"))
    sys.exit(1 if echecs else 0)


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
            erreurs.append(f"outside the allowed paths: {nom}")
        vus[nom] = hashlib.md5(contenu).hexdigest()
        contenus[nom] = contenu
    if vus != declares:
        erreurs.append(f"md5sums does not match: {sorted(set(vus) ^ set(declares))[:5]}")

    for nom in (BINAIRE, CONFIG, UNITE, UNITE_SOCKET, UNITE_SOCKET_ADMIN, ROUTE, COPYRIGHT, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"missing: {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    scripts = {nom: contenus[nom].decode() for nom in (CONFIG,)} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}
    # A tree or a route within zimbra's reach: zmfixperms would hand them to it (see config, at the top).
    for nom, texte in {**{n: contenus[n].decode() for n in (ROUTE, UNITE, UNITE_SOCKET, UNITE_SOCKET_ADMIN)}, **scripts}.items():
        for ligne in texte.splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"/opt/zimbra/fluid-ng-eas|/opt/zimbra/conf/nginx/(zcs|fluid)-ng", ligne):
                erreurs.append(f"{nom}: path within zimbra's reach: '{ligne.strip()}'")
    if contenus[CONFIG].decode().count("su - zimbra") != 1:
        erreurs.append("fluid-ng-eas-config: a single pass through su - zimbra expected")

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binary differs from source.json")
    if not statique(binaire):
        erreurs.append("binary not static, or not x86-64")

    # Contract: the package enables nothing, only fluid-ng-eas-config install does.
    # The migrator: Pre-Depends, preinst with the earlier items, postinst with apres then suite; the postrm guard.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control: Pre-Depends: fluid-ng-migrer expected")
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-eas((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension|renommer) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-eas.service"),
        ("unite", "zcs-ng-eas.socket"),
        ("unite", "zcs-ng-eas-admin.socket"),
        ("chemin", "/etc/zcs-ng-eas"),
        ("chemin", "/var/lib/zcs-ng-eas"),
        ("renommer", "/etc/zcs-ng-eas/zcs-ng-eas.conf")
    ])
    if elements != attendus:
        erreurs.append(f"preinst: items {elements}, expected {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst: the call must be under install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-eas\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-eas"):
        if attendu not in brut_post:
            erreurs.append(f"postinst: '{attendu.strip()}' missing")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst: suite must keep its code (voie=$?), and any code other than 0 and 1 must fail (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        erreurs.append("postinst: apres comes after daemon-reload, and before suite")
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        erreurs.append("postrm: an abort (abort-install, abort-upgrade) must exit doing nothing, at the top of the script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for ligne in ctl.get(script, "").splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} enables or starts the unit: '{ligne.strip()}'")
    for nom, texte in scripts.items():
        for ligne in texte.splitlines():
            if ligne.lstrip().startswith("#"):
                continue
            if re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom}: '{ligne.strip()}' (ZS-176)")
            if re.search(r"\$NGINX\s+-t|\bnginx\s+-t", ligne) and "en_zimbra" not in ligne:
                erreurs.append(f"{nom}: nginx -t outside en_zimbra: '{ligne.strip()}'")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom}: su without a timeout or with the terminal: '{ligne.strip()}'")

    unite = contenus[UNITE].decode()
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-eas", "StateDirectory=fluid-ng-eas", "Requires=fluid-ng-eas.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unit: '{attendu}' missing")
    for attendu in ("-listen systemd ", "-proxy unix ", "-zimbra-ca ", "-zimbra-auth "):
        if attendu not in unite:
            erreurs.append(f"unit: '{attendu.strip()}' missing")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unit: wrong user")
    # A local TCP port is taken as soon as the service lets go of it, and -proxy 127.0.0.1 trusts any local process.
    if re.search(r"-listen\s+(?!systemd\b)\S+|-proxy\s+(?!unix\s)\S+", unite):
        erreurs.append("unit: listener or trusted proxy other than the systemd socket")
    erreurs += ecarts_console(unite)

    socket = contenus[UNITE_SOCKET].decode()
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "FileDescriptorName=nginx", "SocketUser=fluid-ng-eas", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket: a single listening point expected")
    # The nginx listener keeps the zimbra group; moving it to the console's group would open it to the console.
    if f"SocketGroup={GROUPE_ADMIN}" in lignes_socket:
        erreurs.append("socket: the nginx listener must not belong to the console's group")

    # The console listener: owned by ITS group, it carries the "admin" descriptor of the same service. Its
    # path differs from nginx's, and it never serves the ActiveSync route (see cmd/eas).
    socket_admin = contenus[UNITE_SOCKET_ADMIN].decode()
    lignes_admin = set(socket_admin.splitlines())
    for attendu in (f"ListenStream={SOCKET_ADMIN}", "FileDescriptorName=admin", "Service=fluid-ng-eas.service",
                    "SocketUser=fluid-ng-eas", f"SocketGroup={GROUPE_ADMIN}", "SocketMode=0660"):
        if attendu not in lignes_admin:
            erreurs.append(f"console socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", socket_admin, re.M)) != 1:
        erreurs.append("console socket: a single listening point expected")
    if "SocketGroup=zimbra" in lignes_admin:
        erreurs.append("console socket: must not belong to the zimbra group")
    if SOCKET_ADMIN == SOCKET:
        erreurs.append("console socket: must have its own path, distinct from nginx's")

    config = contenus[CONFIG].decode()
    if f"SOCKET={SOCKET}" not in config.splitlines():
        erreurs.append("fluid-ng-eas-config: socket differs from the unit's")
    # The authentication endpoint (EAS_ZIMBRA_AUTH) must be written, and its default value must stay the
    # loopback: this password traffic must not leave the host.
    if "EAS_ZIMBRA_AUTH=%s" not in config:
        erreurs.append("fluid-ng-eas-config: EAS_ZIMBRA_AUTH not written in the configuration")
    if "https://127.0.0.1:7073" not in config:
        erreurs.append("fluid-ng-eas-config: the default authentication endpoint must be the loopback (127.0.0.1)")
    # The health check reads the service's reply: not as root.
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # continued lines joined
    sante = [c for c in commandes if "-health" in c and not c.lstrip().startswith("#")]
    if not sante:
        erreurs.append("fluid-ng-eas-config: no -health check")
    for commande in sante:
        if not re.search(r"setpriv --reuid=\"?\$UTILISATEUR\"? .*-health", commande) or "UTILISATEUR=fluid-ng-eas" not in commandes:
            erreurs.append(f"fluid-ng-eas-config: -health outside the service's user: '{commande.strip()}'")

    route = contenus[ROUTE].decode()
    if len(re.findall(r"^\s*location\b", route, re.M)) != 1 or "location = /Microsoft-Server-ActiveSync" not in route:
        erreurs.append("route: a single location = expected")
    # The console's reserved path (eas.AdminPath, under /fluid-ng-eas/) must never be published by
    # nginx: it is reachable only through the socket, locally. The "a single location =" check above
    # already guarantees it; we say it in plain terms, so that it stays true if the route evolves.
    if re.search(r"location\b[^\n{]*/fluid-ng-eas/", route):
        erreurs.append("route: the console's reserved path must not be published by nginx")
    # The client's address comes from the proxy, not from the header the client sends (docs/installeur.md).
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route:
        erreurs.append("route: X-Forwarded-For must be $fluidng_client_addr")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        erreurs.append("route: a single proxy_pass, to the unit's socket")
    if not any("Microsoft states that it holds patents" in contenus[n].decode() for n in (LISEZMOI,)):
        erreurs.append("Microsoft patents notice missing")
    droits = contenus[COPYRIGHT].decode()
    for attendu in ("Inverse inc.", "Henry Stern"):
        if attendu not in droits:
            erreurs.append(f"copyright: {attendu} missing")
    return fin(ctl, erreurs, len(vus))


def fin(ctl, erreurs, fichiers=0):
    print("control:\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfiles: {fichiers}")
    print("\nRESULT: " + ("pass" if not erreurs else f"fail, {len(erreurs)} fault(s)"))
    for e in erreurs[:30]:
        print("  ! " + e)
    sys.exit(1 if erreurs else 0)


if __name__ == "__main__":
    essai() if sys.argv[1:] == ["--essai"] else main()
