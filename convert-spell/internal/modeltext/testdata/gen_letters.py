"""Writes letterwidths.go: the most each character from U+0020 to U+017F takes on a line, in the
fonts of knownFaces.

Reads TrueType and OpenType files and collections with the standard library only. Run it on a
Mac, with the fonts of the system and, in the directories given, the free fonts of knownFaces
the Mac lacks (Inter, Roboto, Open Sans, Lato, Montserrat, Poppins, Source Sans 3, Noto Sans,
Carlito, Caladea, Gelasio, and the heaviest static weights of those that come as variable
fonts):

    python3 -I testdata/gen_letters.py DIR... > letterwidths.go

A variable font is read at every instance its HVAR table makes a vertex of: the ends and peaks
of its regions, on the axes a page sets without font-variation-settings (weight, optical size,
italic, slant), the others at their default; font-stretch reads the width. One without HVAR is
taken, unless its letters are of fixed pitch, as 1.25 times its default plus 0.2 em: between the
lightest and the heaviest static weights measured (Montserrat, Open Sans, Source Sans 3, Noto
Sans, Poppins, Lato), the heavier is at most 1.25 times the lighter plus 0.16 em. The bound is
the widest font's, plus a tenth and 0.05 em, for the versions and fonts not measured (Segoe UI,
Consolas, the fonts of Linux) and for synthetic bold.
"""
import os
import struct
import sys

SYSTEM = ["/System/Library/Fonts", "/System/Library/Fonts/Supplemental", "/Library/Fonts"]

# The families of knownFaces, by the names the files give them, and the system's own faces that
# system-ui, ui-serif, ui-monospace and ui-rounded draw with.
FAMILIES = {
    "arial", "arial narrow", "arial black", "helvetica", "helvetica neue", "verdana", "tahoma",
    "trebuchet ms", "georgia", "times", "times new roman", "courier", "courier new", "lucida grande",
    "menlo", "monaco", "andale mono", "avenir", "avenir next", "gill sans", "futura", "optima",
    "palatino", "didot", "impact", "comic sans ms", "american typewriter", "rockwell", "cochin",
    "bodoni 72", "inter", "roboto", "open sans", "lato", "montserrat", "poppins", "source sans 3",
    "noto sans", "carlito", "caladea", "gelasio",
    "sf ns", "sf ns rounded", "sf ns mono", "new york", "sf pro", "sf pro text", "sf pro display",
}
FIRST, LAST = 0x20, 0x17F
HEAVIER_FACTOR, HEAVIER_GAIN = 1.25, 0.2


def tables(data, off):
    num = struct.unpack_from(">H", data, off + 4)[0]
    out = {}
    for i in range(num):
        tag, _, toff, tlen = struct.unpack_from(">4sIII", data, off + 12 + 16 * i)
        out[tag.decode("latin-1")] = (toff, tlen)
    return out


def cmap(data, t):
    off, _ = t["cmap"]
    n = struct.unpack_from(">H", data, off + 2)[0]
    best = None
    for i in range(n):
        pid, eid, sub = struct.unpack_from(">HHI", data, off + 4 + 8 * i)
        fmt = struct.unpack_from(">H", data, off + sub)[0]
        if fmt == 12 and (pid, eid) in ((3, 10), (0, 4), (0, 6)):
            best = (12, off + sub)
            break
        if fmt == 4 and (pid, eid) in ((3, 1), (0, 3), (0, 1), (0, 0)) and best is None:
            best = (4, off + sub)
    m = {}
    if best is None:
        return m
    fmt, s = best
    if fmt == 4:
        segx2 = struct.unpack_from(">H", data, s + 6)[0]
        seg = segx2 // 2
        ends = struct.unpack_from(">%dH" % seg, data, s + 14)
        starts = struct.unpack_from(">%dH" % seg, data, s + 16 + segx2)
        deltas = struct.unpack_from(">%dh" % seg, data, s + 16 + 2 * segx2)
        ro_off = s + 16 + 3 * segx2
        ros = struct.unpack_from(">%dH" % seg, data, ro_off)
        for i in range(seg):
            for c in range(max(starts[i], FIRST), min(ends[i], LAST) + 1):
                if ros[i] == 0:
                    g = (c + deltas[i]) & 0xFFFF
                else:
                    g = struct.unpack_from(">H", data, ro_off + 2 * i + ros[i] + 2 * (c - starts[i]))[0]
                    if g:
                        g = (g + deltas[i]) & 0xFFFF
                if g:
                    m[c] = g
    else:
        for i in range(struct.unpack_from(">I", data, s + 12)[0]):
            a, b, g0 = struct.unpack_from(">III", data, s + 16 + 12 * i)
            for c in range(max(a, FIRST), min(b, LAST) + 1):
                if g0 + c - a:
                    m[c] = g0 + c - a
    return m


