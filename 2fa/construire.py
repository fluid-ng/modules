"""Construit fluid-ng-2fa à partir d'un clone de zimbra-maldua-2fa (Maldua, BTACTIC).

Usage : python3 -I 2fa/construire.py <clone maldua> <jars> <répertoire_sortie>

<clone maldua> : un clone du dépôt de source.json ; seuls le tag et le commit épinglés en sont lus.
<jars> : notre archive zcs 10.1.21 (.tgz de source.json), ou un répertoire qui contient les jars
du classpath de source.json. Chaque jar est comparé à son empreinte.

La compilation tourne dans l'image JDK de source.json, sans réseau, sans processeur d'annotations.
Le jar est assemblé ici, entrées triées et non compressées, à date fixe : deux constructions donnent
les mêmes octets, comparés à sha256_jar. Sortie : le .deb, un rapport JSON et une SBOM.
LANCER remplace la commande de conteneur (par défaut, conteneur Apple, amd64 sous Rosetta).
SOURCE_DATE_EPOCH : par défaut, la date du commit.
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

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((HERE / "source.json").read_text(encoding="utf-8"))
NAME = SOURCE["paquet"]
JAR = f"usr/lib/{NAME}/zetatwofactorauth.jar"
DOC = f"usr/share/doc/{NAME}"
ALLOWED_PREFIXES = (f"usr/lib/{NAME}/", f"usr/sbin/{NAME}-config", f"{DOC}/")
EXTENSION_CLASS = "com.btactic.twofactorauth.TwoFactorAuthExtension"
DEFAULT_RUNNER = "container run --rm --arch amd64 --rosetta --network none --memory 2g"


def sha256_bytes(data):
    return hashlib.sha256(data).hexdigest()


def git(clone, *args, binary=False):
    out = subprocess.run(["git", "-C", str(clone), *args], check=True, capture_output=True).stdout
    return out if binary else out.decode().strip()


def check_clone(clone):
    """The pinned tag must still name the pinned commit, and the commit hold the pinned tree."""
    tag_ref = git(clone, "rev-parse", f"refs/tags/{SOURCE['tag']}")
    if tag_ref != SOURCE["objet_tag"]:
        raise SystemExit(f"tag {SOURCE['tag']} : objet {tag_ref}, attendu {SOURCE['objet_tag']} (tag déplacé ?)")
    commit = git(clone, "rev-parse", f"{SOURCE['objet_tag']}^{{commit}}")
    if commit != SOURCE["commit"]:
        raise SystemExit(f"tag {SOURCE['tag']} : commit {commit}, attendu {SOURCE['commit']}")
    tree = git(clone, "rev-parse", f"{commit}^{{tree}}")
    if tree != SOURCE["arbre"]:
        raise SystemExit(f"commit {commit} : arbre {tree}, attendu {SOURCE['arbre']}")


def source_tar(clone):
    """The corresponding source, as git archive writes it (same bytes across git versions)."""
    data = git(clone, "archive", "--format=tar", SOURCE["commit"], "--", *SOURCE["source_chemins"], binary=True)
    if sha256_bytes(data) != SOURCE["sha256_source_tar"]:
        raise SystemExit(f"source : SHA-256 {sha256_bytes(data)}, attendu {SOURCE['sha256_source_tar']}")
    return data


def prepare_sources(data, dest):
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as t:
        t.extractall(dest, filter="data")
    # git apply outside of any enclosing repository: a fresh one, removed afterwards.
    subprocess.run(["git", "init", "-q"], cwd=dest, check=True)
    patches = []
    for name, expected in sorted(SOURCE["patchs"].items()):
        path = HERE / "patches" / name
        content = path.read_bytes()
        if sha256_bytes(content) != expected:
            raise SystemExit(f"patch {name} : SHA-256 {sha256_bytes(content)}, attendu {expected} (source.json)")
        subprocess.run(["git", "apply", "--check", str(path)], cwd=dest, check=True)
        subprocess.run(["git", "apply", str(path)], cwd=dest, check=True)
        patches.append((name, content))
    shutil.rmtree(dest / ".git")
    root = dest / "extension" / "src"
    files = sorted(p.relative_to(root).as_posix() for p in root.rglob("*.java"))
    (dest / "fichiers.txt").write_text("".join(f + "\n" for f in files), encoding="utf-8")
    return patches, len(files)


def jars_from_archive(archive, wanted):
    """Reads the classpath jars from the zimbra .deb files inside our zcs archive."""
    if deb.sha256(archive) != SOURCE["classpath_origine"]["sha256"]:
        raise SystemExit(f"{archive} : ce n'est pas l'archive de source.json")
    found = {}
    packages = tuple(p + "_" for p in SOURCE["classpath_origine"]["paquets"])
    with tarfile.open(archive, mode="r:gz") as tgz, tempfile.TemporaryDirectory() as tmp:
        for member in tgz:
            base = member.name.rsplit("/", 1)[-1]
            if not (member.isfile() and base.endswith(".deb") and base.startswith(packages)):
                continue
            path = Path(tmp) / base
            path.write_bytes(tgz.extractfile(member).read())
            kind, raw = deb.lire_membre(path, "data.tar")
            with tarfile.open(fileobj=deb.decompresseur(kind, raw), mode="r|") as data:
                for entry in data:
                    jar = entry.name.rsplit("/", 1)[-1]
                    if entry.isfile() and "/opt/zimbra/lib/jars/" in entry.name and jar in wanted:
                        found[jar] = data.extractfile(entry).read()
            path.unlink()
    return found


def collect_jars(source, dest):
    wanted = SOURCE["classpath"]
    source = Path(source)
    if source.is_file():
        found = jars_from_archive(source, wanted)
    else:
        found = {j: (source / j).read_bytes() for j in wanted if (source / j).is_file()}
    missing = sorted(set(wanted) - set(found))
    if missing:
        raise SystemExit(f"jars absents : {missing}")
    for jar, expected in sorted(wanted.items()):
        if sha256_bytes(found[jar]) != expected:
            raise SystemExit(f"{jar} : SHA-256 {sha256_bytes(found[jar])}, attendu {expected} (source.json)")
        (dest / jar).write_bytes(found[jar])
    (dest / "jars.txt").write_text("".join(j + "\n" for j in sorted(wanted)), encoding="utf-8")


def compile_classes(src, jars, classes):
    runner = shlex.split(os.environ.get("LANCER", DEFAULT_RUNNER))
    cmd = runner + ["--volume", f"{src}:/w/src:ro", "--volume", f"{jars}:/w/jars:ro",
                    "--volume", f"{classes}:/w/classes", "--volume", f"{HERE}:/w/outils:ro",
                    SOURCE["jdk"]["image"], "/w/outils/compiler.sh"]
    result = subprocess.run(cmd, capture_output=True, text=True)
    if result.returncode != 0:
        raise SystemExit(f"compilation en échec :\n{result.stdout[-3000:]}\n{result.stderr[-3000:]}")
    return result.stdout.strip().splitlines()[-1]


def manifest(version):
    lines = [
        "Manifest-Version: 1.0",
        f"Created-By: {NAME} construire.py",
        "Implementation-Title: Maldua Zimbra 2FA Extension",
        f"Implementation-Version: {version}",
        f"X-fluid-ng-Source-Commit: {SOURCE['commit']}",
        f"Zimbra-Extension-Class: {EXTENSION_CLASS}",
    ]
    if any(len(l.encode()) > 72 for l in lines):
        raise SystemExit("manifeste : ligne de plus de 72 octets")
    return ("\r\n".join(lines) + "\r\n\r\n").encode()


def build_jar(classes, version, mtime):
    """Stored entries, sorted, at a fixed date: the bytes depend on the classes only."""
    date_time = time.gmtime(mtime)[:6]
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", compression=zipfile.ZIP_STORED) as z:
        def add(name, data):
            info = zipfile.ZipInfo(name, date_time)
            info.create_system = 3
            info.external_attr = 0o100644 << 16
            info.compress_type = zipfile.ZIP_STORED
            z.writestr(info, data)
        add("META-INF/MANIFEST.MF", manifest(version))
        for path in sorted(classes.rglob("*.class")):
            add(path.relative_to(classes).as_posix(), path.read_bytes())
    return buf.getvalue()


def copyright_text(src, patches):
    readme = (src / "README.md").read_text(encoding="utf-8")
    start = readme.index("### License (Extension)")
    end = readme.index("### License (Administration zimlet)")
    blocks = [
        f"{NAME} : extension de double authentification de Maldua (BTACTIC, S.C.C.L.), "
        f"{SOURCE['depot']}, tag {SOURCE['tag']}, commit {SOURCE['commit']}.\n\n"
        "Le jar ne contient que l'extension, sous GPL-2 seule (en-têtes des sources, et ci-dessous).\n"
        "Texte de la licence : /usr/share/common-licenses/GPL-2.\n"
        "La zimlet d'administration et le module QR de Maldua ne sont pas livrés par ce paquet.\n",
        "Source correspondante : " + f"{DOC}/source/zimbra-maldua-2fa-{SOURCE['commit'][:12]}.tar, "
        "et les correctifs de Fluid-NG, sous la même licence :\n"
        + "".join(f"  {DOC}/source/{name}\n" for name, _ in patches),
        "Extrait du README de Maldua :\n\n" + readme[start:end].strip() + "\n",
    ]
    return ("\n" + "-" * 72 + "\n\n").join(blocks).encode()


def sbom(version, jar_sha, patches):
    components = [{
        "type": "library", "name": "zimbra-maldua-2fa", "version": SOURCE["tag"].removeprefix("v"),
        "purl": f"pkg:github/maldua-suite/zimbra-maldua-2fa@{SOURCE['tag']}",
        "licenses": [{"license": {"id": "GPL-2.0-only"}}],
        "externalReferences": [{"type": "vcs", "url": SOURCE["depot"], "comment": SOURCE["commit"]}],
        "pedigree": {"patches": [{"type": "backport", "diff": {"url": f"patches/{n}"}} for n, _ in patches]},
    }]
    # Compile-time only: none of these is shipped, they come with zimbra 10.1.21 on the server.
    for jar, digest in sorted(SOURCE["classpath"].items()):
        components.append({"type": "library", "name": jar, "scope": "excluded",
                           "hashes": [{"alg": "SHA-256", "content": digest}]})
    components.append({"type": "application", "name": "eclipse-temurin", "version": SOURCE["jdk"]["version"],
                       "scope": "excluded", "purl": f"pkg:oci/eclipse-temurin@{SOURCE['jdk']['image'].split('@')[1]}"})
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "library", "name": NAME, "version": version,
                                       "hashes": [{"alg": "SHA-256", "content": jar_sha}]}},
            "components": components}


class Archive:
    """data.tar being written: parents before their content, root included, md5sums kept."""

    def __init__(self, tar, mtime):
        self.tar, self.mtime = tar, mtime
        self.dirs, self.md5sums, self.size = set(), {}, 0

    def _info(self, name, kind, mode):
        info = tarfile.TarInfo("./" + name)
        info.type, info.mode, info.mtime = kind, mode, self.mtime
        info.uid = info.gid = 0
        info.uname = info.gname = "root"
        return info

    def directory(self, name):
        name = name.rstrip("/")
        if name in self.dirs:
            return
        if name:
            self.directory(os.path.dirname(name))
        self.tar.addfile(self._info(name + "/" if name else "", tarfile.DIRTYPE, 0o755))
        self.dirs.add(name)

    def file(self, name, content, mode):
        self.directory(os.path.dirname(name))
        info = self._info(name, tarfile.REGTYPE, mode)
        info.size = len(content)
        self.tar.addfile(info, io.BytesIO(content))
        self.md5sums[name] = hashlib.md5(content).hexdigest()
        self.size += len(content)


def control_tar(path, files, mtime):
    with lzma.open(path, "wb", preset=6) as xz, tarfile.open(fileobj=xz, mode="w", format=tarfile.GNU_FORMAT) as t:
        info = tarfile.TarInfo("./")
        info.type, info.mode, info.mtime, info.uname, info.gname = tarfile.DIRTYPE, 0o755, mtime, "root", "root"
        t.addfile(info)
        for name, content, mode in files:
            info = tarfile.TarInfo("./" + name)
            info.size, info.mode, info.mtime, info.uname, info.gname = len(content), mode, mtime, "root", "root"
            t.addfile(info, io.BytesIO(content))


def main():
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    clone, jars_source, out = Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve(), Path(sys.argv[3]).resolve()
    out.mkdir(parents=True, exist_ok=True)
    check_clone(clone)
    version = f"{SOURCE['version']}-{SOURCE['revision']}"
    mtime = int(os.environ.get("SOURCE_DATE_EPOCH", git(clone, "log", "-1", "--format=%ct", SOURCE["commit"])))

    with tempfile.TemporaryDirectory(dir=out) as tmp:
        tmp = Path(tmp)
        src, jars, classes = tmp / "src", tmp / "jars", tmp / "classes"
        for d in (src, jars, classes):
            d.mkdir()
        tar_bytes = source_tar(clone)
        patches, sources = prepare_sources(tar_bytes, src)
        collect_jars(jars_source, jars)
        javac = compile_classes(src, jars, classes)
        jar = build_jar(classes, version, mtime)
        jar_sha = sha256_bytes(jar)
        if jar_sha != SOURCE["sha256_jar"]:
            raise SystemExit(f"jar : SHA-256 {jar_sha}, attendu {SOURCE['sha256_jar']} (source.json)")
        classes_count = sum(1 for _ in classes.rglob("*.class"))

        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with zstd.ZstdFile(data_zst, "w", level=15) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t:
            archive = Archive(t, mtime)
            archive.file(JAR, jar, 0o644)
            root = HERE / "racine"
            for f in sorted(p for p in root.rglob("*") if p.is_file()):
                archive.file(f.relative_to(root).as_posix(), f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
            archive.file(f"{DOC}/copyright", copyright_text(src, patches), 0o644)
            archive.file(f"{DOC}/source/zimbra-maldua-2fa-{SOURCE['commit'][:12]}.tar", tar_bytes, 0o644)
            for name, content in patches:
                archive.file(f"{DOC}/source/{name}", content, 0o644)

        outside = [n for n in archive.md5sums if not n.startswith(ALLOWED_PREFIXES)]
        if outside:
            raise SystemExit(f"fichiers hors périmètre : {outside[:5]}")

        control = (HERE / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=SOURCE["mainteneur"], depot=SOURCE["depot"], tag=SOURCE["tag"],
            commit=SOURCE["commit"], sha256_jar=jar_sha, coeur_minimal=SOURCE["coeur_minimal"],
            taille_kio=(archive.size + 1023) // 1024 + len(archive.dirs)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        files = [("control", control, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            files.append((script, (HERE / "debian" / script).read_bytes(), 0o755))
        control_tar(control_xz, files, mtime)

        package = out / f"{NAME}_{version}_all.deb"
        deb.assembler(package, control_xz, data_zst, mtime)

    bom = sbom(version, jar_sha, patches)
    (out / (package.name + ".sbom.json")).write_text(json.dumps(bom, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    report = {
        "paquet": package.name,
        "sha256": deb.sha256(package),
        "taille": package.stat().st_size,
        "commit": SOURCE["commit"],
        "patchs": [n for n, _ in patches],
        "javac": javac,
        "sources": sources,
        "classes": classes_count,
        "sha256_jar": jar_sha,
        "fichiers": len(archive.md5sums),
    }
    (out / (package.name + ".json")).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
