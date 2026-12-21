# SPDX-License-Identifier: AGPL-3.0-or-later
"""Vérifie un fluid-ng-admin construit, indépendamment du constructeur.

Usage : python3 -I admin/paquet/verifier.py <fluid-ng-admin.deb>

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre ;
- les trois binaires (console, agent Let's Encrypt, gestes) conformes à source.json, statiques, ni
  setuid ni modifiables par un autre que root, et leurs trois sommes dans la description ;
- rien sous /opt : zmfixperms y rend des arbres à zimbra, et root exécuterait ses scripts ;
- contrat de module : aucun script de maintenance n'active ou ne démarre l'unité, aucun ne rend quoi
  que ce soit à zimbra (ZS-176), et aucun n'efface le journal d'audit ;
- tout passage par zimbra est borné et sans le terminal de root ; nginx -t n'a pas d'autre chemin ;
- unité sous son propre utilisateur, durcie, sans aucune capacité, qui n'écrit que dans le
  répertoire du journal d'audit et ne joint que la machine elle-même ; écoute sur le socket de
  systemd ouvert au seul groupe zimbra ; journal remis en ajout seul avant chaque démarrage ;
- route sur le seul port d'administration, vers ce socket, adresse du client par $fluidng_client_addr ;
- rotation sans copytruncate ni compression, ajout seul retiré puis remis autour d'elle, pour le
  journal de la console et pour celui de l'agent, chacun avec son groupe et ses verbes, et chaque bloc
  exact : aucune directive ni aucun script de plus ;
- l'outil du journal a la forme -acme de chaque verbe, vers le journal, le groupe et l'unité de l'agent ;
- contrôle de santé de la console et de l'agent, chacun sous l'utilisateur de son service ;
- route du défi HTTP-01, exacte : GET seul, vers defi.sock, sans l'adresse du client ; posée sous deux
  noms, ports 80 et 443, après le contrôle des points d'inclusion du proxy (§ 3.4) ;
- modèle d'acme.conf : les deux annuaires de Let's Encrypt, rien d'autre d'actif, posé seulement s'il
  manque ;
- postinst crée fluid-ng-admin et fluid-ng-acme ; postrm retire les trois routes, et purge efface l'état de
  l'agent et des gestes avant de retirer les utilisateurs ;
- unités des gestes et de la relance de Let's Encrypt : sockets à root:fluid-ng-acme en 0660, une
  connexion à la fois ; services sous zimbra avec les chemins Perl ; rien hors de leur liste d'options,
  le bac à sable des gestes entier, et pour la relance KillMode=process sans aucun espace de noms ni
  NoNewPrivileges (docs/admin/certificats.md, § 3.3 et § 9) ;
- unités de l'agent Let's Encrypt : console.sock à fluid-ng-acme:fluid-ng-admin, defi.sock à
  fluid-ng-acme:zimbra et nommé defi, en 0660 ; service sous fluid-ng-acme, rien hors de sa liste
  d'options, le bac à sable de la console sauf ce que l'agent joint, et son seul répertoire d'état
  (§ 3.2 et § 9).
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
# Chaque binaire et la clé de sa somme dans source.json.
BINAIRES = {BINAIRE: "sha256_binaire", "usr/lib/fluid-ng-admin/fluid-ng-admin-acme": "sha256_acme",
            "usr/lib/fluid-ng-admin/fluid-ng-admin-acme-gestes": "sha256_acme_gestes"}
CONFIG = "usr/sbin/fluid-ng-admin-config"
JOURNAL_OUTIL = "usr/lib/fluid-ng-admin/fluid-ng-admin-journal"
ROTATION = "usr/lib/fluid-ng-admin/logrotate.in"
UNITE = "usr/lib/systemd/system/fluid-ng-admin.service"
UNITE_SOCKET = "usr/lib/systemd/system/fluid-ng-admin.socket"
SOCKET = "/run/fluid-ng-admin/admin.sock"
ROUTE = "usr/lib/fluid-ng-admin/fluid-ng-admin.admin.conf"
ROUTE_DEFI = "usr/lib/fluid-ng-admin/fluid-ng-admin-acme.defi.conf"
DEFI_SOCKET = "/run/fluid-ng-admin-acme/defi.sock"
ACME_CONF = "usr/lib/fluid-ng-admin/acme.conf"
JOURNAL = "/var/log/fluid-ng/admin/audit.jsonl"
JOURNAL_ACME = "/var/log/fluid-ng/admin-acme/acme.jsonl"
# Les journaux que la rotation tient : fichier, groupe, suffixe des verbes de l'outil.
JOURNAUX = ((JOURNAL, "fluid-ng-admin", ""), (JOURNAL_ACME, "fluid-ng-acme", "-acme"))
# Le bac à sable de la console, que l'agent Let's Encrypt reprend entier.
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
# Les unités des gestes de Let's Encrypt (docs/admin/certificats.md, § 3.3) : chaque option attendue,
# avec sa valeur. Une option hors de la liste est une anomalie : le bac à sable de la relance ne doit
# rien gagner, celui des gestes rien perdre, et sudo casse sous toute option qui pose NoNewPrivileges.
ACME_SOCKETS = {
    "usr/lib/systemd/system/fluid-ng-admin-acme-gestes.socket": "/run/fluid-ng-admin-acme-gestes/gestes.sock",
    "usr/lib/systemd/system/fluid-ng-admin-acme-relance.socket": "/run/fluid-ng-admin-acme-gestes/relance.sock",
}
ACME_SERVICE_COMMUN = {
    "Unit": [("Description", None), ("ConditionPathExists", None), ("CollectMode", "inactive-or-failed")],
    "Service": [("Type", "simple"), ("User", "zimbra"), ("Group", "zimbra"), ("StandardInput", "socket"),
                ("StandardOutput", "socket"), ("StandardError", "journal"), ("Environment", f"PERLLIB={PERL}"),
                ("Environment", f"PERL5LIB={PERL}"), ("UMask", "0027"), ("TimeoutStopSec", None), ("RuntimeMaxSec", None)],
}
ACME_SERVICES = {
    "usr/lib/systemd/system/fluid-ng-admin-acme-gestes@.service": [
        ("ExecStart", "/usr/lib/fluid-ng-admin/fluid-ng-admin-acme-gestes -set actions"),
        ("StateDirectory", "fluid-ng-admin-acme-gestes"), ("StateDirectoryMode", "0700"),
        ("ProtectHome", "yes"), ("PrivateTmp", "yes"), ("ProtectControlGroups", "yes"), ("PrivateIPC", "yes")],
    "usr/lib/systemd/system/fluid-ng-admin-acme-relance@.service": [
        ("ExecStart", "/usr/lib/fluid-ng-admin/fluid-ng-admin-acme-gestes -set renewal"), ("KillMode", "process")],
}
# L'agent Let's Encrypt (§ 3.2) : ses deux sockets et son service, chaque option avec sa valeur. Il
# joint Let's Encrypt, le DNS et les adresses du nom du serveur : ni IPAddressAllow ni IPAddressDeny=any,
# seulement les adresses de lien local refusées, et AF_NETLINK pour les adresses des interfaces.
AGENT = "usr/lib/systemd/system/fluid-ng-admin-acme.service"
AGENT_SOCKETS = {
    "usr/lib/systemd/system/fluid-ng-admin-acme.socket": [
        ("ListenStream", "/run/fluid-ng-admin-acme/console.sock"), ("SocketGroup", "fluid-ng-admin")],
    "usr/lib/systemd/system/fluid-ng-admin-acme-defi.socket": [
        ("ListenStream", "/run/fluid-ng-admin-acme/defi.sock"), ("FileDescriptorName", "defi"), ("SocketGroup", "zimbra")],
}
AGENT_SOCKET_COMMUN = [("Service", "fluid-ng-admin-acme.service"), ("SocketUser", "fluid-ng-acme"), ("SocketMode", "0660"),
                       ("DirectoryMode", "0755"), ("RemoveOnStop", "yes")]
AGENT_SERVICE = {
    "Unit": [("Description", None), ("Requires", "fluid-ng-admin-acme.socket fluid-ng-admin-acme-defi.socket"),
             ("After", "fluid-ng-admin-acme.socket fluid-ng-admin-acme-defi.socket network-online.target"),
             ("Wants", "network-online.target"), ("ConditionPathExists", "/etc/fluid-ng-admin/fluid-ng-admin.conf")],
    "Service": [("Type", "simple"), ("Sockets", "fluid-ng-admin-acme.socket fluid-ng-admin-acme-defi.socket"),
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
    """Itère sur (nom sans ./, membre, contenu ou None) du data.tar."""
    nom, brut = deb.lire_membre(chemin, "data.tar")
    with tarfile.open(fileobj=deb.decompresseur(nom, brut), mode="r|") as t:
        for m in t:
            yield m.name.removeprefix("./").rstrip("/"), m, t.extractfile(m).read() if m.isfile() else None


def statique(binaire):
    """Pas de segment PT_INTERP dans l'ELF : aucun chargeur, donc rien de lié dynamiquement."""
    if binaire[:5] != b"\x7fELF\x02" or int.from_bytes(binaire[18:20], "little") != 62:
        return False
    table = int.from_bytes(binaire[32:40], "little")
    taille, nombre = int.from_bytes(binaire[54:56], "little"), int.from_bytes(binaire[56:58], "little")
    return all(int.from_bytes(binaire[table + i * taille:table + i * taille + 4], "little") != 3 for i in range(nombre))


