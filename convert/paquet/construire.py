"""Builds fluid-ng-convert from a fluid-ng-front tree.

Usage: python3 -I convert/paquet/construire.py <fluid-ng-front tree> <jars> <output_directory>

The package carries two products, built from the same fluid-ng-front commit (source.json):
  - the Go service (cmd/convert), standard library only, compared to sha256_binaire;
  - the Java indexing extension (extension/src), compiled in the JDK image of source.json against the
    frozen classpath of zimbra 10.1.21, assembled into a reproducible jar (sorted, uncompressed
    entries, fixed date), compared to extension.sha256_jar.

<fluid-ng-front tree>: a clean clone at the commit of source.json, Go toolchain of source.json. Without .git (tree
delivered without history), the tree is not compared to the commit: only the sums of source.json (binary, jars,
extension.sha256_jar) guard the content. See outils/deb.py.
<jars>: our zcs 10.1.21 archive (the .tgz of extension.classpath_origine), or a directory that
already holds the classpath jars. Each jar is compared to its hash.

Bootstrap: if a hash of source.json is empty (the first jar, or extension.sha256_jar), the
build prints the computed hash and stops BEFORE producing the .deb - we never ship
unverified bytes. Fill in source.json, then run again.

File date: source_date_epoch of source.json (the %ct of the pinned commit; SOURCE_DATE_EPOCH, if set,
must equal it); LANCER variable: it replaces the container command
(default: podman on the forge, no network; never the workstation, rule of 07-12).
"""
import hashlib
import io
import json
import lzma
import os
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile
from compression import zstd
from pathlib import Path

