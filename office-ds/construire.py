"""Builds fluid-ng-office-ds from the official .deb of ONLYOFFICE Document Server.

Usage: python3 -I office-ds/construire.py <onlyoffice-documentserver.deb> <output_directory>

The editor's files, binaries included, are taken byte for byte. Only these change:
- their location: var/www/onlyoffice/documentserver → usr/lib/fluid-ng-office-ds/documentserver, owned by root;
- the configuration: the editor's (made world-readable, 0644), plus fluid-ng-office-ds.json (NODE_ENV) generated here, and local.json
  which points to the site settings, written by fluid-ng-office-ds-config;
- our additions (racine/) and the maintainer scripts (debian/).
Left out: the example, the editor's nginx, logrotate and sudo configuration, its systemd units.
Output: the .deb, its report (<deb>.json) and its SBOM (<deb>.sbom.json, CycloneDX), which change nothing in the .deb's
bytes.
Optional variable: SOURCE_DATE_EPOCH (date of the added entries; by default, the upstream package's).
"""
import hashlib
import io
import json
import lzma
import os
import re
import sys
import tarfile
import tempfile
from compression import zstd
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "outils"))
import deb  # noqa: E402

UPSTREAM = json.loads((HERE / "amont.json").read_text(encoding="utf-8"))
PACKAGE = "fluid-ng-office-ds"

# paths in data.tar, without "./"
DS_UPSTREAM = "var/www/onlyoffice/documentserver/"
BASE = "usr/lib/fluid-ng-office-ds/"
DS = BASE + "documentserver/"
CONF_UPSTREAM = "etc/onlyoffice/documentserver/"
CONF = DS + "server/Common/config/"
CONF_EXCLUDED = ("nginx/", "logrotate/")
DOC_UPSTREAM = "usr/share/doc/onlyoffice-documentserver/"
DOC = "usr/share/doc/fluid-ng-office-ds/"
SCRIPTS_UPSTREAM = "usr/bin/"
BINARIES = (DS + "server/DocService/docservice", DS + "server/FileConverter/converter")
ALLOWED_PREFIXES = (BASE, DOC, "usr/lib/systemd/system/fluid-ng-office-", "usr/sbin/fluid-ng-office-ds-config")
# the editor's paths → ours, in its configuration (production-linux.json)
PATH_REWRITES = (
    ("/" + DS_UPSTREAM.rstrip("/"), "/" + DS.rstrip("/")),
    ("/" + CONF_UPSTREAM.rstrip("/"), "/" + CONF.rstrip("/")),
    ("/var/lib/onlyoffice/documentserver/App_Data", "/var/lib/fluid-ng-office-ds"),
)
FORBIDDEN_LEFTOVERS = ("/var/www/onlyoffice", "/var/lib/onlyoffice", "/etc/onlyoffice", "/opt/zimbra")
# the site settings, outside the tree: secrets, authorities; written by fluid-ng-office-ds-config
LOCAL_JSON = "/etc/fluid-ng-office-ds/local.json"
# for the SBOM: the editor's lists of third parties, and the ICU libraries it ships next to the converter
THIRD_PARTY_LIST = "3rd-Party.txt"
ICU = re.compile(r"(?:^|/)lib(icu[a-z0-9]+)\.so\.([0-9]+)$")


def mode_of(name, mode):
    """The editor's configuration is 0640 root:ds in its package; here, owned by root, it must stay readable
    by docservice, which runs as fluid-ng-office-ds: 0644. It holds no secret (the default values are public,
    the site settings are in local.json, 0640). Everything else keeps its mode."""
    return 0o644 if name.startswith(CONF_UPSTREAM) and not mode & 0o111 else mode


def destination(name):
    """Fluid-NG path of an upstream file, or None if it is not taken."""
    if name.startswith(DS_UPSTREAM):
        return DS + name[len(DS_UPSTREAM):]
    if name.startswith(CONF_UPSTREAM):
        rest = name[len(CONF_UPSTREAM):]
        return None if (rest + "/").startswith(CONF_EXCLUDED) else CONF + rest
    if name.startswith(DOC_UPSTREAM):
        return DOC + name[len(DOC_UPSTREAM):]
    return None


class HashingReader:
    """Wraps a read stream to compute its md5 and sha256 on the way."""

    def __init__(self, stream):
        self.stream, self.md5, self.sha = stream, hashlib.md5(), hashlib.sha256()

    def read(self, n=-1):
        b = self.stream.read(n)
        self.md5.update(b)
        self.sha.update(b)
        return b


