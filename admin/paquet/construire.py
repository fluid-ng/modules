# SPDX-License-Identifier: AGPL-3.0-or-later
"""Builds fluid-ng-admin from a fluid-ng-front tree.

Usage: python3 -I admin/paquet/construire.py <fluid-ng-front tree> <output_directory>

The tree must be clean and at the commit of source.json, and the Go toolchain that of source.json: two
builds must give the same bytes. The three binaries (the console, the Let's Encrypt agent and its
operations) are compared with their sums in source.json, then stored under usr/lib/fluid-ng-admin with racine/ and
debian/. Output: the .deb, a JSON report and an SBOM.
File date: source_date_epoch of source.json, which equals the %ct of the pinned commit (mandatory; with
.git, equal to the %ct of HEAD; SOURCE_DATE_EPOCH, if set, must equal it). Without .git (a tree delivered
without history), the tree is not compared with the commit: only the sums in source.json guard the
content. See outils/deb.py.

Like fluid-ng-eas, it relies on outils/deb.py of zcs-ng: this directory goes into paquets/ of zcs-ng.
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

# The binaries of the package: path in the package, Go package, key of their sum in source.json. sha256_binaire
# stays that of the console.
BINAIRES = (("usr/lib/fluid-ng-admin/fluid-ng-admin", "./cmd/admin", "sha256_binaire"),
            ("usr/lib/fluid-ng-admin/fluid-ng-admin-acme", "./cmd/admin-acme", "sha256_acme"),
            ("usr/lib/fluid-ng-admin/fluid-ng-admin-acme-actions", "./cmd/admin-acme-actions", "sha256_acme_actions"))
COPYRIGHT = "usr/share/doc/fluid-ng-admin/copyright"
TIERS = "usr/share/doc/fluid-ng-admin/THIRD_PARTY.md"
PREFIXES_ADMIS = ("usr/lib/fluid-ng-admin/", "usr/sbin/fluid-ng-admin-config", "usr/share/doc/fluid-ng-admin/", "usr/lib/systemd/system/")
# The only third-party component embedded in the binary (internal/console/static): see THIRD_PARTY.md.
TIERS_EMBARQUES = "htmx 2.0.11, license 0BSD (Big Sky Software): internal/console/static/htmx.min.js.\n"
MODULE = "github.com/fluid-ng/modules/front"
# What each cmd/ binary may link outside the standard library and the module: a whole module,
# or a package by its full path. A link outside the list, or a binary without a list, stops the
# build (docs/admin/paquet.md, "Construction").
# The console links x/text through internal/zimbra, which relies on internal/mail: reading the imported contact CSVs
# (encoding/charmap, encoding/unicode) and search highlighting, accents folded (unicode/norm).
# It also links three x/net packages, through internal/zimbra, to read an HTML body as sent: html,
# html/atom and html/charset. The packages only, not the module.
# The ACME agent links x/crypto for its client (acme), and x/net for the DNS messages of its public view
# (dns/dnsmessage).
# The webmail and the gateway (fluid-ng-gateway) link the same set.
# The core console (console2) links only the standard library and the module, and rsc.io/qr to draw the
# second-factor QR code (internal/qrcode, its only use): any other addition stops the build.
MODULES_FRONT = ("github.com/aymerick/douceur", "github.com/gorilla/css", "github.com/microcosm-cc/bluemonday",
                 "github.com/yuin/goldmark", "golang.org/x/net", "golang.org/x/text", "rsc.io/qr")
PERMIS = {
    # x/net/idna (RFC 5891), a package of the x/net module the console already links (html): the console's reading of links
    # and trusted senders (internal/lecture, internal/mail) reaches it. The module is the same, no new library.
    "admin": ("golang.org/x/text", "golang.org/x/net/html", "golang.org/x/net/html/atom",
              "golang.org/x/net/html/charset", "golang.org/x/net/idna"),
    "admin-acme": ("golang.org/x/crypto", "golang.org/x/net"),
    "admin-acme-actions": (),
    "console2": ("rsc.io/qr",),
    "convert": (),
    "front": MODULES_FRONT,
    "fluid-ng-gateway": MODULES_FRONT,   # the name of the cmd/ directory of the front tree
    "fluid-ng-spell": (),
    # cmd/fluid-ng-text, the text service of #145: in the front's main, not packaged in GA 154; the line only serves the check of the cut.
    "fluid-ng-text": ("github.com/aymerick/douceur", "github.com/gorilla/css", "github.com/microcosm-cc/bluemonday",
                      "golang.org/x/net", "golang.org/x/text"),
}


def hors_ligne(arbre, cache):
    """Offline (docs/fabrication.md): the workstation's toolchain, and the modules of vendor/. The module
    cache is empty: a module missing from vendor/ stops the build instead of being taken from
    the workstation's."""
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


