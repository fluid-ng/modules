"""Vérifie un fluid-ng-2fa construit, indépendamment du constructeur.

Usage : python3 -I 2fa/verifier.py <fluid-ng-2fa.deb>

Contrôles :
- md5sums conforme au contenu, entrées root:root, parents avant enfants, rien hors périmètre, ni
  setuid ni écriture pour le groupe ou les autres ;
- rien sous /opt : zmfixperms -extended rend /opt/zimbra/lib à zimbra ;
- jar conforme à source.json : seulement le manifeste et les classes de l'extension, en Java 17,
  classe d'extension déclarée, correctifs de Fluid-NG présents dans les classes ;
- source correspondante et correctifs livrés, conformes à source.json ; licence GPL-2 dite ;
- contrat de module : aucun script de maintenance n'active l'extension à la première installation,
  aucun ne rend quoi que ce soit à zimbra ; fluid-ng-2fa-config ne fait jamais chmod ni chown sous
  /opt/zimbra, ne passe par zimbra qu'avec un délai et sans le terminal de root, sonde mailboxd
  et lit le jar du cœur sous nobody ;
- control : version, empreinte du jar, et Depends sur le zimbra-common-core-jar de source.json.
"""
import hashlib
import io
import json
import re
import sys
import tarfile
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "outils"))
import deb  # noqa: E402

SOURCE = json.loads((HERE / "source.json").read_text(encoding="utf-8"))
NAME = SOURCE["paquet"]
JAR = f"usr/lib/{NAME}/zetatwofactorauth.jar"
CONFIG = f"usr/sbin/{NAME}-config"
DOC = f"usr/share/doc/{NAME}"
COPYRIGHT = f"{DOC}/copyright"
README = f"{DOC}/README.fluid-ng"
SOURCE_TAR = f"{DOC}/source/zimbra-maldua-2fa-{SOURCE['commit'][:12]}.tar"
ALLOWED_PREFIXES = (f"usr/lib/{NAME}/", CONFIG, f"{DOC}/")
EXTENSION_CLASS = "com.btactic.twofactorauth.TwoFactorAuthExtension"
CLASS_PREFIX = "com/btactic/twofactorauth/"
# What each Fluid-NG patch must leave in the compiled classes.
PATCH_MARKERS = {
    "com/btactic/twofactorauth/service/EnableTwoFactorAuth.class":
        (b"requireSessionOf", b"auth token doesn't match the named account"),
    "com/btactic/twofactorauth/app/ZetaAppSpecificPasswords.class":
        (b"reactivateAfterExpiredLockout", b"account(or domain) status is "),
    "com/btactic/twofactorauth/ZetaTwoFactorAuth.class": (b"successfulSecondFactorLogin",),
    "com/btactic/twofactorauth/ZetaScratchCodes.class": (b"successfulSecondFactorLogin",),
    "com/btactic/twofactorauth/service/admin/ClearTwoFactorAuthData.class":
        (b"defendAgainstAccountHarvesting", b"clearedAttrs", b"checkCosRight", b"R_modifyCos"),
    "com/btactic/twofactorauth/service/admin/DisableTwoFactorAuth.class":
        (b"defendAgainstAccountHarvesting", b"disabledAttrs"),
    "com/btactic/twofactorauth/service/admin/GetClearTwoFactorAuthDataStatus.class":
        (b"checkCosRight", b"R_modifyCos"),
    "com/btactic/twofactorauth/service/OwnAccount.class":
        (b"isDelegatedRequest", b"act on the account of the session only"),
    "com/btactic/twofactorauth/service/CreateAppSpecificPassword.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/DisableTwoFactorAuth.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/GenerateScratchCodes.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/GetAppSpecificPasswords.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/GetScratchCodes.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/GetTrustedDevices.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/RevokeAppSpecificPassword.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/RevokeOtherTrustedDevices.class": (b"twofactorauth/service/OwnAccount",),
    "com/btactic/twofactorauth/service/RevokeTrustedDevice.class": (b"twofactorauth/service/OwnAccount",),
}


