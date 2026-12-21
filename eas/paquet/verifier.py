"""Vérifie un fluid-ng-eas construit, indépendamment du constructeur.

Usage : python3 -I eas/paquet/verifier.py <fluid-ng-eas.deb>
        python3 -I eas/paquet/verifier.py --essai     (the check of the console's socket, on variants)

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre ;
- binaire conforme à source.json, statique, ni setuid ni modifiable par un autre que root ;
- rien sous /opt : zmfixperms y rend des arbres à zimbra, et root exécuterait ses scripts ;
- contrat de module : aucun script de maintenance n'active ou ne démarre l'unité, et aucun ne rend
  quoi que ce soit à zimbra (ZS-176) ;
- tout passage par zimbra est borné et sans le terminal de root ; nginx -t n'a pas d'autre chemin ;
- unité sous son propre utilisateur, durcie, sur le socket de systemd ouvert au seul groupe zimbra ;
  route vers ce socket, sans clair ; contrôle de santé sous l'utilisateur du service ;
- brevets et licences présents.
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
# Seconde écoute, pour la seule console d'administration : à son groupe à elle, optionnelle.
UNITE_SOCKET_ADMIN = "usr/lib/systemd/system/fluid-ng-eas-admin.socket"
SOCKET_ADMIN = "/run/fluid-ng-eas/admin.sock"
GROUPE_ADMIN = "fluid-ng-admin"
ROUTE = "usr/lib/fluid-ng-eas/fluid-ng-eas.https.conf"
# Durcissement de l'unité, en plus de l'existant.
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
        erreurs.append("unité : « Sockets=fluid-ng-eas.socket » attendu, seul")
    for mot in TIRAGE:
        if re.search(rf"^\s*{mot}\s*=[^\n]*\bfluid-ng-eas-admin\.socket", texte, re.M):
            erreurs.append(f"unité : {mot}= nomme l'écoute de la console, que le service ne doit ni tirer ni attendre")
    return erreurs


def essai():
    """ecarts_console on the package's own unit (nothing to say), then on variants of it, each of which it must
    refuse: each of the nine words naming the console's socket, and the forms systemd also reads."""
    unite = (ICI / "racine" / UNITE).read_text(encoding="utf-8")
    sockets = "Sockets=fluid-ng-eas.socket\n"
    if sockets not in unite or "[Unit]\n" not in unite or "[Install]\n" not in unite:
        print("ÉCHEC : l'unité du paquet n'a pas la forme attendue par l'essai")
        sys.exit(1)
    cas = []
    for mot in TIRAGE:
        if mot == "Sockets":
            cas.append(("Sockets= avec les deux écoutes",
                        unite.replace(sockets, "Sockets=fluid-ng-eas.socket fluid-ng-eas-admin.socket\n")))
        else:
            section = "[Install]\n" if mot == "Also" else "[Unit]\n"
            cas.append((f"{mot}=", unite.replace(section, f"{section}{mot}=fluid-ng-eas-admin.socket\n", 1)))
    cas += [
        ("Wants = avec des espaces et une autre unité",
         unite.replace("[Unit]\n", "[Unit]\n  Wants = network-online.target fluid-ng-eas-admin.socket\n", 1)),
        ("After= sur une ligne continuée",
         unite.replace("[Unit]\n", "[Unit]\nAfter=network-online.target \\\n  fluid-ng-eas-admin.socket\n", 1)),
        ("Sockets= absent", unite.replace(sockets, "")),
        ("Sockets= vidé puis redonné", unite.replace(sockets, "Sockets=\n" + sockets)),
        ("un second Sockets=", unite.replace(sockets, sockets + "Sockets=fluid-ng-eas-admin.socket\n")),
    ]
    echecs = 0
    trouve = ecarts_console(unite)
    if trouve:
        echecs += 1
        print("ÉCHEC : l'unité du paquet est refusée : " + " ; ".join(trouve))
    else:
        print("ok : l'unité du paquet passe")
    for nom, variante in cas:
        trouve = ecarts_console(variante)
        if variante == unite or not trouve:
            echecs += 1
            print(f"ÉCHEC : {nom} : {'variante non construite' if variante == unite else 'accepté'}")
        else:
            print(f"ok : {nom} : refusé ({trouve[0]})")
    print(f"\nESSAI : {1 + len(cas)} cas, " + ("conforme" if not echecs else f"{echecs} échec(s)"))
    sys.exit(1 if echecs else 0)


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

    for nom in (BINAIRE, CONFIG, UNITE, UNITE_SOCKET, UNITE_SOCKET_ADMIN, ROUTE, COPYRIGHT, LISEZMOI):
        if nom not in contenus:
            erreurs.append(f"absent : {nom}")
    if erreurs:
        return fin(ctl, erreurs)

    scripts = {nom: contenus[nom].decode() for nom in (CONFIG,)} | {s: ctl.get(s, "") for s in ("preinst", "postinst", "prerm", "postrm")}
    # Un arbre ou une route à portée de zimbra : zmfixperms les lui rendrait (voir config, en tête).
    for nom, texte in {**{n: contenus[n].decode() for n in (ROUTE, UNITE, UNITE_SOCKET, UNITE_SOCKET_ADMIN)}, **scripts}.items():
        for ligne in texte.splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"/opt/zimbra/fluid-ng-eas|/opt/zimbra/conf/nginx/(zcs|fluid)-ng", ligne):
                erreurs.append(f"{nom} : chemin à portée de zimbra : « {ligne.strip()} »")
    if contenus[CONFIG].decode().count("su - zimbra") != 1:
        erreurs.append("fluid-ng-eas-config : un seul passage par su - zimbra attendu")

    binaire = contenus[BINAIRE]
    if hashlib.sha256(binaire).hexdigest() != SOURCE["sha256_binaire"]:
        erreurs.append("binaire différent de source.json")
    if not statique(binaire):
        erreurs.append("binaire non statique, ou pas en x86-64")

    # Contrat : le paquet n'active rien, seul fluid-ng-eas-config install le fait.
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite ; la garde du postrm.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        erreurs.append("control : Pre-Depends: fluid-ng-migrer attendu")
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
        erreurs.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        erreurs.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-eas\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-eas"):
        if attendu not in brut_post:
            erreurs.append(f"postinst : « {attendu.strip()} » absent")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        erreurs.append("postinst : suite doit garder son code (voie=$?), et tout code autre que 0 et 1 faire échouer (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        erreurs.append("postinst : apres vient après daemon-reload, et avant suite")
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        erreurs.append("postrm : un abandon (abort-install, abort-upgrade) doit sortir sans rien faire, en tête du script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for ligne in ctl.get(script, "").splitlines():
            if not ligne.lstrip().startswith("#") and re.search(r"systemctl\b.*\b(enable|start|restart)\b", ligne):
                erreurs.append(f"{script} active ou démarre l'unité : « {ligne.strip()} »")
    for nom, texte in scripts.items():
        for ligne in texte.splitlines():
            if ligne.lstrip().startswith("#"):
                continue
            if re.search(r"\bchown\b.*\bzimbra\b", ligne):
                erreurs.append(f"{nom} : « {ligne.strip()} » (ZS-176)")
            if re.search(r"\$NGINX\s+-t|\bnginx\s+-t", ligne) and "en_zimbra" not in ligne:
                erreurs.append(f"{nom} : nginx -t hors de en_zimbra : « {ligne.strip()} »")
            if "su - zimbra" in ligne and not (ligne.strip().startswith("timeout ") and "</dev/null" in ligne):
                erreurs.append(f"{nom} : su sans délai ou avec le terminal : « {ligne.strip()} »")

    unite = contenus[UNITE].decode()
    lignes_unite = set(unite.splitlines())
    for attendu in ("User=fluid-ng-eas", "StateDirectory=fluid-ng-eas", "Requires=fluid-ng-eas.socket", *DURCISSEMENT):
        if attendu not in lignes_unite:
            erreurs.append(f"unité : « {attendu} » absent")
    for attendu in ("-listen systemd ", "-proxy unix ", "-zimbra-ca ", "-zimbra-auth "):
        if attendu not in unite:
            erreurs.append(f"unité : « {attendu.strip()} » absent")
    if "User=zimbra" in unite or "User=root" in unite:
        erreurs.append("unité : mauvais utilisateur")
    # Un port TCP local se prend dès que le service le lâche, et -proxy 127.0.0.1 croit tout processus local.
    if re.search(r"-listen\s+(?!systemd\b)\S+|-proxy\s+(?!unix\s)\S+", unite):
        erreurs.append("unité : écoute ou proxy de confiance autre que le socket de systemd")
    erreurs += ecarts_console(unite)

    socket = contenus[UNITE_SOCKET].decode()
    lignes_socket = set(socket.splitlines())
    for attendu in (f"ListenStream={SOCKET}", "FileDescriptorName=nginx", "SocketUser=fluid-ng-eas", "SocketGroup=zimbra", "SocketMode=0660", "DirectoryMode=0755"):
        if attendu not in lignes_socket:
            erreurs.append(f"socket : « {attendu} » absent")
    if len(re.findall(r"^Listen", socket, re.M)) != 1:
        erreurs.append("socket : un seul point d'écoute attendu")
    # L'écoute de nginx garde le groupe zimbra ; la passer au groupe de la console l'ouvrirait à la console.
    if f"SocketGroup={GROUPE_ADMIN}" in lignes_socket:
        erreurs.append("socket : l'écoute de nginx ne doit pas être au groupe de la console")

    # L'écoute de la console : à SON groupe, elle porte le descripteur « admin » du même service. Son
    # chemin diffère de celui de nginx, et elle ne sert jamais la route ActiveSync (voir cmd/eas).
    socket_admin = contenus[UNITE_SOCKET_ADMIN].decode()
    lignes_admin = set(socket_admin.splitlines())
    for attendu in (f"ListenStream={SOCKET_ADMIN}", "FileDescriptorName=admin", "Service=fluid-ng-eas.service",
                    "SocketUser=fluid-ng-eas", f"SocketGroup={GROUPE_ADMIN}", "SocketMode=0660"):
        if attendu not in lignes_admin:
            erreurs.append(f"socket console : « {attendu} » absent")
    if len(re.findall(r"^Listen", socket_admin, re.M)) != 1:
        erreurs.append("socket console : un seul point d'écoute attendu")
    if "SocketGroup=zimbra" in lignes_admin:
        erreurs.append("socket console : ne doit pas être au groupe zimbra")
    if SOCKET_ADMIN == SOCKET:
        erreurs.append("socket console : doit avoir son propre chemin, distinct de celui de nginx")

    config = contenus[CONFIG].decode()
    if f"SOCKET={SOCKET}" not in config.splitlines():
        erreurs.append("fluid-ng-eas-config : socket différent de celui de l'unité")
    # Le point d'authentification (EAS_ZIMBRA_AUTH) doit être écrit, et sa valeur par défaut rester la
    # boucle locale : ce trafic de mot de passe ne doit pas quitter l'hôte.
    if "EAS_ZIMBRA_AUTH=%s" not in config:
        erreurs.append("fluid-ng-eas-config : EAS_ZIMBRA_AUTH non écrit dans la configuration")
    if "https://127.0.0.1:7073" not in config:
        erreurs.append("fluid-ng-eas-config : le point d'authentification par défaut doit être la boucle locale (127.0.0.1)")
    # Le contrôle de santé lit la réponse du service : pas en root.
    commandes = re.sub(r"\\\n\s*", " ", config).splitlines()  # lignes continuées recollées
    sante = [c for c in commandes if "-health" in c and not c.lstrip().startswith("#")]
    if not sante:
        erreurs.append("fluid-ng-eas-config : aucun contrôle -health")
    for commande in sante:
        if not re.search(r"setpriv --reuid=\"?\$UTILISATEUR\"? .*-health", commande) or "UTILISATEUR=fluid-ng-eas" not in commandes:
            erreurs.append(f"fluid-ng-eas-config : -health hors de l'utilisateur du service : « {commande.strip()} »")

    route = contenus[ROUTE].decode()
    if len(re.findall(r"^\s*location\b", route, re.M)) != 1 or "location = /Microsoft-Server-ActiveSync" not in route:
        erreurs.append("route : un seul location = attendu")
    # Le chemin réservé de la console (eas.AdminPath, sous /fluid-ng-eas/) ne doit jamais être publié par
    # nginx : il n'est joignable que par le socket, en local. Le « un seul location = » ci-dessus le
    # garantit déjà ; on le dit en clair, pour que ça le reste si la route évolue.
    if re.search(r"location\b[^\n{]*/fluid-ng-eas/", route):
        erreurs.append("route : le chemin réservé de la console ne doit pas être publié par nginx")
    # L'adresse du client vient du proxy, pas de l'en-tête que le client envoie (docs/installeur.md).
    if not re.search(r"^\s*proxy_set_header\s+X-Forwarded-For\s+\$fluidng_client_addr;", route, re.M) or "proxy_add_x_forwarded_for" in route:
        erreurs.append("route : X-Forwarded-For doit valoir $fluidng_client_addr")
    if not re.search(rf"^\s*proxy_pass\s+http://unix:{re.escape(SOCKET)}:;", route, re.M) or len(re.findall(r"^\s*proxy_pass\b", route, re.M)) != 1:
        erreurs.append("route : un seul proxy_pass, vers le socket de l'unité")
    if not any("Microsoft indique détenir des brevets" in contenus[n].decode() for n in (LISEZMOI,)):
        erreurs.append("mention des brevets Microsoft absente")
    droits = contenus[COPYRIGHT].decode()
    for attendu in ("Inverse inc.", "Henry Stern"):
        if attendu not in droits:
            erreurs.append(f"copyright : {attendu} absent")
    return fin(ctl, erreurs, len(vus))


def fin(ctl, erreurs, fichiers=0):
    print("control :\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfichiers : {fichiers}")
    print("\nRÉSULTAT : " + ("conforme" if not erreurs else f"{len(erreurs)} anomalie(s)"))
    for e in erreurs[:30]:
        print("  ! " + e)
    sys.exit(1 if erreurs else 0)


if __name__ == "__main__":
    essai() if sys.argv[1:] == ["--essai"] else main()