class Archive:
    """data.tar being written: parent directories emitted before their content, md5sums kept up to date."""

    def __init__(self, tar, mtime):
        self.tar, self.mtime = tar, mtime
        self.dirs, self.md5sums, self.sha, self.total_bytes = set(), {}, {}, 0

    def _info(self, name, type_, mode, mtime=None):
        ti = tarfile.TarInfo("./" + name)
        ti.type, ti.mode, ti.mtime = type_, mode, self.mtime if mtime is None else mtime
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

    def add_file(self, name, stream, size, mode, mtime=None):
        self.add_dir(os.path.dirname(name))
        ti = self._info(name, tarfile.REGTYPE, mode, mtime)
        ti.size = size
        reader = HashingReader(stream)
        self.tar.addfile(ti, reader)
        self.md5sums[name] = reader.md5.hexdigest()
        self.sha[name] = reader.sha.hexdigest()
        self.total_bytes += size

    def add_bytes(self, name, content, mode):
        self.add_file(name, io.BytesIO(content), len(content), mode)

    def add_link(self, name, target):
        self.add_dir(os.path.dirname(name))
        ti = self._info(name, tarfile.SYMTYPE, 0o777)
        ti.linkname = target
        self.tar.addfile(ti)


def rewrite_paths(value):
    if isinstance(value, dict):
        return {k: rewrite_paths(v) for k, v in value.items()}
    if isinstance(value, list):
        return [rewrite_paths(v) for v in value]
    if isinstance(value, str):
        for old, new in PATH_REWRITES:
            value = value.replace(old, new)
        return value
    return value


def merge(base, override):
    for k, v in override.items():
        if isinstance(v, dict) and isinstance(base.get(k), dict):
            merge(base[k], v)
        else:
            base[k] = v
    return base


def strings(value, path=""):
    if isinstance(value, dict):
        for k, v in value.items():
            yield from strings(v, f"{path}.{k}" if path else k)
    elif isinstance(value, list):
        for i, v in enumerate(value):
            yield from strings(v, f"{path}[{i}]")
    elif isinstance(value, str):
        yield path, value


def configuration(production_linux):
    """The editor's production-linux.json, paths moved, then Fluid-NG's overrides (no secret)."""
    conf = rewrite_paths(json.loads(production_linux))
    merge(conf, json.loads((HERE / "configuration" / "surcharges.json").read_text(encoding="utf-8")))
    leftovers = [(c, v) for c, v in strings(conf) if any(r in v for r in FORBIDDEN_LEFTOVERS)]
    if leftovers:
        raise SystemExit(f"{PACKAGE}.json: upstream paths not moved: {leftovers}")
    return (json.dumps(conf, indent=2, ensure_ascii=False) + "\n").encode()


def declared_third_parties(text):
    """Entries of an editor's 3rd-Party.txt: "N. Name - description", then "URL:" and "License:" lines
    (or the URL in parentheses on the first line). Numbered 1..n, or the format changed and the build stops."""
    entries = []
    for line in text.splitlines():
        line = line.strip()
        m = re.match(r"(\d+)\.\s+(.+)$", line)
        if m:
            if int(m.group(1)) != len(entries) + 1:
                raise SystemExit(f"{THIRD_PARTY_LIST}: entry {m.group(1)} after {len(entries)}, format to review")
            url = re.search(r"\((https?://[^)\s]+)\)", m.group(2))
            entries.append({"nom": m.group(2).split(" - ", 1)[0].strip(), "url": url.group(1) if url else None,
                            "licence": None})
        elif entries and line.startswith("URL:"):
            entries[-1]["url"] = line[len("URL:"):].strip()
        elif entries and line.startswith("License:"):
            entries[-1]["licence"] = line[len("License:"):].strip()
    if not entries:
        raise SystemExit(f"{THIRD_PARTY_LIST}: no entry read, format to review")
    return entries


def icu_version(name, content):
    """The full ICU version written in libicuuc ("74.2" for libicuuc.so.74): exactly one, or the build stops."""
    major = ICU.search(name).group(2).encode()
    seen = {m.group().decode() for m in re.finditer(rb"(?<![0-9.])" + major + rb"\.[0-9]+(?:\.[0-9]+)?(?![0-9.])",
                                                    content)}
    if len(seen) != 1:
        raise SystemExit(f"{name}: ICU version not found or ambiguous ({sorted(seen)})")
    return seen.pop()


