# SPDX-License-Identifier: AGPL-3.0-or-later
"""Builds fluid-ng-front, the webmail, from a fluid-ng-front tree.

Usage: python3 -I front/paquet/construire.py <fluid-ng-front tree> <output_directory>

The tree must be clean and at the commit of source.json, and the Go toolchain that of source.json: two
builds must give the same bytes. The binary is compared to sha256_binaire, then placed
under usr/lib/fluid-ng-front with racine/ and debian/. Output: the .deb, a JSON report and an SBOM.
Date of the files: source_date_epoch of source.json, which is the %ct of the pinned commit (mandatory; with
.git, equal to the %ct of HEAD; SOURCE_DATE_EPOCH, if set, must be equal to it). Without .git (tree delivered
without history), the tree is not compared to the commit: only the sums of source.json guard the
content. See outils/deb.py.

Like fluid-ng-eas and fluid-ng-admin, it relies on outils/deb.py of zcs-ng: this directory goes in
paquets/ of zcs-ng. The modules come from vendor/, in the tree: without it, nothing builds.
The binary carries the commit of source.json (-X main.commit): it is the one the "Code source" link
names, the build not keeping git's (-buildvcs=false). It also carries the version of
source.json (-X main.version), which the help shows to the signed-in user.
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
    """Without network (docs/fabrication.md): the machine's toolchain, and the modules of vendor/. The module
    cache is empty: a module missing from vendor/ stops the build instead of being taken from
    the machine's."""
    if not (arbre / "vendor" / "modules.txt").is_file():
        raise SystemExit(f"{arbre}: vendor/modules.txt missing, the modules would not come from the tree")
    return {"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=vendor", "GOMODCACHE": str(cache)}


def sortie_de(arbre, env, *commande, **plus):
    environnement = os.environ | env | plus
    return subprocess.run(commande, cwd=arbre, env=environnement, check=True, capture_output=True, text=True).stdout.strip()


def controler_arbre(arbre, env):
    deb.controler_commit(arbre, SOURCE, env)
    go = sortie_de(arbre, env, "go", "env", "GOVERSION")
    if go != SOURCE["go"]:
        raise SystemExit(f"toolchain {go}, expected {SOURCE['go']} (source.json)")


def construire_binaire(arbre, env, sortie):
    sortie_de(arbre, env, "go", "build", "-trimpath", "-buildvcs=false", f"-ldflags=-buildid= -X main.commit={SOURCE['commit']} -X main.version={SOURCE['version']}",
              "-o", str(sortie), "./cmd/front",
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    empreinte = deb.sha256(sortie)
    if empreinte != SOURCE["sha256_binaire"]:
        raise SystemExit(f"binary: SHA-256 {empreinte}, expected {SOURCE['sha256_binaire']} (source.json)")
    return empreinte


def htmx_version(arbre):
    """The version of htmx the binary embeds (go:embed), read in the file itself."""
    texte = (arbre / "internal/web/static/htmx.min.js").read_text(encoding="utf-8")
    trouve = re.findall(r'version:"([0-9]+\.[0-9]+\.[0-9]+)"', texte)
    if len(set(trouve)) != 1:
        raise SystemExit(f"internal/web/static/htmx.min.js: htmx version unreadable ({trouve})")
    return trouve[0]


def sbom(arbre, env, binaire, version):
    """Minimal CycloneDX: the modules actually linked into the binary, and the htmx it embeds."""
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
    """The front's AGPL, then the license of each linked module (vendor/) and Go's: the BSD
    and MIT licenses require their text to accompany the binary."""
    blocs = [f"fluid-ng-front: {SOURCE['depot']}, commit {SOURCE['commit']}.\n"
             "License: AGPL-3.0-or-later, text below. The third-party components, their versions and their\n"
             "uses: THIRD_PARTY.md, next to this file.\n\n" + (arbre / "LICENSE").read_text(encoding="utf-8")]
    for ligne in (arbre / "vendor" / "modules.txt").read_text(encoding="utf-8").splitlines():
        champs = ligne.split()
        if len(champs) != 3 or champs[0] != "#":
            continue
        module, version = champs[1], champs[2]
        textes = sorted(p for p in (arbre / "vendor" / module).glob("LICENSE*") if p.is_file())
        if not textes:
            raise SystemExit(f"{module}: no license in vendor/")
        blocs.append(f"{module} {version} ({textes[0].name})\n\n" + textes[0].read_text(encoding="utf-8"))
    # The Go authors' license, the standard library's: taken from vendor/ rather than from
    # the machine's toolchain, which does not always ship it, so that two machines give the same bytes.
    blocs.append(f"Go {SOURCE['go']}, standard library: the Go authors' license, the same as "
                 "golang.org/x/net\n\n" + (arbre / "vendor" / "golang.org" / "x" / "net" / "LICENSE").read_text(encoding="utf-8"))
    return ("\n" + "-" * 72 + "\n\n").join(blocs).encode()


class Archive:
    """data.tar being written: parents emitted before their content, root included, md5sums kept up to date."""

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
    deb.garder_place(sortie)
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
        # Go's module cache is read-only: make it erasable for the cleanup.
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
            raise SystemExit(f"files out of scope: {hors_perimetre[:5]}")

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
