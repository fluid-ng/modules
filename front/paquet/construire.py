# SPDX-License-Identifier: AGPL-3.0-or-later
"""Construit fluid-ng-front, le webmail, à partir d'un arbre de fluid-ng-front.

Usage : python3 -I front/paquet/construire.py <arbre fluid-ng-front> <répertoire_sortie>

L'arbre doit être propre et au commit de source.json, et la chaîne Go celle de source.json : deux
constructions doivent donner les mêmes octets. Le binaire est comparé à sha256_binaire, puis rangé
sous usr/lib/fluid-ng-front avec racine/ et debian/. Sortie : le .deb, un rapport JSON et une SBOM.
Date des fichiers : source_date_epoch de source.json, qui vaut le %ct du commit épinglé (obligatoire ; avec
.git, égale au %ct de HEAD ; SOURCE_DATE_EPOCH, s'il est posé, doit lui être égale). Sans .git (arbre livré
sans historique), l'arbre n'est pas comparé au commit : seules les sommes de source.json gardent le
contenu. Voir outils/deb.py.

Il s'appuie sur outils/deb.py, à la racine de ce dépôt. Les modules viennent de vendor/, dans l'arbre : sans lui, rien ne se construit.
Le binaire porte le commit de source.json (-X main.commit) : c'est lui que le lien « Code source »
nomme, la construction ne gardant pas celui de git (-buildvcs=false). Il porte aussi la version de
source.json (-X main.version), que l'aide montre à l'utilisateur connecté.
"""
import hashlib
import io
import json
import lzma
import os
import re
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

BINAIRE = "usr/lib/fluid-ng-front/fluid-ng-front"
COPYRIGHT = "usr/share/doc/fluid-ng-front/copyright"
TIERS = "usr/share/doc/fluid-ng-front/THIRD_PARTY.md"
PREFIXES_ADMIS = ("usr/lib/fluid-ng-front/", "usr/sbin/fluid-ng-front-config", "usr/share/doc/fluid-ng-front/", "usr/lib/systemd/system/")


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
    deb.controler_commit(arbre, SOURCE, env)
    go = sortie_de(arbre, env, "go", "env", "GOVERSION")
    if go != SOURCE["go"]:
        raise SystemExit(f"chaîne {go}, attendue {SOURCE['go']} (source.json)")


def construire_binaire(arbre, env, sortie):
    sortie_de(arbre, env, "go", "build", "-trimpath", "-buildvcs=false", f"-ldflags=-buildid= -X main.commit={SOURCE['commit']} -X main.version={SOURCE['version']}",
              "-o", str(sortie), "./cmd/front",
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    empreinte = deb.sha256(sortie)
    if empreinte != SOURCE["sha256_binaire"]:
        raise SystemExit(f"binaire : SHA-256 {empreinte}, attendu {SOURCE['sha256_binaire']} (source.json)")
    return empreinte


def htmx_version(arbre):
    """La version de l'htmx que le binaire embarque (go:embed), lue dans le fichier même."""
    texte = (arbre / "internal/web/static/htmx.min.js").read_text(encoding="utf-8")
    trouve = re.findall(r'version:"([0-9]+\.[0-9]+\.[0-9]+)"', texte)
    if len(set(trouve)) != 1:
        raise SystemExit(f"internal/web/static/htmx.min.js : version de htmx illisible ({trouve})")
    return trouve[0]


def sbom(arbre, env, binaire, version):
    """CycloneDX minimale : les modules réellement liés dans le binaire, et l'htmx qu'il embarque."""
    composants = [{"type": "library", "name": "go", "version": SOURCE["go"].removeprefix("go"), "purl": f"pkg:golang/stdlib@{SOURCE['go']}"}]
    for ligne in sortie_de(arbre, env, "go", "version", "-m", str(binaire)).splitlines():
        champs = ligne.split()
        if len(champs) >= 3 and champs[0] == "dep":
            composants.append({"type": "library", "name": champs[1], "version": champs[2], "purl": f"pkg:golang/{champs[1]}@{champs[2]}"})
    h = htmx_version(arbre)
    composants.append({"type": "library", "name": "htmx.org", "version": h, "purl": f"pkg:npm/htmx.org@{h}"})
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": SOURCE["paquet"], "version": version}},
            "components": composants}