def control(path):
    kind, raw = deb.lire_membre(path, "control.tar")
    with tarfile.open(fileobj=deb.decompresseur(kind, raw), mode="r:") as t:
        return {m.name.removeprefix("./"): t.extractfile(m).read().decode() for m in t if m.isfile()}


def data(path):
    kind, raw = deb.lire_membre(path, "data.tar")
    with tarfile.open(fileobj=deb.decompresseur(kind, raw), mode="r|") as t:
        for m in t:
            yield m.name.removeprefix("./").rstrip("/"), m, t.extractfile(m).read() if m.isfile() else None


def code_lines(text):
    """Lines of a shell script without comments, continuations joined."""
    return [l for l in re.sub(r"\\\n\s*", " ", text).splitlines() if l.strip() and not l.lstrip().startswith("#")]


def check_jar(jar, errors):
    if hashlib.sha256(jar).hexdigest() != SOURCE["sha256_jar"]:
        errors.append("jar différent de source.json")
    z = zipfile.ZipFile(io.BytesIO(jar))
    names = [i.filename for i in z.infolist()]
    if names[0] != "META-INF/MANIFEST.MF":
        errors.append("jar : le manifeste n'est pas la première entrée")
    for info in z.infolist():
        if info.compress_type != zipfile.ZIP_STORED:
            errors.append(f"jar : entrée compressée {info.filename}")
        if info.filename == "META-INF/MANIFEST.MF":
            continue
        if not (info.filename.startswith(CLASS_PREFIX) and info.filename.endswith(".class")):
            errors.append(f"jar : entrée inattendue {info.filename}")
            continue
        head = z.read(info)[:8]
        if head[:4] != b"\xca\xfe\xba\xbe" or int.from_bytes(head[6:8], "big") != 61:
            errors.append(f"jar : {info.filename} n'est pas une classe Java 17")
    attrs = dict(l.split(": ", 1) for l in z.read("META-INF/MANIFEST.MF").decode().split("\r\n") if ": " in l)
    if attrs.get("Zimbra-Extension-Class") != EXTENSION_CLASS:
        errors.append("jar : Zimbra-Extension-Class absent ou différent")
    if attrs.get("X-fluid-ng-Source-Commit") != SOURCE["commit"]:
        errors.append("jar : commit de la source absent du manifeste")
    if EXTENSION_CLASS.replace(".", "/") + ".class" not in names:
        errors.append("jar : classe d'extension absente")
    for name, markers in PATCH_MARKERS.items():
        content = z.read(name) if name in names else b""
        for marker in markers:
            if marker not in content:
                errors.append(f"jar : correctif absent de {name} ({marker.decode()})")


def check_config(text, errors):
    lines = code_lines(text)
    su = [l for l in lines if "su - zimbra" in l]
    if len(su) != 1 or not (su[0].strip().startswith("timeout ") and "</dev/null" in su[0]):
        errors.append("fluid-ng-2fa-config : un seul su - zimbra attendu, borné et sans le terminal")
    for l in lines:
        if re.search(r"\b(chmod|chown)\b", l) and "/opt" in l:
            errors.append(f"fluid-ng-2fa-config : chmod ou chown sous /opt : « {l.strip()} »")
        if re.search(r"\$(EXT|DIR|LINK|OTHER_DIR)\b", l) and re.search(r"\b(chmod|chown|chgrp)\b", l):
            errors.append(f"fluid-ng-2fa-config : chmod ou chown dans lib/ext : « {l.strip()} »")
    if not any(re.search(r"setpriv --reuid=nobody .*/usr/bin/curl", l) for l in lines):
        errors.append("fluid-ng-2fa-config : la sonde doit tourner sous nobody")
    if any("curl" in l and "setpriv" not in l and "-x /usr/bin/curl" not in l for l in lines):
        errors.append("fluid-ng-2fa-config : curl hors de setpriv")
    if not any(re.search(r"setpriv --reuid=nobody .*/usr/bin/python3 -I ", l) for l in lines):
        errors.append("fluid-ng-2fa-config : le jar du cœur doit se lire sous nobody")
    if any("python3" in l and "setpriv" not in l and "-x /usr/bin/python3" not in l for l in lines):
        errors.append("fluid-ng-2fa-config : python3 hors de setpriv")
    if "JAR=/usr/lib/fluid-ng-2fa/zetatwofactorauth.jar" not in text.splitlines():
        errors.append("fluid-ng-2fa-config : le lien ne vise pas le jar du paquet")
    if "root_owned_chain" not in text or text.count("root_owned_chain") < 3:
        errors.append("fluid-ng-2fa-config : écriture de root dans lib/ext sans contrôle de la chaîne")


