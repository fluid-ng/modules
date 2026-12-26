# Le paquet fluid-ng-admin

Lot 4, 2026-11-08. Le paquet de la console, sur le contrat du paquet `fluid-ng-eas` (branche `fluid-ng-eas` de Fluid-NG) :
même forme, même outil de configuration, mêmes leçons. Le pourquoi de la console est dans
[la conception](conception.md), son usage dans [la mise en route](console.md).

## Ce qui est livré

La recette du paquet (`construire.py`, `ci.sh`, `verifier.py`, `racine/`, `debian/`, `source.json`) est dans `admin/paquet/` de ce dépôt, produite à chaque version de la GA : on ne la modifie pas ici.
`construire.py` prend `racine/` et `debian/` dans la recette, et `ci.sh` échoue d'abord si elle diffère de celle de l'arbre construit, en contenu ou en droits d'exécution ;
`construire.py` et `verifier.py` s'appuient sur `outils/deb.py` (`../../outils`), comme ceux d'EAS.
La liste de ce que chaque binaire de `cmd/` peut lier (`PERMIS`, dans `construire.py`) et les bornes des unités de l'agent ACME sont gardées par des essais qui lisent la recette, à `admin/paquet/` de ce dépôt.

**Les unités systemd ne sont pas dans ce dépôt.** Une seule source les porte : la recette du paquet que la version livre, sous les noms `fluid-ng-admin-…`. Trois essais Go en lisent les limites (`TestStopBound`, `TestRestartStopBound`, `TestUnitLimits`) dans le dossier que nomme la variable d'environnement `ZCSNG_UNITES_ADMIN` ; sans elle ils sont sautés, et le disent. Ici ils sautent ; la coupe de la version et la construction du paquet les jouent avec les unités de la recette, et refusent un essai sauté ou en échec.

