#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
# googlefonts.py METADATA.json DATE OUT: writes googlefonts.txt, the families of text of Google Fonts that
# the model text extractor reads, and prints what was left out and why.
import json, sys
src, date, out = sys.argv[1], sys.argv[2], sys.argv[3]
fams = json.load(open(src, encoding="utf-8"))["familyMetadataList"]
CATS = {"Serif": "serif", "Sans Serif": "sans-serif", "Monospace": "monospace", "Handwriting": "handwriting"}

def why_not(f):
    if f["category"] not in CATS:
        return "category " + f["category"]
    if "Symbols" in (f.get("classifications") or []):
        return "symbols"
    if f.get("colorCapabilities"):
        return "color font"
    axes = {a["tag"]: a for a in f.get("axes") or []}
    if "SCAN" in axes or "BLED" in axes:
        return "scanline or bleed axis"
    if "wght" in axes and axes["wght"]["min"] < 100:
        return "weight under 100"
    if any(not k.startswith(("100", "200", "300", "400", "500", "600", "700", "800", "900")) for k in f.get("fonts") or {}):
        return "weight under 100"
    return ""

kept, left = [], {}
for f in fams:
    w = why_not(f)
    if w:
        left.setdefault(w, []).append(f["family"])
    else:
        kept.append(f)
slug = lambda n: n.lower().replace(" ", "")
clash = {slug(f["family"]) for f in kept} & {slug(n) for ns in left.values() for n in ns}
assert not clash, clash
assert len({f["family"].lower() for f in kept}) == len(kept)
lines = [
    "# The families of text of Google Fonts that the extractor reads (fonts.go): of the categories",
    "# Serif, Sans Serif, Monospace and Handwriting, without the families classified Symbols, the",
    "# color fonts (a palette may be made transparent), those with an axis of scanlines or bleed,",
    "# and those whose weight goes under 100 (hairlines). A family by line, a tab, its category.",
    f"# Snapshot of https://fonts.google.com/metadata/fonts taken {date}: {len(fams)} families, {len(kept)} kept.",
    "# Made by googlefonts.py; to update it: docs/maintenance.md of zcs-ng, each update reviewed.",
]
for f in sorted(kept, key=lambda f: f["family"].lower()):
    lines.append(f"{f['family']}\t{CATS[f['category']]}")
open(out, "w", encoding="utf-8", newline="\n").write("\n".join(lines) + "\n")
print(f"{len(fams)} families, {len(kept)} kept")
for w, ns in sorted(left.items()):
    print(f"left out, {w}: {len(ns)}" + (f" {ns}" if len(ns) <= 30 else ""))
