"""Reading and writing .deb packages without dpkg (standard library; zstd members want Python ≥ 3.14).

A .deb is an ar archive: debian-binary, control.tar.*, data.tar.*.
compression.zstd (Python 3.14) is imported only when a zstd member is read or written. Older Pythons read a
package through tar_membre, which falls back to dpkg-deb, as outils/depot/depot.py does.
"""
import gzip
import hashlib
import io
import lzma
import os
import subprocess
from pathlib import Path

MAGIC_AR = b"!<arch>\n"


def membres_ar(chemin):
    """Iterates over (name, offset, size) of the members of the ar archive."""
    with open(chemin, "rb") as f:
        if f.read(8) != MAGIC_AR:
            raise ValueError(f"{chemin}: not an ar archive")
        while True:
            h = f.read(60)
            if len(h) < 60:
                return
            nom = h[:16].decode().strip().rstrip("/")
            taille = int(h[48:58].decode().strip())
            pos = f.tell()
            yield nom, pos, taille
            f.seek(pos + taille + taille % 2)


def lire_membre(chemin, prefixe):
    """Returns (name, bytes) of the first member whose name starts with prefixe."""
    for nom, pos, taille in membres_ar(chemin):
        if nom.startswith(prefixe):
            with open(chemin, "rb") as f:
                f.seek(pos)
                return nom, f.read(taille)
    raise ValueError(f"{chemin}: member {prefixe}* missing")


def decompresseur(nom, brut):
    """Decompressed file object for a control.tar.* or data.tar.* member."""
    flux = io.BytesIO(brut)
    if nom.endswith(".zst"):
        from compression import zstd  # Python 3.14
        return zstd.ZstdFile(flux)
    if nom.endswith(".xz"):
        return lzma.LZMAFile(flux)
    if nom.endswith(".gz"):
        return gzip.GzipFile(fileobj=flux)
    if nom.endswith(".tar"):
        return flux
    raise ValueError(f"unknown compression: {nom}")


def zstd_present():
    """True if this Python has compression.zstd (3.14 or later)."""
    try:
        from compression import zstd  # noqa: F401
    except ImportError:
        return False
    return True


def tar_membre(chemin, prefixe):
    """Decompressed file object of the control.tar.* or data.tar.* member. A zstd member without
    compression.zstd is read through dpkg-deb (--ctrl-tarfile, --fsys-tarfile)."""
    nom, brut = lire_membre(chemin, prefixe)
    if not nom.endswith(".zst") or zstd_present():
        return decompresseur(nom, brut)
    option = {"control.tar": "--ctrl-tarfile", "data.tar": "--fsys-tarfile"}[prefixe]
    r = subprocess.run(["dpkg-deb", option, str(chemin)], capture_output=True)
    if r.returncode:
        raise ValueError(f"{chemin}: dpkg-deb {option}: {r.stderr.decode(errors='replace').strip()}")
    return io.BytesIO(r.stdout)


def sha256(chemin):
    h = hashlib.sha256()
    with open(chemin, "rb") as f:
        for bloc in iter(lambda: f.read(1 << 20), b""):
            h.update(bloc)
    return h.hexdigest()


def garder_place(dossier):
    """Refuses, before anything is written, when the disk of dossier has less than 25 Go free (GARDE_PLACE_MIN_GB):
    runs outils/garde-place.sh, which says the free space and the three biggest directories (#159)."""
    r = subprocess.run(["sh", os.path.join(os.path.dirname(os.path.abspath(__file__)), "garde-place.sh"), str(dossier)],
                       capture_output=True, text=True)
    if r.returncode:
        raise SystemExit(r.stderr.strip() or "garde-place : refus")


def assembler(sortie, control_tar_xz, data_tar_zst, mtime):
    """Writes the .deb from the two archives already compressed, in the dpkg-deb format."""

    def entete(nom, taille):
        return f"{nom:<16}{mtime:<12}{0:<6}{0:<6}{'100644':<8}{taille:<10}`\n".encode()

    with open(sortie, "wb") as out:
        out.write(MAGIC_AR)
        out.write(entete("debian-binary", 4) + b"2.0\n")
        for nom, chemin in (("control.tar.xz", control_tar_xz), ("data.tar.zst", data_tar_zst)):
            taille = os.path.getsize(chemin)
            out.write(entete(nom, taille))
            with open(chemin, "rb") as f:
                for bloc in iter(lambda: f.read(1 << 20), b""):
                    out.write(bloc)
            if taille % 2:
                out.write(b"\n")


def _git(arbre, env, *args):
    return subprocess.run(["git", *args], cwd=arbre, env=os.environ | (env or {}), check=True,
                          capture_output=True, text=True).stdout.strip()


def avec_git(arbre):
    """True if the tree has its own .git (a tree shipped without history has none)."""
    return (Path(arbre) / ".git").exists()


def controler_commit(arbre, source, env=None):
    """The commit of the sources, the one of source.json (the `source` dictionary).

    With a .git: HEAD is the pinned commit and the tree is clean, as always. Without .git (tree
    shipped without history): the commit is the one of source.json and the tree is not compared to the
    commit; only the checksums pinned in source.json (binary, and for convert the jars and the
    extension's jar) guard the content."""
    if not avec_git(arbre):
        return source["commit"]
    commit = _git(arbre, env, "rev-parse", "HEAD")
    if commit != source["commit"]:
        raise SystemExit(f"{arbre}: commit {commit}, expected {source['commit']} (source.json)")
    if _git(arbre, env, "status", "--porcelain"):
        raise SystemExit(f"{arbre}: tree modified")
    return commit


def date_sources(arbre, source, env=None):
    """The date of the files: the source_date_epoch field of source.json, equal to the %ct of the pinned
    commit (git log -1 --format=%ct), which reproduces our bytes.

    The field is required. With a .git, it must equal the %ct of HEAD. SOURCE_DATE_EPOCH, if set,
    must equal it: any other value is refused. Never a fallback to the current time."""
    champ = source.get("source_date_epoch")
    if not isinstance(champ, int) or isinstance(champ, bool) or champ <= 0:
        raise SystemExit("source.json: source_date_epoch missing (integer, %ct of the pinned commit)")
    valeur = os.environ.get("SOURCE_DATE_EPOCH")
    if valeur and valeur != str(champ):
        raise SystemExit(f"SOURCE_DATE_EPOCH {valeur} differs from source_date_epoch {champ} (source.json)")
    if avec_git(arbre):
        ct = _git(arbre, env, "log", "-1", "--format=%ct")
        if ct != str(champ):
            raise SystemExit(f"{arbre}: %ct of HEAD {ct}, source.json says {champ} (source_date_epoch)")
    return champ