| Fichier | Rôle |
|---|---|
| `source.json` | dans Fluid-NG seulement : version, révision `zcsngN`, commit de fluid-ng-front, chaîne Go, empreintes des trois binaires (`sha256_binaire` pour la console, `sha256_acme` et `sha256_acme_gestes` pour l'agent et ses gestes). Il nomme un commit de ce dépôt, et ne peut donc pas y vivre à jour : il n'y en a pas de copie ici |
| `construire.py` | construction reproductible et hors ligne, rapport JSON, SBOM CycloneDX |
| `verifier.py` | contrôle indépendant du `.deb` : contenu, binaires, unités, sockets, routes, `acme.conf`, rotation, scripts |
| `ci.sh` | la copie de Fluid-NG comparée à celle-ci, essais Go, govulncheck, deux constructions comparées, vérificateur, essai dans les deux Ubuntu |
| `essai-conteneur.sh` | le paquet installé et manœuvré dans un conteneur jetable, console et agent réels compris |
| `debian/` | `control.in`, `postinst`, `prerm`, `postrm` |
| `racine/usr/sbin/fluid-ng-admin-config` | `install`, `status`, `remove` |
| `racine/usr/lib/fluid-ng-admin/fluid-ng-admin-journal` | tient les deux journaux en ajout seul, celui de la console et celui de l'agent (verbes `-acme`), en root |
| `racine/usr/lib/fluid-ng-admin/fluid-ng-admin.admin.conf` | la route nginx de la console |
| `racine/usr/lib/fluid-ng-admin/fluid-ng-admin-acme.defi.conf` | la route du défi de Let's Encrypt, posée sous deux noms (ports 80 et 443) |
| `racine/usr/lib/fluid-ng-admin/acme.conf` | le modèle de `/etc/fluid-ng-admin/acme.conf`, les annuaires de l'agent, posé s'il manque |
| `racine/usr/lib/fluid-ng-admin/logrotate.in` | la rotation des deux journaux, rétention en paramètre |
| `racine/usr/lib/systemd/system/fluid-ng-admin.{service,socket}` | l'unité de la console et son socket (dans la recette du paquet que la version livre, pas dans ce dépôt) |
| `racine/usr/lib/systemd/system/fluid-ng-admin-acme*` | l'agent Let's Encrypt : son service, ses deux sockets, ceux des gestes et de la relance, et leurs instances (de même) |
| `racine/usr/share/doc/fluid-ng-admin/README.fluid-ng` | pour l'exploitant |

**Le second facteur est recommandé, pas exigé.** `control.in` dépend de `zimbra-proxy`, `e2fsprogs` et `logrotate`, et
*recommande* `fluid-ng-2fa (>= 0.9.5)` : le paquet s'installe sans lui. Sans
lui, la console démarre avec `-require-second-factor` à `false` (le défaut) : un administrateur sans second facteur se
connecte avec son mot de passe. Avec l'option à `true` et sans le paquet (`dpkg` ne le tient pas installé), elle refuse de
démarrer, code de sortie 2, en disant que le paquet manque ; un état de `dpkg` illisible refuse de même. `verifier.py` vérifie les
deux lignes de `control`.

Et, pour le chantier de l'installeur, le patch du point d'inclusion :
[zm-nginx-conf/0006-Include-module-routes-on-the-administration-port.patch](zm-nginx-conf/0006-Include-module-routes-on-the-administration-port.patch).

## Le contrat : install, status, remove

Les trois verbes d'EAS, pour que l'installeur traite tous les modules de la même façon. Ce que la demande appelait
`restaurer` et `etat` :
- **`status`** est l'état : une ligne par point, ceux de la console (`route`, `socket`, `service`, `sante`,
  `journal_ajout_seul`) puis ceux de l'agent (`acme`, `gestes`, `relance`, `route_acme`, `journal_acme_ajout_seul`) ;
  code 0 si tout est bon, 3 si le module est inactif, 1 s'il est à moitié en place. `route_acme` vaut `partielle`
  quand une seule des deux routes du défi est là. Depuis la 0.8.7, elle vaut `sans-port-80` quand les deux sont
  là mais que rien n'écoute sur le port 80 (lu dans `/proc/net/tcp` et `tcp6`), comme avec le proxy de Zimbra en
  mode `https` : Let's Encrypt ne joint pas le serveur en HTTP-01. Le code est alors 1 : un serveur laissé en
  `https` passe de 0 à 1 à la mise à jour. Le mode `redirect` du proxy écoute sur le port 80
  ([certificats.md](certificats.md) § 3.4).
- **la restauration** est dans `install` : l'état d'avant (routes, configuration, rotation, services) est sauvé
  avant toute écriture, et remis si nginx refuse (code 4), si la console ou l'agent ne répond pas (code 5), ou si
  l'un des deux journaux ne peut pas être mis en ajout seul (code 3). Ce qu'`install` a créé et laissé vide est
  retiré.
- **`remove`** rend l'état d'avant l'installation, sauf ce qui est voulu : la configuration
  (`/etc/fluid-ng-admin/fluid-ng-admin.conf` et `acme.conf`), reprise à la réinstallation comme chez EAS, et les deux
  journaux, qu'on n'efface jamais. C'est aussi la coupure d'urgence : arrêt d'abord, sans attendre le verrou ni
  zimbra. Seul un déploiement de l'agent en cours va d'abord au bout (15 min au plus).

```
fluid-ng-admin-config install [--zimbra URL] [--zimbra-nom NOM] [--zimbra-ca FICHIER] [--retention MOIS]
```

