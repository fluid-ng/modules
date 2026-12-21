"""Checks a built fluid-ng-office-ds, independently of the builder.

Usage: python3 -I office-ds/verifier.py <fluid-ng-office-ds.deb> <onlyoffice-documentserver.deb>

Checks:
- every file taken from upstream is identical, md5 for md5;
- the package's md5sums match the content, entries root:root, parents before children, nothing out of scope,
  nothing under /opt/zimbra, no setuid, no setgid, no world-writable entry;
- none of our scripts (maintainer, bin/, config) changes an owner in the tree: root runs its binaries, so
  it must stay root's;
- local.json points to the site settings, and the generated configuration switches off what must be;
- list of the files specific to Fluid-NG.
"""
import hashlib
import json
import re
import sys
import tarfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "outils"))
import deb  # noqa: E402

DS_UPSTREAM, DS = "var/www/onlyoffice/documentserver/", "usr/lib/fluid-ng-office-ds/documentserver/"
CONF_UPSTREAM, CONF = "etc/onlyoffice/documentserver/", DS + "server/Common/config/"
DOC_UPSTREAM, DOC = "usr/share/doc/onlyoffice-documentserver/", "usr/share/doc/fluid-ng-office-ds/"
ALLOWED_PREFIXES = ("usr/lib/fluid-ng-office-ds/", DOC, "usr/lib/systemd/system/fluid-ng-office-",
                    "usr/sbin/fluid-ng-office-ds-config")
OUR_SCRIPTS = ("usr/lib/fluid-ng-office-ds/bin/", "usr/sbin/")
X2T = "usr/lib/fluid-ng-office-ds/documentserver/server/FileConverter/bin/x2t"
X2T_WRAPPER = "usr/lib/fluid-ng-office-ds/bin/fluid-ng-office-ds-x2t"
LOCAL_JSON = "/etc/fluid-ng-office-ds/local.json"


def control_members(path):
    name, raw = deb.lire_membre(path, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(name, raw), mode="r:") as t:
        return {m.name.removeprefix("./"): t.extractfile(m).read().decode() for m in t if m.isfile()}


def md5sums(text):
    return {l[34:]: l[:32] for l in text.splitlines() if l}


def walk(path, keep=lambda name: False):
    """Iterates over (name without ./, member, md5 or None, content if keep(name)) of data.tar."""
    name, raw = deb.lire_membre(path, "data.tar")
    with tarfile.open(fileobj=deb.decompresseur(name, raw), mode="r|") as t:
        for m in t:
            n = m.name.removeprefix("./").rstrip("/")
            h = content = None
            if m.isfile():
                f, md5 = t.extractfile(m), hashlib.md5()
                chunks = []
                for block in iter(lambda: f.read(1 << 20), b""):
                    md5.update(block)
                    if keep(n):
                        chunks.append(block)
                h = md5.hexdigest()
                content = b"".join(chunks) if keep(n) else None
            yield n, m, h, content


def upstream_of(name):
    """Possible upstream paths: CONF is under DS, so a configuration file may come from either."""
    return [theirs + name[len(ours):] for ours, theirs in ((CONF, CONF_UPSTREAM), (DS, DS_UPSTREAM), (DOC, DOC_UPSTREAM))
            if name.startswith(ours)]


def value_at(conf, path):
    for k in path.split("."):
        if not isinstance(conf, dict) or k not in conf:
            return None
        conf = conf[k]
    return conf


