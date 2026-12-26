"""Builds fluid-ng-migrer: the script that moves a server from its zcs-ng-* names to its fluid-ng-* names.

Usage: python3 -I migrer/construire.py <output directory>

The package holds the script, /usr/lib/fluid-ng/fluid-ng-migrer (0755), and its copyright (the AGPL, from the
repository's LICENSE), nothing else. Architecture: all, no dependency and no maintainer script: each fluid-ng-*
package pre-depends on it and calls it from its own scripts.
The script's source is here (racine/), as zcs-ng-office's: paquet.json, not source.json, which names a commit of
another repository.
Two builds give the same bytes (date from paquet.json, or SOURCE_DATE_EPOCH).
Output: the .deb, its report (<deb>.json) and its SBOM (<deb>.sbom.json, CycloneDX, no third-party component).
Python 3.14 or later (compression.zstd), standard library only.
"""
import calendar
import hashlib
import io
import json
import lzma
import os
import sys
import tarfile
import tempfile
import time
from compression import zstd
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "outils"))
import deb  # noqa: E402

PACKAGE = json.loads((HERE / "paquet.json").read_text(encoding="utf-8"))
SCRIPT = "usr/lib/fluid-ng/fluid-ng-migrer"
TABLE = "usr/lib/fluid-ng/noms-internes.tsv"
COPYRIGHT = "usr/share/doc/fluid-ng-migrer/copyright"


def copyright_text():
    """The script's licence, its text from the repository's LICENSE; no third-party component."""
    return ("fluid-ng-migrer: the script that moves a server from its zcs-ng-* names to its fluid-ng-* names,\n"
            "and back.\n"
            "License: AGPL-3.0-or-later, text below. No third-party component.\n\n"
            + (HERE.parent / "LICENSE").read_text(encoding="utf-8")).encode()


class Archive:
    """data.tar being written: parents emitted before their content, root included, md5sums kept up to date."""

    def __init__(self, tar, mtime):
        self.tar, self.mtime = tar, mtime
        self.dirs, self.md5sums, self.size = set(), {}, 0

    def _info(self, name, type_, mode):
        ti = tarfile.TarInfo("./" + name)
        ti.type, ti.mode, ti.mtime = type_, mode, self.mtime
        ti.uid = ti.gid = 0
        ti.uname = ti.gname = "root"
        return ti

    def add_dir(self, name):
        name = name.rstrip("/")
        if name in self.dirs:
            return
        if name:
            self.add_dir(os.path.dirname(name))
        self.tar.addfile(self._info(name + "/" if name else "", tarfile.DIRTYPE, 0o755))
        self.dirs.add(name)

    def add_file(self, name, content, mode):
        self.add_dir(os.path.dirname(name))
        ti = self._info(name, tarfile.REGTYPE, mode)
        ti.size = len(content)
        self.tar.addfile(ti, io.BytesIO(content))
        self.md5sums[name] = hashlib.md5(content).hexdigest()
        self.size += len(content)


def control_tar(path, files, mtime):
    with lzma.open(path, "wb", preset=6) as xz, tarfile.open(fileobj=xz, mode="w", format=tarfile.GNU_FORMAT) as t:
        ti = tarfile.TarInfo("./")
        ti.type, ti.mode, ti.mtime, ti.uname, ti.gname = tarfile.DIRTYPE, 0o755, mtime, "root", "root"
        t.addfile(ti)
        for name, content, mode in files:
            ti = tarfile.TarInfo("./" + name)
            ti.size, ti.mode, ti.mtime, ti.uname, ti.gname = len(content), mode, mtime, "root", "root"
            t.addfile(ti, io.BytesIO(content))


def sbom(version):
    """Minimal CycloneDX: our script only, no third-party component in the package."""
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": PACKAGE["paquet"], "version": version}},
            "components": []}


def main():
    if len(sys.argv) != 2:
        raise SystemExit(__doc__.split("\n\n")[1])
    out_dir = Path(sys.argv[1]).resolve()
    deb.garder_place(out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    version = f"{PACKAGE['version']}-{PACKAGE['revision']}"
    mtime = int(os.environ.get("SOURCE_DATE_EPOCH") or calendar.timegm(time.strptime(PACKAGE["date"], "%Y-%m-%d")))

    root = HERE / "racine"
    found = sorted(p.relative_to(root).as_posix() for p in root.rglob("*") if p.is_file() and p.name != ".DS_Store")
    if found != sorted([SCRIPT, TABLE]):
        raise SystemExit(f"racine/ must hold {SCRIPT} and {TABLE} only; found {found}")
    script = root / SCRIPT
    if not os.access(script, os.X_OK):
        raise SystemExit(f"{SCRIPT} is not executable in the repository")

    with tempfile.TemporaryDirectory(dir=out_dir) as tmp:
        tmp = Path(tmp)
        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with (zstd.ZstdFile(data_zst, "w", level=15) as z,
              tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t):
            archive = Archive(t, mtime)
            archive.add_file(SCRIPT, script.read_bytes(), 0o755)
            archive.add_file(TABLE, (root / TABLE).read_bytes(), 0o644)
            archive.add_file(COPYRIGHT, copyright_text(), 0o644)
        control = (HERE / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=PACKAGE["mainteneur"],
            taille_kio=(archive.size + 1023) // 1024 + len(archive.dirs)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        control_tar(control_xz, [("control", control, 0o644), ("md5sums", md5sums, 0o644)], mtime)
        deb_path = out_dir / f"{PACKAGE['paquet']}_{version}_all.deb"
        deb.assembler(deb_path, control_xz, data_zst, mtime)

    report = {"paquet": deb_path.name, "sha256": deb.sha256(deb_path), "taille": deb_path.stat().st_size,
              "fichiers": dict(sorted(archive.md5sums.items()))}
    (out_dir / (deb_path.name + ".json")).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n",
                                                     encoding="utf-8")
    (out_dir / (deb_path.name + ".sbom.json")).write_text(json.dumps(sbom(version), indent=2, ensure_ascii=False)
                                                          + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
