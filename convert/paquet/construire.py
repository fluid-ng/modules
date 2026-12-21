"""Construit fluid-ng-convert à partir d'un arbre de fluid-ng-front.

Usage : python3 -I convert/paquet/construire.py <arbre fluid-ng-front> <jars> <répertoire_sortie>

Le paquet porte deux produits, bâtis depuis le même commit de fluid-ng-front (source.json) :
  - le service Go (cmd/convert), bibliothèque standard seule, comparé à sha256_binaire ;
  - l'extension Java d'indexation (extension/src), compilée dans l'image JDK de source.json contre le
    classpath figé de zimbra 10.1.21, assemblée en jar reproductible (entrées triées, non compressées,
    date fixe), comparée à extension.sha256_jar.

<arbre fluid-ng-front> : un clone propre au commit de source.json, chaîne Go de source.json. Sans .git (arbre
livré sans historique), l'arbre n'est pas comparé au commit : seules les sommes de source.json (binaire, jars,
extension.sha256_jar) gardent le contenu. Voir outils/deb.py.
<jars> : notre archive zcs 10.1.21 (le .tgz de extension.classpath_origine), ou un répertoire qui
contient déjà les jars du classpath. Chaque jar est comparé à son empreinte.

Amorce : si une empreinte de source.json est vide (le premier jar, ou extension.sha256_jar), la
construction imprime l'empreinte calculée et s'arrête AVANT de produire le .deb — on ne livre jamais
d'octets non vérifiés. Remplir source.json, puis relancer.

Date des fichiers : source_date_epoch de source.json (le %ct du commit épinglé ; SOURCE_DATE_EPOCH, s'il est posé,
doit lui être égale) ; variable LANCER : elle remplace la commande de
conteneur (par défaut, conteneur Apple, amd64 sous Rosetta, sans réseau).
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
LANCEUR_DEFAUT = "container run --rm --arch amd64 --rosetta --network none --memory 2g"

# Sans réseau (docs/fabrication.md) : le binaire n'importe que la bibliothèque standard, donc aucun
# module externe à récupérer. GOPROXY=off -mod=readonly : la construction est hors ligne et
# reproductible sans vendor/. Une directive toolchain arrêterait la construction.
HORS_LIGNE = {"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=readonly"}

# Empreintes vides de source.json, remplies au fil de la construction pour le message d'amorce.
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
        raise SystemExit(f"chaîne {go}, attendue {SOURCE['go']} (source.json)")


# ---- service Go -----------------------------------------------------------------------------

def construire_binaire(arbre, sortie):
    sortie_de(arbre, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-o", str(sortie), "./cmd/convert",
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    empreinte = deb.sha256(sortie)
    if empreinte != SOURCE["sha256_binaire"]:
        raise SystemExit(f"binaire : SHA-256 {empreinte}, attendu {SOURCE['sha256_binaire']} (source.json)")
    return empreinte


# ---- extension Java -------------------------------------------------------------------------

def preparer_source(arbre, dest):
    """Les sources Java, telles que git archive les écrit (mêmes octets d'une version de git à l'autre)."""
    if deb.avec_git(arbre):
        data = sortie_de(arbre, "git", "archive", "--format=tar", SOURCE["commit"], "--", EXT["sources"], binaire=True)
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as t:
            t.extractall(dest, filter="data")
    else:
        # Arbre livré sans historique : les mêmes fichiers, copiés tels quels (les sommes du binaire gardent le contenu).
        shutil.copytree(arbre / EXT["sources"], dest / EXT["sources"], symlinks=True)
    racine = dest / EXT["sources"] / "src"
    if not racine.is_dir():
        raise SystemExit(f"sources de l'extension absentes : {EXT['sources']}/src dans le commit")
    fichiers = sorted(p.relative_to(racine).as_posix() for p in racine.rglob("*.java"))
    if not fichiers:
        raise SystemExit("aucune source .java dans l'extension")
    (dest / "fichiers.txt").write_text("".join(f + "\n" for f in fichiers), encoding="utf-8")
    return len(fichiers)


def jars_depuis_archive(archive, voulus):
    """Lit les jars du classpath dans les .deb zimbra de notre archive zcs."""
    if deb.sha256(archive) != EXT["classpath_origine"]["sha256"]:
        raise SystemExit(f"{archive} : ce n'est pas l'archive de source.json")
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
        raise SystemExit(f"jars absents : {manquants}")
    for jar, attendu in sorted(voulus.items()):
        calcule = sha256_octets(trouves[jar])
        if not attendu:
            A_REMPLIR[f"extension.classpath.{jar}"] = calcule
        elif calcule != attendu:
            raise SystemExit(f"{jar} : SHA-256 {calcule}, attendu {attendu} (source.json)")
        (dest / jar).write_bytes(trouves[jar])
    (dest / "jars.txt").write_text("".join(j + "\n" for j in sorted(voulus)), encoding="utf-8")


def compiler_classes(src, jars, classes):
    lanceur = shlex.split(os.environ.get("LANCER", LANCEUR_DEFAUT))
    cmd = lanceur + ["--volume", f"{src}:/w/src:ro", "--volume", f"{jars}:/w/jars:ro",
                     "--volume", f"{classes}:/w/classes", "--volume", f"{ICI}:/w/outils:ro",
                     EXT["jdk"]["image"], "/w/outils/compiler.sh"]
    res = subprocess.run(cmd, capture_output=True, text=True)
    if res.returncode != 0:
        raise SystemExit(f"compilation en échec :\n{res.stdout[-3000:]}\n{res.stderr[-3000:]}")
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
        raise SystemExit("manifeste : ligne de plus de 72 octets")
    return ("\r\n".join(lignes) + "\r\n\r\n").encode()


def construire_jar(classes, version, mtime):
    """Entrées non compressées, triées, à date fixe : les octets ne dépendent que des classes."""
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
        raise SystemExit(f"jar : SHA-256 {empreinte}, attendu {EXT['sha256_jar']} (source.json)")
    return data, empreinte


# ---- nomenclature et droits -----------------------------------------------------------------

def sbom(arbre, binaire, version, jar_sha):
    """CycloneDX minimale : le service (stdlib Go liée) et l'extension ; le classpath est exclu (non livré)."""
    composants = [{"type": "library", "name": "go", "version": SOURCE["go"].removeprefix("go"), "purl": f"pkg:golang/stdlib@{SOURCE['go']}"}]
    for ligne in sortie_de(arbre, "go", "version", "-m", str(binaire)).splitlines():
        champs = ligne.split()
        if len(champs) >= 3 and champs[0] == "dep":
            composants.append({"type": "library", "name": champs[1], "version": champs[2], "purl": f"pkg:golang/{champs[1]}@{champs[2]}"})
    composants.append({"type": "library", "name": EXT["jar"], "version": version,
                       "hashes": [{"alg": "SHA-256", "content": jar_sha}]})
    # Classpath et JDK : à la compilation seulement, rien n'en est embarqué (zimbra 10.1.21 les fournit).
    for jar, digest in sorted(EXT["classpath"].items()):
        composants.append({"type": "library", "name": jar, "scope": "excluded",
                           "hashes": [{"alg": "SHA-256", "content": digest}] if digest else []})
    composants.append({"type": "application", "name": "eclipse-temurin", "version": EXT["jdk"]["version"],
                       "scope": "excluded", "purl": f"pkg:oci/eclipse-temurin@{EXT['jdk']['image'].split('@')[1]}"})
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": SOURCE["paquet"], "version": version}},
            "components": composants}