| Option | Par défaut | Contrôle |
|---|---|---|
| `--zimbra` | `https://127.0.0.1:7071` | `https://127.0.0.1:port` ou `https://[::1]:port` : une seule machine (voir l'unité) |
| `--zimbra-nom` | `zimbra_server_hostname`, lu sous zimbra | lettres, chiffres, points, tirets ; le certificat de 7071 est vérifié contre ce nom |
| `--zimbra-ca` | celle de la configuration, puis `/opt/zimbra/conf/ca/ca.pem` | jointe aux autorités du système, pas à leur place ; `""` : le système seul |
| `--retention` | 12 | 1 à 120 mois, pour les deux journaux. 12 par défaut, à valider |

Prérequis vérifiés, code 3 sinon : `nginx.d` à root sans écriture de groupe, nginx configuré, le port
d'administration du proxy ouvert, les points d'inclusion `*.admin.conf`, `*.http.conf` et `*.https.conf` présents,
le groupe zimbra, l'utilisateur fluid-ng-acme, et un système de fichiers qui accepte `chattr +a` sous `/var/log`.
Un point d'inclusion manque : le message le nomme, avec le gabarit qui devrait le porter, et donne la sortie,
mettre la GA de Fluid-NG à jour avec `install.sh`, dont le zimbra-proxy les porte tous les trois.

## L'unité

*Les noms de cette section sont ceux d'avant le renommage du paquet (`zcs-ng-admin-…`) : le paquet livré porte ses unités sous `fluid-ng-admin-…`, et elles ne sont plus dans ce dépôt.*

La console n'écoute sur **aucun port TCP**. Elle prend le socket `/run/fluid-ng-admin/admin.sock`, que systemd tient
(`fluid-ng-admin.socket`, `fluid-ng-admin:zimbra` en `0660`, répertoire à root) : seul nginx, sous zimbra, s'y
connecte. C'est plus strict qu'une écoute sur la boucle locale, qu'un autre compte local pourrait prendre pendant
une relance pour recevoir les mots de passe des administrateurs. `-proxy unix` croit le `X-Forwarded-For` de qui
arrive par ce socket, et la route n'y met que `$fluidng_client_addr`.

| Réglage | Pourquoi |
|---|---|
| `User=fluid-ng-admin`, créé par `postinst` | un utilisateur à elle, sans shell ni répertoire |
| `CapabilityBoundingSet=` vide, `AmbientCapabilities=` vide, `NoNewPrivileges=yes` | aucune capacité : en particulier pas `CAP_LINUX_IMMUTABLE`, qui retirerait l'ajout seul |
| `ProtectSystem=strict`, `ReadWritePaths=/var/log/fluid-ng/admin` seulement | la seule écriture possible ; ni `StateDirectory` ni `LogsDirectory` (le vérificateur le refuse) |
| `IPAddressDeny=any`, `IPAddressAllow=localhost` | elle ne joint que la machine : mailboxd sur 127.0.0.1:7071. Le multiserveur élargira cette liste et `--zimbra` ensemble |
| `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX` | IP pour mailboxd, Unix pour le socket et journald |
| `ExecStartPre=+…fluid-ng-admin-journal preparer` | en root, hors du bac à sable : remet le journal en ajout seul à chaque démarrage ; s'il n'y parvient pas, la console ne démarre pas |
| `ExecReload=/bin/kill -HUP $MAINPID` | la rotation : la console rouvre son journal |
| le reste, comme EAS | `ProtectHome`, `PrivateTmp`, `PrivateDevices`, `ProtectProc=invisible`, `ProtectKernel*`, `RestrictNamespaces`, `MemoryDenyWriteExecute`, `SystemCallFilter=@system-service`, `UMask=0077`… |

Ni le paquet ni ses mises à jour n'activent rien : seul `install` le fait, et une mise à jour relance un module
actif (la route fait foi), jamais un module coupé.

## L'agent Let's Encrypt

Son pourquoi et son détail sont dans [certificats.md](certificats.md) (§ 3 et § 9). Ce que le paquet pose :

| Unité | Ce qu'elle tient |
|---|---|
| `fluid-ng-admin-acme.service` | l'agent, sous `fluid-ng-acme`, que `postinst` crée comme `fluid-ng-admin`. `StateDirectory=fluid-ng-admin-acme` en `0700` (les clés des comptes ACME), et pour seule autre écriture `/var/log/fluid-ng/admin-acme`. Aucune capacité. Il joint Let's Encrypt, le DNS et les adresses du nom du serveur : son `Dialer` refuse toute autre destination, et l'unité les adresses de lien local |
| `fluid-ng-admin-acme.socket` | `/run/fluid-ng-admin-acme/console.sock`, `fluid-ng-acme:fluid-ng-admin` en `0660` : la console seule y entre |
| `fluid-ng-admin-acme-defi.socket` (devenu `…-challenge`, voir [noms-internes.md](noms-internes.md)) | `/run/fluid-ng-admin-acme/defi.sock`, `fluid-ng-acme:zimbra` en `0660` : nginx y relaie le défi HTTP-01 |
| `fluid-ng-admin-acme-gestes.socket`, `fluid-ng-admin-acme-relance.socket` (devenus `…-actions` et `…-renewal`, voir [noms-internes.md](noms-internes.md)) | `/run/fluid-ng-admin-acme-gestes/gestes.sock` et `relance.sock`, `root:fluid-ng-acme` en `0660` : l'agent seul y entre. Chaque connexion lance une instance (`…@.service`) sous zimbra, pour les gestes de Zimbra que l'agent demande (§ 3.3 de certificats.md) |

Comme la console, l'agent prépare son journal en root avant chaque démarrage (`ExecStartPre=+…preparer-acme`), et
le rouvre sur `reload`. Son arrêt attend la fin d'un déploiement en cours (`TimeoutStopSec=930s`) : un déploiement
va au bout. La console le joint par défaut sur `console.sock` (`-acme`) : son unité n'a rien à passer.

## Le journal d'audit

### Qui peut quoi

| Chemin | Propriétaire, mode | Attribut |
|---|---|---|
| `/var/log/fluid-ng` | `root:root 0755` | |
| `/var/log/fluid-ng/admin` | `root:fluid-ng-admin 0750` | |
| `audit.jsonl` | `root:fluid-ng-admin 0660` | `+a` |
| `audit.jsonl-AAAAMMJJ-<secondes>` (tournés) | `root:fluid-ng-admin 0440` | `+a` |
| `/var/log/fluid-ng/admin-acme` | `root:fluid-ng-acme 0750` | |
| `acme.jsonl` | `root:fluid-ng-acme 0660` | `+a` |
| `acme.jsonl-AAAAMMJJ-<secondes>` (tournés) | `root:fluid-ng-acme 0440` | `+a` |

Le journal de l'agent suit les mêmes règles que celui de la console, avec son groupe : le même outil le tient (les
verbes `-acme`), un second bloc de la même rotation le tourne, et `fluid-ng-admin audit verifier` vérifie sa chaîne.