def sbom(version, archive, captures):
    """Minimal CycloneDX: the editor's package (files taken byte for byte), its two binaries, the ICU it ships and
    the third parties its 3rd-Party.txt files declare, without versions (the editor gives none)."""
    def file_component(n):
        return {"type": "file", "name": n.removeprefix(DS), "hashes": [{"alg": "SHA-256", "content": archive.sha[n]}]}

    icu = sorted(n for n in captures if ICU.search(n))
    uc = [n for n in icu if ICU.search(n).group(1) == "icuuc"]
    if len(uc) != 1:
        raise SystemExit(f"libicuuc: {len(uc)} file(s) taken from the upstream package, expected 1")
    v_icu = icu_version(uc[0], captures[uc[0]])
    inner = [file_component(n) for n in BINARIES]
    inner.append({"type": "library", "name": "icu", "version": v_icu, "purl": f"pkg:generic/icu@{v_icu}",
                  "components": [file_component(n) for n in icu]})
    lists = sorted(n for n in captures if os.path.basename(n) == THIRD_PARTY_LIST)
    if not lists:
        raise SystemExit(f"no {THIRD_PARTY_LIST} in the upstream package")
    for n in lists:
        for e in declared_third_parties(captures[n].decode("utf-8-sig")):
            c = {"type": "library", "name": e["nom"]}
            if e["licence"]:
                c["licenses"] = [{"license": {"name": e["licence"]}}]
            if e["url"]:
                c["externalReferences"] = [{"type": "website", "url": e["url"]}]
            c["properties"] = [{"name": "fluid-ng:declare-dans", "value": n.removeprefix(DS)},
                               {"name": "fluid-ng:version", "value": "not given by the publisher"}]
            inner.append(c)
    upstream = {"type": "application", "name": UPSTREAM["paquet_amont"], "version": UPSTREAM["version_amont"],
                "purl": f"pkg:deb/onlyoffice/{UPSTREAM['paquet_amont']}@{UPSTREAM['version_amont']}?arch=amd64",
                "hashes": [{"alg": "SHA-256", "content": UPSTREAM["sha256"]}],
                "externalReferences": [{"type": "distribution", "url": UPSTREAM["url"]}],
                "components": inner}
    return {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
            "metadata": {"component": {"type": "application", "name": PACKAGE, "version": version}},
            "components": [upstream]}


def control_tar(path, files, mtime):
    with lzma.open(path, "wb", preset=6) as xz, tarfile.open(fileobj=xz, mode="w", format=tarfile.GNU_FORMAT) as t:
        ti = tarfile.TarInfo("./")
        ti.type, ti.mode, ti.mtime, ti.uname, ti.gname = tarfile.DIRTYPE, 0o755, mtime, "root", "root"
        t.addfile(ti)
        for name, content, mode in files:
            ti = tarfile.TarInfo("./" + name)
            ti.size, ti.mode, ti.mtime, ti.uname, ti.gname = len(content), mode, mtime, "root", "root"
            t.addfile(ti, io.BytesIO(content))


def compressor(path):
    P = zstd.CompressionParameter
    try:
        return zstd.ZstdFile(path, "w", options={P.compression_level: 15, P.nb_workers: os.cpu_count() or 1})
    except (zstd.ZstdError, ValueError):
        return zstd.ZstdFile(path, "w", level=15)


