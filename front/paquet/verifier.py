# SPDX-License-Identifier: AGPL-3.0-or-later
"""Vérifie un fluid-ng-front construit, indépendamment du constructeur.

Usage : python3 -I front/paquet/verifier.py <fluid-ng-front.deb>

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre ;
- binaire conforme à source.json, statique, au commit de source.json, ni setuid ni modifiable par un
  autre que root ;
- rien des scripts n'écrit sous /opt : zmfixperms y rend des arbres à zimbra ;
- contrat de module : aucun script de maintenance n'active ou ne démarre l'unité, aucun ne rend quoi
  que ce soit à zimbra ; tout passage par zimbra est borné et sans le terminal de root ;
- unité sous son propre utilisateur, durcie, sans capacité, sans écriture, sur le socket de systemd,
  derrière nginx (-proxy unix), en HTTPS (-https), sa clé de session à part, ne joignant que la boucle
  locale tant que le complément d'install ne dit pas plus ;
- socket Unix au groupe zimbra seul ; celui de la console au groupe fluid-ng-admin seul, nommé « sante »,
  pour le même service, activé par install seulement si ce groupe existe ;
- route : /ng et /ng/ seulement, vers ce socket, l'adresse du client par $fluidng_client_addr ;
- options : toutes en commentaire dans le modèle, avec les valeurs par défaut du script, Document
  Server et proxy d'images éteints ; contrôle de santé et lien « Code source » sous l'utilisateur du
  service ;
- copyright : l'AGPL, la licence de chaque module lié et celle de Go.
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
UNITE_SANTE = "usr/lib/systemd/system/fluid-ng-front-sante.socket"
SOCKET_SANTE = "/run/fluid-ng-front/sante.sock"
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

    for nom in (BINAIRE, CONFIG, UNITE, UNITE_SOCKET, UNITE_SANTE, ROUTE, OPTIONS, COPYRIGHT, TIERS, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"absent : {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    texte = {n: contenus[n].decode() for n in (CONFIG, UNITE, UNITE_SOCKET, UNITE_SANTE, ROUTE, OPTIONS)}
    scripts = {CONFIG: texte[CONFIG]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binaire différent de source.json")
    if not statique(binaire):
        erreurs.append("binaire non statique, ou pas en x86-64")
    # Le lien « Code source » nomme ce commit : -X main.commit, la construction ne gardant pas git.
    if SOURCE["commit"].encode() not in binaire:
        erreurs.append("binaire : le commit de source.json n'y est pas (-X main.commit)")
    # L'aide montre la version de source.json : -X main.version.
    if SOURCE["version"].encode() not in binaire:
        erreurs.append("binaire : la version de source.json n'y est pas (-X main.version)")

    # Contrat : le paquet n'active rien, seul fluid-ng-front-config install le fait.
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control : Pre-Depends: fluid-ng-migrer attendu")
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
        erreurs.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-front\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-front"):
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
    for nom, t in scripts.items():
        for ligne in lignes_actives(t):
            if re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom} : « {ligne.strip()} » rend quelque chose à zimbra")
            if re.search(r"(>>?|\b(cp|mv|install|mkdir|touch|tee|ln)\b[^|;]*)\s*\"?/opt/", ligne):
                erreurs.append(f"{nom} : écriture sous /opt : « {ligne.strip()} »")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom} : su sans délai ou avec le terminal : « {ligne.strip()} »")
    if texte[CONFIG].count("su - zimbra") != 1:
        erreurs.append("fluid-ng-front-config : un seul passage par su - zimbra attendu")
    depends = next((l.split(":", 1)[1].strip() for l in ctl["control"].splitlines() if l.startswith("Depends:")), "")
    if depends != "fluid-ng-nginx-d":
        erreurs.append(f"control : Depends « {depends} », fluid-ng-nginx-d attendu (la capacité du proxy qui lit nginx.d de fluid-ng et définit $fluidng_client_addr)")

    unite = texte[UNITE]
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-front", "Group=fluid-ng-front", "Requires=fluid-ng-front.socket", f"EnvironmentFile={CONF}", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unité : « {attendu} » absent")
    # Aucune écriture : ni répertoire d'état, de cache, d'exécution ou de journaux, ni chemin ouvert.
    for interdit in ("StateDirectory", "CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory",
                     "ReadWritePaths", "ExecStartPre", "Environment"):
        if re.search(rf"^{interdit}=", unite, re.M):
            erreurs.append(f"unité : {interdit}= n'a pas lieu d'être")
    if len(re.findall(r"^EnvironmentFile=", unite, re.M)) != 1:
        erreurs.append("unité : un seul EnvironmentFile=, celui qu'install écrit")
    if len(re.findall(r"^CapabilityBoundingSet=", unite, re.M)) != 1 or re.search(r"^AmbientCapabilities=.", unite, re.M):
        erreurs.append("unité : aucune capacité attendue")
    debut = re.findall(r"^ExecStart=(.*)$", unite, re.M)
    commande = (debut[0] + " ") if len(debut) == 1 else ""
    noms_options = re.findall(r"\b(FRONT_[A-Z_]+)\b", re.search(r"^NOMS_OPTIONS=\(([^)]*)\)", texte[CONFIG], re.M | re.S).group(1)) \
        if re.search(r"^NOMS_OPTIONS=\(", texte[CONFIG], re.M) else []
    for attendu in ("-listen systemd ", "-proxy unix ", "-https ", f"-session-key {CLE} ", "-zimbra ${FRONT_ZIMBRA} ",
                    "-zimbra-ca ${FRONT_ZIMBRA_CA} ", *(f"${{{n}}} " for n in noms_options)):
        if attendu not in commande:
            erreurs.append(f"unité : « {attendu.strip()} » absent de ExecStart")
    if not noms_options:
        erreurs.append("fluid-ng-front-config : NOMS_OPTIONS absent")
    if "-demo" in commande or "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unité : -demo ou mauvais utilisateur")
    # Un port TCP local se prend dès que le service le lâche, et un proxy TCP de confiance croit tout
    # processus local.
    if re.search(r"-listen\s+(?!systemd\b)\S+|-proxy\s+(?!unix\s)\S+", unite):
        erreurs.append("unité : écoute ou proxy de confiance autre que le socket de systemd")

    socket = texte[UNITE_SOCKET]
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "SocketUser=fluid-ng-front", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket : « {attendu} » absent")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket : un seul point d'écoute attendu")
    if "FileDescriptorName=sante" in lignes_socket:
        erreurs.append("socket : le principal ne doit pas porter le nom de celui de la console")

    # La console : sa santé seule, au groupe fluid-ng-admin seul, pour ce même service.
    sante = texte[UNITE_SANTE]
    lignes_sante = set(sante.splitlines())
    for attendu in (f"ListenStream={SOCKET_SANTE}", "FileDescriptorName=sante", "Service=fluid-ng-front.service", "SocketUser=fluid-ng-front",
                    "SocketGroup=fluid-ng-admin", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_sante:
            erreurs.append(f"socket de la console : « {attendu} » absent")
    if len(re.findall(r"^Listen", sante, re.M)) != 1 or re.search(r"^Accept=yes", sante, re.M):
        erreurs.append("socket de la console : un seul point d'écoute, tenu par le service")

    config = texte[CONFIG]
    for attendu in (f"SOCKET={SOCKET}", "UTILISATEUR=fluid-ng-front", f"CONF_DIR={CONF.rsplit('/', 1)[0]}", "CLE=$CONF_DIR/session.key",
                    "COMPLEMENT=$COMPLEMENT_DIR/fluid-ng-front-config.conf", f"SOCKET_SANTE={SOCKET_SANTE}", "GROUPE_ADMIN=fluid-ng-admin",
                    "UNITE_SANTE=fluid-ng-front-sante.socket", 'console_prevue() { getent group "$GROUPE_ADMIN" >/dev/null; }',
                    "SOCKET_PASSERELLE=/run/fluid-ng-gateway/front.sock", "COMPTE_PASSERELLE=fluid-ng-gateway"):
        if attendu not in config.splitlines():
            erreurs.append(f"fluid-ng-front-config : « {attendu} » absent")
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # lignes continuées recollées
    if not any(re.search(r"setpriv --reuid=\"?\$UTILISATEUR\"?", c) for c in commandes):
        erreurs.append("fluid-ng-front-config : rien ne passe sous l'utilisateur du service")
    # Le drapeau seul, pas un nom qui le contient (fluid-ng-front-sante.socket).
    for drapeau in ("-health", "-show-source", "-verify-clients"):
        lignes = [c for c in commandes if re.search(rf"(?<![\w-]){drapeau}(?![\w-])", c) and not c.lstrip().startswith("#")]
        if not lignes or any("en_service" not in c for c in lignes):
            erreurs.append(f"fluid-ng-front-config : {drapeau} hors de l'utilisateur du service")
    # Les valeurs par défaut du script sont celles que le modèle dit, prudentes. La dernière ferme le
    # tableau : « ) » n'est jamais dans une valeur.
    defauts = dict(re.findall(r"\[(FRONT_[A-Z_]+)\]=\"?([^\"\s\])]*)\"?", re.search(r"options_par_defaut\(\) \{(.*?)\n\}", config, re.S).group(1)))
    modele = dict(re.findall(r"^#(FRONT_[A-Z_]+)=(\S*)$", texte[OPTIONS], re.M))
    if set(defauts) != set(noms_options) or set(modele) != set(noms_options):
        erreurs.append(f"options : script {sorted(defauts)}, modèle {sorted(modele)}, unité {sorted(noms_options)}")
    for nom, valeur in defauts.items():
        if modele.get(nom) != valeur:
            erreurs.append(f"options : {nom} vaut « {valeur} » dans le script, « {modele.get(nom)} » dans le modèle")
    for nom, valeur in OPTIONS_PRUDENTES.items():
        if defauts.get(nom) != valeur:
            erreurs.append(f"options : {nom} par défaut doit valoir « {valeur} »")
    if lignes_actives(texte[OPTIONS]):
        erreurs.append("options : le modèle n'a que des commentaires, les valeurs par défaut")

    route = texte[ROUTE]
    emplacements = re.findall(r"^\s*location\s+([^{]+?)\s*\{", route, re.M)
    if emplacements != ["= /ng", "^~ /ng/"]:
        erreurs.append(f"route : location = /ng et ^~ /ng/ attendus, vu {emplacements}")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route:
        erreurs.append("route : X-Forwarded-For doit valoir $fluidng_client_addr")
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-Proto\s+https;", route, re.M):
        erreurs.append("route : X-Forwarded-Proto https attendu")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        erreurs.append("route : un seul proxy_pass, vers le socket de l'unité")
    if not re.search(r"^\s*client_max_body_size\s+@IMPORT_MAX@m;", route, re.M):
        erreurs.append("route : client_max_body_size doit suivre FRONT_IMPORT_MAX")

    droits = contenus[COPYRIGHT].decode()
    for attendu in ("GNU AFFERO GENERAL PUBLIC LICENSE", "github.com/microcosm-cc/bluemonday", "golang.org/x/net",
                    "rsc.io/qr", "github.com/yuin/goldmark", f"Go {SOURCE['go']}"):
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
