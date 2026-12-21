"""Vérifie un fluid-ng-convert construit, indépendamment du constructeur.

Usage : python3 -I convert/paquet/verifier.py <fluid-ng-convert.deb>

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre, ni
  setuid ni modifiable par un autre que root ;
- binaire conforme à source.json, statique, x86-64 ;
- rien sous /opt (zmfixperms y rend des arbres à zimbra) ;
- contrat de module : aucun script de maintenance n'active ou ne démarre l'unité, et aucun ne rend
  quoi que ce soit à zimbra (chown) ;
- unité sous son propre utilisateur, durcie, SANS réseau (le service convertit des fichiers hostiles),
  sur le socket de systemd ouvert au groupe zimbra ; pas d'écoute TCP ;
- copyright présent, binaire sans tiers (bibliothèque standard seule).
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
EXT_CLASSE = "com.eyona.zcsng.convert.ConvertExtension"
EXT_PREFIXE_CLASSES = "com/eyona/zcsng/convert/"
# Chemin du lien d'extension tel qu'il apparaît dans le config : construit à partir de $ZHOME
# (= ${FLUID_NG_ZHOME:-/opt/zimbra}), donc on cherche la partie distinctive, pas le chemin concaténé.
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
# Durcissement attendu. PrivateNetwork=yes est propre à ce service (pièces hostiles, pas de SSRF
# possible). MemoryDenyWriteExecute n'est VOLONTAIREMENT pas exigé : LibreOffice a besoin de W^X.
# ProcSubset=all (et non pid) et @chown rendu au filtre d'appels système sont eux aussi volontaires :
# LibreOffice les exige en systemd natif (sinon « /proc not mounted », ou SIGSYS). Voir l'unité.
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
    """Pas de segment PT_INTERP dans l'ELF : aucun chargeur, donc rien de lié dynamiquement."""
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

    for nom in (BINAIRE, JAR, CONFIG, UNITE, UNITE_SOCKET, UNITE_SOCKET_FRONT,
                UNITE_ETAT_SERVICE, UNITE_ETAT_TIMER, COPYRIGHT, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"absent : {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    scripts = {CONFIG: contenus[CONFIG].decode()} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}
    # Rien sous /opt (zmfixperms y rendrait un arbre à zimbra).
    for nom, texte in {**{n: contenus[n].decode() for n in (UNITE, UNITE_SOCKET)}, **scripts}.items():
        for ligne in texte.splitlines():
            if not ligne.lstrip().startswith("#") and ("/opt/zimbra/zcs-ng" in ligne or "/opt/zimbra/fluid-ng" in ligne):
                erreurs.append(f"{nom} : chemin sous /opt/zimbra : « {ligne.strip()} »")

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binaire différent de source.json")
    if not statique(binaire):
        erreurs.append("binaire non statique, ou pas en x86-64")

    # Contrat : le paquet n'active rien ; seul fluid-ng-convert-config install le fait. Aucun chown zimbra.
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control : Pre-Depends: fluid-ng-migrer attendu")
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
        erreurs.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-convert\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-convert"):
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
        for ligne in ctl.get(script, "").splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} active ou démarre l'unité : « {ligne.strip()} »")
    for nom, texte in scripts.items():
        for ligne in texte.splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom} : chown vers zimbra : « {ligne.strip()} »")

    unite = contenus[UNITE].decode()
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-convert", "Group=fluid-ng-convert", "Requires=fluid-ng-convert.socket",
                    "Sockets=fluid-ng-convert.socket fluid-ng-convert-front.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unité : « {attendu} » absent")
    if "-listen systemd " not in unite:
        erreurs.append("unité : « -listen systemd » absent")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unité : mauvais utilisateur")
    if re.search(r"-listen\s+(?!systemd\b)\S+", unite):
        erreurs.append("unité : écoute autre que le socket de systemd")
    # L'écoute du webmail est optionnelle : le service ne doit pas en dépendre (sinon un serveur sans
    # webmail ne démarrerait pas).
    if re.search(r"^(Requires|Requisite|BindsTo|PartOf)=[^\n]*fluid-ng-convert-front\.socket", unite, re.M):
        erreurs.append("unité : l'écoute du webmail est optionnelle, le service ne doit pas en dépendre")

    socket = contenus[UNITE_SOCKET].decode()
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "FileDescriptorName=mbox", "SocketUser=fluid-ng-convert",
                    "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket : « {attendu} » absent")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket : un seul point d'écoute attendu")

    # L'écoute du webmail : à SON groupe (fluid-ng-front), jamais le groupe zimbra ; nom « front » ;
    # rattachée au service ; un seul point d'écoute, distinct de celui de mbox ; sert /pdf seul (côté code).
    socket_front = contenus[UNITE_SOCKET_FRONT].decode()
    lignes_front = set(socket_front.splitlines())
    for attendu in (f"ListenStream={SOCKET_FRONT}", "FileDescriptorName=front", "Service=fluid-ng-convert.service",
                    "SocketUser=fluid-ng-convert", f"SocketGroup={FRONT_GROUP}", "SocketMode=0660"):
        if attendu not in lignes_front:
            erreurs.append(f"socket webmail : « {attendu} » absent")
    if "SocketGroup=zimbra" in lignes_front:
        erreurs.append("socket webmail : ne doit pas être au groupe zimbra")
    if len(re.findall(r"^Listen", socket_front, re.M)) != 1:
        erreurs.append("socket webmail : un seul point d'écoute attendu")
    if SOCKET_FRONT == SOCKET:
        erreurs.append("socket webmail : doit avoir son propre chemin, distinct de celui de mbox")

    config = contenus[CONFIG].decode()
    if f"SOCKET={SOCKET}" not in config.splitlines():
        erreurs.append("fluid-ng-convert-config : socket différent de celui de l'unité")
    if "-health" not in config:
        erreurs.append("fluid-ng-convert-config : aucun contrôle -health")
    # État pour la console : config écrit etat.json sous /var/lib/fluid-ng-convert, en interrogeant /etat.
    if ETATDIR not in config or "-etat" not in config:
        erreurs.append("fluid-ng-convert-config : n'écrit pas l'état (/etat -> %s/etat.json)" % ETATDIR)
    # Le paquet crée le répertoire d'état et l'efface au retrait ; il n'active rien pour autant.
    if ETATDIR not in ctl.get("postinst", ""):
        erreurs.append("postinst : ne crée pas %s" % ETATDIR)
    if ETATDIR not in ctl.get("postrm", ""):
        erreurs.append("postrm : n'efface pas %s au retrait" % ETATDIR)

    droits = contenus[COPYRIGHT].decode()
    if "bibliothèque standard" not in droits:
        erreurs.append("copyright : ne dit pas que le binaire ne lie que la bibliothèque standard")

    # --- extension Java : jar reproductible, nos classes seules, manifeste d'extension zimbra ---
    jar = contenus[JAR]
    attendu_jar = SOURCE["extension"].get("sha256_jar", "")
    if attendu_jar and hashlib.sha256(jar).hexdigest() != attendu_jar:
        erreurs.append("jar différent de extension.sha256_jar (source.json)")
    elif not attendu_jar:
        print("note : extension.sha256_jar vide (amorce) — empreinte du jar non vérifiée")
    try:
        with zipfile.ZipFile(io.BytesIO(jar)) as z:
            noms = z.namelist()
            # Forme reproductible : toutes les entrées non compressées (STORED), triées, manifeste d'abord.
            for info in z.infolist():
                if info.compress_type != zipfile.ZIP_STORED:
                    erreurs.append(f"jar : entrée compressée (non reproductible) : {info.filename}")
            if noms and noms[0] != "META-INF/MANIFEST.MF":
                erreurs.append("jar : le manifeste n'est pas la première entrée")
            classes = [n for n in noms if n != "META-INF/MANIFEST.MF"]
            if classes != sorted(classes):
                erreurs.append("jar : entrées de classes non triées (non reproductible)")
            # Rien d'autre que le manifeste et nos classes (aucun tiers embarqué).
            etrangers = [n for n in classes if not (n.startswith(EXT_PREFIXE_CLASSES) and n.endswith(".class"))]
            if etrangers:
                erreurs.append(f"jar : contenu étranger (tiers embarqué ?) : {etrangers[:5]}")
            if not any(n.startswith(EXT_PREFIXE_CLASSES) for n in classes):
                erreurs.append("jar : aucune classe de l'extension")
            manifeste = z.read("META-INF/MANIFEST.MF").decode("utf-8", "replace")
            if f"Zimbra-Extension-Class: {EXT_CLASSE}" not in manifeste:
                erreurs.append("jar : manifeste sans « Zimbra-Extension-Class: %s »" % EXT_CLASSE)
            if "Created-By" in manifeste and "construire.py" not in manifeste:
                erreurs.append("jar : manifeste inattendu (pas le nôtre)")
    except zipfile.BadZipFile:
        erreurs.append("jar : archive illisible")

    # --- contrat lot 2 : config branche mailboxd (lien + MIME + relance + sonde), réversible ---
    for attendu, quoi in ((ZEXTLINK, "lien du jar dans lib/ext"),
                          ("zmmailboxdctl", "relance de mailboxd"),
                          ("zimbraMimeHandlerExtension", "inscription MIME"),
                          ("fluid-ng-convert.loaded", "sonde de chargement (marque PID)"),
                          ("zmmailboxd_java.pid", "sonde de chargement (PID de la JVM mailboxd)"),
                          ("ext=unknown", "troisième état de la sonde (ni chargée ni non)")):
        if attendu not in config:
            erreurs.append(f"fluid-ng-convert-config : {quoi} absente (« {attendu} »)")
    # La clef localconfig mailboxd_pidfile pointe un fichier absent (relevé VM) : la sonde ne doit pas s'y fier.
    for ligne in config.splitlines():
        if not ligne.lstrip().startswith("#") and "mailboxd_pidfile" in ligne:
            erreurs.append(f"fluid-ng-convert-config : sonde sur mailboxd_pidfile (fichier absent) : « {ligne.strip()} »")
    # La sonde ne doit PAS dépendre du mailbox.log (qui tourne) : défaut relevé à l'essai. On ne regarde
    # que les lignes de code (un commentaire peut citer mailbox.log pour dire qu'on ne s'en sert pas).
    for ligne in config.splitlines():
        if not ligne.lstrip().startswith("#") and "mailbox.log" in ligne:
            erreurs.append(f"fluid-ng-convert-config : la sonde lit encore mailbox.log (tourne) : « {ligne.strip()} »")
    # Le mot de passe LDAP passe par un fichier -y, jamais par -w sur la ligne de commande.
    if re.search(r"ldap(add|modify|delete|search)\b[^\n]*\s-w\b", config):
        erreurs.append("fluid-ng-convert-config : mot de passe LDAP en clair sur la ligne (-w)")
    # Le débranchement retire le lien et les entrées MIME (réversible).
    if "retirer_mime" not in config or "delier_jar" not in config:
        erreurs.append("fluid-ng-convert-config : le retrait ne débranche pas mailboxd")
    if "bibliothèque standard" in droits and "Extension (Java)" not in droits:
        erreurs.append("copyright : ne décrit pas l'extension Java")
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
