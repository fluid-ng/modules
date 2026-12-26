"""Checks a built fluid-ng-migrer, independently of the builder.

Usage: python3 -I migrer/verifier.py <fluid-ng-migrer.deb>

Checks:
- control: fluid-ng-migrer, Architecture: all, Multi-Arch: foreign, and no relation to another package (Depends,
  Pre-Depends, Breaks, Replaces…): every fluid-ng-* pre-depends on it, it depends on nothing;
- control.tar holds control and md5sums only: no maintainer script, no conffile, no trigger;
- data: the script /usr/lib/fluid-ng/fluid-ng-migrer, its copyright and their parents, nothing else; root:root,
  parents before children, directories 0755, the script 0755, the copyright 0644 and holding the AGPL; md5sums
  matches the content;
- the script: #!/bin/sh, its SPDX line, no carriage return; sh -n and dash -n, if those tools are present.
"""
import hashlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "outils"))
import deb  # noqa: E402

SCRIPT = "usr/lib/fluid-ng/fluid-ng-migrer"
TABLE = "usr/lib/fluid-ng/noms-internes.tsv"
COPYRIGHT = "usr/share/doc/fluid-ng-migrer/copyright"
MODES = {SCRIPT: 0o755, TABLE: 0o644, COPYRIGHT: 0o644}
DIRS = {".", "usr", "usr/lib", "usr/lib/fluid-ng", "usr/share", "usr/share/doc", "usr/share/doc/fluid-ng-migrer"}
RELATIONS = ("Depends", "Pre-Depends", "Recommends", "Suggests", "Enhances", "Breaks", "Conflicts", "Replaces",
             "Provides")


def control_members(path):
    name, raw = deb.lire_membre(path, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(name, raw), mode="r:") as t:
        return {m.name.removeprefix("./"): (t.extractfile(m).read().decode(), m.mode) for m in t if m.isfile()}


def check_syntax(text, errors, notes):
    with tempfile.TemporaryDirectory() as tmp:
        f = Path(tmp) / "fluid-ng-migrer"
        f.write_text(text, encoding="utf-8")
        for tool in ("sh", "dash"):
            if not shutil.which(tool):
                notes.append(f"{tool} missing: the script is not checked by it")
                continue
            r = subprocess.run([tool, "-n", str(f)], capture_output=True, text=True)
            if r.returncode:
                errors.append(f"{SCRIPT}: {tool} -n: {(r.stderr or r.stdout).strip()[:300]}")


def main():
    if len(sys.argv) != 2:
        raise SystemExit(__doc__.split("\n\n")[1])
    path = sys.argv[1]
    errors, notes = [], []
    ctl = control_members(path)
    if sorted(ctl) != ["control", "md5sums"]:
        errors.append(f"control.tar: only control and md5sums expected, seen {sorted(ctl)}")
    fields = dict(l.split(": ", 1) for l in ctl["control"][0].splitlines() if ": " in l and not l.startswith(" "))
    for key, want in (("Package", "fluid-ng-migrer"), ("Architecture", "all"), ("Multi-Arch", "foreign")):
        if fields.get(key) != want:
            errors.append(f"{key}: {fields.get(key)}, attendu {want}")
    for key in RELATIONS:
        if key in fields:
            errors.append(f"{key}: {fields[key]}: the migrator depends on nothing")
    for m in ("control", "md5sums"):
        if m in ctl and ctl[m][1] & 0o7777 != 0o644:
            errors.append(f"{m}: mode {oct(ctl[m][1])}, expected 0o644")
    declared = {l[34:]: l[:32] for l in ctl["md5sums"][0].splitlines() if l}

    name_d, raw_d = deb.lire_membre(path, "data.tar")
    seen, dirs, text, licence, table = {}, set(), "", "", ""
    with tarfile.open(fileobj=deb.decompresseur(name_d, raw_d), mode="r|") as t:
        for m in t:
            n = m.name.removeprefix("./").rstrip("/") or "."
            if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
                errors.append(f"owner {m.uname}:{m.gname} ({m.uid}:{m.gid}): {n}")
            parent = n.rsplit("/", 1)[0] if "/" in n else "."
            if n != "." and parent not in dirs:
                errors.append(f"parent not written before: {n}")
            if m.isdir():
                dirs.add(n)
                if m.mode & 0o7777 != 0o755:
                    errors.append(f"mode {oct(m.mode)}, expected 0o755: {n}/")
                continue
            if not m.isfile():
                errors.append(f"unexpected type: {n}")
                continue
            if m.mode & 0o7777 != MODES.get(n, 0o644):
                errors.append(f"mode {oct(m.mode)}, expected {oct(MODES.get(n, 0o644))}: {n}")
            content = t.extractfile(m).read()
            seen[n] = hashlib.md5(content).hexdigest()
            if n == SCRIPT:
                text = content.decode("utf-8", "replace")
            elif n == TABLE:
                table = content.decode("utf-8", "replace")
            elif n == COPYRIGHT:
                licence = content.decode("utf-8", "replace")
    if sorted(seen) != sorted(MODES) or dirs != DIRS:
        errors.append(f"content: only {SCRIPT}, {TABLE}, {COPYRIGHT} and their parents expected; "
                      f"seen {sorted(dirs | set(seen))}")
    if "License: AGPL-3.0-or-later" not in licence or "GNU AFFERO GENERAL PUBLIC LICENSE" not in licence:
        errors.append(f"{COPYRIGHT}: the AGPL-3.0-or-later license and its text expected")
    if seen != declared:
        bad = sorted(n for n in set(seen) | set(declared) if seen.get(n) != declared.get(n))
        errors.append(f"md5sums do not match: {bad[:5]}")
    if not text.startswith("#!/bin/sh\n# SPDX-License-Identifier: AGPL-3.0-or-later\n"):
        errors.append(f"{SCRIPT}: #!/bin/sh then the SPDX line expected")
    if "\r" in text:
        errors.append(f"{SCRIPT}: carriage return")
    check_syntax(text, errors, notes)
    # The table of the internal renames: "kind<TAB>old<TAB>new", comments after #; a unit pairs a name with another
    # of the same kind (service, socket, template), a binary a name with a name, and none renames itself.
    if "\r" in table or not table.endswith("\n"):
        errors.append(f"{TABLE}: carriage return, or no final newline")
    for k, ligne in enumerate(table.splitlines(), 1):
        if not ligne or ligne.startswith("#"):
            continue
        champs = ligne.split("\t")
        if len(champs) != 3 or not all(champs):
            errors.append(f"{TABLE}:{k}: three fields expected")
        elif champs[0] == "unité":
            ancien, nouveau = champs[1], champs[2]
            genre = lambda u: ("template" if u.endswith("@.service") else u.rsplit(".", 1)[-1])
            if ancien == nouveau or genre(ancien) != genre(nouveau) or not re.fullmatch(r"fluid-ng-[A-Za-z0-9@._-]+", nouveau):
                errors.append(f"{TABLE}:{k}: unit {ancien} to {nouveau} refused")
        elif champs[0] == "binaire" and (champs[1] == champs[2] or "/" in champs[1] + champs[2]):
            errors.append(f"{TABLE}:{k}: binary {champs[1]} to {champs[2]} refused")

    print("control:\n  " + ctl["control"][0].strip().replace("\n", "\n  "))
    print(f"\nfiles: {len(seen)}")
    for n in sorted(seen):
        print("  + " + n)
    for n in notes:
        print("  · " + n)
    print("\nRESULT: " + ("pass" if not errors else f"fail, {len(errors)} fault(s)"))
    for e in errors[:30]:
        print("  ! " + e)
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