Le service ne crée, ne renomme ni n'efface rien dans le répertoire, et ne peut qu'ajouter au fichier courant. Il lit
le dernier fichier tourné, pour reprendre la chaîne après une rotation faite pendant qu'il était arrêté. Root
lui-même ne peut ni tronquer ni effacer un fichier en ajout seul sans retirer l'attribut d'abord. zimbra n'y lit
rien.

C'est un écart avec la conception (§ 5.2), qui donnait le fichier à `fluid-ng-admin` en `0640` : propriétaire, le
service pourrait en changer le mode. À root, il ne le peut pas.

Mesuré dans l'essai, sous le vrai utilisateur du service : troncature, ouverture en écriture sans ajout, retrait
d'`O_APPEND` sur un descripteur ouvert (`fcntl`), `ftruncate`, effacement, renommage, `chattr -a`, création d'un
autre fichier, tous refusés ; troncature et effacement refusés à root aussi ; taille inchangée et chaîne intacte
après ces tentatives.

### Qui pose l'attribut

`fluid-ng-admin-journal`, en root seulement, appelé à quatre moments :
- `install`, avant toute autre écriture : sans ajout seul, rien n'est installé ;
- l'unité, avant chaque démarrage (`ExecStartPre=+`) : un attribut retiré à la main revient, ou la console reste
  arrêtée ;
- logrotate, autour de chaque rotation (ci-dessous).

### Un seul écrivain