def copyright_texte(arbre, env):
    """L'AGPL du front, puis la licence de chaque module lié (vendor/) et celle de Go : les licences BSD
    et MIT demandent que leur texte accompagne le binaire."""
    blocs = [f"fluid-ng-front : {SOURCE['depot']}, commit {SOURCE['commit']}.\n"
             "Licence : AGPL-3.0-or-later, texte ci-dessous. Les composants tiers, leurs versions et leurs\n"
             "usages : THIRD_PARTY.md, à côté de ce fichier.\n\n" + (arbre / "LICENSE").read_text(encoding="utf-8")]
    for ligne in (arbre / "vendor" / "modules.txt").read_text(encoding="utf-8").splitlines():
        champs = ligne.split()
        if len(champs) != 3 or champs[0] != "#":
            continue
        module, version = champs[1], champs[2]
        textes = sorted(p for p in (arbre / "vendor" / module).glob("LICENSE*") if p.is_file())
        if not textes:
            raise SystemExit(f"{module} : aucune licence dans vendor/")
        blocs.append(f"{module} {version} ({textes[0].name})\n\n" + textes[0].read_text(encoding="utf-8"))
    # La licence des auteurs de Go, celle de la bibliothèque standard : prise dans vendor/ plutôt que
    # dans la chaîne du poste, qui ne la range pas toujours, pour que deux postes donnent les mêmes octets.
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
        mtime = deb.date_sources(arbre, SOURCE, env)
        empreinte = construire_binaire(arbre, env, tmp / "fluid-ng-front")
        nomenclature = sbom(arbre, env, tmp / "fluid-ng-front", version)
        # Le cache de modules de go est en lecture seule : le rendre effaçable pour le nettoyage.
        for p in (tmp / "modules").rglob("*"):
            p.chmod(0o700 if p.is_dir() else 0o600)
        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with zstd.ZstdFile(data_zst, "w", level=15) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t:
            archive = Archive(t, mtime)
            archive.fichier(BINAIRE, (tmp / "fluid-ng-front").read_bytes(), 0o755)
            racine = ICI / "racine"
            for f in sorted(p for p in racine.rglob("*") if p.is_file()):
                archive.fichier(f.relative_to(racine).as_posix(), f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
            archive.fichier(COPYRIGHT, copyright_texte(arbre, env), 0o644)
            archive.fichier(TIERS, (arbre / "THIRD_PARTY.md").read_bytes(), 0o644)

        hors_perimetre = [n for n in archive.md5sums if not n.startswith(PREFIXES_ADMIS)]
        if hors_perimetre:
            raise SystemExit(f"fichiers hors périmètre : {hors_perimetre[:5]}")

        controle = (ICI / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=SOURCE["mainteneur"], depot=SOURCE["depot"], commit=SOURCE["commit"],
            sha256_binaire=empreinte, taille_kio=(archive.octets + 1023) // 1024 + len(archive.reps)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        fichiers = [("control", controle, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            fichiers.append((script, (ICI / "debian" / script).read_bytes(), 0o755))
        tar_controle(control_xz, fichiers, mtime)

        paquet = sortie / f"fluid-ng-front_{version}_amd64.deb"
        deb.assembler(paquet, control_xz, data_zst, mtime)

    (sortie / (paquet.name + ".sbom.json")).write_text(json.dumps(nomenclature, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    rapport = {
        "paquet": paquet.name,
        "sha256": deb.sha256(paquet),
        "taille": paquet.stat().st_size,
        "commit": SOURCE["commit"],
        "go": SOURCE["go"],
        "sha256_binaire": empreinte,
        "fichiers": len(archive.md5sums),
        "modules": [c["name"] + "@" + c["version"] for c in nomenclature["components"]],
    }
    (sortie / (paquet.name + ".json")).write_text(json.dumps(rapport, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(rapport, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
