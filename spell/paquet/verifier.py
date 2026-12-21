# SPDX-License-Identifier: AGPL-3.0-or-later
"""Checks a built fluid-ng-spell, independently of the builder.

Usage: python3 -I spell/paquet/verifier.py <fluid-ng-spell.deb>

Checks:
- md5sums matches the content, entries root:root, parents before children, nothing out of scope;
- binary matches source.json, static, neither setuid nor writable by anyone but root;
- no script writes under /opt: zmfixperms gives trees there back to zimbra;
- module contract: no maintenance script enables or starts the unit, none gives anything back to
  zimbra;
- every passage through zimbra is bounded and without root's terminal;
- unit under its own user, hardened, without capability, without write access or network of its own, on
  systemd's socket; socket on 127.0.0.1:7780 only, open to the loopback only;
- mailboxd pointed at that address only; health check under the service's user;
- copyright: the AGPL text.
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
PREFIXES_ADMIS = ("usr/lib/fluid-ng-spell/", "usr/sbin/fluid-ng-spell-config", "usr/share/doc/fluid-ng-spell/", "usr/lib/systemd/system/")
BINAIRE = "usr/lib/fluid-ng-spell/fluid-ng-spell"
CONFIG = "usr/sbin/fluid-ng-spell-config"
UNITE = "usr/lib/systemd/system/fluid-ng-spell.service"
UNITE_SOCKET = "usr/lib/systemd/system/fluid-ng-spell.socket"
COPYRIGHT = "usr/share/doc/fluid-ng-spell/copyright"
LISEZMOI = "usr/share/doc/fluid-ng-spell/README.fluid-ng"
ADRESSE = "127.0.0.1:7780"
DURCISSEMENT = ("NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
                "PrivateNetwork=yes", "ProtectProc=invisible", "ProcSubset=pid", "ProtectKernelTunables=yes",
                "ProtectKernelModules=yes", "ProtectKernelLogs=yes", "ProtectControlGroups=yes", "ProtectClock=yes",
                "ProtectHostname=yes", "RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes",
                "LockPersonality=yes", "MemoryDenyWriteExecute=yes", "SystemCallArchitectures=native",
                "SystemCallFilter=@system-service", "UMask=0077", "CapabilityBoundingSet=", "AmbientCapabilities=",
                "IPAddressDeny=any", "IPAddressAllow=localhost", "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX",
                "MemoryMax=512M", "TasksMax=128")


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

    for nom in (BINAIRE, CONFIG, UNITE, UNITE_SOCKET, COPYRIGHT, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"missing: {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    texte = {n: contenus[n].decode() for n in (CONFIG, UNITE, UNITE_SOCKET)}
    scripts = {CONFIG: texte[CONFIG]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binary differs from source.json")
    if not statique(binaire):
        erreurs.append("binary not static, or not x86-64")

    # Contract: the package enables nothing, only fluid-ng-spell-config install does.
    # The migrator: Pre-Depends, preinst with the elements from before, postinst with apres then suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control: Pre-Depends: fluid-ng-migrer expected")
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-spell((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension|renommer) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-spell.service"),
        ("unite", "zcs-ng-spell.socket"),
        ("chemin", "/etc/zcs-ng-spell"),
        ("renommer", "/etc/zcs-ng-spell/zcs-ng-spell.conf"),
    ])
    if elements != attendus:
        erreurs.append(f"preinst: elements {elements}, expected {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst: the call must be under install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-spell\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-spell"):
        if attendu not in brut_post:
            erreurs.append(f"postinst: '{attendu.strip()}' missing")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst: suite must keep its code (voie=$?), and any code other than 0 and 1 must fail (exit 1)")
    i_apres = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres")
    i_suite = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite")
    i_reload = brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        erreurs.append("postinst: apres comes after daemon-reload, and before suite")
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
            # Nothing is written under /opt: no redirection, no copy, no creation.
            if re.search(r"(>>?|\b(cp|mv|install|mkdir|touch|tee|ln)\b[^|;]*)\s*\"?/opt/", ligne):
                erreurs.append(f"{nom}: write under /opt: '{ligne.strip()}'")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom}: su without a timeout or with the terminal: '{ligne.strip()}'")
    if texte[CONFIG].count("su - zimbra") != 1:
        erreurs.append("fluid-ng-spell-config: a single passage through su - zimbra expected")
    # The engine, 0.60.8.3 at least (recipe 0057, its CVEs fixed): without a bound, a server that already has Zimbra's
    # aspell 0.60.8 keeps it. And the dictionaries' meta package: since 2.0.24, it no longer pulls in httpd or PHP.
    depends = next((l.split(":", 1)[1].strip() for l in ctl["control"].splitlines() if l.startswith("Depends:")), "")
    if [d.strip() for d in depends.split(",")] != ["zimbra-aspell (>= 0.60.8.3)", "zimbra-spell-components (>= 2.0.24)"]:
        erreurs.append(f"control: Depends '{depends}', expected the engine (zimbra-aspell (>= 0.60.8.3)) and the "
                       "dictionaries (zimbra-spell-components (>= 2.0.24))")

    unite = texte[UNITE]
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-spell", "Group=fluid-ng-spell", "Requires=fluid-ng-spell.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unit: '{attendu}' missing")
    # No write access: no state, cache, runtime or logs directory, no open path.
    for interdit in ("StateDirectory", "CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory",
                     "ReadWritePaths", "ExecStartPre", "EnvironmentFile", "Environment"):
        if re.search(rf"^{interdit}=", unite, re.M):
            erreurs.append(f"unit: {interdit}= has no business being there")
    if len(re.findall(r"^CapabilityBoundingSet=", unite, re.M)) != 1 or re.search(r"^AmbientCapabilities=.", unite, re.M):
        erreurs.append("unit: no capability expected")
    debut = re.findall(r"^ExecStart=(.*)$", unite, re.M)
    if debut != ["/usr/lib/fluid-ng-spell/fluid-ng-spell -listen systemd"]:
        erreurs.append(f"unit: ExecStart must be the binary on systemd's socket, with no other option: {debut}")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unit: wrong user")

    socket = texte[UNITE_SOCKET]
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={ADRESSE}", "IPAddressDeny=any", "IPAddressAllow=localhost"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket: a single listening point expected")
    if re.search(r"^FreeBind=yes", socket, re.M):
        erreurs.append("socket: FreeBind=yes would let it listen on an absent address")

    config = texte[CONFIG]
    lignes_config = config.splitlines()
    for attendu in (f"ADRESSE={ADRESSE}", "URL=http://$ADRESSE/aspell.php", "UTILISATEUR=fluid-ng-spell"):
        if attendu not in lignes_config:
            erreurs.append(f"fluid-ng-spell-config: '{attendu}' missing")
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # continued lines glued back together
    if not any(re.search(r"setpriv --reuid=\"?\$UTILISATEUR\"?", c) for c in commandes):
        erreurs.append("fluid-ng-spell-config: nothing runs under the service's user")
    sante = [c for c in commandes if "-health" in c and not c.lstrip().startswith("#")]
    if not sante or any("en_service" not in c for c in sante):
        erreurs.append("fluid-ng-spell-config: -health outside the service's user")
    # mailboxd is pointed only at our address, or emptied.
    for c in commandes:
        if "zimbraSpellCheckURL" in c and re.search(r"\bmodifier\b", c) and not re.search(r"zimbraSpellCheckURL (\$URL|'')\"", c):
            erreurs.append(f"fluid-ng-spell-config: zimbraSpellCheckURL to something other than $URL: '{c.strip()}'")

    if "GNU AFFERO GENERAL PUBLIC LICENSE" not in contenus[COPYRIGHT].decode():
        erreurs.append("copyright: AGPL text missing")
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
