"""Lecture et écriture de paquets .deb sans dpkg (bibliothèque standard, Python ≥ 3.14).

Un .deb est une archive ar : debian-binary, control.tar.*, data.tar.*.
"""
import gzip
import hashlib
import io
import lzma
import os
import subprocess
from compression import zstd
from pathlib import Path

MAGIC_AR = b"!<arch>\n"


def membres_ar(chemin):
    """Itère sur (nom, position, taille) des membres de l'archive ar."""
    with open(chemin, "rb") as f:
        if f.read(8) != MAGIC_AR:
            raise ValueError(f"{chemin} : pas une archive ar")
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
    """Renvoie (nom, octets) du premier membre dont le nom commence par prefixe."""
    for nom, pos, taille in membres_ar(chemin):
        if nom.startswith(prefixe):
            with open(chemin, "rb") as f:
                f.seek(pos)
                return nom, f.read(taille)
    raise ValueError(f"{chemin} : membre {prefixe}* absent")


def decompresseur(nom, brut):
    """Objet fichier décompressé pour un membre control.tar.* ou data.tar.*."""
    flux = io.BytesIO(brut)
    if nom.endswith(".zst"):
        return zstd.ZstdFile(flux)
    if nom.endswith(".xz"):
        return lzma.LZMAFile(flux)
    if nom.endswith(".gz"):
        return gzip.GzipFile(fileobj=flux)
    if nom.endswith(".tar"):
        return flux
    raise ValueError(f"compression inconnue : {nom}")


def sha256(chemin):
    h = hashlib.sha256()
    with open(chemin, "rb") as f:
        for bloc in iter(lambda: f.read(1 << 20), b""):
            h.update(bloc)
    return h.hexdigest()


def assembler(sortie, control_tar_xz, data_tar_zst, mtime):
    """Écrit le .deb à partir des deux archives déjà compressées, au format de dpkg-deb."""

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
    """Vrai si l'arbre porte son propre .git (un arbre livré sans historique n'en a pas)."""
    return (Path(arbre) / ".git").exists()


def controler_commit(arbre, source, env=None):
    """Le commit des sources, celui de source.json (le dictionnaire `source`).

    Avec un .git : HEAD est le commit épinglé et l'arbre est propre, comme toujours. Sans .git (arbre
    livré sans historique) : le commit est celui de source.json et l'arbre n'est pas comparé au commit ;
    seules les sommes épinglées dans source.json (binaire, et pour convert les jars et le jar de
    l'extension) gardent le contenu."""
    if not avec_git(arbre):
        return source["commit"]
    commit = _git(arbre, env, "rev-parse", "HEAD")
    if commit != source["commit"]:
        raise SystemExit(f"{arbre} : commit {commit}, attendu {source['commit']} (source.json)")
    if _git(arbre, env, "status", "--porcelain"):
        raise SystemExit(f"{arbre} : arbre modifié")
    return commit


def date_sources(arbre, source, env=None):
    """La date des fichiers : le champ source_date_epoch de source.json, qui vaut le %ct du commit épinglé
    (git log -1 --format=%ct) et redonne nos octets.

    Le champ est obligatoire. Avec un .git, il doit être égal au %ct de HEAD. SOURCE_DATE_EPOCH, s'il est
    posé, doit lui être égal : toute autre valeur est refusée. Jamais de repli sur l'heure courante."""
    champ = source.get("source_date_epoch")
    if not isinstance(champ, int) or isinstance(champ, bool) or champ <= 0:
        raise SystemExit("source.json : source_date_epoch manque (entier, %ct du commit épinglé)")
    valeur = os.environ.get("SOURCE_DATE_EPOCH")
    if valeur and valeur != str(champ):
        raise SystemExit(f"SOURCE_DATE_EPOCH {valeur} diffère de source_date_epoch {champ} (source.json)")
    if avec_git(arbre):
        ct = _git(arbre, env, "log", "-1", "--format=%ct")
        if ct != str(champ):
            raise SystemExit(f"{arbre} : %ct de HEAD {ct}, source.json dit {champ} (source_date_epoch)")
    return champ