La console prend un verrou exclusif (`flock`) sur le fichier avant d'en lire la dernière ligne. Une seconde console
sur le même journal refuse de démarrer : chacune aurait enchaîné ses lignes à sa propre dernière, et la chaîne
aurait fourché. C'est l'essai du paquet qui l'a montré, avec deux lancements qui se chevauchaient.

### Copie dans journald

Chaque ligne part aussi dans journald par son protocole natif, une entrée par ligne :
`FLUIDNG_AUDIT_ACTION`, `_PHASE`, `_RESULTAT`, `_CODE`, `_ADMIN`, `_IP`, `_SESSION`, `_CIBLE`, `_CIBLE_TYPE`, `_ID`,
`_EMPREINTE`, `_PREC`, et la ligne entière dans `FLUIDNG_AUDIT_LIGNE`. Un refus ou une erreur sort en priorité
`warning`.

```sh
journalctl -u fluid-ng-admin FLUIDNG_AUDIT_ACTION=account.modify
journalctl -u fluid-ng-admin FLUIDNG_AUDIT_ADMIN=admin@exemple.fr -o verbose
```

Les entrées écrites avant le renommage en Fluid-NG portent l'ancien nom de ces champs, `ZCSNG_AUDIT_*`, et l'ancien
identifiant `zcs-ng-admin` : pour remonter avant la GA de renommage, la requête prend l'ancien nom. Le registre qui
fait foi, le journal d'audit chaîné, ne change pas : ses lignes sont les mêmes avant et après.

Le fichier fait foi : une panne de journald n'arrête pas la console, elle le dit une fois et la ligne passe par la
sortie d'erreur, que journald lit aussi. Hors de systemd (démo, terminal), la copie va à la sortie d'erreur.

Nouveau aussi : une ligne `console.start` à chaque démarrage, et `console.stop` à l'arrêt, après dix secondes
laissées aux actions en cours.

### Rotation et rétention

`/etc/logrotate.d/fluid-ng-admin`, écrit par `install` : mensuelle, `dateext` en `-AAAAMMJJ-<secondes>`, ni
`copytruncate` (il tronquerait un fichier en ajout seul) ni compression (la vérification lit les fichiers tels quels).
`rotate` vaut `--retention`. Les secondes évitent qu'une seconde rotation forcée le même jour (`logrotate -f`) soit
refusée, son nom étant déjà pris ; les noms se trient toujours dans l'ordre du temps, anciens noms en `-AAAAMMJJ`
compris, ce dont logrotate (le plus ancien est effacé) et la console (la chaîne reprend au dernier) ont besoin.

L'ordre de logrotate (3.19, lu dans `logrotate.c`) est : `firstaction`, suppression des fichiers en surnombre,
`prerotate`, renommage et création, `postrotate`, suppression du plus ancien, `lastaction`. D'où :

| Étape | Appel | Effet |
|---|---|---|
| `firstaction` | `avant-rotation` | retire `+a` du courant et des tournés, pour que logrotate puisse renommer et effacer |
| `postrotate` | `apres-rotation` | `+a` sur le nouveau fichier, `systemctl reload`, puis attend la ligne `journal.join` : la console ne tient plus l'ancien |
| `lastaction` | `fin-rotation` | `+a` et `0440` sur les tournés qui restent |

Entre `firstaction` et `postrotate`, quelques millisecondes une fois par mois, le fichier courant n'est pas en ajout
seul ; la copie dans journald couvre cet intervalle. La rétention efface bien des fichiers qui étaient en ajout seul
(vérifié avec le vrai logrotate).

Le journal ne part jamais avec le paquet, pas même avec `purge`, qui le dit.

## La route et le point d'inclusion

`fluid-ng-admin.admin.conf`, déposé dans `/etc/fluid-ng/nginx.d` :

```nginx
location ^~ /ngadmin/ {
    proxy_pass            http://unix:/run/fluid-ng-admin/admin.sock:;
    proxy_set_header      X-Forwarded-For $fluidng_client_addr;
    proxy_set_header      X-Forwarded-Proto https;
    client_max_body_size  1m;
    proxy_read_timeout    330s;   # zmcertmgr, et les contrôles de Let's Encrypt (5 min au plus)
    …
}
location = /ngadmin { return 301 /ngadmin/; }
```