def family(data, t):
    off, _ = t["name"]
    count, soff = struct.unpack_from(">HH", data, off + 2)
    names = {}
    for i in range(count):
        pid, eid, lid, nid, ln, o = struct.unpack_from(">HHHHHH", data, off + 6 + 12 * i)
        if nid not in (1, 16) or (pid == 3 and lid != 0x409):
            continue
        raw = data[off + soff + o: off + soff + o + ln]
        s = raw.decode("utf-16-be", "replace") if pid in (0, 3) else raw.decode("latin-1")
        names.setdefault(nid, s)
    return names.get(16, names.get(1, "")).strip().lstrip(".").lower()


def axes(data, t):
    """The tags of the axes of fvar, in order."""
    off = t["fvar"][0]
    axes_off, count, size = struct.unpack_from(">HxxHH", data, off + 4)
    return [data[off + axes_off + i * size: off + axes_off + i * size + 4].decode("latin-1") for i in range(count)]


def hvar(data, t, nglyphs):
    """The advance of each glyph at every vertex of the variations, as deltas in font units: a
    list of {glyph: delta} per vertex, or None without HVAR."""
    if "HVAR" not in t or "fvar" not in t:
        return None
    base = t["HVAR"][0]
    store_off, map_off = struct.unpack_from(">II", data, base + 4)
    store = base + store_off
    regions_off, ndata = struct.unpack_from(">IH", data, store + 2)
    data_offs = struct.unpack_from(">%dI" % ndata, data, store + 8)
    rl = store + regions_off
    naxes, nregions = struct.unpack_from(">HH", data, rl)
    regions = []
    for r in range(nregions):
        coords = []
        for a in range(naxes):
            st, pk, en = struct.unpack_from(">hhh", data, rl + 4 + (r * naxes + a) * 6)
            coords.append((st / 16384, pk / 16384, en / 16384))
        regions.append(coords)
    rows = []  # per outer index: list of rows of (region index, delta)
    for d in data_offs:
        p = store + d
        nitems, word, nidx = struct.unpack_from(">HHH", data, p)
        long_words, nword = bool(word & 0x8000), word & 0x7FFF
        idx = struct.unpack_from(">%dH" % nidx, data, p + 6)
        q = p + 6 + 2 * nidx
        big, small = (">i", 4) if long_words else (">h", 2), (">h", 2) if long_words else (">b", 1)
        items = []
        for _ in range(nitems):
            deltas = []
            for k in range(nidx):
                fmt, size = big if k < nword else small
                deltas.append(struct.unpack_from(fmt, data, q)[0])
                q += size
            items.append(list(zip(idx, deltas)))
        rows.append(items)

    def entry(g):
        if map_off == 0:
            return 0, g
        m = base + map_off
        fmt, ef = struct.unpack_from(">BB", data, m)
        count = struct.unpack_from(">I" if fmt == 1 else ">H", data, m + 2)[0]
        start = m + (6 if fmt == 1 else 4)
        size, inner_bits = ((ef & 0x30) >> 4) + 1, (ef & 0x0F) + 1
        i = min(g, count - 1)
        v = int.from_bytes(data[start + i * size: start + (i + 1) * size], "big")
        return v >> inner_bits, v & ((1 << inner_bits) - 1)

    tags = axes(data, t)
    values = []
    for a in range(naxes):
        if tags[a] not in ("wght", "opsz", "ital", "slnt"):
            values.append([0.0])
            continue
        v = {-1.0, 0.0, 1.0}
        for reg in regions:
            v.update(reg[a])
        values.append(sorted(v))
    vertices = [[]]
    for vs in values:
        vertices = [x + [y] for x in vertices for y in vs]

    def scalar(reg, at):
        out = 1.0
        for (st, pk, en), c in zip(reg, at):
            if pk == 0 or st > pk or pk > en or st < 0 < en:
                continue
            if c < st or c > en:
                return 0.0
            if c != pk:
                out *= (c - st) / (pk - st) if c < pk else (en - c) / (en - pk)
        return out

    out = []
    for at in vertices:
        scalars = [scalar(reg, at) for reg in regions]
        deltas = {}
        for g in range(nglyphs):
            o, i = entry(g)
            if o < len(rows) and i < len(rows[o]):
                deltas[g] = sum(scalars[r] * d for r, d in rows[o][i])
        out.append(deltas)
    return out