def lignes_actives(texte):
    return [l for l in texte.splitlines() if l.strip() and not l.lstrip().startswith("#")]


def options(texte):
    """Les options actives d'une unité, par section, dans l'ordre : [(clé, valeur)]."""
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
    """Chaque option attendue présente une fois avec sa valeur (None : toute valeur non vide), et
    aucune autre."""
    erreurs = []
    reste = list(vues)
    for cle, valeur in attendues:
        trouvee = next((o for o in reste if o[0] == cle and (o[1] == valeur if valeur is not None else o[1] != "")), None)
        if trouvee is None:
            erreurs.append(f"{nom} : « {cle}={valeur if valeur is not None else '…'} » absent")
        else:
            reste.remove(trouvee)
    for cle, valeur in reste:
        erreurs.append(f"{nom} : « {cle}={valeur} » hors de la liste")
    return erreurs


def regles_acme(textes):
    """Les sockets et les services des gestes de Let's Encrypt (§ 3.3, § 9), puis ceux de l'agent (§ 3.2)."""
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
            erreurs.append(f"propriétaire {m.uname}:{m.gname} : {nom}")
        parent = nom.rsplit("/", 1)[0] if "/" in nom else ""
        if nom and parent not in reps:
            erreurs.append(f"parent non émis avant : {nom}")
        if m.mode & 0o6000 or m.mode & 0o022:
            erreurs.append(f"mode {m.mode:o} : {nom}")
        if m.isdir():
            reps.add(nom)
            continue
        if not m.isfile():
            erreurs.append(f"type inattendu : {nom}")
            continue
        if not nom.startswith(PREFIXES_ADMIS):
            erreurs.append(f"hors périmètre : {nom}")
        vus[nom] = hashlib.md5(contenu).hexdigest()
        contenus[nom] = contenu
    if vus != declares:
        erreurs.append(f"md5sums non conforme : {sorted(set(vus) ^ set(declares))[:5]}")

    for nom in (*BINAIRES, CONFIG, JOURNAL_OUTIL, ROTATION, UNITE, UNITE_SOCKET, ROUTE, ROUTE_DEFI, ACME_CONF, COPYRIGHT, LISEZMOI,
                *ACME_SOCKETS, *ACME_SERVICES, *AGENT_SOCKETS, AGENT):
        if nom not in contenus:
            erreurs.append(f"absent : {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    texte = {n: contenus[n].decode() for n in (CONFIG, JOURNAL_OUTIL, ROTATION, UNITE, UNITE_SOCKET, ROUTE, ROUTE_DEFI,
                                                 ACME_CONF)}
    scripts = {CONFIG: texte[CONFIG], JOURNAL_OUTIL: texte[JOURNAL_OUTIL]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}
    # Un arbre ou une route à portée de zimbra : zmfixperms les lui rendrait (voir config, en tête).
    for nom, t in {**texte, **scripts}.items():
        for ligne in lignes_actives(t):
            if re.search(r"/opt/zimbra/(zcs|fluid)-ng-admin|/opt/zimbra/conf/nginx/(zcs|fluid)-ng", ligne):
                erreurs.append(f"{nom} : chemin à portée de zimbra : « {ligne.strip()} »")
    if texte[CONFIG].count("su - zimbra") != 1:
        erreurs.append("fluid-ng-admin-config : un seul passage par su - zimbra attendu")
    if "su - zimbra" in texte[JOURNAL_OUTIL] or "zimbra" in "".join(lignes_actives(texte[ROTATION])):
        erreurs.append("journal d'audit : rien ne doit y passer par zimbra")

    for nom, cle in BINAIRES.items():
        if hashlib.sha256(contenus[nom]).hexdigest() != SOURCE[cle]:
            erreurs.append(f"{nom} : différent de {cle} (source.json)")
        if not statique(contenus[nom]):
            erreurs.append(f"{nom} : non statique, ou pas en x86-64")
        # La description nomme la somme de chaque binaire : celle que l'administrateur compare.
        if SOURCE[cle] not in ctl["control"]:
            erreurs.append(f"control : {cle} absent de la description")

    # Contrat : le paquet n'active rien, seul fluid-ng-admin-config install le fait.
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control : Pre-Depends: fluid-ng-migrer attendu")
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
    # Chaque répertoire d'état ou de cache d'une unité est un élément : sans lui, le service repart d'un répertoire neuf
    # (l'état de l'agent, ses clés, son historique, perdus). Contrôlé sur les unités du paquet, pas sur une liste.
    for nom_u, brut_u in contenus.items():
        for genre, racine_u in (("State", "/var/lib/"), ("Cache", "/var/cache/")):
            for dossier in re.findall(r"^" + genre + r"Directory=(fluid-ng-\S+)$", brut_u.decode("utf-8", "replace"), re.M):
                voulu = ("chemin", racine_u + "zcs-" + dossier.removeprefix("fluid-"))
                if elements is not None and voulu not in elements:
                    erreurs.append(f"preinst : {nom_u} a {genre}Directory={dossier}, {voulu[1]} doit être un élément")
    if elements != attendus:
        erreurs.append(f"preinst : éléments {elements}, attendus {attendus}")
    # E8 : la chaîne d'audit vérifiée avant et après le déplacement, par l'outil de l'ancien paquet ; un écart rend la main
    # au migrateur (retour) et fait échouer l'installation.
    i_av, i_mig = brut_pre.find("audit verifier"), brut_pre.find("fluid-ng-migrer avant")
    i_ap = brut_pre.find("audit.jsonl", brut_pre.find("fluid-ng-migrer avant"))
    if not 0 <= i_av < i_mig < i_ap or "fluid-ng-migrer retour fluid-ng-admin" not in brut_pre \
            or '[ "$avant_admin" != "$apres_admin" ]' not in brut_pre or '[ "$avant_acme" != "$apres_acme" ]' not in brut_pre:
        erreurs.append("preinst : la chaîne d'audit doit être vérifiée avant et après le déplacement, avec un retour sur un écart")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-admin\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-admin"):
        if attendu not in brut_post:
            erreurs.append(f"postinst : « {attendu.strip()} » absent")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst : suite doit garder son code (voie=$?), et tout code autre que 0 et 1 faire échouer (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        erreurs.append("postinst : apres vient après daemon-reload, et avant suite")
    # Un abandon d'installation ou de mise à jour (abort-install, abort-upgrade) ne fait rien : la garde est la
    # première commande du postrm, avant tout retrait et avant le rechargement de systemd.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        erreurs.append("postrm : un abandon (abort-install, abort-upgrade) doit sortir sans rien faire, en tête du script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for ligne in lignes_actives(ctl.get(script, "")):
            if re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} active ou démarre l'unité : « {ligne.strip()} »")
            # Le journal d'audit est une trace : ni remove ni purge ne l'efface.
            if re.search(r"\brm\b.*(/var/log/fluid-ng\b|audit\.jsonl|acme\.jsonl)", ligne) or re.match(r"\s*chattr\s+-a", ligne):
                erreurs.append(f"{script} touche au journal d'audit : « {ligne.strip()} »")
    for nom, t in scripts.items():
        for ligne in lignes_actives(t):
            if re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom} : « {ligne.strip()} » (ZS-176)")
            if re.search(r"\$NGINX\s+-t|\bnginx\s+-t", ligne) and "en_zimbra" not in ligne:
                erreurs.append(f"{nom} : nginx -t hors de en_zimbra : « {ligne.strip()} »")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom} : su sans délai ou avec le terminal : « {ligne.strip()} »")
    # Les deux utilisateurs système ; purge efface l'état de l'agent et des gestes, puis les retire.
    postinst = [" ".join(l.split()) for l in re.sub(r"\\\n\s*", " ", "\n".join(lignes_actives(ctl.get("postinst", "")))).splitlines()]
    for attendu in ('useradd --system $groupe --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$1"',
                    "utilisateur fluid-ng-admin", "utilisateur fluid-ng-acme"):
        if attendu not in postinst:
            erreurs.append(f"postinst : « {attendu} » absent")
    postrm = [" ".join(l.split()) for l in re.sub(r"\\\n\s*", " ", "\n".join(lignes_actives(ctl.get("postrm", "")))).splitlines()]
    routes_rm = ("rm -f /etc/fluid-ng/nginx.d/fluid-ng-admin.admin.conf /etc/fluid-ng/nginx.d/fluid-ng-admin-acme.http.conf "
                 "/etc/fluid-ng/nginx.d/fluid-ng-admin-acme.https.conf /etc/logrotate.d/fluid-ng-admin")
    etat_rm = "rm -rf /var/lib/fluid-ng-admin-acme /var/lib/fluid-ng-admin-acme-gestes"
    ordre_rm = [l for l in postrm if l in ("remove|purge)", routes_rm, "purge)", etat_rm, "userdel fluid-ng-acme || true")]
    if ordre_rm != ["remove|purge)", routes_rm, "purge)", etat_rm, "userdel fluid-ng-acme || true"] \
            or sum("/var/lib/" in l for l in postrm) != 1:
        erreurs.append(f"postrm : les trois routes à remove, l'état de l'agent puis fluid-ng-acme à purge, vu {ordre_rm}")
    if 'id -u)" -ne 0' not in texte[JOURNAL_OUTIL] or "chattr +a" not in texte[JOURNAL_OUTIL]:
        erreurs.append("fluid-ng-admin-journal : root seul, et chattr +a attendus")
    # La forme -acme de chaque verbe : le journal, le groupe et l'unité de l'agent, rien d'autre.
    outil = [l.strip() for l in lignes_actives(texte[JOURNAL_OUTIL])]
    acme = outil[outil.index("*-acme)") + 1:outil.index("*-acme)") + 8] if "*-acme)" in outil else []
    if acme != ["verbe=${verbe%-acme}", "REP=$PARENT/admin-acme", "JOURNAL=$REP/acme.jsonl",
                "FORMER_JOURNAL=/var/log/zcs-ng/admin-acme/acme.jsonl", "GROUPE=fluid-ng-acme",
                "UNITE=fluid-ng-admin-acme.service", ";;"]:
        erreurs.append(f"fluid-ng-admin-journal : forme -acme attendue vers le journal de l'agent, vu {acme}")
    for verbe in ("preparer", "avant-rotation", "apres-rotation", "fin-rotation"):
        if not any(l.startswith(verbe + ") ") for l in outil):
            erreurs.append(f"fluid-ng-admin-journal : verbe {verbe} absent")
    if "Depends: fluid-ng-nginx-d, e2fsprogs, logrotate\n" not in ctl["control"]:
        erreurs.append("control : la capacité fluid-ng-nginx-d, chattr (e2fsprogs) et logrotate doivent être les seules dépendances")
    if "Recommends: fluid-ng-2fa (>= 0.9.5)\n" not in ctl["control"]:
        erreurs.append("control : fluid-ng-2fa (>= 0.9.5) doit être recommandé")
    if any(l.startswith(("Depends:", "Pre-Depends:")) and "2fa" in l for l in ctl["control"].splitlines()):
        erreurs.append("control : le second facteur ne doit être dans aucune dépendance ni pré-dépendance")

    unite = texte[UNITE]
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-admin", "Group=fluid-ng-admin", "Requires=fluid-ng-admin.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unité : « {attendu} » absent")
    # Aucune autre écriture : ni répertoire d'état, de cache, d'exécution ou de journaux.
    for interdit in ("StateDirectory", "CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory"):
        if re.search(rf"^{interdit}=", unite, re.M):
            erreurs.append(f"unité : {interdit}= ouvre une écriture de plus")
    if len(re.findall(r"^ReadWritePaths=", unite, re.M)) != 1 or len(re.findall(r"^ExecStartPre=", unite, re.M)) != 1:
        erreurs.append("unité : un seul ReadWritePaths= et un seul ExecStartPre= attendus")
    if len(re.findall(r"^CapabilityBoundingSet=", unite, re.M)) != 1 or re.search(r"^AmbientCapabilities=.", unite, re.M):
        erreurs.append("unité : aucune capacité attendue")
    pos_def = re.search(r"^Environment=ADMIN_SECOND_FACTOR=false$", unite, re.M)
    pos_fic = re.search(r"^EnvironmentFile=", unite, re.M)
    if not pos_def or not pos_fic or pos_def.start() > pos_fic.start():
        erreurs.append("unité : Environment=ADMIN_SECOND_FACTOR=false attendu avant EnvironmentFile=")
    debut = re.search(r"^ExecStart=(.*)$", unite, re.M)
    commande = debut.group(1) + " " if debut else ""
    for attendu in ("-listen systemd ", "-proxy unix ", f"-audit {JOURNAL} ", "-zimbra ${ADMIN_ZIMBRA} ",
                    "-zimbra-name ${ADMIN_ZIMBRA_NOM} ", "-zimbra-ca ${ADMIN_ZIMBRA_CA} ", "-eas unix:/run/fluid-ng-eas/admin.sock ", "-gateway-admin unix:/run/fluid-ng-gateway/admin.sock ", "-require-second-factor=${ADMIN_SECOND_FACTOR} "):
        if attendu not in commande:
            erreurs.append(f"unité : « {attendu.strip()} » absent de ExecStart")
    if "-demo" in commande:
        erreurs.append("unité : -demo en production")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unité : mauvais utilisateur")
    # Un port TCP local se prend dès que le service le lâche, et un proxy TCP de confiance croit tout
    # processus local.
    if re.search(r"-listen\s+(?!systemd\b)\S+|-proxy\s+(?!unix\s)\S+", unite):
        erreurs.append("unité : écoute ou proxy de confiance autre que le socket de systemd")

    socket = texte[UNITE_SOCKET]
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "SocketUser=fluid-ng-admin", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket : « {attendu} » absent")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket : un seul point d'écoute attendu")

    erreurs += regles_acme({n: contenus[n].decode() for n in (*ACME_SOCKETS, *ACME_SERVICES, *AGENT_SOCKETS, AGENT)})
    # Ni drop-in ni unité de plus : un fichier de unit.d/ réécrirait les options vérifiées ici.
    unites = {UNITE, UNITE_SOCKET, *ACME_SOCKETS, *ACME_SERVICES, *AGENT_SOCKETS, AGENT}
    for nom in sorted(n for n in contenus if n.startswith("usr/lib/systemd/") and n not in unites):
        erreurs.append(f"unité inconnue ou drop-in : {nom}")

    config = texte[CONFIG]
    for attendu in (f"SOCKET={SOCKET}", f"JOURNAL_DIR=$JOURNAL_PARENT/admin", "JOURNAL=$JOURNAL_DIR/audit.jsonl",
                    "UTILISATEUR=fluid-ng-admin", f"BINAIRE=/{BINAIRE}", "AGENT_SOCKET=/run/fluid-ng-admin-acme/console.sock",
                    "AGENT_UTILISATEUR=fluid-ng-acme", "AGENT_BINAIRE=/usr/lib/fluid-ng-admin/fluid-ng-admin-acme",
                    "JOURNAL_ACME_DIR=$JOURNAL_PARENT/admin-acme", "JOURNAL_ACME=$JOURNAL_ACME_DIR/acme.jsonl",
                    f"MODELE_DEFI=/{ROUTE_DEFI}", "ROUTE_DEFI_HTTP=$FLUID_NG_D/fluid-ng-admin-acme.http.conf",
                    "ROUTE_DEFI_HTTPS=$FLUID_NG_D/fluid-ng-admin-acme.https.conf", f"MODELE_ACME_CONF=/{ACME_CONF}",
                    "ACME_CONF=$CONF_DIR/acme.conf"):
        if attendu not in config.splitlines():
            erreurs.append(f"fluid-ng-admin-config : « {attendu} » absent")
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # lignes continuées recollées
    # Les routes du défi depuis leur modèle, après le contrôle des points d'inclusion ; acme.conf
    # seulement s'il manque : les réglages d'essai s'y écrivent à la main.
    for attendu in ('install -o root -g root -m 0644 "$MODELE_DEFI" "$ROUTE_DEFI_HTTP"',
                    'install -o root -g root -m 0644 "$MODELE_DEFI" "$ROUTE_DEFI_HTTPS"',
                    '{ [ "$AVAIT_ACME_CONF" = oui ] || install -o root -g root -m 0644 "$MODELE_ACME_CONF" "$ACME_CONF"; }'):
        if not any(attendu in c for c in commandes):
            erreurs.append(f"fluid-ng-admin-config : « {attendu} » absent")
    if "  points_defi || exit 3" not in commandes:
        erreurs.append("fluid-ng-admin-config : install sans contrôle des points d'inclusion du défi")
    # Chaque contrôle de santé sous l'utilisateur du service qu'il interroge, sans ses groupes : la
    # console sous fluid-ng-admin, l'agent sous fluid-ng-acme, chacun au moins une fois.
    sante = [" ".join(c.split()) for c in commandes if "-health" in c and not c.lstrip().startswith("#")]
    formes = {p: re.compile(rf'setpriv --reuid="\${p}UTILISATEUR" --regid="\${p}UTILISATEUR" --clear-groups '
                            rf'--no-new-privs "\${p}BINAIRE" -health "unix:\${p}SOCKET"') for p in ("", "AGENT_")}
    vues = {p for c in sante for p, f in formes.items() if f.search(c)}
    if vues != set(formes):
        erreurs.append(f"fluid-ng-admin-config : un contrôle -health attendu pour la console et pour l'agent, vu {sorted(vues)}")
    for c in sante:
        if not any(f.search(c) for f in formes.values()):
            erreurs.append(f"fluid-ng-admin-config : -health hors de l'utilisateur du service : « {c.strip()} »")

    # La route du défi HTTP-01 (§ 3.4) : GET seul, vers defi.sock, sans l'adresse du client. Exacte.
    defi = [" ".join(l.split()) for l in lignes_actives(texte[ROUTE_DEFI])]
    if defi != ["location ^~ /.well-known/acme-challenge/ {", "limit_except GET { deny all; }",
                f"proxy_pass http://unix:{DEFI_SOCKET}:;", "proxy_set_header Host $host;",
                'proxy_set_header X-Forwarded-For "";', "client_max_body_size 1k;", "proxy_read_timeout 10s;", "}"]:
        erreurs.append(f"route du défi : contenu inattendu, vu {defi}")
    # Le modèle d'acme.conf : les deux annuaires de Let's Encrypt ; racines, réglage d'essai, reste en commentaire.
    if [" ".join(l.split()) for l in lignes_actives(texte[ACME_CONF])] != [
            "annuaire_production = https://acme-v02.api.letsencrypt.org/directory",
            "annuaire_essai = https://acme-staging-v02.api.letsencrypt.org/directory"]:
        erreurs.append("modèle d'acme.conf : les deux annuaires de Let's Encrypt attendus, et rien d'autre d'actif")

    route = texte[ROUTE]
    emplacements = re.findall(r"^\s*location\s+([^{]+?)\s*\{", route, re.M)
    if emplacements != ["^~ /ngadmin/", "= /ngadmin", "= /"]:
        erreurs.append(f"route : location ^~ /ngadmin/, = /ngadmin et = / attendus, vu {emplacements}")
    # La racine du port d'administration mène à la console : « = / » renvoie en 302 vers /ngadmin/.
    if not re.search(r"^\s*location = /\s*\{\s*return 302 /ngadmin/;\s*\}", route, re.M):
        erreurs.append("route : location = / doit renvoyer en 302 vers /ngadmin/")
    # L'adresse du client vient du proxy, pas de l'en-tête que le client envoie (docs/installeur.md).
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route:
        erreurs.append("route : X-Forwarded-For doit valoir $fluidng_client_addr")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        erreurs.append("route : un seul proxy_pass, vers le socket de l'unité")
    # Les contrôles de l'agent Let's Encrypt durent 5 min au plus, et la console les attend 15 s de plus.
    attente = re.findall(r"^\s*proxy_read_timeout\s+(\d+)s;", route, re.M)
    if len(attente) != 1 or int(attente[0]) < 330:
        erreurs.append(f"route : un seul proxy_read_timeout, de 330s au moins, vu {attente}")

    rotation = texte[ROTATION]
    actives = [l.strip() for l in lignes_actives(rotation)]
    # Un bloc par journal, dans l'ordre de JOURNAUX, et rien hors d'eux.
    debuts = [i for i, l in enumerate(actives) if l.endswith("{")]
    if [actives[i] for i in debuts] != [f"{j} {{" for j, _, _ in JOURNAUX] or (debuts and debuts[0] != 0) \
            or actives[-1:] != ["}"]:
        erreurs.append(f"rotation : un bloc par journal attendu, {[j for j, _, _ in JOURNAUX]}, vu {[actives[i] for i in debuts]}")
    for n, (journal, groupe, suffixe) in enumerate(JOURNAUX):
        bloc = actives[debuts[n]:debuts[n + 1] if n + 1 < len(debuts) else len(actives)] if n < len(debuts) else []
        outil_rot = "/usr/lib/fluid-ng-admin/fluid-ng-admin-journal "
        for attendu in (f"{journal} {{", "rotate @RETENTION@", "nocopytruncate", "nocompress", f"create 0660 root {groupe}",
                        outil_rot + "avant-rotation" + suffixe, outil_rot + "apres-rotation" + suffixe,
                        outil_rot + "fin-rotation" + suffixe):
            if attendu not in bloc:
                erreurs.append(f"rotation de {journal} : « {attendu} » absent")
        # copytruncate tronquerait un fichier en ajout seul ; compress l'effacerait pour en écrire un autre.
        for interdit in ("copytruncate", "copy", "compress", "delaycompress", "shred"):
            if interdit in bloc:
                erreurs.append(f"rotation de {journal} : « {interdit} » interdit")
        ordre = [l for l in bloc if l in ("firstaction", "postrotate", "lastaction") or "fluid-ng-admin-journal" in l]
        if ordre != ["firstaction", outil_rot + "avant-rotation" + suffixe, "postrotate", outil_rot + "apres-rotation" + suffixe,
                     "lastaction", outil_rot + "fin-rotation" + suffixe]:
            erreurs.append(f"rotation de {journal} : ajout seul retiré en firstaction, remis en postrotate et lastaction : {ordre}")
        # Le bloc entier, exact : une directive de plus (prerotate, preremove, mail…) s'exécuterait en root.
        if bloc != [f"{journal} {{", "monthly", "rotate @RETENTION@", "dateext", "dateformat -%Y%m%d-%s", "missingok",
                    "ifempty", "nocompress", "nocopytruncate", f"create 0660 root {groupe}",
                    "firstaction", outil_rot + "avant-rotation" + suffixe, "endscript",
                    "postrotate", outil_rot + "apres-rotation" + suffixe, "endscript",
                    "lastaction", outil_rot + "fin-rotation" + suffixe, "endscript", "}"]:
            erreurs.append(f"rotation de {journal} : bloc différent de celui attendu")

    droits = contenus[COPYRIGHT].decode()
    # Le bloc d'un module commence par son chemin et sa version : « golang.org/x/net » seul est aussi dans
    # celui de Go.
    for attendu in ("GNU AFFERO GENERAL PUBLIC LICENSE", "htmx", "golang.org/x/text", "golang.org/x/crypto v",
                    "golang.org/x/net v", f"Go {SOURCE['go']}"):
        if attendu not in droits:
            erreurs.append(f"copyright : « {attendu} » absent")
    return fin(ctl, erreurs, len(vus))


def fin(ctl, erreurs, fichiers=0):
    print("control :\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfichiers : {fichiers}")
    print("\nRÉSULTAT : " + ("conforme" if not erreurs else f"{len(erreurs)} anomalie(s)"))
    for e in erreurs[:30]:
        print("  ! " + e)
    sys.exit(1 if erreurs else 0)


if __name__ == "__main__":
    main()