def main():
    neuf, official = sys.argv[1], sys.argv[2]
    errors = []

    ref = md5sums(control_members(official)["md5sums"])
    for name, m, h, _ in walk(official):
        if h and name.startswith(CONF_UPSTREAM):
            ref[name] = h

    ctl = control_members(neuf)
    declared = md5sums(ctl["md5sums"])
    seen, dirs, own, links, texts, modes = {}, set(), [], {}, {}, {}
    identical = 0
    keep = lambda n: n.startswith(OUR_SCRIPTS) or n == CONF + "fluid-ng-office-ds.json"
    for name, m, h, content in walk(neuf, keep):
        if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
            errors.append(f"propriétaire {m.uname}:{m.gname} : {name}")
        if m.mode & 0o6000 or (m.mode & 0o002 and not m.issym()):
            errors.append(f"mode {oct(m.mode)} : {name}")
        # everything is root's, and docservice runs as another user: everything must be world-readable
        if not m.issym() and (not m.mode & 0o004 or (m.isdir() and not m.mode & 0o001)):
            errors.append(f"illisible par le service, mode {oct(m.mode)} : {name}")
        if "opt/zimbra" in name:
            errors.append(f"sous /opt/zimbra : {name}")
        parent = name.rsplit("/", 1)[0] if "/" in name else "."
        if name != "." and parent not in dirs:
            errors.append(f"parent non émis avant : {name}")
        if m.isdir():
            dirs.add(name)
            continue
        if not name.startswith(ALLOWED_PREFIXES):
            errors.append(f"hors périmètre : {name}")
        if m.issym():
            links[name] = m.linkname
            continue
        modes[name] = m.mode
        if content is not None:
            texts[name] = content.decode("utf-8", "replace")
        if h is None:
            continue
        seen[name] = h
        sources = [s for s in upstream_of(name) if s in ref]
        if not sources:
            own.append(name)
        elif any(ref[s] == h for s in sources):
            identical += 1
        else:
            errors.append(f"diffère de l'amont : {name}")

    # our scripts change no owner: the tree stays root's
    for n, text in list(ctl.items()) + [(n, t) for n, t in texts.items() if n.startswith(OUR_SCRIPTS)]:
        for line in text.splitlines():
            if not line.lstrip().startswith("#") and re.search(r"\bchown\b.*(/usr/lib/fluid-ng-office-ds|\$BASE|\$DIR)", line):
                errors.append(f"{n} : « {line.strip()} »")

    if links.get(CONF + "local.json") != LOCAL_JSON:
        errors.append(f"{CONF}local.json doit renvoyer à {LOCAL_JSON} : {links.get(CONF + 'local.json')}")

    conf = json.loads(texts.get(CONF + "fluid-ng-office-ds.json", "{}"))
    expected = {
        "services.CoAuthoring.server.host": "127.0.0.1",
        "services.CoAuthoring.server.port": 8000,
        "services.CoAuthoring.server.docbuilderEnable": False,
        "services.CoAuthoring.server.convertServiceEnable": False,
        "services.CoAuthoring.autoAssembly.enable": False,
        "services.CoAuthoring.requestDefaults.rejectUnauthorized": True,
        "aiSettings.enable": False,
        "aiSettings.allowBrowserProxy": False,
        "wopi.enable": False,
        # only the addresses of the token are reached (document, callback, changes), directly; any other one,
        # an image asked for by its address in an open editor, is refused before any connection
        "externalRequest.directIfIn.jwtToken": True,
        "externalRequest.directIfIn.allowList": [],
        "externalRequest.action.allow": False,
        "storage.fs.folderPath": "/var/lib/fluid-ng-office-ds/cache/files",
        "FileConverter.converter.x2tPath": "/" + X2T_WRAPPER,
    }
    for path, v in expected.items():
        if value_at(conf, path) != v:
            errors.append(f"fluid-ng-office-ds.json : {path} = {value_at(conf, path)!r}, attendu {v!r}")
    for path in ("services.CoAuthoring.secret", "storage.fs.secretString", "aesEncrypt"):
        if value_at(conf, path) is not None:
            errors.append(f"fluid-ng-office-ds.json : {path} dans la configuration du paquet (secret du site)")

    # x2t goes through our wrapper: the kernel kills it before docservice when memory runs out
    wrapper = texts.get(X2T_WRAPPER, "")
    if modes.get(X2T_WRAPPER, 0) & 0o777 != 0o755:
        errors.append(f"{X2T_WRAPPER} : absent ou mode {oct(modes.get(X2T_WRAPPER, 0))}, attendu 0755")
    lines = [l.strip() for l in wrapper.splitlines() if l.strip() and not l.lstrip().startswith("#")]
    if "echo 1000 >/proc/self/oom_score_adj" not in wrapper or not lines or lines[-1] != f'exec /{X2T} "$@"':
        errors.append(f"{X2T_WRAPPER} : doit monter oom_score_adj à 1000 puis finir par exec /{X2T}")
    if X2T not in seen:
        errors.append(f"{X2T} absent de l'arbre")

    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres après daemon-reload ; la garde
    # du postrm : un abandon d'installation ou de mise à jour ne fait rien.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        errors.append("control : Pre-Depends: fluid-ng-migrer attendu")
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid-ng/fluid-ng-migrer avant fluid-ng-office-ds((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-office-ds.service"), ("unite", "zcs-ng-office-ds-relais.service"),
        ("chemin", "/etc/zcs-ng-office-ds"), ("chemin", "/var/lib/zcs-ng-office-ds"),
        ("chemin", "/var/cache/zcs-ng-office-ds"), ("chemin", "/var/lib/zcs-ng-office-relais"),
    ])
    if elements != attendus:
        errors.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        errors.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    i_apres, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-office-ds\n"), brut_post.find("daemon-reload")
    if not 0 <= i_reload < i_apres:
        errors.append("postinst : apres absent, ou avant daemon-reload")
    # apres est appelé sans condition : aucun « if » ouvert à cet endroit du bras « configure »
    avant_apres = brut_post.split("fluid-ng-migrer apres fluid-ng-office-ds")[0]
    profondeur = 0
    for ligne in avant_apres.split("configure)")[-1].splitlines():
        t = ligne.strip()
        if t.startswith("#"):
            continue
        profondeur += bool(re.match(r"if .*; then$", t)) - (t == "fi")
    # et sa ligne exacte, à quatre espaces : le bras « configure » l'appelle seul sur sa ligne, pas dans une liste « && »
    if not re.search(r"^    /usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-office-ds$", brut_post, re.M):
        errors.append("postinst : apres doit être la seule commande de sa ligne, au niveau du bras « configure »")
    if profondeur != 0:
        errors.append("postinst : apres doit être appelé sans condition (hors d'un « if », par exemple le test de /run/systemd/system)")
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        errors.append("postrm : un abandon (abort-install, abort-upgrade) doit sortir sans rien faire, en tête du script")
    if not re.search(r"^Version: \S+\.\d+-fluidng\d+$", ctl["control"], re.M):
        errors.append("control : la version doit être celle de l'amont, un chiffre de plus, et la révision fluidng")

    if seen != declared:
        missing = sorted(set(seen) ^ set(declared))[:5]
        diff = [n for n in seen if n in declared and seen[n] != declared[n]][:5]
        errors.append(f"md5sums non conforme : présence {missing}, empreinte {diff}")

    print("control :\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfichiers : {len(seen)} ; identiques à l'amont : {identical} ; propres à Fluid-NG : {len(own)}")
    for n in own:
        print("  + " + n)
    for n, target in links.items():
        print(f"  → {n} -> {target}")

    print("\nRÉSULTAT : " + ("conforme" if not errors else f"{len(errors)} anomalie(s)"))
    for e in errors[:30]:
        print("  ! " + e)
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