def faces(paths):
    for p in paths:
        data = open(p, "rb").read()
        offs = [0]
        if data[:4] == b"ttcf":
            n = struct.unpack_from(">I", data, 8)[0]
            offs = list(struct.unpack_from(">%dI" % n, data, 12))
        for o in offs:
            t = tables(data, o)
            if not all(k in t for k in ("head", "hhea", "hmtx", "cmap", "name")):
                continue
            fam = family(data, t)
            if fam not in FAMILIES:
                continue
            upm = struct.unpack_from(">H", data, t["head"][0] + 18)[0]
            nhm = struct.unpack_from(">H", data, t["hhea"][0] + 34)[0]
            adv = [struct.unpack_from(">H", data, t["hmtx"][0] + 4 * i)[0] for i in range(nhm)]
            fixed = "post" in t and struct.unpack_from(">I", data, t["post"][0] + 12)[0] != 0
            glyphs = cmap(data, t)
            nglyphs = struct.unpack_from(">H", data, t["maxp"][0] + 4)[0]
            width = {g: (adv[g] if g < nhm else adv[-1]) for g in set(glyphs.values())}
            variations = hvar(data, t, nglyphs) if "fvar" in t else None
            if variations is not None:
                yield fam, {c: max(width[g] + v.get(g, 0) for v in variations) / upm for c, g in glyphs.items()}
                continue
            factor, gain = (HEAVIER_FACTOR, HEAVIER_GAIN) if "fvar" in t and not fixed else (1, 0)
            yield fam, {c: factor * width[g] / upm + gain for c, g in glyphs.items()}


def main():
    paths = []
    for d in SYSTEM + sys.argv[1:]:
        if os.path.isdir(d):
            paths += [os.path.join(d, f) for f in sorted(os.listdir(d)) if f.lower().endswith((".ttf", ".otf", ".ttc"))]
    widest = [0.0] * (LAST - FIRST + 1)
    seen = set()
    for fam, w in faces(paths):
        seen.add(fam)
        for c, x in w.items():
            widest[c - FIRST] = max(widest[c - FIRST], x)
    missing = sorted(FAMILIES - seen - {"sf pro", "sf pro text", "sf pro display"})
    if missing:
        raise SystemExit("families not found: %s" % ", ".join(missing))
    bounds = []
    for c in range(FIRST, LAST + 1):
        x = widest[c - FIRST]
        # Not drawn by any known face (the C1 controls): 0, the caller's farWidth.
        bounds.append(0 if x == 0 or 0x7F <= c <= 0x9F else min(255, int(-(-(x * 1.1 + 0.05) * 100 // 1))))
    out = ["// Code generated by testdata/gen_letters.py; DO NOT EDIT.", "",
           "// SPDX-License-Identifier: AGPL-3.0-or-later", "", "package modeltext", "",
           "// nearWidths are, in hundredths of em, the most each character from U+0020 to U+017F takes",
           "// on a line in the fonts of knownFaces, %d families measured; 0 where none draws it." % len(seen),
           "var nearWidths = [...]uint8{"]
    for i in range(0, len(bounds), 16):
        out.append("\t" + " ".join("%d," % b for b in bounds[i:i + 16]) + " // U+%04X" % (FIRST + i))
    out.append("}")
    print("\n".join(out))


main()
