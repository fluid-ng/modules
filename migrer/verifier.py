"""Checks a built fluid-ng-migrer, independently of the builder.

Usage : python3 -I migrer/verifier.py <fluid-ng-migrer.deb>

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
COPYRIGHT = "usr/share/doc/fluid-ng-migrer/copyright"
MODES = {SCRIPT: 0o755, COPYRIGHT: 0o644}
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
                notes.append(f"{tool} absent : le script n'est pas relu par lui")
                continue
            r = subprocess.run([tool, "-n", str(f)], capture_output=True, text=True)
            if r.returncode:
                errors.append(f"{SCRIPT} : {tool} -n : {(r.stderr or r.stdout).strip()[:300]}")


def main():
    if len(sys.argv) != 2:
        raise SystemExit(__doc__.split("\n\n")[1])
    path = sys.argv[1]
    errors, notes = [], []
    ctl = control_members(path)
    if sorted(ctl) != ["control", "md5sums"]:
        errors.append(f"control.tar : control et md5sums seuls attendus, vu {sorted(ctl)}")
    fields = dict(l.split(": ", 1) for l in ctl["control"][0].splitlines() if ": " in l and not l.startswith(" "))
    for key, want in (("Package", "fluid-ng-migrer"), ("Architecture", "all"), ("Multi-Arch", "foreign")):
        if fields.get(key) != want:
            errors.append(f"{key}: {fields.get(key)}, attendu {want}")
    for key in RELATIONS:
        if key in fields:
            errors.append(f"{key}: {fields[key]} : le migrateur ne dépend de rien")
    for m in ("control", "md5sums"):
        if m in ctl and ctl[m][1] & 0o7777 != 0o644:
            errors.append(f"{m} : mode {oct(ctl[m][1])}, attendu 0o644")
    declared = {l[34:]: l[:32] for l in ctl["md5sums"][0].splitlines() if l}

    name_d, raw_d = deb.lire_membre(path, "data.tar")
    seen, dirs, text, licence = {}, set(), "", ""
    with tarfile.open(fileobj=deb.decompresseur(name_d, raw_d), mode="r|") as t:
        for m in t:
            n = m.name.removeprefix("./").rstrip("/") or "."
            if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
                errors.append(f"propriétaire {m.uname}:{m.gname} ({m.uid}:{m.gid}) : {n}")
            parent = n.rsplit("/", 1)[0] if "/" in n else "."
            if n != "." and parent not in dirs:
                errors.append(f"parent non émis avant : {n}")
            if m.isdir():
                dirs.add(n)
                if m.mode & 0o7777 != 0o755:
                    errors.append(f"mode {oct(m.mode)}, attendu 0o755 : {n}/")
                continue
            if not m.isfile():
                errors.append(f"type inattendu : {n}")
                continue
            if m.mode & 0o7777 != MODES.get(n, 0o644):
                errors.append(f"mode {oct(m.mode)}, attendu {oct(MODES.get(n, 0o644))} : {n}")
            content = t.extractfile(m).read()
            seen[n] = hashlib.md5(content).hexdigest()
            if n == SCRIPT:
                text = content.decode("utf-8", "replace")
            elif n == COPYRIGHT:
                licence = content.decode("utf-8", "replace")
    if sorted(seen) != sorted(MODES) or dirs != DIRS:
        errors.append(f"contenu : {SCRIPT}, {COPYRIGHT} et leurs parents seuls attendus ; "
                      f"vu {sorted(dirs | set(seen))}")
    if "Licence : AGPL-3.0-or-later" not in licence or "GNU AFFERO GENERAL PUBLIC LICENSE" not in licence:
        errors.append(f"{COPYRIGHT} : la licence AGPL-3.0-or-later et son texte attendus")
    if seen != declared:
        bad = sorted(n for n in set(seen) | set(declared) if seen.get(n) != declared.get(n))
        errors.append(f"md5sums non conforme : {bad[:5]}")
    if not text.startswith("#!/bin/sh\n# SPDX-License-Identifier: AGPL-3.0-or-later\n"):
        errors.append(f"{SCRIPT} : #!/bin/sh puis la ligne SPDX attendus")
    if "\r" in text:
        errors.append(f"{SCRIPT} : retour chariot")
    check_syntax(text, errors, notes)

    print("control :\n  " + ctl["control"][0].strip().replace("\n", "\n  "))
    print(f"\nfichiers : {len(seen)}")
    for n in sorted(seen):
        print("  + " + n)
    for n in notes:
        print("  · " + n)
    print("\nRÉSULTAT : " + ("conforme" if not errors else f"{len(errors)} anomalie(s)"))
    for e in errors[:30]:
        print("  ! " + e)
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
