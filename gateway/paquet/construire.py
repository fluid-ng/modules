# SPDX-License-Identifier: AGPL-3.0-or-later
"""Construit fluid-ng-gateway, la passerelle MCP, à partir d'un arbre de fluid-ng-front.

Usage : python3 -I gateway/paquet/construire.py <arbre fluid-ng-front> <répertoire_sortie>

L'arbre doit être propre et au commit de source.json, et la chaîne Go celle de source.json : deux
constructions doivent donner les mêmes octets. Le binaire est comparé à sha256_binaire, puis rangé
en usr/sbin/fluid-ng-gateway avec racine/ et debian/. Sortie : le .deb, un rapport JSON et une SBOM.
Date des fichiers : source_date_epoch de source.json, qui vaut le %ct du commit épinglé (obligatoire ; avec
.git, égale au %ct de HEAD ; SOURCE_DATE_EPOCH, s'il est posé, doit lui être égale). Sans .git (arbre livré
sans historique), l'arbre n'est pas comparé au commit : seules les sommes de source.json gardent le
contenu. Voir outils/deb.py.

Il s'appuie sur outils/deb.py, à la racine de ce dépôt. Les modules viennent de vendor/, dans l'arbre : sans lui, rien ne se construit. Le binaire
porte la version du paquet (-X main.version), celle que le serveur MCP donne à ses clients.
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

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((HERE / "source.json").read_text(encoding="utf-8"))

BINARY = "usr/sbin/fluid-ng-gateway"
COPYRIGHT = "usr/share/doc/fluid-ng-gateway/copyright"
THIRD_PARTY = "usr/share/doc/fluid-ng-gateway/THIRD_PARTY.md"
ALLOWED_PREFIXES = ("usr/lib/fluid-ng-gateway/", "usr/sbin/fluid-ng-gateway", "usr/share/doc/fluid-ng-gateway/",
                    "usr/lib/systemd/system/fluid-ng-gateway.", "usr/lib/systemd/system/fluid-ng-gateway-front.socket",
                    "usr/lib/systemd/system/fluid-ng-gateway-admin.socket")


def offline(tree, cache):
    """No network (docs/fabrication.md): the host's toolchain, and the modules of vendor/. The module
    cache is empty: a module missing from vendor/ stops the build instead of being taken from the
    host's cache."""
    if not (tree / "vendor" / "modules.txt").is_file():
        raise SystemExit(f"{tree} : vendor/modules.txt absent, les modules ne viendraient pas de l'arbre")
    return {"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=vendor", "GOMODCACHE": str(cache)}


def output_of(tree, env, *command, **extra):
    environment = os.environ | env | extra
    return subprocess.run(command, cwd=tree, env=environment, check=True, capture_output=True, text=True).stdout.strip()


def check_tree(tree, env):
    deb.controler_commit(tree, SOURCE, env)
    go = output_of(tree, env, "go", "env", "GOVERSION")
    if go != SOURCE["go"]:
        raise SystemExit(f"chaîne {go}, attendue {SOURCE['go']} (source.json)")


def build_binary(tree, env, out, version):
    output_of(tree, env, "go", "build", "-trimpath", "-buildvcs=false", f"-ldflags=-buildid= -X main.version={version}",
              "-o", str(out), "./cmd/fluid-ng-gateway",
              CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    digest = deb.sha256(out)
    if digest != SOURCE["sha256_binaire"]:
        raise SystemExit(f"binaire : SHA-256 {digest}, attendu {SOURCE['sha256_binaire']} (source.json)")
    return digest


def sbom(tree, env, binary, version):
    """Minimal CycloneDX: the modules actually linked into the binary."""
    components = [{"type": "library", "name": "go", "version": SOURCE["go"].removeprefix("go"), "purl": f"pkg:golang/stdlib@{SOURCE['go']}"}]
    for line in output_of(tree, env, "go", "version", "-m", str(binary)).splitlines():
        fields = line.split()
        if len(fields) >= 3 and fields[0] == "dep":
            components.append({"type": "library", "name": fields[1], "version": fields[2], "purl": f"pkg:golang/{fields[1]}@{fields[2]}"})
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": SOURCE["paquet"], "version": version}},
            "components": components}


def linked_modules(tree, env, binary):
    """The modules go version -m names in the binary, with their versions."""
    out = {}
    for line in output_of(tree, env, "go", "version", "-m", str(binary)).splitlines():
        fields = line.split()
        if len(fields) >= 3 and fields[0] == "dep":
            out[fields[1]] = fields[2]
    return out