def copyright_texte():
    return (f"fluid-ng-convert : {SOURCE['depot']}, commit {SOURCE['commit']}.\n\n"
            "Code original (Eyona, Fluid-NG), sous AGPL-3.0-or-later ; source correspondante : le dépôt\n"
            f"ci-dessus au commit indiqué. Texte : /usr/share/common-licenses/AGPL-3.\n\n"
            "Service (Go) : le binaire ne lie que la bibliothèque standard de Go ; aucun composant\n"
            "tiers n'y est embarqué. En marche, il appelle LibreOffice et pdftotext, fournis par les\n"
            "paquets Ubuntu (libreoffice-*, poppler-utils, poppler-data), non redistribués ici.\n\n"
            "Extension (Java) : le jar ne contient que nos classes ; il se compile contre les jars de\n"
            "zimbra 10.1.21 (zimbrastore, zimbracommon, lucene-core, activation), qui ne sont pas\n"
            "embarqués et restent fournis par le serveur.\n").encode()


# ---- assemblage du .deb ---------------------------------------------------------------------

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
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    arbre, jars_source, sortie = (Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve(), Path(sys.argv[3]).resolve())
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
            lignes = "\n".join(f"  {clef} : {val}" for clef, val in sorted(A_REMPLIR.items()))
            raise SystemExit("amorce : empreintes à reporter dans source.json, puis relancer :\n"
                             + lignes + "\n(le .deb n'est pas produit tant qu'une empreinte est vide)")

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
            raise SystemExit(f"fichiers hors périmètre : {hors_perimetre[:5]}")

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