def main():
    source, out_dir = Path(sys.argv[1]), Path(sys.argv[2])
    deb.garder_place(out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)

    digest = deb.sha256(source)
    if digest != UPSTREAM["sha256"]:
        raise SystemExit(f"{source}: SHA-256 {digest}, expected {UPSTREAM['sha256']} (amont.json)")
    name_c, raw_c = deb.lire_membre(source, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(name_c, raw_c), mode="r:") as t:
        upstream_control = t.extractfile("./control").read().decode()
    fields = dict(l.split(": ", 1) for l in upstream_control.splitlines() if ": " in l and not l.startswith(" "))
    if fields.get("Version") != UPSTREAM["version_amont"] or fields.get("Package") != UPSTREAM["paquet_amont"]:
        raise SystemExit(f"unexpected upstream package: {fields.get('Package')} {fields.get('Version')}")

    # OnlyOffice's upstream, one more digit: 10.0.0.169 becomes 10.0.0.169.1, never the next upstream (the rule for
    # modules that carry the version of their upstream).
    version = UPSTREAM["version_amont"].replace("-", ".") + "." + UPSTREAM["rang"] + "-" + UPSTREAM["revision"]
    name_d, raw_d = deb.lire_membre(source, "data.tar")
    del raw_c
    kept, excluded, scripts, captures = {}, {}, {}, {}
    production_linux = None
    mtime = None

    with tempfile.TemporaryDirectory(dir=out_dir) as tmp:
        data_zst, control_xz = Path(tmp) / "data.tar.zst", Path(tmp) / "control.tar.xz"
        with compressor(data_zst) as z, tarfile.open(fileobj=z, mode="w|", format=tarfile.GNU_FORMAT) as out, \
                tarfile.open(fileobj=deb.decompresseur(name_d, raw_d), mode="r|") as upstream:
            archive = None
            for m in upstream:
                name = m.name.removeprefix("./").removeprefix("/")
                if mtime is None:
                    mtime = int(os.environ.get("SOURCE_DATE_EPOCH", m.mtime))
                    archive = Archive(out, mtime)
                    archive.add_dir(DS)
                if name.startswith(SCRIPTS_UPSTREAM) and m.isfile() and os.path.basename(name) in UPSTREAM["scripts_adaptes"]:
                    scripts[os.path.basename(name)] = hashlib.sha256(upstream.extractfile(m).read()).hexdigest()
                    continue
                dest = destination(name) if name else None
                if dest is None:
                    if not m.isdir():
                        root = "/".join(name.split("/")[:4])
                        excluded[root] = excluded.get(root, 0) + 1
                    continue
                if m.isdir():
                    archive.add_dir(dest)
                elif m.isfile():
                    if name == CONF_UPSTREAM + "production-linux.json":
                        production_linux = upstream.extractfile(m).read()
                        archive.add_bytes(dest, production_linux, mode_of(name, m.mode))
                    elif os.path.basename(name) == THIRD_PARTY_LIST or ICU.search(name):
                        # read for the SBOM, written exactly as the branch below would (same mode, same mtime)
                        captures[dest] = upstream.extractfile(m).read()
                        archive.add_file(dest, io.BytesIO(captures[dest]), m.size, mode_of(name, m.mode), m.mtime)
                    else:
                        archive.add_file(dest, upstream.extractfile(m), m.size, mode_of(name, m.mode), m.mtime)
                    kept[dest] = m.size
                else:
                    raise SystemExit(f"upstream entry of unexpected type ({m.type!r}): {name}")
            del raw_d

            # upstream scripts adapted by hand: the adaptation only holds for the checked version
            for name, expected in UPSTREAM["scripts_adaptes"].items():
                if scripts.get(name) != expected:
                    raise SystemExit(f"upstream usr/bin/{name}: SHA-256 {scripts.get(name)}, expected {expected} "
                                     f"→ review racine/{BASE}bin/{name}.sh then amont.json")
            if production_linux is None:
                raise SystemExit("production-linux.json missing from the upstream package")

            # Fluid-NG additions
            root = HERE / "racine"
            for f in sorted(p for p in root.rglob("*") if p.is_file()):
                rel = f.relative_to(root).as_posix()
                archive.add_bytes(rel, f.read_bytes(), 0o755 if os.access(f, os.X_OK) else 0o644)
            archive.add_bytes(CONF + PACKAGE + ".json", configuration(production_linux), 0o644)
            archive.add_link(CONF + "local.json", LOCAL_JSON)

        out_of_scope = [n for n in archive.md5sums if not n.startswith(ALLOWED_PREFIXES)]
        if out_of_scope:
            raise SystemExit(f"files out of scope: {out_of_scope[:5]}")

        control = (HERE / "debian" / "control.in").read_text(encoding="utf-8").format(
            version=version, mainteneur=UPSTREAM["mainteneur"], taille_kio=(archive.total_bytes + 1023) // 1024 + len(archive.dirs),
            version_amont=UPSTREAM["version_amont"], sha256_amont=UPSTREAM["sha256"]).encode()
        md5sums = "".join(f"{h}  {n}\n" for n, h in sorted(archive.md5sums.items())).encode()
        files = [("control", control, 0o644), ("md5sums", md5sums, 0o644)]
        for script in ("preinst", "postinst", "prerm", "postrm"):
            files.append((script, (HERE / "debian" / script).read_bytes(), 0o755))
        control_tar(control_xz, files, mtime)

        deb_path = out_dir / f"{PACKAGE}_{version}_amd64.deb"
        deb.assembler(deb_path, control_xz, data_zst, mtime)

    report = {
        "paquet": deb_path.name,
        "sha256": deb.sha256(deb_path),
        "taille": deb_path.stat().st_size,
        "amont": {"paquet": UPSTREAM["paquet_amont"], "version": UPSTREAM["version_amont"], "sha256": UPSTREAM["sha256"]},
        "binaires_officiels_inchanges": {n: archive.sha[n] for n in BINARIES},
        "fichiers": len(archive.md5sums),
        "fichiers_amont_repris": len(kept),
        "ecartes": dict(sorted(excluded.items())),
    }
    (out_dir / (deb_path.name + ".json")).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    bom = sbom(version, archive, captures)
    (out_dir / (deb_path.name + ".sbom.json")).write_text(json.dumps(bom, indent=2, ensure_ascii=False) + "\n",
                                                          encoding="utf-8")
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