def copyright_text(tree, modules):
    """The gateway's AGPL, then the licence of each module linked (vendor/) and Go's: the BSD and MIT
    licences ask that their text go with the binary."""
    blocks = [f"fluid-ng-gateway : {SOURCE['depot']}, commit {SOURCE['commit']}.\n"
              "Licence : AGPL-3.0-or-later, texte ci-dessous. Les composants tiers, leurs versions et leurs\n"
              "usages : THIRD_PARTY.md, à côté de ce fichier.\n\n" + (tree / "LICENSE").read_text(encoding="utf-8")]
    for module, version in sorted(modules.items()):
        texts = sorted(p for p in (tree / "vendor" / module).glob("LICENSE*") if p.is_file())
        if not texts:
            raise SystemExit(f"{module} : aucune licence dans vendor/")
        blocks.append(f"{module} {version} ({texts[0].name})\n\n" + texts[0].read_text(encoding="utf-8"))
    # The Go authors' licence, the standard library's: taken from vendor/ rather than from the host's
    # toolchain, which does not always ship it, so that two hosts give the same bytes.
    blocks.append(f"Go {SOURCE['go']}, bibliothèque standard : la licence des auteurs de Go, la même que "
                  "golang.org/x/net\n\n" + (tree / "vendor" / "golang.org" / "x" / "net" / "LICENSE").read_text(encoding="utf-8"))
    return ("\n" + "-" * 72 + "\n\n").join(blocks).encode()


class Archive:
    """data.tar being written: parents before their content, the root included, md5sums kept up to date."""

    def __init__(self, tar, mtime):
        self.tar, self.mtime = tar, mtime
        self.dirs, self.md5sums, self.size = set(), {}, 0

    def _info(self, name, kind, mode):
        ti = tarfile.TarInfo("./" + name)
        ti.type, ti.mode, ti.mtime = kind, mode, self.mtime
        ti.uid = ti.gid = 0
        ti.uname = ti.gname = "root"
        return ti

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


def main():
    if len(sys.argv) != 3:
        raise SystemExit(__doc__)
    tree, out = Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve()
    out.mkdir(parents=True, exist_ok=True)
    version = f"{SOURCE['version']}-{SOURCE['revision']}"

    with tempfile.TemporaryDirectory(dir=out) as tmp:
        tmp = Path(tmp)
        (tmp / "modules").mkdir()
        env = offline(tree, tmp / "modules")
        check_tree(tree, env)
        mtime = deb.date_sources(tree, SOURCE, env)
        digest = build_binary(tree, env, tmp / "fluid-ng-gateway", version)
        bill = sbom(tree, env, tmp / "fluid-ng-gateway", version)
        modules = linked_modules(tree, env, tmp / "fluid-ng-gateway")
        # go's module cache is read only: made removable for the clean-up.
        for p in (tmp / "modules").rglob("*"):
            p.chmod(0o700 if p.is_dir() else 0o600)
        data_zst, control_xz = tmp / "data.tar.zst", tmp / "control.tar.xz"
        with zstd.ZstdFile(data_zst, "w", level=15) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as t:
            archive = Archive(t, mtime)
            archive.file(BINARY, (tmp / "fluid-ng-gateway").read_bytes(), 0o755)
            root = HERE / "racine"
            for f in sorted(p for p in root.rglob("*") if p.is_file()):
                archive.file(f.relative_to(root).as_posix(), f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
            archive.file(COPYRIGHT, copyright_text(tree, modules), 0o644)
            archive.file(THIRD_PARTY, (tree / "THIRD_PARTY.md").read_bytes(), 0o644)

        outside = [n for n in archive.md5sums if not n.startswith(ALLOWED_PREFIXES)]
        if outside:
            raise SystemExit(f"fichiers hors périmètre : {outside[:5]}")

        control = (HERE / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=SOURCE["mainteneur"], depot=SOURCE["depot"], commit=SOURCE["commit"],
            sha256_binaire=digest, taille_kio=(archive.size + 1023) // 1024 + len(archive.dirs)).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        files = [("control", control, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            files.append((script, (HERE / "debian" / script).read_bytes(), 0o755))
        control_tar(control_xz, files, mtime)

        package = out / f"fluid-ng-gateway_{version}_amd64.deb"
        deb.assembler(package, control_xz, data_zst, mtime)

    (out / (package.name + ".sbom.json")).write_text(json.dumps(bill, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    report = {
        "paquet": package.name,
        "sha256": deb.sha256(package),
        "taille": package.stat().st_size,
        "commit": SOURCE["commit"],
        "go": SOURCE["go"],
        "sha256_binaire": digest,
        "fichiers": len(archive.md5sums),
        "modules": [c["name"] + "@" + c["version"] for c in bill["components"]],
    }
    (out / (package.name + ".json")).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
