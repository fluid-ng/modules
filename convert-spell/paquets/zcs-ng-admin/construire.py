# SPDX-License-Identifier: AGPL-3.0-or-later
"""Construit zcs-ng-admin à partir d'un arbre de zcs-ng-front.

Usage : python3 -I paquets/zcs-ng-admin/construire.py <arbre zcs-ng-front> <répertoire_sortie>

L'arbre doit être propre et au commit de source.json, et la chaîne Go celle de source.json : deux
constructions doivent donner les mêmes octets. Les trois binaires (la console, l'agent Let's Encrypt et ses
gestes) sont comparés à leurs sommes de source.json, puis rangés sous usr/lib/zcs-ng-admin avec racine/ et
debian/. Sortie : le .deb, un rapport JSON et une SBOM.
Variable facultative : SOURCE_DATE_EPOCH (par défaut, la date du commit).

Comme zcs-ng-eas, il s'appuie sur outils/deb.py de zcs-ng : ce répertoire va dans paquets/ de zcs-ng.
"""
import hashlib
import io
import json
import lzma
import os
import subprocess
import sys
import tarfile
import tempfile
from compression import zstd
from pathlib import Path

ICI = Path(__file__).resolve().parent
sys.path.insert(0, str(ICI.parents[1] / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((ICI / "source.json").read_text(encoding="utf-8"))

# Les binaires du paquet : chemin dans le paquet, paquet Go, clé de leur somme dans source.json. sha256_binaire
# reste celui de la console.
BINAIRES = (("usr/lib/zcs-ng-admin/zcs-ng-admin", "./cmd/admin", "sha256_binaire"),
            ("usr/lib/zcs-ng-admin/zcs-ng-admin-acme", "./cmd/admin-acme", "sha256_acme"),
            ("usr/lib/zcs-ng-admin/zcs-ng-admin-acme-gestes", "./cmd/admin-acme-gestes", "sha256_acme_gestes"))
COPYRIGHT = "usr/share/doc/zcs-ng-admin/copyright"
TIERS = "usr/share/doc/zcs-ng-admin/THIRD_PARTY.md"
PREFIXES_ADMIS = ("usr/lib/zcs-ng-admin/", "usr/sbin/zcs-ng-admin-config", "usr/share/doc/zcs-ng-admin/", "usr/lib/systemd/system/")
# Seul composant tiers embarqué dans le binaire (internal/console/static) : voir THIRD_PARTY.md.
TIERS_EMBARQUES = "htmx 2.0.11, licence 0BSD (Big Sky Software) : internal/console/static/htmx.min.js.\n"
MODULE = "github.com/fluid-ng/modules/front"
# Ce que chaque binaire de cmd/ peut lier hors de la bibliothèque standard et du module : un module entier,
# ou un paquet par son chemin complet. Un lien hors de la liste, ou un binaire sans liste, arrête la
# construction (docs/admin/paquet.md, « Construction »).
# La console lie x/text par internal/zimbra, qui s'appuie sur internal/mail : la lecture des CSV de contacts
# importés (encoding/charmap, encoding/unicode) et le surlignage de la recherche, accents pliés (unicode/norm).
# Elle lie aussi trois paquets de x/net, par internal/zimbra, pour lire un corps HTML tel qu'envoyé : html,
# html/atom et html/charset. Les paquets seuls, pas le module.
# L'agent ACME lie x/crypto pour son client (acme), et x/net pour les messages DNS de sa vue publique
# (dns/dnsmessage).
# Le webmail et la passerelle (zcs-ng-gateway, et gateway-vmtest et gateway-testmodule qui l'essaient) lient le
# même ensemble.
# La console du cœur (console2) ne lie que la bibliothèque standard et le module, et rsc.io/qr pour dessiner le
# QR code du second facteur (internal/qrcode, son seul usage) : tout autre ajout arrête la construction.
MODULES_FRONT = ("github.com/aymerick/douceur", "github.com/gorilla/css", "github.com/microcosm-cc/bluemonday",
                 "github.com/yuin/goldmark", "golang.org/x/net", "golang.org/x/text", "rsc.io/qr")
PERMIS = {
    "admin": ("golang.org/x/text", "golang.org/x/net/html", "golang.org/x/net/html/atom",
              "golang.org/x/net/html/charset"),
    "admin-acme": ("golang.org/x/crypto", "golang.org/x/net"),
    "admin-acme-gestes": (),
    "console2": ("rsc.io/qr",),
    "convert": (),
    "front": MODULES_FRONT,
    "gateway-testmodule": MODULES_FRONT,
    "gateway-vmtest": MODULES_FRONT,
    "zcs-ng-gateway": MODULES_FRONT,
    "zcs-ng-spell": (),
}


def hors_ligne(arbre, cache):
    """Sans réseau (docs/fabrication.md) : la chaîne du poste, et les modules de vendor/. Le cache de
    modules est vide : un module absent de vendor/ arrête la construction au lieu d'être pris dans
    celui du poste."""
    if not (arbre / "vendor" / "modules.txt").is_file():
        raise SystemExit(f"{arbre} : vendor/modules.txt absent, les modules ne viendraient pas de l'arbre")
    return {"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=vendor", "GOMODCACHE": str(cache)}


def sortie_de(arbre, env, *commande, **plus):
    environnement = os.environ | env | plus
    return subprocess.run(commande, cwd=arbre, env=environnement, check=True, capture_output=True, text=True).stdout.strip()


def controler_arbre(arbre, env):
    commit = sortie_de(arbre, env, "git", "rev-parse", "HEAD")
    if commit != SOURCE["commit"]:
        raise SystemExit(f"{arbre} : commit {commit}, attendu {SOURCE['commit']} (source.json)")
    if sortie_de(arbre, env, "git", "status", "--porcelain"):
        raise SystemExit(f"{arbre} : arbre modifié")
    go = sortie_de(arbre, env, "go", "env", "GOVERSION")
    if go != SOURCE["go"]:
        raise SystemExit(f"chaîne {go}, attendue {SOURCE['go']} (source.json)")


def controler_dependances(arbre, env):
    """Chaque binaire de cmd/ ne lie, hors de la bibliothèque standard et du module, que sa liste permise."""
    binaires = sorted(p.name for p in (arbre / "cmd").iterdir() if p.is_dir())
    sans_liste = [b for b in binaires if b not in PERMIS]
    if sans_liste:
        raise SystemExit(f"binaires sans liste permise : {sans_liste}")
    for b in binaires:
        liste = sortie_de(arbre, env, "go", "list", "-buildvcs=false", "-deps", "-f",
                          "{{if not .Standard}}{{.ImportPath}} {{with .Module}}{{.Path}}{{end}}{{end}}", "./cmd/" + b,
                          CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
        hors = []
        for ligne in liste.splitlines():
            paquet, _, module = ligne.strip().partition(" ")
            if paquet and module != MODULE and paquet not in PERMIS[b] and module not in PERMIS[b]:
                hors.append(paquet)
        if hors:
            raise SystemExit(f"cmd/{b} lie hors de sa liste permise : {hors[:5]}")


def construire_binaire(arbre, env, paquet_go, cle, sortie):
    sortie_de(arbre, env, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-o", str(sortie), paquet_go,
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    empreinte = deb.sha256(sortie)
    if empreinte != SOURCE[cle]:
        raise SystemExit(f"{sortie.name} : SHA-256 {empreinte}, attendu {SOURCE[cle]} ({cle}, source.json)")
    return empreinte


def sbom(arbre, env, binaires, version):
    """CycloneDX minimale : les modules réellement liés dans les binaires, chacun une fois."""
    composants = [{"type": "library", "name": "go", "version": SOURCE["go"].removeprefix("go"), "purl": f"pkg:golang/stdlib@{SOURCE['go']}"},
                  {"type": "library", "name": "htmx.org", "version": "2.0.11", "purl": "pkg:npm/htmx.org@2.0.11"}]
    vus = set()
    for binaire in binaires:
        for ligne in sortie_de(arbre, env, "go", "version", "-m", str(binaire)).splitlines():
            champs = ligne.split()
            if len(champs) >= 3 and champs[0] == "dep" and (champs[1], champs[2]) not in vus:
                vus.add((champs[1], champs[2]))
                composants.append({"type": "library", "name": champs[1], "version": champs[2], "purl": f"pkg:golang/{champs[1]}@{champs[2]}"})
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": SOURCE["paquet"], "version": version}},
            "components": composants}


def module_de(chemin, versions):
    """Le module de vendor/ d'une entrée de PERMIS : l'entrée elle-même si c'est un module, sinon le plus
    long module dont elle est un paquet."""
    modules = [m for m in versions if chemin == m or chemin.startswith(m + "/")]
    if not modules:
        raise SystemExit(f"{chemin} : absent de vendor/modules.txt")
    return max(modules, key=len)


def copyright_texte(arbre):
    """L'AGPL de la console et htmx, la licence de chaque module que lient la console et l'agent ACME
    (PERMIS["admin"], puis PERMIS["admin-acme"], un module une fois), puis celle de Go : les licences BSD
    demandent que leur texte accompagne le binaire."""
    blocs = [f"zcs-ng-admin : {SOURCE['depot']}, commit {SOURCE['commit']}.\n"
             "Licence : AGPL-3.0-or-later, texte ci-dessous. Les composants tiers, leurs versions et leurs\n"
             "usages : THIRD_PARTY.md, à côté de ce fichier.\n\n"
             f"Composant tiers embarqué :\n  {TIERS_EMBARQUES}\n" + (arbre / "LICENSE").read_text(encoding="utf-8")]
    versions = {}
    for ligne in (arbre / "vendor" / "modules.txt").read_text(encoding="utf-8").splitlines():
        champs = ligne.split()
        if len(champs) == 3 and champs[0] == "#":
            versions[champs[1]] = champs[2]
    for module in dict.fromkeys(module_de(c, versions) for c in PERMIS["admin"] + PERMIS["admin-acme"]):
        textes = sorted(p for p in (arbre / "vendor" / module).glob("LICENSE*") if p.is_file())
        if not textes:
            raise SystemExit(f"{module} : aucune licence dans vendor/")
        blocs.append(f"{module} {versions[module]} ({textes[0].name})\n\n" + textes[0].read_text(encoding="utf-8"))
    # La licence des auteurs de Go, comme pour le webmail : prise dans vendor/ plutôt que dans la chaîne
    # du poste, qui ne la range pas toujours, pour que deux postes donnent les mêmes octets.
    blocs.append(f"Go {SOURCE['go']}, bibliothèque standard : la licence des auteurs de Go, la même que "
                 "golang.org/x/net\n\n" + (arbre / "vendor" / "golang.org" / "x" / "net" / "LICENSE").read_text(encoding="utf-8"))
    return ("\n" + "-" * 72 + "\n\n").join(blocs).encode()


class Archive:
    """data.tar en écriture : parents émis avant leur contenu, racine comprise, md5sums tenu à jour."""

    def __init__(self, tar, mtime):
        self.tar, self.mtime = tar, mtime
        self.reps, self.md5sums, self.octets = set(), {}, 0

    def _info(self, nom, type_, mode):
        ti = tarfile.TarInfo("./" + nom)
        ti.type, ti.mode, ti.mtime = type_, mode, self.mtime
        ti.uid = ti.gid = 0
        ti.uname = ti.gname = "root"
        return ti

    def repertoire(self, nom):
        nom = nom.rstrip("/")
        if nom in self.reps:
            return
        if nom:
            self.repertoire(os.path.dirname(nom))
        self.tar.addfile(self._info(nom + "/" if nom else "", tarfile.DIRTYPE, 0o755))
        self.reps.add(nom)

    def fichier(self, nom, contenu, mode):
        # Deux entrées du même nom : dpkg garderait la dernière, md5sums n'en dirait qu'une.
        if nom in self.md5sums:
            raise SystemExit(f"{nom} : deux fois dans le paquet")
        self.repertoire(os.path.dirname(nom))
        ti = self._info(nom, tarfile.REGTYPE, mode)
        ti.size = len(contenu)
        self.tar.addfile(ti, io.BytesIO(contenu))
        self.md5sums[nom] = hashlib.md5(contenu).hexdigest()
        self.octets += len(contenu)


def tar_controle(chemin, fichiers, mtime):
    with lzma.open(chemin, "wb", preset=6) as xz, tarfile.open(fileobj=xz, mode="w", format=tarfile.GNU_FORMAT) as t:
        ti = tarfile.TarInfo("./")
        ti.type, ti.mode, ti.mtime, ti.uname, ti.gname = tarfile.DIRTYPE, 0o755, mtime, "root", "root"
        t.addfile(ti)
        for nom, contenu, mode in fichiers:
            ti = tarfile.TarInfo("./" + nom)
            ti.size, ti.mode, ti.mtime, ti.uname, ti.gname = len(contenu), mode, mtime, "root", "root"
            t.addfile(ti, io.BytesIO(contenu))


def main():
    if len(sys.argv) != 3:
        raise SystemExit(__doc__)
    arbre, sortie = Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve()
    sortie.mkdir(parents=True, exist_ok=True)
    version = f"{SOURCE['version']}-{SOURCE['revision']}"

    with tempfile.TemporaryDirectory(dir=sortie) as tmp:
        tmp = Path(tmp)
        (tmp / "modules").mkdir()
        env = hors_ligne(arbre, tmp / "modules")
        controler_arbre(arbre, env)
        controler_dependances(arbre, env)
        mtime = int(os.environ.get("SOURCE_DATE_EPOCH", sortie_de(arbre, env, "git", "log", "-1", "--format=%ct")))
        empreintes = {chemin: construire_binaire(arbre, env, paquet_go, cle, tmp / Path(chemin).name)
                      for chemin, paquet_go, cle in BINAIRES}
        nomenclature = sbom(arbre, env, [tmp / Path(chemin).name for chemin, _, _ in BINAIRES], version)
        # Le cache de modules de go est en lecture seule : le rendre effaçable pour le nettoyage.
        for p in (tmp / "modules").rglob("*"):
            p.chmod(0o700 if p.is_dir() else 0o600)
        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with zstd.ZstdFile(data_zst, "w", level=15) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t:
            archive = Archive(t, mtime)
            for chemin, _, _ in BINAIRES:
                archive.fichier(chemin, (tmp / Path(chemin).name).read_bytes(), 0o755)
            racine = ICI / "racine"
            for f in sorted(p for p in racine.rglob("*") if p.is_file()):
                archive.fichier(f.relative_to(racine).as_posix(), f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
            archive.fichier(COPYRIGHT, copyright_texte(arbre), 0o644)
            archive.fichier(TIERS, (arbre / "THIRD_PARTY.md").read_bytes(), 0o644)

        hors_perimetre = [n for n in archive.md5sums if not n.startswith(PREFIXES_ADMIS)]
        if hors_perimetre:
            raise SystemExit(f"fichiers hors périmètre : {hors_perimetre[:5]}")

        controle = (ICI / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=SOURCE["mainteneur"], depot=SOURCE["depot"], commit=SOURCE["commit"],
            **{cle: empreintes[chemin] for chemin, _, cle in BINAIRES}, taille_kio=(archive.octets + 1023) // 1024 + len(archive.reps)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        fichiers = [("control", controle, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("postinst", "prerm", "postrm"):
            fichiers.append((script, (ICI / "debian" / script).read_bytes(), 0o755))
        tar_controle(control_xz, fichiers, mtime)

        paquet = sortie / f"zcs-ng-admin_{version}_amd64.deb"
        deb.assembler(paquet, control_xz, data_zst, mtime)

    (sortie / (paquet.name + ".sbom.json")).write_text(json.dumps(nomenclature, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    rapport = {
        "paquet": paquet.name,
        "sha256": deb.sha256(paquet),
        "taille": paquet.stat().st_size,
        "commit": SOURCE["commit"],
        "go": SOURCE["go"],
        "sha256_binaire": empreintes[BINAIRES[0][0]],
        "sha256_binaires": {Path(chemin).name: empreintes[chemin] for chemin, _, _ in BINAIRES},
        "fichiers": len(archive.md5sums),
        "modules": [c["name"] + "@" + c["version"] for c in nomenclature["components"]],
    }
    (sortie / (paquet.name + ".json")).write_text(json.dumps(rapport, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(rapport, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
