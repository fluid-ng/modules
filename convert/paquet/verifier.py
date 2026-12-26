"""Checks a built fluid-ng-convert, independently of the builder.

Usage: python3 -I convert/paquet/verifier.py <fluid-ng-convert.deb>

Checks:
- md5sums matches the content, entries are root:root, parents before children, nothing outside the
  allowed paths, nothing setuid or writable by anyone but root;
- binary matches source.json, static, x86-64;
- nothing under /opt (zmfixperms would hand trees there to zimbra);
- module contract: no maintainer script enables or starts the unit, and none hands anything over
  to zimbra (chown);
- unit under its own user, hardened, WITHOUT network (the service converts hostile files),
  on the systemd socket open to the zimbra group; no TCP listening;
- copyright present, binary without third parties (standard library only).
"""
import hashlib
import io
import json
import re
import sys
import tarfile
import zipfile
from pathlib import Path

ICI = Path(__file__).resolve().parent
sys.path.insert(0, str(ICI.parents[1] / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((ICI / "source.json").read_text(encoding="utf-8"))
PREFIXES_ADMIS = ("usr/lib/fluid-ng-convert/", "usr/sbin/fluid-ng-convert-config",
                  "usr/share/doc/fluid-ng-convert/", "usr/lib/systemd/system/")
BINAIRE = "usr/lib/fluid-ng-convert/fluid-ng-convert"
JAR = "usr/lib/fluid-ng-convert/fluid-ng-convert.jar"
EXT_CLASSE = "com.fluid_ng.convert.ConvertExtension"
EXT_PREFIXE_CLASSES = "com/fluid_ng/convert/"
# The handler under its former name: zimbraMimeHandlerClass still names it in the LDAP that the mailbox servers
# share, until the switch. The jar keeps a class under that name, which extends the new one.
EXT_CLASSE_ANCIENNE = "com/eyona/zcsng/convert/ConvertMimeHandler.class"
EXT_CLASSES_NEUVES = ("com/fluid_ng/convert/ConvertExtension.class", "com/fluid_ng/convert/ConvertMimeHandler.class")
# Path of the extension link as it appears in the config script: built from $ZHOME
# (= ${FLUID_NG_ZHOME:-/opt/zimbra}), so we look for the distinctive part, not the concatenated path.
ZEXTLINK = "lib/ext/fluid-ng-convert"
CONFIG = "usr/sbin/fluid-ng-convert-config"
UNITE = "usr/lib/systemd/system/fluid-ng-convert.service"
UNITE_SOCKET = "usr/lib/systemd/system/fluid-ng-convert.socket"
SOCKET = "/run/fluid-ng-convert/convert.sock"
UNITE_SOCKET_FRONT = "usr/lib/systemd/system/fluid-ng-convert-front.socket"
SOCKET_FRONT = "/run/fluid-ng-convert/front.sock"
FRONT_GROUP = "fluid-ng-front"
UNITE_ETAT_SERVICE = "usr/lib/systemd/system/fluid-ng-convert-etat.service"
UNITE_ETAT_TIMER = "usr/lib/systemd/system/fluid-ng-convert-etat.timer"
ETATDIR = "/var/lib/fluid-ng-convert"
COPYRIGHT = "usr/share/doc/fluid-ng-convert/copyright"
LISEZMOI = "usr/share/doc/fluid-ng-convert/README.fluid-ng"
# Expected hardening. PrivateNetwork=yes is specific to this service (hostile attachments, no SSRF
# possible). MemoryDenyWriteExecute is DELIBERATELY not required: LibreOffice needs W^X.
# ProcSubset=all (not pid) and @chown given back to the system call filter are deliberate too:
# LibreOffice requires them under native systemd (otherwise "/proc not mounted", or SIGSYS). See the unit.
DURCISSEMENT = ("NoNewPrivileges=yes", "PrivateNetwork=yes", "PrivateTmp=yes", "PrivateDevices=yes",
                "ProtectSystem=strict", "ProtectHome=yes", "ProtectProc=invisible", "ProcSubset=all",
                "ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes",
                "ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes",
                "RestrictAddressFamilies=AF_UNIX", "RestrictNamespaces=yes", "RestrictSUIDSGID=yes",
                "RestrictRealtime=yes", "LockPersonality=yes", "SystemCallArchitectures=native",
                "SystemCallFilter=@system-service", "SystemCallFilter=@chown", "UMask=0077")


def controle(chemin):
    nom, brut = deb.lire_membre(chemin, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(nom, brut), mode="r:") as t:
        return {m.name.removeprefix("./"): t.extractfile(m).read().decode() for m in t if m.isfile()}


def donnees(chemin):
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

    for nom in (BINAIRE, JAR, CONFIG, UNITE, UNITE_SOCKET, UNITE_SOCKET_FRONT,
                UNITE_ETAT_SERVICE, UNITE_ETAT_TIMER, COPYRIGHT, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"missing: {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    scripts = {CONFIG: contenus[CONFIG].decode()} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}
    # Nothing under /opt (zmfixperms would hand a tree there to zimbra).
    for nom, texte in {**{n: contenus[n].decode() for n in (UNITE, UNITE_SOCKET)}, **scripts}.items():
        for ligne in texte.splitlines():
            if not ligne.lstrip().startswith("#") and ("/opt/zimbra/zcs-ng" in ligne or "/opt/zimbra/fluid-ng" in ligne):
                erreurs.append(f"{nom}: path under /opt/zimbra: '{ligne.strip()}'")

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binary differs from source.json")
    if not statique(binaire):
        erreurs.append("binary not static, or not x86-64")

    # Contract: the package enables nothing; only fluid-ng-convert-config install does. No chown to zimbra.
    # The migrator: Pre-Depends, preinst with the earlier items, postinst with apres then suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control: Pre-Depends: fluid-ng-migrer expected")
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-convert((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-convert.service"),
        ("unite", "zcs-ng-convert.socket"),
        ("unite", "zcs-ng-convert-front.socket"),
        ("unite", "zcs-ng-convert-etat.service"),
        ("unite", "zcs-ng-convert-etat.timer"),
        ("chemin", "/etc/zcs-ng-convert"),
        ("chemin", "/var/lib/zcs-ng-convert")
    ])
    if elements != attendus:
        erreurs.append(f"preinst: items {elements}, expected {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst: the call must be under install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-convert\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-convert"):
        if attendu not in brut_post:
            erreurs.append(f"postinst: '{attendu.strip()}' missing")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst: suite must keep its code (voie=$?), and any code other than 0 and 1 must fail (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        erreurs.append("postinst: apres comes after daemon-reload, and before suite")
    # An aborted install or upgrade (abort-install, abort-upgrade) does nothing: the guard is the
    # first command of the postrm, before any removal and before the systemd reload.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        erreurs.append("postrm: an abort (abort-install, abort-upgrade) must exit doing nothing, at the top of the script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for ligne in ctl.get(script, "").splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} enables or starts the unit: '{ligne.strip()}'")
    for nom, texte in scripts.items():
        for ligne in texte.splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom}: chown to zimbra: '{ligne.strip()}'")

    unite = contenus[UNITE].decode()
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-convert", "Group=fluid-ng-convert", "Requires=fluid-ng-convert.socket",
                    "Sockets=fluid-ng-convert.socket fluid-ng-convert-front.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unit: '{attendu}' missing")
    if "-listen systemd " not in unite:
        erreurs.append("unit: '-listen systemd' missing")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unit: wrong user")
    if re.search(r"-listen\s+(?!systemd\b)\S+", unite):
        erreurs.append("unit: listening on something other than the systemd socket")
    # The webmail listener is optional: the service must not depend on it (otherwise a server without
    # webmail would not start).
    if re.search(r"^(Requires|Requisite|BindsTo|PartOf)=[^\n]*fluid-ng-convert-front\.socket", unite, re.M):
        erreurs.append("unit: the webmail listener is optional, the service must not depend on it")

    socket = contenus[UNITE_SOCKET].decode()
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "FileDescriptorName=mbox", "SocketUser=fluid-ng-convert",
                    "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket: a single listening point expected")

    # The webmail listener: owned by ITS group (fluid-ng-front), never the zimbra group; named "front";
    # attached to the service; a single listening point, distinct from the mbox one; serves /pdf only (code side).
    socket_front = contenus[UNITE_SOCKET_FRONT].decode()
    lignes_front = set(socket_front.splitlines())
    for attendu in (f"ListenStream={SOCKET_FRONT}", "FileDescriptorName=front", "Service=fluid-ng-convert.service",
                    "SocketUser=fluid-ng-convert", f"SocketGroup={FRONT_GROUP}", "SocketMode=0660"):
        if attendu not in lignes_front:
            erreurs.append(f"webmail socket: '{attendu}' missing")
    if "SocketGroup=zimbra" in lignes_front:
        erreurs.append("webmail socket: must not belong to the zimbra group")
    if len(re.findall(r"^Listen", socket_front, re.M)) != 1:
        erreurs.append("webmail socket: a single listening point expected")
    if SOCKET_FRONT == SOCKET:
        erreurs.append("webmail socket: must have its own path, distinct from the mbox one")

    config = contenus[CONFIG].decode()
    if f"SOCKET={SOCKET}" not in config.splitlines():
        erreurs.append("fluid-ng-convert-config: socket differs from the unit's")
    if "-health" not in config:
        erreurs.append("fluid-ng-convert-config: no -health check")
    # State for the console: config writes etat.json under /var/lib/fluid-ng-convert, by querying /etat.
    if ETATDIR not in config or "-etat" not in config:
        erreurs.append("fluid-ng-convert-config: does not write the state (/etat -> %s/etat.json)" % ETATDIR)
    # The package creates the state directory and deletes it on removal; it still enables nothing.
    if ETATDIR not in ctl.get("postinst", ""):
        erreurs.append("postinst: does not create %s" % ETATDIR)
    if ETATDIR not in ctl.get("postrm", ""):
        erreurs.append("postrm: does not delete %s on removal" % ETATDIR)

    droits = contenus[COPYRIGHT].decode()
    if "standard library" not in droits:
        erreurs.append("copyright: does not say that the binary links only the standard library")

    # --- Java extension: reproducible jar, our classes only, zimbra extension manifest ---
    jar = contenus[JAR]
    attendu_jar = SOURCE["extension"].get("sha256_jar", "")
    if attendu_jar and hashlib.sha256(jar).hexdigest() != attendu_jar:
        erreurs.append("jar differs from extension.sha256_jar (source.json)")
    elif not attendu_jar:
        print("note: extension.sha256_jar empty (bootstrap) - jar hash not verified")
    try:
        with zipfile.ZipFile(io.BytesIO(jar)) as z:
            noms = z.namelist()
            # Reproducible form: every entry uncompressed (STORED), sorted, manifest first.
            for info in z.infolist():
                if info.compress_type != zipfile.ZIP_STORED:
                    erreurs.append(f"jar: compressed entry (not reproducible): {info.filename}")
            if noms and noms[0] != "META-INF/MANIFEST.MF":
                erreurs.append("jar: the manifest is not the first entry")
            classes = [n for n in noms if n != "META-INF/MANIFEST.MF"]
            if classes != sorted(classes):
                erreurs.append("jar: class entries not sorted (not reproducible)")
            # Nothing but the manifest and our classes (no third party embedded).
            etrangers = [n for n in classes if n != EXT_CLASSE_ANCIENNE
                         and not (n.startswith(EXT_PREFIXE_CLASSES) and n.endswith(".class"))]
            if etrangers:
                erreurs.append(f"jar: foreign content (third party embedded?): {etrangers[:5]}")
            if not any(n.startswith(EXT_PREFIXE_CLASSES) for n in classes):
                erreurs.append("jar: no class of the extension")
            for n in EXT_CLASSES_NEUVES + (EXT_CLASSE_ANCIENNE,):
                if n not in classes:
                    erreurs.append(f"jar: class missing: {n}")
            manifeste = z.read("META-INF/MANIFEST.MF").decode("utf-8", "replace")
            if f"Zimbra-Extension-Class: {EXT_CLASSE}" not in manifeste:
                erreurs.append("jar: manifest without 'Zimbra-Extension-Class: %s'" % EXT_CLASSE)
            # The class the manifest names must be in the jar: mailboxd loads it by that name (GA 152: the manifest named the
            # former name, whose class the jar no longer held: ClassNotFoundException at every start).
            m_ext = re.search(r"^Zimbra-Extension-Class: *(\S+)", manifeste, re.M)
            if m_ext and m_ext.group(1).replace(".", "/") + ".class" not in classes:
                erreurs.append("jar: the manifest names %s, which is not in the jar" % m_ext.group(1))
            if "Created-By" in manifeste and "construire.py" not in manifeste:
                erreurs.append("jar: unexpected manifest (not ours)")
    except zipfile.BadZipFile:
        erreurs.append("jar: unreadable archive")

    # --- lot 2 contract: config hooks up mailboxd (link + MIME + restart + probe), reversible ---
    for attendu, quoi in ((ZEXTLINK, "jar link in lib/ext"),
                          ("zmmailboxdctl", "mailboxd restart"),
                          ("zimbraMimeHandlerExtension", "MIME registration"),
                          ("fluid-ng-convert.loaded", "load probe (PID mark)"),
                          ("zmmailboxd_java.pid", "load probe (PID of the mailboxd JVM)"),
                          ("ext=unknown", "third state of the probe (neither loaded nor not)")):
        if attendu not in config:
            erreurs.append(f"fluid-ng-convert-config: {quoi} missing ('{attendu}')")
    # The localconfig key mailboxd_pidfile points to a missing file (seen on the VM): the probe must not trust it.
    for ligne in config.splitlines():
        if not ligne.lstrip().startswith("#") and "mailboxd_pidfile" in ligne:
            erreurs.append(f"fluid-ng-convert-config: probe on mailboxd_pidfile (missing file): '{ligne.strip()}'")
    # The probe must NOT depend on mailbox.log (which rotates): defect found in the trial. We look only
    # at code lines (a comment may mention mailbox.log to say it is not used).
    for ligne in config.splitlines():
        if not ligne.lstrip().startswith("#") and "mailbox.log" in ligne:
            erreurs.append(f"fluid-ng-convert-config: the probe still reads mailbox.log (rotates): '{ligne.strip()}'")
    # The LDAP password goes through a -y file, never through -w on the command line.
    if re.search(r"ldap(add|modify|delete|search)\b[^\n]*\s-w\b", config):
        erreurs.append("fluid-ng-convert-config: LDAP password in clear on the command line (-w)")
    # Unhooking removes the link and the MIME entries (reversible).
    if "retirer_mime" not in config or "delier_jar" not in config:
        erreurs.append("fluid-ng-convert-config: removal does not unhook mailboxd")
    if "standard library" in droits and "Extension (Java)" not in droits:
        erreurs.append("copyright: does not describe the Java extension")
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
