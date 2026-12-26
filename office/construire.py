"""Builds fluid-ng-office: the /ds/ route and the webmail's OnlyOffice settings, on the mail server side.

Usage: python3 -I office/construire.py <output_directory>

The package holds only scripts and text files (racine/), plus its maintainer scripts (debian/):
Architecture: all. Modes come from the repository: executable 0755, otherwise 0644.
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
ALLOWED_PREFIXES = ("usr/lib/fluid-ng-office/", "usr/sbin/fluid-ng-office-config", "usr/share/doc/fluid-ng-office/",
                    "usr/lib/systemd/system/fluid-ng-office-etat.")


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
    """Minimal CycloneDX: our scripts and text files only, no third-party component in the package."""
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

    with tempfile.TemporaryDirectory(dir=out_dir) as tmp:
        tmp = Path(tmp)
        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with zstd.ZstdFile(data_zst, "w", level=15) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t:
            archive = Archive(t, mtime)
            root = HERE / "racine"
            for f in sorted(p for p in root.rglob("*") if p.is_file() and p.name != ".DS_Store"):
                rel = f.relative_to(root).as_posix()
                if not rel.startswith(ALLOWED_PREFIXES):
                    raise SystemExit(f"out of scope: {rel}")
                archive.add_file(rel, f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
        control = (HERE / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=PACKAGE["mainteneur"],
            taille_kio=(archive.size + 1023) // 1024 + len(archive.dirs)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        files = [("control", control, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            files.append((script, (HERE / "debian" / script).read_bytes(), 0o755))
        control_tar(control_xz, files, mtime)
        deb_path = out_dir / f"{PACKAGE['paquet']}_{version}_all.deb"
        deb.assembler(deb_path, control_xz, data_zst, mtime)

    report = {"paquet": deb_path.name, "sha256": deb.sha256(deb_path), "taille": deb_path.stat().st_size,
              "fichiers": dict(sorted(archive.md5sums.items()))}
    (out_dir / (deb_path.name + ".json")).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    (out_dir / (deb_path.name + ".sbom.json")).write_text(json.dumps(sbom(version), indent=2, ensure_ascii=False) + "\n",
                                                          encoding="utf-8")
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