Le suffixe `.admin.conf` est nouveau : aujourd'hui, nos gabarits n'incluent que `*.https.conf`, `*.http.conf` et
`*.global.conf`. Le patch 0006 l'ajoute aux deux gabarits du port d'administration
(`nginx.conf.web.admin.default.template` et `nginx.conf.web.admin.template`), avant leur premier `location`, comme
pour `*.https.conf`. Il s'applique sur 0001 à 0005 de `sources/zm-nginx-conf/10.1.21/` : l'arbre obtenu avant lui
est bien celui du fichier `arbre` de Fluid-NG (`29883cd…`).

Un suffixe à part, plutôt que `*.https.conf` : une route pour les administrateurs ne doit jamais arriver sur le
port 443, et une route du webmail jamais sur 9071.

Côté Fluid-NG (lot 5, branche locale `fluid-ng-admin`, partie de `fabrication`) :
1. le patch est dans `sources/zm-nginx-conf/10.1.21/`, et `arbre` vaut `b153b83…` : la série rejouée depuis
   `10.1.12`, comme le fait `outils/conteneur/preparer-sources.sh`, le donne ;
2. `docs/installeur.md` a sa ligne au tableau des points d'inclusion ;
3. `essais/archive.py`, A5, vérifie le point d'inclusion dans les gabarits ; `essais/serveur.py`, F11, vérifie
   la console sur 9071, et son absence sur 443, une fois la route posée ;
4. l'installeur la met en service par `MODULES=fluid-ng-admin`, sans changement : il appelle
   `<module>-config install` et `status`. Le pare-feu n'ouvre déjà 9071 qu'à `ADMIN_NETWORKS`.

`install` vérifie que le point d'inclusion est là, dans les fichiers que génère zmproxyconfgen : sans lui, la route
serait posée sans erreur et la console resterait injoignable.

**La route du défi de Let's Encrypt** : `fluid-ng-admin-acme.defi.conf`, déposé sous deux noms,
`fluid-ng-admin-acme.http.conf` (port 80) et `fluid-ng-admin-acme.https.conf` (port 443). Les gabarits web les incluent
déjà, dans le bloc par défaut et dans ceux des domaines :

```nginx
location ^~ /.well-known/acme-challenge/ {
    limit_except GET { deny all; }
    proxy_pass            http://unix:/run/fluid-ng-admin-acme/defi.sock:;
    proxy_set_header      Host $host;
    proxy_set_header      X-Forwarded-For "";
    client_max_body_size  1k;
    proxy_read_timeout    10s;
}
```

`install` vérifie de même les points d'inclusion `*.http.conf` et `*.https.conf`, dans les deux gabarits web par
défaut : sans eux, la route du défi n'aurait pas d'effet, et aucune commande n'aboutirait.

## Construction

Reproductible et hors ligne, comme EAS : `GOTOOLCHAIN=local GOPROXY=off`, `-trimpath -buildvcs=false
-ldflags=-buildid=`, `CGO_ENABLED=0`, linux/amd64. Chacun des trois binaires est comparé à sa somme de
`source.json` (`sha256_binaire`, `sha256_acme`, `sha256_acme_gestes`), et le rapport JSON les redonne
(`sha256_binaires`).

- **Les modules viennent de `vendor/`**, en `-mod=vendor`, avec un cache de modules vide. Un module absent de
  `vendor/` arrête la construction au lieu d'être pris dans le cache du poste. C'est le `vendor/` du webmail, aux
  mêmes versions.
