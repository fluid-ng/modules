"""Checks a built fluid-ng-office, independently of the builder.

Usage : python3 -I office/verifier.py <fluid-ng-office.deb>

Checks:
- md5sums matches the content, root:root entries, parents before children, nothing outside the allowed
  prefixes, nothing under /opt/zimbra, no setuid, no setgid, no write for group or others; scripts in 0755;
- the package is Architecture: all and depends on what its scripts call;
- the route: a single ^~ /ds/ prefix, the internal paths refused inside it, the server API kept to the loopback
  inside it (nothing else in that location, so that it inherits the headers), the headers the Document Server
  reads set by nginx (announced name, https, /ds, client address), nothing in clear text;
- the configuration script: nginx only as zimbra, nothing written under /opt/zimbra, no secret on a
  command line;
- a first installation enables nothing; the state timer runs every 60 s;
- bash -n and perl -c, if those tools are present.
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

ALLOWED_PREFIXES = ("usr/lib/fluid-ng-office/", "usr/sbin/fluid-ng-office-config", "usr/share/doc/fluid-ng-office/",
                    "usr/lib/systemd/system/fluid-ng-office-etat.")
CONFIG = "usr/sbin/fluid-ng-office-config"
TOKEN_TOOL = "usr/lib/fluid-ng-office/jeton"
ROUTE = "usr/lib/fluid-ng-office/fluid-ng-office.https.conf.in"
SERVICE = "usr/lib/systemd/system/fluid-ng-office-etat.service"
TIMER = "usr/lib/systemd/system/fluid-ng-office-etat.timer"
EXECUTABLES = {CONFIG, TOKEN_TOOL}
DEPENDENCIES = ("fluid-ng-nginx-d", "fluid-ng-front", "curl", "perl", "openssl")
REFUSAL = r"location ~* ^/ds(/\d+\.\d+\.\d+[.-]\w+)?/(info|internal|docbuilder|ai-proxy|hosting|wopi|lool|cool)(/|$)"
# The server API, for the loopback only; its location holds these lines and nothing else: a proxy_set_header in it
# would stop it inheriting those of /ds/.
API = (r"location ~* ^/ds(/\d+\.\d+\.\d+[.-]\w+)?/"
       r"(coauthoring/CommandService\.ashx|command|ConvertService\.ashx|converter|dummyCallback)(/|$)")
API_BODY = ["allow 127.0.0.1;", "allow ::1;", "deny all;", "rewrite ^/ds(/.*)$ $1 break;",
            "proxy_pass          @AMONT_HOTE@;"]
HEADERS = {
    "Host": "@NOM@",
    "X-Forwarded-Host": "@NOM@",
    "X-Forwarded-Proto": "https",
    "X-Forwarded-Prefix": "/ds",
    "X-Forwarded-For": "$fluidng_client_addr",
    "Upgrade": "$http_upgrade",
    "Connection": "$proxy_connection",
}
# The only mentions of /opt/zimbra allowed in the script: constants, read or executed.
OPT_ZIMBRA = {"NGINX", "NGINX_CONF", "ZMPROXYCTL", "CA_ZIMBRA"}


def control_members(path):
    name, raw = deb.lire_membre(path, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(name, raw), mode="r:") as t:
        return {m.name.removeprefix("./"): (t.extractfile(m).read().decode(), m.mode) for m in t if m.isfile()}


def code(text):
    """The lines that are not comments."""
    return [l for l in text.splitlines() if l.strip() and not l.lstrip().startswith("#")]


def check_route(route, errors):
    lines = code(route)
    openings = [l.strip() for l in lines if l.strip().startswith("location")]
    if openings[:2] != ["location = /ds {", "location ^~ /ds/ {"] or len(openings) != 4:
        errors.append(f"route : location attendues « = /ds », « ^~ /ds/ », le refus et l'API serveur, vues {openings}")
    depth, refusal_inside, api_inside, api_body, in_api = 0, False, False, [], False
    for l in lines:
        s = l.strip()
        if s.startswith("location ~*"):
            if s.removesuffix(" {") == REFUSAL:
                refusal_inside = depth == 1
            elif s.removesuffix(" {") == API:
                api_inside, in_api = depth == 1, True
        elif in_api and s != "}":
            api_body.append(s)
        depth += s.count("{") - s.count("}")
        if in_api and depth == 1:
            in_api = False
    if not refusal_inside:
        errors.append("route : le refus des chemins internes doit être imbriqué dans ^~ /ds/, avec la liste du relais")
    if not api_inside or api_body != API_BODY:
        errors.append(f"route : l'API serveur doit être imbriquée dans ^~ /ds/, réservée à la boucle locale, "
                      f"avec {API_BODY} seulement ; vu {api_body}")
    if depth:
        errors.append("route : accolades déséquilibrées")
    seen = {}
    for l in lines:
        m = re.match(r"\s*proxy_set_header\s+(\S+)\s+(\S+);$", l)
        if m:
            if m.group(1) in seen:
                errors.append(f"route : en-tête {m.group(1)} posé deux fois")
            seen[m.group(1)] = m.group(2)
    if seen != HEADERS:
        errors.append(f"route : en-têtes {seen}, attendus {HEADERS}")
    if [l.strip() for l in lines].count("@TLS@") != 1 or not any(l.strip() == "proxy_pass              @AMONT@;" for l in lines):
        errors.append("route : @AMONT@ et @TLS@ attendus une fois chacun")
    if sum(l.count("@AMONT_HOTE@") for l in lines) != 1:
        errors.append("route : @AMONT_HOTE@ attendu une fois, dans la location de l'API serveur")
    for forbidden in ("listen", "server ", "ssl_certificate", "add_header", "$http_host", "$host"):
        if any(forbidden in l for l in lines):
            errors.append(f"route : « {forbidden} » n'a rien à faire ici")


def check_config(text, errors):
    lines = code(text)
    for l in lines:
        if "/opt/zimbra" in l:
            m = re.match(r"([A-Z_]+)=/opt/zimbra/", l)
            if not m or m.group(1) not in OPT_ZIMBRA:
                errors.append(f"{CONFIG} : /opt/zimbra hors des constantes permises : « {l.strip()} »")
        if re.search(r'"?\$NGINX"?\s+-t', l) and "as_zimbra" not in l:
            errors.append(f"{CONFIG} : nginx -t hors de as_zimbra : « {l.strip()} »")
        # secrets are read only by jeton and by the checks (valid_content, same_secrets, on $1/$2)
        if re.search(r"\b(cat|head|read|tail|sed|grep)\b[^|;]*\$\{?(JWT_COPY|SEAL_COPY|jwt|seal)\b", l):
            errors.append(f"{CONFIG} : un secret lu hors de jeton : « {l.strip()} »")
        if re.search(r"curl\b.*(\$\(|`)", l):
            errors.append(f"{CONFIG} : substitution sur une ligne de curl : « {l.strip()} »")
    if 'as_zimbra "$NGINX -t -q -c $NGINX_CONF"' not in text:
        errors.append(f"{CONFIG} : nginx -t doit passer par as_zimbra")
    if '-H @"$PROBE_DIR/entete"' not in text:
        errors.append(f"{CONFIG} : le jeton doit passer à curl par un fichier (-H @fichier)")
    if not text.startswith("#!/bin/bash -p\n"):
        errors.append(f"{CONFIG} : #!/bin/bash -p attendu")


def check_syntax(texts, errors, notes):
    with tempfile.TemporaryDirectory() as tmp:
        for name, text, tool, args in texts:
            if not shutil.which(tool):
                notes.append(f"{tool} absent : {name} non relu")
                continue
            f = Path(tmp) / Path(name).name
            f.write_text(text, encoding="utf-8")
            r = subprocess.run([tool, *args, str(f)], capture_output=True, text=True)
            if r.returncode:
                errors.append(f"{name} : {tool} {' '.join(args)} : {(r.stderr or r.stdout).strip()[:300]}")


def main():
    path = sys.argv[1]
    errors, notes = [], []
    ctl = control_members(path)
    fields = dict(l.split(": ", 1) for l in ctl["control"][0].splitlines() if ": " in l and not l.startswith(" "))
    if fields.get("Architecture") != "all":
        errors.append(f"Architecture: {fields.get('Architecture')}, attendu all")
    deps = [d.strip().split(" ")[0] for d in fields.get("Depends", "").split(",")]
    for d in DEPENDENCIES:
        if d not in deps:
            errors.append(f"Depends sans {d}")
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"][0] + "\n":
        errors.append("control : Pre-Depends: fluid-ng-migrer attendu")
    brut_pre = (ctl["preinst"][0] if "preinst" in ctl else "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-office((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("unite", "zcs-ng-office-etat.service"),
        ("unite", "zcs-ng-office-etat.timer"),
        ("chemin", "/etc/zcs-ng-office"),
        ("chemin", "/var/lib/zcs-ng-office")
    ])
    if elements != attendus:
        errors.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        errors.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = (ctl["postinst"][0] if "postinst" in ctl else "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-office\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-office"):
        if attendu not in brut_post:
            errors.append(f"postinst : « {attendu.strip()} » absent")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        errors.append("postinst : suite doit garder son code (voie=$?), et tout code autre que 0 et 1 faire échouer (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        errors.append("postinst : apres vient après daemon-reload, et avant suite")
    # Un abandon d'installation ou de mise à jour (abort-install, abort-upgrade) ne fait rien : la garde est la
    # première commande du postrm, avant tout retrait et avant le rechargement de systemd.
    postrm_actif = [l.strip() for l in (ctl["postrm"][0] if "postrm" in ctl else "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        errors.append("postrm : un abandon (abort-install, abort-upgrade) doit sortir sans rien faire, en tête du script")
    for s in ("preinst", "postinst", "prerm", "postrm"):
        if s not in ctl or ctl[s][1] & 0o777 != 0o755:
            errors.append(f"{s} absent ou mode {oct(ctl.get(s, ('', 0))[1])}")
    declared = {l[34:]: l[:32] for l in ctl["md5sums"][0].splitlines() if l}

    name_d, raw_d = deb.lire_membre(path, "data.tar")
    seen, dirs, texts = {}, {"."}, {}
    with tarfile.open(fileobj=deb.decompresseur(name_d, raw_d), mode="r|") as t:
        for m in t:
            n = m.name.removeprefix("./").rstrip("/") or "."
            if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
                errors.append(f"propriétaire {m.uname}:{m.gname} : {n}")
            if m.mode & 0o6000 or m.mode & 0o022:
                errors.append(f"mode {oct(m.mode)} : {n}")
            parent = n.rsplit("/", 1)[0] if "/" in n else "."
            if n != "." and parent not in dirs:
                errors.append(f"parent non émis avant : {n}")
            if m.isdir():
                dirs.add(n)
                continue
            if not m.isfile():
                errors.append(f"type inattendu : {n}")
                continue
            if "opt/zimbra" in n or not n.startswith(ALLOWED_PREFIXES):
                errors.append(f"hors périmètre : {n}")
            expected = 0o755 if n in EXECUTABLES else 0o644
            if m.mode & 0o7777 != expected:
                errors.append(f"mode {oct(m.mode)}, attendu {oct(expected)} : {n}")
            content = t.extractfile(m).read()
            seen[n] = hashlib.md5(content).hexdigest()
            texts[n] = content.decode("utf-8", "replace")
    if seen != declared:
        errors.append(f"md5sums non conforme : {sorted(set(seen) ^ set(declared))[:5]}")
    for n in (CONFIG, TOKEN_TOOL, ROUTE, SERVICE, TIMER):
        if n not in texts:
            errors.append(f"absent : {n}")
    if any(n.endswith(".http.conf.in") or n.endswith(".http.conf") for n in texts):
        errors.append("une route en clair (.http.conf) : /ds/ ne se sert qu'en https")

    check_route(texts.get(ROUTE, ""), errors)
    check_config(texts.get(CONFIG, ""), errors)
    if "ExecStart=/usr/sbin/fluid-ng-office-config etat" not in texts.get(SERVICE, ""):
        errors.append(f"{SERVICE} : ExecStart=/usr/sbin/fluid-ng-office-config etat attendu")
    if "OnUnitActiveSec=60s" not in texts.get(TIMER, ""):
        errors.append(f"{TIMER} : OnUnitActiveSec=60s attendu")
    if any("systemctl enable" in l or "systemctl start" in l for l in code(ctl.get("postinst", ("", 0))[0])):
        errors.append("postinst : une première installation ne doit rien activer")
    if "hmac_sha256" not in texts.get(TOKEN_TOOL, "") or not texts.get(TOKEN_TOOL, "").startswith("#!/usr/bin/perl -T\n"):
        errors.append(f"{TOKEN_TOOL} : perl -T et Digest::SHA attendus")

    check_syntax([(CONFIG, texts.get(CONFIG, ""), "bash", ["-n"]),
                  (TOKEN_TOOL, texts.get(TOKEN_TOOL, ""), "perl", ["-T", "-c"])]
                 + [(s, ctl[s][0], "sh", ["-n"]) for s in ("preinst", "postinst", "prerm", "postrm") if s in ctl],
                 errors, notes)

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
