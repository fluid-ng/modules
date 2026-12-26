# SPDX-License-Identifier: AGPL-3.0-or-later
"""Checks a built fluid-ng-admin, independently of the builder.

Usage: python3 -I admin/paquet/verifier.py <fluid-ng-admin.deb>

Checks:
- md5sums matches the contents, entries are root:root, parents come before children, nothing out of scope;
- the three binaries (console, Let's Encrypt agent, operations) match source.json, are static, neither
  setuid nor writable by anyone other than root, and their three sums are in the description;
- nothing under /opt: zmfixperms gives trees there back to zimbra, and root would run their scripts;
- module contract: no maintenance script enables or starts the unit, none gives anything back to
  zimbra (ZS-176), and none erases the audit log;
- every pass through zimbra is bounded and without root's terminal; nginx -t has no other path;
- unit under its own user, hardened, with no capability, writing only to the audit log
  directory and reaching only the machine itself; listening on the systemd socket open to the
  zimbra group only; log put back to append-only before each start;
- route on the administration port only, to that socket, client address from $fluidng_client_addr;
- rotation without copytruncate or compression, append-only removed then restored around it, for the
  console log and for the agent log, each with its group and its verbs, and each block
  exact: no extra directive or script;
- the log tool has the -acme form of each verb, towards the agent's log, group and unit;
- health check of the console and of the agent, each under the user of its service;
- HTTP-01 challenge route, exact: GET only, to challenge.sock, without the client address; installed under two
  names, ports 80 and 443, after the check of the proxy include points (§ 3.4);
- acme.conf template: the two Let's Encrypt directories, nothing else active, installed only if it is
  missing;
- postinst creates fluid-ng-admin and fluid-ng-acme; postrm removes the three routes, and purge erases the state of
  the agent and of the operations before removing the users;
- units of the Let's Encrypt operations and renewal: sockets at root:fluid-ng-acme in 0660, one
  connection at a time; services under zimbra with the Perl paths; nothing outside their option list,
  the whole operations sandbox, and for renewal KillMode=process without any namespace or
  NoNewPrivileges (docs/admin/certificats.md, § 3.3 and § 9);
- units of the Let's Encrypt agent: console.sock at fluid-ng-acme:fluid-ng-admin, challenge.sock at
  fluid-ng-acme:zimbra and named challenge, in 0660; service under fluid-ng-acme, nothing outside its
  option list, the console's sandbox except what the agent reaches, and its one state directory
  (§ 3.2 and § 9).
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
PREFIXES_ADMIS = ("usr/lib/fluid-ng-admin/", "usr/sbin/fluid-ng-admin-config", "usr/share/doc/fluid-ng-admin/", "usr/lib/systemd/system/")
BINAIRE = "usr/lib/fluid-ng-admin/fluid-ng-admin"
# Each binary and the key of its sum in source.json.
BINAIRES = {BINAIRE: "sha256_binaire", "usr/lib/fluid-ng-admin/fluid-ng-admin-acme": "sha256_acme",
            "usr/lib/fluid-ng-admin/fluid-ng-admin-acme-actions": "sha256_acme_actions"}
CONFIG = "usr/sbin/fluid-ng-admin-config"
JOURNAL_OUTIL = "usr/lib/fluid-ng-admin/fluid-ng-admin-journal"
ROTATION = "usr/lib/fluid-ng-admin/logrotate.in"
UNITE = "usr/lib/systemd/system/fluid-ng-admin.service"
UNITE_SOCKET = "usr/lib/systemd/system/fluid-ng-admin.socket"
SOCKET = "/run/fluid-ng-admin/admin.sock"
ROUTE = "usr/lib/fluid-ng-admin/fluid-ng-admin.admin.conf"
ROUTE_DEFI = "usr/lib/fluid-ng-admin/fluid-ng-admin-acme.challenge.conf"
DEFI_SOCKET = "/run/fluid-ng-admin-acme/challenge.sock"
ACME_CONF = "usr/lib/fluid-ng-admin/acme.conf"
JOURNAL = "/var/log/fluid-ng/admin/audit.jsonl"
JOURNAL_ACME = "/var/log/fluid-ng/admin-acme/acme.jsonl"
# The logs that rotation maintains: file, group, suffix of the tool's verbs.
JOURNAUX = ((JOURNAL, "fluid-ng-admin", ""), (JOURNAL_ACME, "fluid-ng-acme", "-acme"))
# The console's sandbox, which the Let's Encrypt agent takes over whole.
BAC_A_SABLE = ("NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
               "ProtectProc=invisible", "ProcSubset=pid", "ProtectKernelTunables=yes", "ProtectKernelModules=yes",
               "ProtectKernelLogs=yes", "ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes",
               "RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "LockPersonality=yes",
               "MemoryDenyWriteExecute=yes", "SystemCallArchitectures=native", "SystemCallFilter=@system-service",
               "UMask=0077", "CapabilityBoundingSet=", "AmbientCapabilities=")
DURCISSEMENT = BAC_A_SABLE + ("IPAddressDeny=any", "IPAddressAllow=localhost",
                              "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX", "ReadWritePaths=/var/log/fluid-ng/admin",
                              "ExecStartPre=+/usr/lib/fluid-ng-admin/fluid-ng-admin-journal preparer",
                              "ExecReload=/bin/kill -HUP $MAINPID")
PERL = "/opt/zimbra/common/lib/perl5/x86_64-linux-gnu-thread-multi:/opt/zimbra/common/lib/perl5"
# The units of the Let's Encrypt operations (docs/admin/certificats.md, § 3.3): each expected option,
# with its value. An option outside the list is an anomaly: the sandbox of the renewal must gain
# nothing, that of the operations lose nothing, and sudo breaks under any option that sets NoNewPrivileges.
ACME_SOCKETS = {
    "usr/lib/systemd/system/fluid-ng-admin-acme-actions.socket": "/run/fluid-ng-admin-acme-actions/actions.sock",
    "usr/lib/systemd/system/fluid-ng-admin-acme-renewal.socket": "/run/fluid-ng-admin-acme-actions/renewal.sock",
}
ACME_SERVICE_COMMUN = {
    "Unit": [("Description", None), ("ConditionPathExists", None), ("CollectMode", "inactive-or-failed")],
    "Service": [("Type", "simple"), ("User", "zimbra"), ("Group", "zimbra"), ("StandardInput", "socket"),
                ("StandardOutput", "socket"), ("StandardError", "journal"), ("Environment", f"PERLLIB={PERL}"),
                ("Environment", f"PERL5LIB={PERL}"), ("UMask", "0027"), ("TimeoutStopSec", None), ("RuntimeMaxSec", None)],
}
ACME_SERVICES = {
    "usr/lib/systemd/system/fluid-ng-admin-acme-actions@.service": [
        ("ExecStart", "/usr/lib/fluid-ng-admin/fluid-ng-admin-acme-actions -set actions"),
        ("StateDirectory", "fluid-ng-admin-acme-gestes"), ("StateDirectoryMode", "0700"),
        ("ProtectHome", "yes"), ("PrivateTmp", "yes"), ("ProtectControlGroups", "yes"), ("PrivateIPC", "yes")],
    "usr/lib/systemd/system/fluid-ng-admin-acme-renewal@.service": [
        ("ExecStart", "/usr/lib/fluid-ng-admin/fluid-ng-admin-acme-actions -set renewal"), ("KillMode", "process")],
}
# The Let's Encrypt agent (§ 3.2): its two sockets and its service, each option with its value. It
# reaches Let's Encrypt, the DNS and the addresses of the server name: neither IPAddressAllow nor IPAddressDeny=any,
# only the link-local addresses denied, and AF_NETLINK for the addresses of the interfaces.
AGENT = "usr/lib/systemd/system/fluid-ng-admin-acme.service"
AGENT_SOCKETS = {
    "usr/lib/systemd/system/fluid-ng-admin-acme.socket": [
        ("ListenStream", "/run/fluid-ng-admin-acme/console.sock"), ("SocketGroup", "fluid-ng-admin")],
    "usr/lib/systemd/system/fluid-ng-admin-acme-challenge.socket": [
        ("ListenStream", "/run/fluid-ng-admin-acme/challenge.sock"), ("FileDescriptorName", "challenge"), ("SocketGroup", "zimbra")],
}
AGENT_SOCKET_COMMUN = [("Service", "fluid-ng-admin-acme.service"), ("SocketUser", "fluid-ng-acme"), ("SocketMode", "0660"),
                       ("DirectoryMode", "0755"), ("RemoveOnStop", "yes")]
AGENT_SERVICE = {
    "Unit": [("Description", None), ("Requires", "fluid-ng-admin-acme.socket fluid-ng-admin-acme-challenge.socket"),
             ("After", "fluid-ng-admin-acme.socket fluid-ng-admin-acme-challenge.socket network-online.target"),
             ("Wants", "network-online.target"), ("ConditionPathExists", "/etc/fluid-ng-admin/fluid-ng-admin.conf")],
    "Service": [("Type", "simple"), ("Sockets", "fluid-ng-admin-acme.socket fluid-ng-admin-acme-challenge.socket"),
                ("User", "fluid-ng-acme"), ("Group", "fluid-ng-acme"),
                ("EnvironmentFile", "/etc/fluid-ng-admin/fluid-ng-admin.conf"),
                ("ExecStartPre", "+/usr/lib/fluid-ng-admin/fluid-ng-admin-journal preparer-acme"),
                ("ExecStart", "/usr/lib/fluid-ng-admin/fluid-ng-admin-acme -listen systemd -zimbra-name ${ADMIN_ZIMBRA_NOM}"
                              " -zimbra-ca ${ADMIN_ZIMBRA_CA} -zimbra-port ${ADMIN_ZIMBRA_PORT}"),
                ("ExecReload", "/bin/kill -HUP $MAINPID"), ("StateDirectory", "fluid-ng-admin-acme"),
                ("StateDirectoryMode", "0700"), ("ReadWritePaths", "/var/log/fluid-ng/admin-acme"), ("Restart", "on-failure"),
                ("RestartSec", "5s"), ("TimeoutStopSec", "930s"),
                ("RestrictAddressFamilies", "AF_INET AF_INET6 AF_UNIX AF_NETLINK"),
                ("IPAddressDeny", "169.254.0.0/16 fe80::/10"),
                *(tuple(o.split("=", 1)) for o in BAC_A_SABLE)],
    "Install": [("WantedBy", "multi-user.target")],
}
COPYRIGHT = "usr/share/doc/fluid-ng-admin/copyright"
LISEZMOI = "usr/share/doc/fluid-ng-admin/README.fluid-ng"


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
    """No PT_INTERP segment in the ELF: no loader, hence nothing dynamically linked."""
    if binaire[:5] != b"\x7fELF\x02" or int.from_bytes(binaire[18:20], "little") != 62:
        return False
    table = int.from_bytes(binaire[32:40], "little")
    taille, nombre = int.from_bytes(binaire[54:56], "little"), int.from_bytes(binaire[56:58], "little")
    return all(int.from_bytes(binaire[table + i * taille:table + i * taille + 4], "little") != 3 for i in range(nombre))


def lignes_actives(texte):
    return [l for l in texte.splitlines() if l.strip() and not l.lstrip().startswith("#")]


def options(texte):
    """The active options of a unit, by section, in order: [(key, value)]."""
    sections, courante = {}, None
    for ligne in lignes_actives(texte):
        ligne = ligne.strip()
        if ligne.startswith("[") and ligne.endswith("]"):
            courante = sections.setdefault(ligne[1:-1], [])
        elif courante is None or "=" not in ligne:
            sections.setdefault("?", []).append((ligne, ""))
        else:
            cle, _, valeur = ligne.partition("=")
            courante.append((cle.strip(), valeur.strip()))
    return sections


def comparer(nom, vues, attendues):
    """Each expected option present once with its value (None: any non-empty value), and
    no other."""
    erreurs = []
    reste = list(vues)
    for cle, valeur in attendues:
        trouvee = next((o for o in reste if o[0] == cle and (o[1] == valeur if valeur is not None else o[1] != "")), None)
        if trouvee is None:
            erreurs.append(f"{nom}: '{cle}={valeur if valeur is not None else '…'}' missing")
        else:
            reste.remove(trouvee)
    for cle, valeur in reste:
        erreurs.append(f"{nom}: '{cle}={valeur}' not in the list")
    return erreurs


def regles_acme(textes):
    """The sockets and services of the Let's Encrypt operations (§ 3.3, § 9), then those of the agent (§ 3.2)."""
    erreurs = []
    for nom, ecoute in ACME_SOCKETS.items():
        o = options(textes[nom])
        erreurs += comparer(nom, o.get("Unit", []), [("Description", None),
                            ("ConditionPathExists", "/etc/fluid-ng-admin/fluid-ng-admin.conf")])
        erreurs += comparer(nom, o.get("Socket", []), [("ListenStream", ecoute), ("Accept", "yes"), ("MaxConnections", "1"),
                            ("SocketUser", "root"), ("SocketGroup", "fluid-ng-acme"), ("SocketMode", "0660"),
                            ("DirectoryMode", "0755"), ("RemoveOnStop", "yes")])
        erreurs += comparer(nom, o.get("Install", []), [("WantedBy", "sockets.target")])
        erreurs += comparer(nom, [(s, "") for s in o if s not in ("Unit", "Socket", "Install")], [])
    for nom, propres in ACME_SERVICES.items():
        o = options(textes[nom])
        erreurs += comparer(nom, o.get("Unit", []), ACME_SERVICE_COMMUN["Unit"])
        erreurs += comparer(nom, o.get("Service", []), ACME_SERVICE_COMMUN["Service"] + propres)
        erreurs += comparer(nom, [(s, "") for s in o if s not in ("Unit", "Service")], [])
    for nom, propres in AGENT_SOCKETS.items():
        o = options(textes[nom])
        erreurs += comparer(nom, o.get("Unit", []), [("Description", None),
                            ("ConditionPathExists", "/etc/fluid-ng-admin/fluid-ng-admin.conf")])
        erreurs += comparer(nom, o.get("Socket", []), propres + AGENT_SOCKET_COMMUN)
        erreurs += comparer(nom, o.get("Install", []), [("WantedBy", "sockets.target")])
        erreurs += comparer(nom, [(s, "") for s in o if s not in ("Unit", "Socket", "Install")], [])
    o = options(textes[AGENT])
    for section, attendues in AGENT_SERVICE.items():
        erreurs += comparer(AGENT, o.get(section, []), attendues)
    erreurs += comparer(AGENT, [(s, "") for s in o if s not in AGENT_SERVICE], [])
    return erreurs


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
        erreurs.append(f"md5sums mismatch: {sorted(set(vus) ^ set(declares))[:5]}")

    for nom in (*BINAIRES, CONFIG, JOURNAL_OUTIL, ROTATION, UNITE, UNITE_SOCKET, ROUTE, ROUTE_DEFI, ACME_CONF, COPYRIGHT, LISEZMOI,
                *ACME_SOCKETS, *ACME_SERVICES, *AGENT_SOCKETS, AGENT):
        if nom not in contenus:
            erreurs.append(f"missing: {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    texte = {n: contenus[n].decode() for n in (CONFIG, JOURNAL_OUTIL, ROTATION, UNITE, UNITE_SOCKET, ROUTE, ROUTE_DEFI,
                                                 ACME_CONF)}
    scripts = {CONFIG: texte[CONFIG], JOURNAL_OUTIL: texte[JOURNAL_OUTIL]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}
    # A tree or a route within zimbra's reach: zmfixperms would give them back to it (see config, at the top).
    for nom, t in {**texte, **scripts}.items():
        for ligne in lignes_actives(t):
            if re.search(r"/opt/zimbra/(zcs|fluid)-ng-admin|/opt/zimbra/conf/nginx/(zcs|fluid)-ng", ligne):
                erreurs.append(f"{nom}: path within zimbra's reach: '{ligne.strip()}'")
    if texte[CONFIG].count("su - zimbra") != 1:
        erreurs.append("fluid-ng-admin-config: exactly one pass through su - zimbra expected")
    if "su - zimbra" in texte[JOURNAL_OUTIL] or "zimbra" in "".join(lignes_actives(texte[ROTATION])):
        erreurs.append("audit log: nothing there may go through zimbra")

    for nom, cle in BINAIRES.items():
        if hashlib.sha256(contenus[nom]).hexdigest() != SOURCE[cle]:
            erreurs.append(f"{nom}: differs from {cle} (source.json)")
        if not statique(contenus[nom]):
            erreurs.append(f"{nom}: not static, or not x86-64")
        # The description names the sum of each binary: the one the administrator compares.
        if SOURCE[cle] not in ctl["control"]:
            erreurs.append(f"control: {cle} missing from the description")

    # Contract: the package activates nothing, only fluid-ng-admin-config install does.
    # The migrator: Pre-Depends, preinst with the items from before, postinst with apres then suite.
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-admin((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension|renommer) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-admin.service"),
        ("unite", "zcs-ng-admin.socket"),
        ("unite", "zcs-ng-admin-acme.service"),
        ("unite", "zcs-ng-admin-acme.socket"),
        ("unite", "zcs-ng-admin-acme-defi.socket"),
        ("unite", "zcs-ng-admin-acme-gestes.socket"),
        ("unite", "zcs-ng-admin-acme-gestes@.service"),
        ("unite", "zcs-ng-admin-acme-relance.socket"),
        ("unite", "zcs-ng-admin-acme-relance@.service"),
        ("chemin", "/etc/zcs-ng-admin"),
        ("chemin", "/var/lib/zcs-ng-admin-acme"),
        ("chemin", "/var/lib/zcs-ng-admin-acme-gestes"),
        ("chemin-ajout-seul", "/var/log/zcs-ng/admin"),
        ("chemin-ajout-seul", "/var/log/zcs-ng/admin-acme"),
        ("renommer", "/etc/zcs-ng-admin/zcs-ng-admin.conf")
    ])
    # Each state or cache directory of a unit is an item: without it, the service restarts from a fresh directory
    # (the agent's state, its keys, its history, lost). Checked on the package's units, not on a list.
    for nom_u, brut_u in contenus.items():
        for genre, racine_u in (("State", "/var/lib/"), ("Cache", "/var/cache/")):
            for dossier in re.findall(r"^" + genre + r"Directory=(fluid-ng-\S+)$", brut_u.decode("utf-8", "replace"), re.M):
                voulu = ("chemin", racine_u + "zcs-" + dossier.removeprefix("fluid-"))
                if elements is not None and voulu not in elements:
                    erreurs.append(f"preinst: {nom_u} has {genre}Directory={dossier}, {voulu[1]} must be an item")
    if elements != attendus:
        erreurs.append(f"preinst: items {elements}, expected {attendus}")
    # E8: the audit chain verified before and after the move, by the tool of the old package; a mismatch hands control back
    # to the migrator (retour) and fails the installation.
    i_av, i_mig = brut_pre.find("audit verifier"), brut_pre.find("fluid-ng-migrer avant")
    i_ap = brut_pre.find("audit.jsonl", brut_pre.find("fluid-ng-migrer avant"))
    if not 0 <= i_av < i_mig < i_ap or "fluid-ng-migrer retour fluid-ng-admin" not in brut_pre \
            or '[ "$avant_admin" != "$apres_admin" ]' not in brut_pre or '[ "$avant_acme" != "$apres_acme" ]' not in brut_pre:
        erreurs.append("preinst: the audit chain must be verified before and after the move, with a retour on a mismatch")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst: the call must be under install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-admin\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-admin"):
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
    if not any(l.startswith("Breaks:") and "fluid-ng-gateway (<< 0.8.0)" in l for l in ctl["control"].splitlines()):
        erreurs.append("control: Breaks: fluid-ng-gateway (<< 0.8.0) expected (#342: the two go up together)")
    if "Pre-Depends: fluid-ng-migrer (>= 0.1.3)\n" not in ctl["control"] + "\n":
        erreurs.append("control: Pre-Depends: fluid-ng-migrer (>= 0.1.3) expected (the version that has interne-*)")
    if "/usr/lib/fluid-ng/fluid-ng-migrer interne-avant fluid-ng-admin /usr/lib/fluid-ng/noms-internes.tsv\n" not in brut_pre:
        erreurs.append("preinst: interne-avant fluid-ng-admin /usr/lib/fluid-ng/noms-internes.tsv missing")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer interne-apres fluid-ng-admin /usr/lib/fluid-ng/noms-internes.tsv\n",
                    "/usr/lib/fluid-ng/fluid-ng-migrer interne-fin fluid-ng-admin /usr/lib/fluid-ng/noms-internes.tsv \\\n"):
        if attendu not in brut_post:
            erreurs.append(f"postinst: '{attendu.strip()}' missing")
    i_ia = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer interne-apres")
    # the call (its line goes on with a backslash), not the messages that name the command
    i_if = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer interne-fin fluid-ng-admin /usr/lib/fluid-ng/noms-internes.tsv \\\n")
    i_ins = brut_post.find("fluid-ng-admin-config install", i_suite)
    if not 0 <= i_apres < i_ia < i_suite < i_ins < i_if:
        erreurs.append("postinst: the order apres, interne-apres, suite, the configuration, interne-fin is required")
    if "|| echo \"fluid-ng-admin: old units not stopped" not in brut_post:
        erreurs.append("postinst: interne-fin must not fail the installation (|| echo ...)")
    # interne-fin only follows a configuration that succeeded: a failure sets fin=non, and the call is under [ "$fin" = oui ].
    if "fin=non" not in brut_post or 'if [ "$fin" = oui ]; then' not in brut_post or brut_post.find("fin=non") > i_if:
        erreurs.append("postinst: interne-fin must only run after a configuration that succeeded (fin=non on a failure)")
    # An aborted installation or upgrade (abort-install, abort-upgrade) does nothing: the guard is the
    # first command of postrm, before any removal and before the systemd reload.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        erreurs.append("postrm: an abort (abort-install, abort-upgrade) must exit without doing anything, at the top of the script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for ligne in lignes_actives(ctl.get(script, "")):
            if re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} enables or starts the unit: '{ligne.strip()}'")
            # The audit log is a record: neither remove nor purge erases it.
            if re.search(r"\brm\b.*(/var/log/fluid-ng\b|audit\.jsonl|acme\.jsonl)", ligne) or re.match(r"\s*chattr\s+-a", ligne):
                erreurs.append(f"{script} touches the audit log: '{ligne.strip()}'")
    for nom, t in scripts.items():
        for ligne in lignes_actives(t):
            if re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom}: '{ligne.strip()}' (ZS-176)")
            if re.search(r"\$NGINX\s+-t|\bnginx\s+-t", ligne) and "en_zimbra" not in ligne:
                erreurs.append(f"{nom}: nginx -t outside en_zimbra: '{ligne.strip()}'")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom}: su without a timeout or with the terminal: '{ligne.strip()}'")
    # The two system users; purge erases the state of the agent and of the operations, then removes them.
    postinst = [" ".join(l.split()) for l in re.sub(r"\\\n\s*", " ", "\n".join(lignes_actives(ctl.get("postinst", "")))).splitlines()]
    for attendu in ('useradd --system $groupe --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$1"',
                    "utilisateur fluid-ng-admin", "utilisateur fluid-ng-acme"):
        if attendu not in postinst:
            erreurs.append(f"postinst: '{attendu}' missing")
    postrm = [" ".join(l.split()) for l in re.sub(r"\\\n\s*", " ", "\n".join(lignes_actives(ctl.get("postrm", "")))).splitlines()]
    routes_rm = ("rm -f /etc/fluid-ng/nginx.d/fluid-ng-admin.admin.conf /etc/fluid-ng/nginx.d/fluid-ng-admin-acme.http.conf "
                 "/etc/fluid-ng/nginx.d/fluid-ng-admin-acme.https.conf /etc/logrotate.d/fluid-ng-admin")
    etat_rm = "rm -rf /var/lib/fluid-ng-admin-acme /var/lib/fluid-ng-admin-acme-gestes"
    ordre_rm = [l for l in postrm if l in ("remove|purge)", routes_rm, "purge)", etat_rm, "userdel fluid-ng-acme || true")]
    if ordre_rm != ["remove|purge)", routes_rm, "purge)", etat_rm, "userdel fluid-ng-acme || true"] \
            or sum("/var/lib/" in l for l in postrm) != 1:
        erreurs.append(f"postrm: the three routes at remove, the agent's state then fluid-ng-acme at purge, seen {ordre_rm}")
    if 'id -u)" -ne 0' not in texte[JOURNAL_OUTIL] or "chattr +a" not in texte[JOURNAL_OUTIL]:
        erreurs.append("fluid-ng-admin-journal: root only, and chattr +a expected")
    # The -acme form of each verb: the agent's log, group and unit, nothing else.
    outil = [l.strip() for l in lignes_actives(texte[JOURNAL_OUTIL])]
    acme = outil[outil.index("*-acme)") + 1:outil.index("*-acme)") + 8] if "*-acme)" in outil else []
    if acme != ["verbe=${verbe%-acme}", "REP=$PARENT/admin-acme", "JOURNAL=$REP/acme.jsonl",
                "FORMER_JOURNAL=/var/log/zcs-ng/admin-acme/acme.jsonl", "GROUPE=fluid-ng-acme",
                "UNITE=fluid-ng-admin-acme.service", ";;"]:
        erreurs.append(f"fluid-ng-admin-journal: -acme form expected towards the agent's log, seen {acme}")
    for verbe in ("preparer", "avant-rotation", "apres-rotation", "fin-rotation"):
        if not any(l.startswith(verbe + ") ") for l in outil):
            erreurs.append(f"fluid-ng-admin-journal: verb {verbe} missing")
    if "Depends: fluid-ng-nginx-d, e2fsprogs, logrotate\n" not in ctl["control"]:
        erreurs.append("control: the capability fluid-ng-nginx-d, chattr (e2fsprogs) and logrotate must be the only dependencies")
    if "Recommends: fluid-ng-2fa (>= 0.9.5)\n" not in ctl["control"]:
        erreurs.append("control: fluid-ng-2fa (>= 0.9.5) must be recommended")
    if any(l.startswith(("Depends:", "Pre-Depends:")) and "2fa" in l for l in ctl["control"].splitlines()):
        erreurs.append("control: the second factor must be in no dependency or pre-dependency")

    unite = texte[UNITE]
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-admin", "Group=fluid-ng-admin", "Requires=fluid-ng-admin.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unit: '{attendu}' missing")
    # No other write: no state, cache, runtime or logs directory.
    for interdit in ("StateDirectory", "CacheDirectory", "LogsDirectory", "ConfigurationDirectory"):
        if re.search(rf"^{interdit}=", unite, re.M):
            erreurs.append(f"unit: {interdit}= opens one more write")
    # The one runtime directory: the public key of the signed orders, for the gateway, world-readable and nothing else.
    if re.findall(r"^RuntimeDirectory=(.*)$", unite, re.M) != ["fluid-ng-admin-keys"] or re.findall(r"^RuntimeDirectoryMode=(.*)$", unite, re.M) != ["0755"]:
        erreurs.append("unit: exactly RuntimeDirectory=fluid-ng-admin-keys with RuntimeDirectoryMode=0755 expected")
    if len(re.findall(r"^ReadWritePaths=", unite, re.M)) != 1 or len(re.findall(r"^ExecStartPre=", unite, re.M)) != 1:
        erreurs.append("unit: exactly one ReadWritePaths= and one ExecStartPre= expected")
    if len(re.findall(r"^CapabilityBoundingSet=", unite, re.M)) != 1 or re.search(r"^AmbientCapabilities=.", unite, re.M):
        erreurs.append("unit: no capability expected")
    pos_def = re.search(r"^Environment=ADMIN_SECOND_FACTOR=false$", unite, re.M)
    pos_fic = re.search(r"^EnvironmentFile=", unite, re.M)
    if not pos_def or not pos_fic or pos_def.start() > pos_fic.start():
        erreurs.append("unit: Environment=ADMIN_SECOND_FACTOR=false expected before EnvironmentFile=")
    debut = re.search(r"^ExecStart=(.*)$", unite, re.M)
    commande = debut.group(1) + " " if debut else ""
    for attendu in ("-listen systemd ", "-proxy unix ", f"-audit {JOURNAL} ", "-zimbra ${ADMIN_ZIMBRA} ",
                    "-zimbra-name ${ADMIN_ZIMBRA_NOM} ", "-zimbra-ca ${ADMIN_ZIMBRA_CA} ", "-eas unix:/run/fluid-ng-eas/admin.sock ", "-gateway-admin unix:/run/fluid-ng-gateway/admin.sock ", "-gateway-keys /run/fluid-ng-admin-keys ", "-require-second-factor=${ADMIN_SECOND_FACTOR} "):
        if attendu not in commande:
            erreurs.append(f"unit: '{attendu.strip()}' missing from ExecStart")
    if "-demo" in commande:
        erreurs.append("unit: -demo in production")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unit: wrong user")
    # A local TCP port is taken as soon as the service lets go of it, and a trusted TCP proxy believes any
    # local process.
    if re.search(r"-listen\s+(?!systemd\b)\S+|-proxy\s+(?!unix\s)\S+", unite):
        erreurs.append("unit: listen or trusted proxy other than the systemd socket")

    socket = texte[UNITE_SOCKET]
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "SocketUser=fluid-ng-admin", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket: '{attendu}' missing")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket: exactly one listen point expected")

    erreurs += regles_acme({n: contenus[n].decode() for n in (*ACME_SOCKETS, *ACME_SERVICES, *AGENT_SOCKETS, AGENT)})
    # Neither a drop-in nor an extra unit: a file under unit.d/ would rewrite the options verified here.
    unites = {UNITE, UNITE_SOCKET, *ACME_SOCKETS, *ACME_SERVICES, *AGENT_SOCKETS, AGENT}
    for nom in sorted(n for n in contenus if n.startswith("usr/lib/systemd/") and n not in unites):
        erreurs.append(f"unknown unit or drop-in: {nom}")

    config = texte[CONFIG]
    for attendu in (f"SOCKET={SOCKET}", f"JOURNAL_DIR=$JOURNAL_PARENT/admin", "JOURNAL=$JOURNAL_DIR/audit.jsonl",
                    "UTILISATEUR=fluid-ng-admin", f"BINAIRE=/{BINAIRE}", "AGENT_SOCKET=/run/fluid-ng-admin-acme/console.sock",
                    "AGENT_UTILISATEUR=fluid-ng-acme", "AGENT_BINAIRE=/usr/lib/fluid-ng-admin/fluid-ng-admin-acme",
                    "JOURNAL_ACME_DIR=$JOURNAL_PARENT/admin-acme", "JOURNAL_ACME=$JOURNAL_ACME_DIR/acme.jsonl",
                    f"MODELE_DEFI=/{ROUTE_DEFI}", "ROUTE_DEFI_HTTP=$FLUID_NG_D/fluid-ng-admin-acme.http.conf",
                    "ROUTE_DEFI_HTTPS=$FLUID_NG_D/fluid-ng-admin-acme.https.conf", f"MODELE_ACME_CONF=/{ACME_CONF}",
                    "ACME_CONF=$CONF_DIR/acme.conf"):
        if attendu not in config.splitlines():
            erreurs.append(f"fluid-ng-admin-config: '{attendu}' missing")
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # continued lines joined back
    # The challenge routes from their template, after the check of the include points; acme.conf
    # only if missing: the test settings are written there by hand.
    for attendu in ('install -o root -g root -m 0644 "$MODELE_DEFI" "$ROUTE_DEFI_HTTP"',
                    'install -o root -g root -m 0644 "$MODELE_DEFI" "$ROUTE_DEFI_HTTPS"',
                    '{ [ "$AVAIT_ACME_CONF" = oui ] || install -o root -g root -m 0644 "$MODELE_ACME_CONF" "$ACME_CONF"; }'):
        if not any(attendu in c for c in commandes):
            erreurs.append(f"fluid-ng-admin-config: '{attendu}' missing")
    if "  points_defi || exit 3" not in commandes:
        erreurs.append("fluid-ng-admin-config: install without the check of the challenge include points")
    # Each health check under the user of the service it queries, without its groups: the
    # console under fluid-ng-admin, the agent under fluid-ng-acme, each at least once.
    sante = [" ".join(c.split()) for c in commandes if "-health" in c and not c.lstrip().startswith("#")]
    formes = {p: re.compile(rf'setpriv --reuid="\${p}UTILISATEUR" --regid="\${p}UTILISATEUR" --clear-groups '
                            rf'--no-new-privs "\${p}BINAIRE" -health "unix:\${p}SOCKET"') for p in ("", "AGENT_")}
    vues = {p for c in sante for p, f in formes.items() if f.search(c)}
    if vues != set(formes):
        erreurs.append(f"fluid-ng-admin-config: a -health check expected for the console and for the agent, seen {sorted(vues)}")
    for c in sante:
        if not any(f.search(c) for f in formes.values()):
            erreurs.append(f"fluid-ng-admin-config: -health outside the user of the service: '{c.strip()}'")

    # The HTTP-01 challenge route (§ 3.4): GET only, to challenge.sock, without the client address. Exact.
    defi = [" ".join(l.split()) for l in lignes_actives(texte[ROUTE_DEFI])]
    if defi != ["location ^~ /.well-known/acme-challenge/ {", "limit_except GET { deny all; }",
                f"proxy_pass http://unix:{DEFI_SOCKET}:;", "proxy_set_header Host $host;",
                'proxy_set_header X-Forwarded-For "";', "client_max_body_size 1k;", "proxy_read_timeout 10s;", "}"]:
        erreurs.append(f"challenge route: unexpected content, seen {defi}")
    # The acme.conf template: the two Let's Encrypt directories; roots, test setting, the rest in comments.
    if [" ".join(l.split()) for l in lignes_actives(texte[ACME_CONF])] != [
            "annuaire_production = https://acme-v02.api.letsencrypt.org/directory",
            "annuaire_essai = https://acme-staging-v02.api.letsencrypt.org/directory"]:
        erreurs.append("acme.conf template: the two Let's Encrypt directories expected, and nothing else active")

    route = texte[ROUTE]
    emplacements = re.findall(r"^\s*location\s+([^{]+?)\s*\{", route, re.M)
    if emplacements != ["^~ /ngadmin/", "= /ngadmin", "= /"]:
        erreurs.append(f"route: location ^~ /ngadmin/, = /ngadmin and = / expected, seen {emplacements}")
    # The root of the administration port leads to the console: "= /" redirects with a 302 to /ngadmin/.
    if not re.search(r"^\s*location = /\s*\{\s*return 302 /ngadmin/;\s*\}", route, re.M):
        erreurs.append("route: location = / must redirect with a 302 to /ngadmin/")
    # The client address comes from the proxy, not from the header the client sends (docs/installeur.md).
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route:
        erreurs.append("route: X-Forwarded-For must be $fluidng_client_addr")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        erreurs.append("route: exactly one proxy_pass, to the socket of the unit")
    # The checks of the Let's Encrypt agent last 5 min at most, and the console waits 15 s longer for them.
    attente = re.findall(r"^\s*proxy_read_timeout\s+(\d+)s;", route, re.M)
    if len(attente) != 1 or int(attente[0]) < 330:
        erreurs.append(f"route: exactly one proxy_read_timeout, of at least 330s, seen {attente}")

    rotation = texte[ROTATION]
    actives = [l.strip() for l in lignes_actives(rotation)]
    # One block per log, in the order of JOURNAUX, and nothing outside them.
    debuts = [i for i, l in enumerate(actives) if l.endswith("{")]
    if [actives[i] for i in debuts] != [f"{j} {{" for j, _, _ in JOURNAUX] or (debuts and debuts[0] != 0) \
            or actives[-1:] != ["}"]:
        erreurs.append(f"rotation: one block per log expected, {[j for j, _, _ in JOURNAUX]}, seen {[actives[i] for i in debuts]}")
    for n, (journal, groupe, suffixe) in enumerate(JOURNAUX):
        bloc = actives[debuts[n]:debuts[n + 1] if n + 1 < len(debuts) else len(actives)] if n < len(debuts) else []
        outil_rot = "/usr/lib/fluid-ng-admin/fluid-ng-admin-journal "
        for attendu in (f"{journal} {{", "rotate @RETENTION@", "nocopytruncate", "nocompress", f"create 0660 root {groupe}",
                        outil_rot + "avant-rotation" + suffixe, outil_rot + "apres-rotation" + suffixe,
                        outil_rot + "fin-rotation" + suffixe):
            if attendu not in bloc:
                erreurs.append(f"rotation of {journal}: '{attendu}' missing")
        # copytruncate would truncate an append-only file; compress would erase it to write another.
        for interdit in ("copytruncate", "copy", "compress", "delaycompress", "shred"):
            if interdit in bloc:
                erreurs.append(f"rotation of {journal}: '{interdit}' forbidden")
        ordre = [l for l in bloc if l in ("firstaction", "postrotate", "lastaction") or "fluid-ng-admin-journal" in l]
        if ordre != ["firstaction", outil_rot + "avant-rotation" + suffixe, "postrotate", outil_rot + "apres-rotation" + suffixe,
                     "lastaction", outil_rot + "fin-rotation" + suffixe]:
            erreurs.append(f"rotation of {journal}: append-only removed in firstaction, restored in postrotate and lastaction: {ordre}")
        # The whole block, exact: an extra directive (prerotate, preremove, mail…) would run as root.
        if bloc != [f"{journal} {{", "monthly", "rotate @RETENTION@", "dateext", "dateformat -%Y%m%d-%s", "missingok",
                    "ifempty", "nocompress", "nocopytruncate", f"create 0660 root {groupe}",
                    "firstaction", outil_rot + "avant-rotation" + suffixe, "endscript",
                    "postrotate", outil_rot + "apres-rotation" + suffixe, "endscript",
                    "lastaction", outil_rot + "fin-rotation" + suffixe, "endscript", "}"]:
            erreurs.append(f"rotation of {journal}: block differs from the expected one")

    droits = contenus[COPYRIGHT].decode()
    # A module's block starts with its path and version: "golang.org/x/net" alone is also in
    # Go's.
    for attendu in ("GNU AFFERO GENERAL PUBLIC LICENSE", "htmx", "golang.org/x/text", "golang.org/x/crypto v",
                    "golang.org/x/net v", f"Go {SOURCE['go']}"):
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