- **Ce que lie chaque binaire de `cmd/`** est contrôlé avant la construction (`go list -deps`), contre la liste
  `PERMIS` de `construire.py`. Une entrée de la liste est un module entier, ou un paquet par son chemin complet.
  Tous les binaires de `cmd/` sont contrôlés, même ceux qui ne vont pas dans ce paquet :
  - la console lie `golang.org/x/text`, par `internal/zimbra` et `internal/mail` (lecture des CSV de contacts
    importés, surlignage de la recherche). Elle lie aussi trois paquets de `golang.org/x/net`, par
    `internal/zimbra`, pour lire un corps HTML tel qu'envoyé : `html`, `html/atom` et `html/charset`. Sa liste
    nomme ces trois paquets, pas le module : un autre paquet de `x/net` arrêterait la construction. htmx est un
    fichier embarqué ;
  - l'agent de Let's Encrypt lie `golang.org/x/crypto` (son client ACME) et `golang.org/x/net` (les messages DNS de
    sa vue publique) ;
  - le copyright du paquet porte la licence du module de chaque entrée des listes de la console et de l'agent, une
    fois par module ;
  - les gestes de Let's Encrypt et le correcteur ne lient que la bibliothèque standard et le module : leur liste est
    vide, et un paquet d'un autre module arrête la construction ;
  - la console du cœur (`console2`) lie en plus `rsc.io/qr`, pour dessiner le QR code du second facteur
    (`internal/qrcode`, son seul usage) ;
  - le webmail (`front`) et la passerelle (`fluid-ng-gateway`, et `gateway-vmtest` et `gateway-testmodule` qui
    l'essaient) ont la même liste, les sept modules du webmail ;
  - un lien hors de la liste, ou un binaire sans liste, arrête la construction.

| | |
|---|---|
| version | 0.8.0 (Let's Encrypt), construite le 2026-11-30 |
| commit | `f554d6bab1bd5e9e1fd2fa502af78a37c63481ed` |
| Go | go1.27.4 |
| `fluid-ng-admin` | `ef39c4f75bbf940467f4ca8987802d55a679b60b2327919d8adfafca4304365e` |
| `fluid-ng-admin-acme` | `0afa705f590da8ae1d1f47963b301a384a1f9bcb91a0b9661271b9bdec8c76f8` |
| `fluid-ng-admin-acme-gestes` | `afe18336ff7cc9d6b2fd76faa33888a426314ec5ebe08f6b6036cdd6eb94613a` |
| `data.tar.zst` du paquet | `9f296d81cb5efd1bc6dbb2f86f066bededf9bf116d30eb98d9d6ca82b2aac479` |

Le paquet de la 0.8.0 est construit à ce commit, et porte ces fichiers.
- **Les trois binaires** ont été construits sur deux machines, deux fois sur chacune, avec les mêmes sommes.
  govulncheck v1.10.0 ne trouve aucune vulnérabilité connue dans les trois commandes.
- **`data.tar.zst`** tient tout ce que le paquet installe. Il ne dépend pas du numéro de version, mais du commit :
  le fichier `copyright` le nomme, et l'heure des fichiers est la sienne. Les essais ci-dessous l'ont installé
  tel quel.

La 0.2.0 (commit `7cb15d0`) donnait le binaire `3032147b…` et le paquet `46d975ff…`. La 0.1.0 (commit
`f169461`) donnait le binaire `8c714255…` et le paquet `b24eb672…`.

La révision suit `docs/fabrication.md` (« Versions ») : `-zcsngN` pour les paquets de `paquets/`.

## Essais faits

| Essai | Résultat |
|---|---|
| la copie de Fluid-NG comparée, en tête de `ci.sh` | 19 mutations arrêtent `ci.sh` avant les essais Go : un octet changé au début, au milieu ou à la fin de `logrotate.in`, `fluid-ng-admin-journal`, `fluid-ng-admin.admin.conf` et `README.fluid-ng`, d'un côté ou de l'autre ; un octet de `debian/postinst` ou de `ci.sh` ; un droit d'exécution retiré ; un fichier en trop ou manquant. Sans changement, ou avec un autre `source.json`, `ci.sh` passe la comparaison |
| `go test -race` de `cmd/admin`, `internal/console`, `internal/zimbra` | passent ; nouveaux : socket de systemd, `-sante`, proxy `unix`, copie dans journald (faux socket), panne de journald, reprise de la chaîne après rotation, un seul écrivain |
| deux constructions | octet pour octet identiques |
| `verifier.py` | conforme ; et sur un paquet abîmé exprès (sans `IPAddressDeny`, écoute TCP, `copytruncate`, `postrm` qui efface le journal) : six anomalies, les quatre défauts trouvés |
| `essai-conteneur.sh`, Ubuntu 22.04 (image épinglée de Fluid-NG) | conforme, 257 contrôles, rotation rejouée dans l'ordre de logrotate |
| `essai-conteneur.sh`, Ubuntu 24.04 | conforme, 257 contrôles |
| sur une VM d'essai, un serveur Zimbra 10.1 sous Ubuntu 22.04 : le paquet posé par `dpkg -i`, puis `fluid-ng-admin-config install` et `status` | conforme : les trois binaires de la double construction ; 7 unités actives, 5 sockets en 660, `acme.conf` égal au modèle, aucun drop-in ; `/ngadmin/` répond sur 9071, pas sur 443 ; l'agent en bonne santé |
| sur la même VM, contre Pebble v2.10.3 ([certificats.md](certificats.md), § 13.3) | conforme : A1, le compte ; A2 et A20, un certificat obtenu en mode `redirect`, le défi suivant la redirection vers 443, puis servi sur 443, 993, 995, 9071, 465, 25, 587, 143 et 110 après `recharger` (second rechargement du § 6.11 compris) ; une chaîne complétée par la racine du magasin du système ; A15, sauf le départ de la clé après 24 h : arrêté pendant la partie ACME, l'agent ne déploie rien et ne passe pas de seconde commande ; arrêté après `deployer`, il attend la vérification et écrit la fin de l'opération avant de s'arrêter. 4 commandes, 3 certificats |
| `essai-conteneur.sh`, Ubuntu 22.04 avec logrotate 3.19.0 (0.2.0, pas rejoué depuis) | conforme, 149 contrôles : vraie rotation, rétention qui efface des fichiers en ajout seul |

Pour le dernier, logrotate a été installé dans le conteneur depuis l'archive Ubuntu, après contrôle des dates
(règle des 8 jours) : logrotate 3.19.0-1ubuntu1.1 du 2022-05-25, libpopt0 1.18-3build1 et cron 3.0pl1-137ubuntu3
de mars 2022. L'essai de `ci.sh` reste hors ligne : sans logrotate dans l'image, il rejoue la rotation.

Le conteneur demande `--cap-add CAP_LINUX_IMMUTABLE` : sans lui, `chattr +a` est refusé, et l'essai le dit et
s'arrête.

## Ce que l'essai en conteneur ne montre pas

- **Le durcissement de l'unité** : la doublure de systemctl lance le service sous son utilisateur, avec son socket
  et son `ExecStartPre`, mais n'applique ni `ProtectSystem`, ni `IPAddressDeny`, ni le filtre d'appels système. Sur
  la VM : `systemd-analyze security fluid-ng-admin.service`, et une connexion réelle (voir
  [essais-vm.md](essais-vm.md), partie B).
- **La copie dans journald** sous systemd : essayée en Go contre un faux socket, pas contre le vrai journald.
- **nginx** : la route n'est pas chargée par un vrai nginx. Sur la VM, partie B.
- **L'agent Let's Encrypt au travail** : l'essai le lance sous `fluid-ng-acme`, avec ses deux sockets nommés et son
  répertoire d'état, et vérifie qui entre dans chaque socket. Mais l'agent n'y reçoit aucune demande : ni ACME, ni
  Zimbra, ni les gestes sous zimbra. Cela se fait sur une VM d'essai, contre Pebble
  ([certificats.md](certificats.md), § 13.3). Pour la 0.8.0, A1, A2, A20 et A15 (sauf le départ de la clé après 24 h)
  y sont passés (« Essais faits »).