def controler_dependances(arbre, env):
    """Each cmd/ binary links, outside the standard library and the module, only its permitted list."""
    binaires = sorted(p.name for p in (arbre / "cmd").iterdir() if p.is_dir())
    sans_liste = [b for b in binaires if b not in PERMIS]
    if sans_liste:
        raise SystemExit(f"binaries without a permitted list: {sans_liste}")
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
            raise SystemExit(f"cmd/{b} links outside its permitted list: {hors[:5]}")


def construire_binaire(arbre, env, paquet_go, cle, sortie):
    sortie_de(arbre, env, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-o", str(sortie), paquet_go,
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    empreinte = deb.sha256(sortie)
    if empreinte != SOURCE[cle]:
        raise SystemExit(f"{sortie.name}: SHA-256 {empreinte}, expected {SOURCE[cle]} ({cle}, source.json)")
    return empreinte


def sbom(arbre, env, binaires, version):
    """Minimal CycloneDX: the modules really linked in the binaries, each once."""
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
    """The vendor/ module of a PERMIS entry: the entry itself if it is a module, otherwise the longest
    module of which it is a package."""
    modules = [m for m in versions if chemin == m or chemin.startswith(m + "/")]
    if not modules:
        raise SystemExit(f"{chemin}: missing from vendor/modules.txt")
    return max(modules, key=len)


def copyright_texte(arbre):
    """The AGPL of the console and htmx, the license of each module that the console and the ACME agent link
    (PERMIS["admin"], then PERMIS["admin-acme"], each module once), then that of Go: the BSD licenses
    require their text to accompany the binary."""
    blocs = [f"fluid-ng-admin: {SOURCE['depot']}, commit {SOURCE['commit']}.\n"
             "License: AGPL-3.0-or-later, text below. The third-party components, their versions and their\n"
             "uses: THIRD_PARTY.md, next to this file.\n\n"
             f"Embedded third-party component:\n  {TIERS_EMBARQUES}\n" + (arbre / "LICENSE").read_text(encoding="utf-8")]
    versions = {}
    for ligne in (arbre / "vendor" / "modules.txt").read_text(encoding="utf-8").splitlines():
        champs = ligne.split()
        if len(champs) == 3 and champs[0] == "#":
            versions[champs[1]] = champs[2]
    for module in dict.fromkeys(module_de(c, versions) for c in PERMIS["admin"] + PERMIS["admin-acme"]):
        textes = sorted(p for p in (arbre / "vendor" / module).glob("LICENSE*") if p.is_file())
        if not textes:
            raise SystemExit(f"{module}: no license in vendor/")
        blocs.append(f"{module} {versions[module]} ({textes[0].name})\n\n" + textes[0].read_text(encoding="utf-8"))
    # The license of the Go authors, as for the webmail: taken from vendor/ rather than from the workstation's
    # toolchain, which does not always ship it, so that two workstations give the same bytes.
    blocs.append(f"Go {SOURCE['go']}, standard library: the Go authors' license, the same as "
                 "golang.org/x/net\n\n" + (arbre / "vendor" / "golang.org" / "x" / "net" / "LICENSE").read_text(encoding="utf-8"))
    return ("\n" + "-" * 72 + "\n\n").join(blocs).encode()


class Archive:
    """data.tar in write mode: parents emitted before their content, root included, md5sums kept up to date."""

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
        # Two entries of the same name: dpkg would keep the last, md5sums would only list one.
        if nom in self.md5sums:
            raise SystemExit(f"{nom}: twice in the package")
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
        controler_dependances(arbre, env)
        mtime = deb.date_sources(arbre, SOURCE, env)
        empreintes = {chemin: construire_binaire(arbre, env, paquet_go, cle, tmp / Path(chemin).name)
                      for chemin, paquet_go, cle in BINAIRES}
        nomenclature = sbom(arbre, env, [tmp / Path(chemin).name for chemin, _, _ in BINAIRES], version)
        # Go's module cache is read-only: make it deletable for the cleanup.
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
            raise SystemExit(f"files out of scope: {hors_perimetre[:5]}")

        controle = (ICI / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=SOURCE["mainteneur"], depot=SOURCE["depot"], commit=SOURCE["commit"],
            **{cle: empreintes[chemin] for chemin, _, cle in BINAIRES}, taille_kio=(archive.octets + 1023) // 1024 + len(archive.reps)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        fichiers = [("control", controle, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            fichiers.append((script, (ICI / "debian" / script).read_bytes(), 0o755))
        tar_controle(control_xz, fichiers, mtime)

        paquet = sortie / f"fluid-ng-admin_{version}_amd64.deb"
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