def check_scripts(ctl, errors):
    # Le migrateur : Pre-Depends, preinst avec les éléments d'avant, postinst avec apres puis suite.
    if "Pre-Depends: fluid-ng-migrer\n" not in ctl["control"] + "\n":
        errors.append("control : Pre-Depends: fluid-ng-migrer attendu")
    brut_pre = ctl.get("preinst", "")
    appel = re.search(r"/usr/lib/fluid\-ng/fluid\-ng\-migrer avant fluid-ng-2fa((?:\s*\\\n|[^\n])*)", brut_pre)
    elements = sorted(re.findall(r"--(unite|chemin-ajout-seul|chemin|extension|renommer) (\S+)", appel.group(1))) if appel else None
    attendus = sorted([
        ("chemin", "/etc/zcs-ng-2fa"),
        ("chemin", "/var/lib/zcs-ng-2fa"),
        ("extension", "/opt/zimbra/lib/ext/zcs-ng-2fa"),
        ("renommer", "/etc/zcs-ng-2fa/zcs-ng-2fa.conf")
    ])
    if elements != attendus:
        errors.append(f"preinst : éléments {elements}, attendus {attendus}")
    if not re.search(r"\n\s+install\|upgrade\)\n", brut_pre):
        errors.append("preinst : l'appel doit être sous install|upgrade")
    brut_post = ctl.get("postinst", "")
    for attendu in ("/usr/lib/fluid-ng/fluid-ng-migrer apres fluid-ng-2fa\n", "/usr/lib/fluid-ng/fluid-ng-migrer suite fluid-ng-2fa"):
        if attendu not in brut_post:
            errors.append(f"postinst : « {attendu.strip()} » absent")
    if "voie=$?" not in brut_post or not re.search(r"\*\) exit 1 ;;", brut_post):
        errors.append("postinst : suite doit garder son code (voie=$?), et tout code autre que 0 et 1 faire échouer (exit 1)")
    i_apres, i_suite, i_reload = brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer apres"), brut_post.find("/usr/lib/fluid-ng/fluid-ng-migrer suite"), brut_post.find("daemon-reload")
    if not 0 <= i_apres < i_suite or (i_reload >= 0 and i_reload > i_apres):
        errors.append("postinst : apres vient après daemon-reload, et avant suite")
    # Un abandon d'installation ou de mise à jour (abort-install, abort-upgrade) ne fait rien : la garde est la
    # première commande du postrm, avant tout retrait et avant le rechargement de systemd.
    postrm_actif = [l.strip() for l in ctl.get("postrm", "").splitlines() if l.strip() and not l.strip().startswith("#")]
    if postrm_actif[:4] != ['set -e', 'case "$1" in', 'abort-install|abort-upgrade) exit 0 ;;', 'esac']:
        errors.append("postrm : un abandon (abort-install, abort-upgrade) doit sortir sans rien faire, en tête du script")
    for script in ("preinst", "postinst", "prerm", "postrm"):
        for l in code_lines(ctl.get(script, "")):
            if re.search(r"\bchown\b.*\bzimbra\b", l):
                errors.append(f"{script} : « {l.strip()} » (ZS-176)")
            if re.search(r"zmmailboxdctl|zmcontrol", l):
                errors.append(f"{script} : relance de Zimbra hors de fluid-ng-2fa-config : « {l.strip()} »")
            if re.search(r"/opt/zimbra", l) and not re.search(r"\[ -L /opt/zimbra/lib/ext/(fluid|zcs)-ng-2fa/", l) \
                    and "fluid-ng-migrer avant" not in l and "--extension /opt/zimbra/lib/ext/zcs-ng-2fa" not in l:
                errors.append(f"{script} : écrit ou lit sous /opt/zimbra : « {l.strip()} »")
    # First install: nothing is enabled, install only runs for an upgrade of an active module.
    install = [l for l in code_lines(ctl.get("postinst", "")) if "fluid-ng-2fa-config install" in l or "-L /opt" in l]
    if not install or not re.search(r'\[ -L /opt/zimbra/lib/ext/fluid-ng-2fa/zetatwofactorauth.jar \]', install[0]):
        errors.append("postinst : install hors d'une mise à jour d'un module actif")