ICI = Path(__file__).resolve().parent
sys.path.insert(0, str(ICI.parents[1] / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((ICI / "source.json").read_text(encoding="utf-8"))
EXT = SOURCE["extension"]

BINAIRE = "usr/lib/fluid-ng-convert/fluid-ng-convert"
JAR = f"usr/lib/fluid-ng-convert/{EXT['jar']}"
COPYRIGHT = "usr/share/doc/fluid-ng-convert/copyright"
PREFIXES_ADMIS = ("usr/lib/fluid-ng-convert/", "usr/sbin/fluid-ng-convert-config",
                  "usr/share/doc/fluid-ng-convert/", "usr/lib/systemd/system/")
LANCEUR_DEFAUT = "podman run --rm --network none --memory 2g"

# No network (docs/fabrication.md): the binary imports only the standard library, so there is no
# external module to fetch. GOPROXY=off -mod=readonly: the build is offline and
# reproducible without vendor/. A toolchain directive would stop the build.
HORS_LIGNE = {"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=readonly"}

# Empty hashes of source.json, filled in as the build goes along, for the bootstrap message.
A_REMPLIR = {}


def sha256_octets(data):
    return hashlib.sha256(data).hexdigest()


def sortie_de(arbre, *commande, binaire=False, **env):
    environnement = os.environ | HORS_LIGNE | env
    res = subprocess.run(commande, cwd=arbre, env=environnement, check=True, capture_output=True)
    return res.stdout if binaire else res.stdout.decode().strip()


def controler_arbre(arbre):
    deb.controler_commit(arbre, SOURCE)
    go = sortie_de(arbre, "go", "env", "GOVERSION")
    if go != SOURCE["go"]:
        raise SystemExit(f"toolchain {go}, expected {SOURCE['go']} (source.json)")


# ---- service Go -----------------------------------------------------------------------------

def construire_binaire(arbre, sortie):
    sortie_de(arbre, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-o", str(sortie), "./cmd/convert",
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    empreinte = deb.sha256(sortie)
    if empreinte != SOURCE["sha256_binaire"]:
        raise SystemExit(f"binary: SHA-256 {empreinte}, expected {SOURCE['sha256_binaire']} (source.json)")
    return empreinte


# ---- extension Java -------------------------------------------------------------------------

def preparer_source(arbre, dest):
    """The Java sources, as git archive writes them (same bytes from one git version to another)."""
    if deb.avec_git(arbre):
        data = sortie_de(arbre, "git", "archive", "--format=tar", SOURCE["commit"], "--", EXT["sources"], binaire=True)
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as t:
            t.extractall(dest, filter="data")
    else:
        # Tree delivered without history: the same files, copied as they are (the binary sums guard the content).
        shutil.copytree(arbre / EXT["sources"], dest / EXT["sources"], symlinks=True)
    racine = dest / EXT["sources"] / "src"
    if not racine.is_dir():
        raise SystemExit(f"extension sources missing: {EXT['sources']}/src in the commit")
    fichiers = sorted(p.relative_to(racine).as_posix() for p in racine.rglob("*.java"))
    if not fichiers:
        raise SystemExit("no .java source in the extension")
    (dest / "fichiers.txt").write_text("".join(f + "\n" for f in fichiers), encoding="utf-8")
    return len(fichiers)


def jars_depuis_archive(archive, voulus):
    """Reads the classpath jars from the zimbra .deb files of our zcs archive."""
    if deb.sha256(archive) != EXT["classpath_origine"]["sha256"]:
        raise SystemExit(f"{archive}: not the archive of source.json")
    trouves = {}
    paquets = tuple(p + "_" for p in EXT["classpath_origine"]["paquets"])
    with tarfile.open(archive, mode="r:gz") as tgz, tempfile.TemporaryDirectory() as tmp:
        for membre in tgz:
            base = membre.name.rsplit("/", 1)[-1]
            if not (membre.isfile() and base.endswith(".deb") and base.startswith(paquets)):
                continue
            chemin = Path(tmp) / base
            chemin.write_bytes(tgz.extractfile(membre).read())
            genre, brut = deb.lire_membre(chemin, "data.tar")
            with tarfile.open(fileobj=deb.decompresseur(genre, brut), mode="r|") as data:
                for entree in data:
                    jar = entree.name.rsplit("/", 1)[-1]
                    if entree.isfile() and "/opt/zimbra/lib/jars/" in entree.name and jar in voulus:
                        trouves[jar] = data.extractfile(entree).read()
            chemin.unlink()
    return trouves


def rassembler_jars(source, dest):
    voulus = EXT["classpath"]
    source = Path(source)
    if source.is_file():
        trouves = jars_depuis_archive(source, voulus)
    else:
        trouves = {j: (source / j).read_bytes() for j in voulus if (source / j).is_file()}
    manquants = sorted(set(voulus) - set(trouves))
    if manquants:
        raise SystemExit(f"jars missing: {manquants}")
    for jar, attendu in sorted(voulus.items()):
        calcule = sha256_octets(trouves[jar])
        if not attendu:
            A_REMPLIR[f"extension.classpath.{jar}"] = calcule
        elif calcule != attendu:
            raise SystemExit(f"{jar}: SHA-256 {calcule}, expected {attendu} (source.json)")
        (dest / jar).write_bytes(trouves[jar])
    (dest / "jars.txt").write_text("".join(j + "\n" for j in sorted(voulus)), encoding="utf-8")


def compiler_classes(src, jars, classes):
    lanceur = shlex.split(os.environ.get("LANCER", LANCEUR_DEFAUT))
    cmd = lanceur + ["--volume", f"{src}:/w/src:ro", "--volume", f"{jars}:/w/jars:ro",
                     "--volume", f"{classes}:/w/classes", "--volume", f"{ICI}:/w/outils:ro",
                     EXT["jdk"]["image"], "/w/outils/compiler.sh"]
    res = subprocess.run(cmd, capture_output=True, text=True)
    if res.returncode != 0:
        raise SystemExit(f"compilation failed:\n{res.stdout[-3000:]}\n{res.stderr[-3000:]}")
    return res.stdout.strip().splitlines()[-1]


def manifeste(version):
    lignes = [
        "Manifest-Version: 1.0",
        "Created-By: fluid-ng-convert construire.py",
        "Implementation-Title: fluid-ng-convert MIME indexing extension",
        f"Implementation-Version: {version}",
        f"X-fluid-ng-Source-Commit: {SOURCE['commit']}",
        f"Zimbra-Extension-Class: {EXT['classe']}",
    ]
    if any(len(l.encode()) > 72 for l in lignes):
        raise SystemExit("manifest: line longer than 72 bytes")
    return ("\r\n".join(lignes) + "\r\n\r\n").encode()


def construire_jar(classes, version, mtime):
    """Uncompressed, sorted entries with a fixed date: the bytes depend only on the classes."""
    date_time = time.gmtime(mtime)[:6]
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", compression=zipfile.ZIP_STORED) as z:
        def ajouter(nom, data):
            info = zipfile.ZipInfo(nom, date_time)
            info.create_system = 3
            info.external_attr = 0o100644 << 16
            info.compress_type = zipfile.ZIP_STORED
            z.writestr(info, data)
        ajouter("META-INF/MANIFEST.MF", manifeste(version))
        for chemin in sorted(classes.rglob("*.class")):
            ajouter(chemin.relative_to(classes).as_posix(), chemin.read_bytes())
    data = buf.getvalue()
    empreinte = sha256_octets(data)
    if not EXT["sha256_jar"]:
        A_REMPLIR["extension.sha256_jar"] = empreinte
    elif empreinte != EXT["sha256_jar"]:
        raise SystemExit(f"jar: SHA-256 {empreinte}, expected {EXT['sha256_jar']} (source.json)")
    return data, empreinte


# ---- bill of materials and rights -----------------------------------------------------------------

def sbom(arbre, binaire, version, jar_sha):
    """Minimal CycloneDX: the service (Go stdlib linked) and the extension; the classpath is excluded (not shipped)."""
    composants = [{"type": "library", "name": "go", "version": SOURCE["go"].removeprefix("go"), "purl": f"pkg:golang/stdlib@{SOURCE['go']}"}]
    for ligne in sortie_de(arbre, "go", "version", "-m", str(binaire)).splitlines():
        champs = ligne.split()
        if len(champs) >= 3 and champs[0] == "dep":
            composants.append({"type": "library", "name": champs[1], "version": champs[2], "purl": f"pkg:golang/{champs[1]}@{champs[2]}"})
    composants.append({"type": "library", "name": EXT["jar"], "version": version,
                       "hashes": [{"alg": "SHA-256", "content": jar_sha}]})
    # Classpath and JDK: at compile time only, nothing of them is embedded (zimbra 10.1.21 provides them).
    for jar, digest in sorted(EXT["classpath"].items()):
        composants.append({"type": "library", "name": jar, "scope": "excluded",
                           "hashes": [{"alg": "SHA-256", "content": digest}] if digest else []})
    composants.append({"type": "application", "name": "eclipse-temurin", "version": EXT["jdk"]["version"],
                       "scope": "excluded", "purl": f"pkg:oci/eclipse-temurin@{EXT['jdk']['image'].split('@')[1]}"})
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": SOURCE["paquet"], "version": version}},
            "components": composants}


def copyright_texte():
    return (f"fluid-ng-convert: {SOURCE['depot']}, commit {SOURCE['commit']}.\n\n"
            "Original code (Eyona, Fluid-NG), under AGPL-3.0-or-later; corresponding source: the repository\n"
            f"above at the commit given. Text: /usr/share/common-licenses/AGPL-3.\n\n"
            "Service (Go): the binary links only Go's standard library; no third-party\n"
            "component is embedded in it. When running, it calls LibreOffice and pdftotext, provided by the\n"
            "Ubuntu packages (libreoffice-*, poppler-utils, poppler-data), not redistributed here.\n\n"
            "Extension (Java): the jar contains only our classes; it is compiled against the\n"
            "zimbra 10.1.21 jars (zimbrastore, zimbracommon, lucene-core, activation), which are not\n"
            "embedded and stay provided by the server.\n").encode()


# ---- assembling the .deb ---------------------------------------------------------------------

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
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    arbre, jars_source, sortie = (Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve(), Path(sys.argv[3]).resolve())
    deb.garder_place(sortie)
    sortie.mkdir(parents=True, exist_ok=True)
    controler_arbre(arbre)
    version = f"{SOURCE['version']}-{SOURCE['revision']}"
    mtime = deb.date_sources(arbre, SOURCE)

    with tempfile.TemporaryDirectory(dir=sortie) as tmp:
        tmp = Path(tmp)
        src, jars, classes = tmp / "src", tmp / "jars", tmp / "classes"
        for d in (src, jars, classes):
            d.mkdir()

        empreinte = construire_binaire(arbre, tmp / "fluid-ng-convert")
        sources = preparer_source(arbre, src)
        rassembler_jars(jars_source, jars)
        javac = compiler_classes(src, jars, classes)
        jar, jar_sha = construire_jar(classes, version, mtime)
        classes_n = sum(1 for _ in classes.rglob("*.class"))

        if A_REMPLIR:
            lignes = "\n".join(f"  {clef}: {val}" for clef, val in sorted(A_REMPLIR.items()))
            raise SystemExit("bootstrap: hashes to copy into source.json, then run again:\n"
                             + lignes + "\n(the .deb is not produced while a hash is empty)")

        nomenclature = sbom(arbre, tmp / "fluid-ng-convert", version, jar_sha)
        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with zstd.ZstdFile(data_zst, "w", level=15) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t:
            archive = Archive(t, mtime)
            archive.fichier(BINAIRE, (tmp / "fluid-ng-convert").read_bytes(), 0o755)
            archive.fichier(JAR, jar, 0o644)
            racine = ICI / "racine"
            for f in sorted(p for p in racine.rglob("*") if p.is_file()):
                archive.fichier(f.relative_to(racine).as_posix(), f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
            archive.fichier(COPYRIGHT, copyright_texte(), 0o644)

        hors_perimetre = [n for n in archive.md5sums if not n.startswith(PREFIXES_ADMIS)]
        if hors_perimetre:
            raise SystemExit(f"files outside the allowed paths: {hors_perimetre[:5]}")

        controle = (ICI / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=SOURCE["mainteneur"], depot=SOURCE["depot"], commit=SOURCE["commit"],
            sha256_binaire=empreinte, sha256_jar=jar_sha,
            taille_kio=(archive.octets + 1023) // 1024 + len(archive.reps)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        fichiers = [("control", controle, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            fichiers.append((script, (ICI / "debian" / script).read_bytes(), 0o755))
        tar_controle(control_xz, fichiers, mtime)

        paquet = sortie / f"fluid-ng-convert_{version}_amd64.deb"
        deb.assembler(paquet, control_xz, data_zst, mtime)

    (sortie / (paquet.name + ".sbom.json")).write_text(json.dumps(nomenclature, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    rapport = {
        "paquet": paquet.name,
        "sha256": deb.sha256(paquet),
        "taille": paquet.stat().st_size,
        "commit": SOURCE["commit"],
        "go": SOURCE["go"],
        "sha256_binaire": empreinte,
        "javac": javac,
        "sources": sources,
        "classes": classes_n,
        "sha256_jar": jar_sha,
        "fichiers": len(archive.md5sums),
        "modules": [c["name"] + "@" + c.get("version", "") for c in nomenclature["components"]],
    }
    (sortie / (paquet.name + ".json")).write_text(json.dumps(rapport, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(rapport, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
