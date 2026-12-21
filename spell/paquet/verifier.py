# SPDX-License-Identifier: AGPL-3.0-or-later
"""Vérifie un fluid-ng-spell construit, indépendamment du constructeur.

Usage : python3 -I spell/paquet/verifier.py <fluid-ng-spell.deb>

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre ;
- binaire conforme à source.json, statique, ni setuid ni modifiable par un autre que root ;
- rien des scripts n'écrit sous /opt : zmfixperms y rend des arbres à zimbra ;
- contrat de module : aucun script de maintenance n'active ou ne démarre l'unité, aucun ne rend quoi
  que ce soit à zimbra ;
- tout passage par zimbra est borné et sans le terminal de root ;
- unité sous son propre utilisateur, durcie, sans capacité, sans écriture ni réseau à elle, sur le
  socket de systemd ; socket sur 127.0.0.1:7780 seulement, ouvert à la seule boucle locale ;
- mailboxd pointé sur cette seule adresse ; contrôle de santé sous l'utilisateur du service ;
- copyright : le texte de l'AGPL.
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

    for nom in (BINAIRE, CONFIG, UNITE, UNITE_SOCKET, COPYRIGHT, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"absent : {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    texte = {n: contenus[n].decode() for n in (CONFIG, UNITE, UNITE_SOCKET)}
    scripts = {CONFIG: texte[CONFIG]} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binaire différent de source.json")
    if not statique(binaire):
        erreurs.append("binaire non statique, ou pas en x86-64")

    # Contrat : le paquet n'active rien, seul fluid-ng-spell-config install le fait.
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control : Pre-Depends: fluid-ng-migrer attendu")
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
        erreurs.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-spell\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-spell"):
        if attendu not in brut_post:
            erreurs.append(f"postinst : « {attendu.strip()} » absent")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst : suite doit garder son code (voie=$?), et tout code autre que 0 et 1 faire échouer (exit 1)")
    i_apres = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres")
    i_suite = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite")
    i_reload = brut_post.find("daemon-reload")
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
            # Rien n'est écrit sous /opt : ni redirection, ni copie, ni création.
            if re.search(r"(>>?|\b(cp|mv|install|mkdir|touch|tee|ln)\b[^|;]*)\s*\"?/opt/", ligne):
                erreurs.append(f"{nom} : écriture sous /opt : « {ligne.strip()} »")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom} : su sans délai ou avec le terminal : « {ligne.strip()} »")
    if texte[CONFIG].count("su - zimbra") != 1:
        erreurs.append("fluid-ng-spell-config : un seul passage par su - zimbra attendu")
    # Le moteur, 0.60.8.3 au moins (recette 0057, ses CVE corrigées) : sans borne, un serveur qui a déjà l'aspell
    # 0.60.8 de Zimbra le garde. Et le méta des dictionnaires : depuis 2.0.24, il ne tire plus ni httpd ni PHP.
    depends = next((l.split(":", 1)[1].strip() for l in ctl["control"].splitlines() if l.startswith("Depends:")), "")
    if [d.strip() for d in depends.split(",")] != ["zimbra-aspell (>= 0.60.8.3)", "zimbra-spell-components (>= 2.0.24)"]:
        erreurs.append(f"control : Depends « {depends} », attendu le moteur (zimbra-aspell (>= 0.60.8.3)) et les "
                       "dictionnaires (zimbra-spell-components (>= 2.0.24))")

    unite = texte[UNITE]
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-spell", "Group=fluid-ng-spell", "Requires=fluid-ng-spell.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unité : « {attendu} » absent")
    # Aucune écriture : ni répertoire d'état, de cache, d'exécution ou de journaux, ni chemin ouvert.
    for interdit in ("StateDirectory", "CacheDirectory", "LogsDirectory", "RuntimeDirectory", "ConfigurationDirectory",
                     "ReadWritePaths", "ExecStartPre", "EnvironmentFile", "Environment"):
        if re.search(rf"^{interdit}=", unite, re.M):
            erreurs.append(f"unité : {interdit}= n'a pas lieu d'être")
    if len(re.findall(r"^CapabilityBoundingSet=", unite, re.M)) != 1 or re.search(r"^AmbientCapabilities=.", unite, re.M):
        erreurs.append("unité : aucune capacité attendue")
    debut = re.findall(r"^ExecStart=(.*)$", unite, re.M)
    if debut != ["/usr/lib/fluid-ng-spell/fluid-ng-spell -listen systemd"]:
        erreurs.append(f"unité : ExecStart doit être le binaire sur le socket de systemd, sans autre option : {debut}")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unité : mauvais utilisateur")

    socket = texte[UNITE_SOCKET]
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={ADRESSE}", "IPAddressDeny=any", "IPAddressAllow=localhost"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket : « {attendu} » absent")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket : un seul point d'écoute attendu")
    if re.search(r"^FreeBind=yes", socket, re.M):
        erreurs.append("socket : FreeBind=yes laisserait écouter une adresse absente")

    config = texte[CONFIG]
    lignes_config = config.splitlines()
    for attendu in (f"ADRESSE={ADRESSE}", "URL=http://$ADRESSE/aspell.php", "UTILISATEUR=fluid-ng-spell"):
        if attendu not in lignes_config:
            erreurs.append(f"fluid-ng-spell-config : « {attendu} » absent")
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # lignes continuées recollées
    if not any(re.search(r"setpriv --reuid=\"?\$UTILISATEUR\"?", c) for c in commandes):
        erreurs.append("fluid-ng-spell-config : rien ne passe sous l'utilisateur du service")
    sante = [c for c in commandes if "-health" in c and not c.lstrip().startswith("#")]
    if not sante or any("en_service" not in c for c in sante):
        erreurs.append("fluid-ng-spell-config : -health hors de l'utilisateur du service")
    # mailboxd n'est pointé que sur notre adresse, ou vidé.
    for c in commandes:
        if "zimbraSpellCheckURL" in c and re.search(r"\bmodifier\b", c) and not re.search(r"zimbraSpellCheckURL (\$URL|'')\"", c):
            erreurs.append(f"fluid-ng-spell-config : zimbraSpellCheckURL vers autre chose que $URL : « {c.strip()} »")

    if "GNU AFFERO GENERAL PUBLIC LICENSE" not in contenus[COPYRIGHT].decode():
        erreurs.append("copyright : texte de l'AGPL absent")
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