def main():
    path = sys.argv[1]
    errors = []
    ctl = control(path)
    declared = {l[34:]: l[:32] for l in ctl["md5sums"].splitlines() if l}
    seen, dirs, contents = {}, {""}, {}
    for name, m, content in data(path):
        if m.uname != "root" or m.gname != "root" or m.uid or m.gid:
            errors.append(f"propriétaire {m.uname}:{m.gname} : {name}")
        parent = name.rsplit("/", 1)[0] if "/" in name else ""
        if name and parent not in dirs:
            errors.append(f"parent non émis avant : {name}")
        if m.mode & 0o6000 or m.mode & 0o022:
            errors.append(f"mode {m.mode:o} : {name}")
        if name.startswith("opt"):
            errors.append(f"sous /opt : {name}")
        if m.isdir():
            dirs.add(name)
            continue
        if not m.isfile():
            errors.append(f"type inattendu : {name}")
            continue
        if not name.startswith(ALLOWED_PREFIXES):
            errors.append(f"hors périmètre : {name}")
        seen[name] = hashlib.md5(content).hexdigest()
        contents[name] = content
    if seen != declared:
        errors.append(f"md5sums non conforme : {sorted(set(seen) ^ set(declared))[:5]}")
    for name in (JAR, CONFIG, COPYRIGHT, README, SOURCE_TAR):
        if name not in contents:
            errors.append(f"absent : {name}")
    if errors:
        return finish(ctl, errors)

    check_jar(contents[JAR], errors)
    if hashlib.sha256(contents[SOURCE_TAR]).hexdigest() != SOURCE["sha256_source_tar"]:
        errors.append("source correspondante différente de source.json")
    for patch, digest in SOURCE["patchs"].items():
        shipped = contents.get(f"{DOC}/source/{patch}")
        if shipped is None or hashlib.sha256(shipped).hexdigest() != digest:
            errors.append(f"correctif absent ou différent : {patch}")
    rights = contents[COPYRIGHT].decode()
    for expected in ("BTACTIC", "version 2 of the License", "/usr/share/common-licenses/GPL-2", SOURCE["commit"]):
        if expected not in rights:
            errors.append(f"copyright : « {expected} » absent")
    if "ne demande plus de second facteur" not in contents[README].decode():
        errors.append("README : l'effet de remove n'est pas dit")
    check_config(contents[CONFIG].decode(), errors)
    check_scripts(ctl, errors)
    fields = dict(l.split(": ", 1) for l in ctl["control"].splitlines() if ": " in l and not l.startswith(" "))
    if fields.get("Architecture") != "all" or fields.get("Version") != f"{SOURCE['version']}-{SOURCE['revision']}":
        errors.append("control : architecture ou version inattendue")
    if SOURCE["sha256_jar"] not in ctl["control"]:
        errors.append("control : empreinte du jar absente")
    core = f"zimbra-common-core-jar (>= {SOURCE['coeur_minimal']})"
    if core not in [d.strip() for d in fields.get("Depends", "").split(",")]:
        errors.append(f"control : Depends sans « {core} »")
    return finish(ctl, errors, len(seen))


def finish(ctl, errors, files=0):
    print("control :\n  " + ctl["control"].strip().replace("\n", "\n  "))
    print(f"\nfichiers : {files}")
    print("\nRÉSULTAT : " + ("conforme" if not errors else f"{len(errors)} anomalie(s)"))
    for e in errors[:30]:
        print("  ! " + e)
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
