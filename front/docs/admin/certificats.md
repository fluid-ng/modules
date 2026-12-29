# Console d'administration : Let's Encrypt, l'auto-signé et le rechargement

Conception de la 0.8, partie de la 0.7.5. « Établi » : lu dans la source, ou mesuré sur un serveur d'essai.
« À vérifier » : à confirmer sur une VM d'essai avant le code (§ 12).

> **Noms d'avant.** Les gestes, les clés JSON, les mots, les routes, les unités et les sockets de l'agent ont des noms anglais depuis la mise à jour qui suit la 0.8.4 ; les noms de ce document sont ceux d'avant. La table ancien → nouveau est dans [noms-internes.md](noms-internes.md).

## Résumé

- **Ce que fait la 0.8**, sur le serveur de la console :
  - obtenir un certificat de Let's Encrypt et le renouveler : de lui-même par défaut (0.8.4), à la main au choix de
    l'administrateur, certificat par certificat ;
  - le retirer, pour revenir au certificat d'avant ou à un auto-signé ;
  - poser un auto-signé ;
  - mettre `autodiscover.<domaine>` et `autoconfig.<domaine>` dans le certificat quand ces noms mènent au serveur.
- **Le nouveau certificat sert sans geste.** Le proxy et le MTA se rechargent dès le déploiement, sans coupure. Ce
  qui coupe attend une fenêtre de nuit, réglable dans la console : LDAP et mailboxd redémarrent ensemble, en une
  minute environ (§ 6.10). Il n'y a aucune tâche planifiée à poser.
- **Trois pièces :**
  - **la console**, dont le bac à sable ne change pas : elle ne joint que la machine et ne garde aucun état ;
  - **un agent**, `fluid-ng-admin-acme`. Il parle à Let's Encrypt, répond au défi HTTP-01 et tient l'état. Il ne
    détient ni clé de certificat, ni secret de Zimbra ;
  - **les gestes** : deux services sous l'utilisateur zimbra, lancés à chaque demande de l'agent, qui ne savent
    faire qu'une liste fermée de choses. L'un crée une clé et sa demande, déploie, revient en arrière, pose un
    auto-signé, lit les domaines et l'état du jeu commercial. L'autre recharge le proxy et le MTA, et redémarre LDAP
    et mailboxd. Ils ne diffèrent que par leur bac à sable (§ 3.3).
- **La clé du certificat naît sous zimbra et y reste.** L'agent ne voit que la demande (CSR) et le certificat, qui
  sont publics.
- **Le serveur reste juge des gestes d'un administrateur.** La console passe son jeton à l'agent, qui interroge
  Zimbra (`CheckRight`) avant d'agir. Le renouvellement automatique agit sans administrateur : il refait ce qu'un
  administrateur a décidé, et le journal garde qui et quand (§ 3.6).

## 1. Les besoins

| | Besoin |
|---|---|
| B1 | Obtenir un certificat de Let's Encrypt pour le serveur, par HTTP-01, sans arrêter le proxy |
| B2 | Le renouveler : automatique par défaut, à la main au choix de l'administrateur, certificat par certificat |
| B3 | Le retirer, avec un retour clair : au certificat précédent, ou à un auto-signé |
| B4 | Le proxy reprend le nouveau certificat sans geste à la main ni tâche planifiée |
| B5 | `autodiscover.<domaine>` et `autoconfig.<domaine>` entrent dans le certificat quand ces noms pointent sur le serveur |
| B6 | Poser un auto-signé |
| B7 | L'administrateur accepte les conditions de Let's Encrypt et donne l'adresse de contact |

Déjà décidé :
- **le profil classique** de Let's Encrypt, pas les certificats de 6 jours ;
- **mailboxd redémarre dans une fenêtre de nuit**, réglable dans la console ;
- **un seul serveur d'abord**, plusieurs en 0.9 ;
- **la bibliothèque `golang.org/x/crypto/acme`**, qui finalise une commande avec une CSR fournie.

## 2. Ce qui existe dans la 0.7.5 (établi)

- **« Certificats »** lit, pour chaque serveur, le certificat en service de ldap, mailboxd, mta et proxy
  (`GetCertRequest`). La carte renvoie à zmcertmgr pour imapd.
- **Le certificat commercial**, sur le serveur de la console :
  - `GenCSRRequest` crée la clé sur le serveur et dans l'annuaire, à la place de la précédente ;
  - le certificat signé et sa chaîne sont collés, vérifiés, puis posés par `InstallCertRequest` type `comm` ;
  - la console ne redémarre rien : « le certificat sert après `zmcontrol restart` ».
- **Aucun auto-signé** : la console ne sait pas en poser.
- **L'unité de la console** :
  - `User=fluid-ng-admin` ;
  - `IPAddressAllow=localhost` ;
  - `ProtectSystem=strict`, avec pour seule écriture `/var/log/fluid-ng/admin` ;
  - aucun `StateDirectory`, et le vérificateur du paquet le refuse.
- **Les routes des modules** : `/etc/fluid-ng/nginx.d/*.http.conf` est inclus dans les blocs du port 80, celui par
  défaut et ceux des domaines, avant les `location` de Zimbra. `zmproxyctl reload` suffit après l'ajout d'un
  fichier.
- **Mesuré sur un serveur d'essai**, pour un certificat neuf :
  - le rechargement du proxy suffit pour 443, 993, 995 et 9071 ;
  - celui du MTA suffit pour 25, 465 et 587 ;
  - 7071 et 8443 attendent un redémarrage de mailboxd ;
  - LDAP n'a pas été observé.
- **`zmcertmgr deploycrt comm` sans fichiers régénère d'abord `commercial.crt` et `commercial.key` depuis
  l'annuaire.** Le même essai l'a montré : après un auto-signé, l'annuaire ne tient plus le certificat commercial,
  ni sa clé. D'où deux règles :
  - toujours passer la clé, le certificat et la chaîne ;
  - garder nos propres copies.
- **L'Autodiscover est celui de Zimbra.** Le proxy relaie `/Autodiscover` à mailboxd, quel que soit le nom
  demandé. Il annonce `zimbraPublicServiceHostname`, que l'installeur règle sur 443 en https.

## 3. Architecture

### 3.1 Pourquoi une pièce de plus

| ACME demande | La console |
|---|---|
| Internet, pour joindre Let's Encrypt | ne joint que la machine. Elle tient les sessions des administrateurs : une sortie vers Internet laisserait une faille les envoyer dehors |
| Un état qui dure : clé du compte, historique | n'en a aucun |
| D'agir sans administrateur, pour le renouvellement automatique | n'agit qu'avec le jeton de l'administrateur connecté |
| De recharger le proxy et le MTA, et de redémarrer LDAP et mailboxd | n'a aucun privilège |

D'où deux pièces nouvelles, chacune avec le moins possible :
- **l'agent** a le réseau et un état, mais aucun privilège ;
- **les gestes** ont le privilège de zimbra, sans réseau à eux et sans autre état que des copies de clés.

### 3.2 L'agent

- **Binaire et compte** : `fluid-ng-admin-acme` (`cmd/admin-acme`), dans le paquet fluid-ng-admin, à la même version.
  Il tourne sous l'utilisateur `fluid-ng-acme`.
  - C'est le seul binaire qui lie `golang.org/x/crypto/acme`. La console ne lie rien de plus pour Let's Encrypt :
    ce qu'elle lie est dans [paquet.md](paquet.md#construction), « Construction ».
- **L'état** : `StateDirectory=fluid-ng-admin-acme`, en `0700`. Il garde :
  - `compte-production.key` et `compte-essai.key` (EC P-256, `0600`) ;
  - `etat.json` (`0600`) : la fenêtre, le redémarrage en attente, les certificats obtenus depuis 7 jours, pour la
    limite (§ 6.4), l'adresse des comptes (§ 6.1) et, depuis la 0.8.4, l'enregistrement du certificat de l'agent
    (`renouvellement`, § 6.5). Il est réécrit en entier à chaque changement, ou pas du tout. Il est lu strictement :
    un état que l'agent ne comprend pas, d'une version plus récente par exemple, l'arrête au lieu d'être pris pour un
    état vide.
- **Les certificats eux-mêmes** ne sont pas gardés par l'agent. Les gestes tiennent le jeu en service et les
  précédents (§ 4.4), et le journal de l'agent garde l'empreinte de chaque certificat qu'il obtient et déploie (§ 7).
- **La version de l'état.** La 0.8.4 écrit la version 2. Elle lit la 1 et la 2, et refuse toute autre.
  - **Une porte à sens unique.** Une fois la 0.8.4 posée, l'agent passe son état en version 2 (ci-dessous). L'agent
    de la 0.8.3 la refuse (« version 2, l'agent lit la 1 ») et ne démarre plus : remettre le paquet 0.8.3 ne suffit
    pas. Le retour en arrière passe par l'instantané de la machine pris avant la mise à jour. Retirer `etat.json` à
    la main n'en est pas un : il perd l'historique de la limite et l'adresse des comptes.
  - **Le passage de la 1 à la 2.** Un état v1 ne dit pas quel certificat est celui de l'agent : il ne garde que les
    noms et la date des certificats de 7 jours. Tant que l'état lu est en version 1, la minuterie (§ 6.10) fait le
    passage à chaque tour, sous le verrou des actions, et l'agent garde la version 1 à chaque autre écriture. Elle
    lit le certificat que sert 443 (TLS sur 127.0.0.1, le nom du serveur en SNI, comme pour la dérive, § 6.5). Il
    est celui de l'agent si son journal, fichiers tournés compris (§ 9), a une ligne `deploiement` réussie
    d'« Obtenir » ou de « Renouveler » qui porte son empreinte.
    - Alors l'agent écrit son enregistrement, et l'état en version 2 : l'environnement de cette ligne, la taille de
      clé et les noms lus du certificat, son début et sa fin, le mode automatique, une échéance tirée à ce
      moment-là (§ 6.5), et la date du passage (`repris`). Une échéance déjà passée est tirée de nouveau, entre
      1 h et 24 h après le passage (§ 6.5) : la mise à jour ne lance aucune commande pendant l'intervention. Les
      lignes sont celles d'une décision prise seule (§ 7), sous l'action `certificate.acme.mode`, et la page le
      montre.
    - Les noms : les décochés sont les noms proposés du moment que le certificat ne porte pas, et les saisis, les
      noms du certificat que la règle ne propose pas. Les deux s'établissent au premier renouvellement, contre les
      noms que ses contrôles proposent. Ce renouvellement redemande donc exactement les noms en service, sauf ceux
      que la règle écarte ce jour-là (§ 5.4). Un nom qui pointe depuis la dernière commande compte comme décoché :
      rien ne change en silence. La page le montre, et un administrateur peut le recocher.
    - Sinon, rien n'est enregistré, et l'état passe en version 2 sans enregistrement : aucun certificat de l'agent
      n'est en service, et la page le dit. C'est le cas d'un certificat posé hors de l'agent, ou dont la ligne a
      quitté le journal, quand la rétention réglée est plus courte que la vie du certificat. Il faut alors commander
      de nouveau.
    - Un 443 muet, ou un journal qui ne se lit pas : rien n'est conclu, l'état reste en version 1, et le tour
      suivant réessaie. L'échec est dit une fois. Une commande déployée entre-temps fait le passage elle-même : son
      enregistrement est celui du nouveau certificat.
    - Raison : seule une empreinte que l'agent a écrite en déployant prouve que le certificat est le sien. Un émetteur
      Let's Encrypt ne suffit pas : un certificat posé par un autre client ACME passerait pour le sien, et serait
      renouvelé sans que personne l'ait choisi.
- **Le journal** : `/var/log/fluid-ng/admin-acme/acme.jsonl`.
  - C'est le format et la chaîne d'empreintes de `audit.jsonl`, en ajout seul, posés par le même outil
    (`fluid-ng-admin-journal`, étendu à ce second fichier).
  - La chaîne n'a qu'une mise en œuvre, `internal/auditchain`, que la console et l'agent appellent tous deux. Elle
    n'utilise que la bibliothèque standard. L'écrivain de l'agent contrôle chaque ligne avant de l'écrire : un seul
    objet JSON, sur une ligne, qui porte l'empreinte de la précédente. Une ligne refusée n'est pas écrite, et une
    écriture qui échoue arrête le journal jusqu'au redémarrage.
  - Un seul écrivain, par un verrou exclusif.
  - Une copie va dans journald, avec les champs de l'agent (§ 7). Le transport n'a lui aussi qu'une mise en œuvre,
    `internal/journald`, partagée avec la console et en bibliothèque standard seule : la connexion, le délai par
    envoi, l'attente courte et l'encodage. Un journald qui ne lit plus n'arrête pas l'agent. Une copie l'attend 1 s
    au plus, puis 5 ms tant qu'aucune ne passe. L'échec est dit une fois, et le fichier tient chaque ligne.
- **Deux sockets, tenus par systemd :**
  - `console.sock`, `fluid-ng-acme:fluid-ng-admin` en `0660` : les demandes de la console, en HTTP sur le socket, comme
    pour fluid-ng-eas ;
  - `defi.sock`, `fluid-ng-acme:zimbra` en `0660` : nginx y relaie `/.well-known/acme-challenge/`.
- **Le réseau.** L'agent ne joint que :
  - la boucle locale : mailboxd sur 7071 pour `CheckRight`, les ports du serveur pour voir ce qu'ils servent, et
    nginx sur 80 et 443 pour la sonde ;
  - LDAP sur 389 et 636, à une adresse de la machine elle-même, pour voir ce qu'il sert (§ 6.11) : slapd n'écoute
    pas toujours sur la boucle locale. Le `Dialer` n'ouvre 389 et 636 que vers une adresse des interfaces de la
    machine, la boucle locale d'abord, et chaque autre port que vers 127.0.0.1 ;
  - les serveurs DNS du système, sur le port 53 (§ 5.2) ;
  - l'hôte de l'annuaire ACME configuré, sur son port : 443 pour Let's Encrypt ;
  - pour la sonde publique (§ 5.3), les adresses du nom du serveur, sur les ports 80 et 443 seulement ;
  - pour la vue publique du DNS (§ 5.2), le port 53, en UDP et en TCP, de toute adresse publique : les serveurs
    racine, puis ceux des délégations. Le `Dialer` refuse le port 53 vers une adresse non publique, hors des
    serveurs DNS du système, des racines du banc (`--dns-racines`) et des plages du banc (`--plages-publiques`).

  C'est le code qui l'impose : un `Dialer` refuse toute autre destination, et aucune redirection ne mène ailleurs.
  L'unité refuse en plus les adresses de lien local (`169.254.0.0/16`, `fe80::/10`), où se trouvent les métadonnées
  des hébergeurs. Elle ne refuse pas les plages privées, où vit souvent le serveur DNS.
- **Ce que l'agent ne garde pas :**
  - aucune clé de certificat ;
  - aucun mot de passe ni compte de service de Zimbra ;
  - aucun jeton d'administrateur au-delà de la requête qui l'apporte. Le jeton sert à `CheckRight`, puis il est
    oublié : jamais écrit, jamais au journal.

### 3.3 Les gestes

- **Deux sockets et deux services**, parce qu'un geste qui relance un démon de Zimbra ne supporte pas le bac à sable
  des autres (V6, plus bas) :
  - **les gestes** : `fluid-ng-admin-acme-gestes.socket` et `fluid-ng-admin-acme-gestes@.service`, pour `demande`,
    `deployer`, `revenir`, `auto-signe`, `domaines` et `etat`. Aucun ne relance de démon ;
  - **la relance** : `fluid-ng-admin-acme-relance.socket` et `fluid-ng-admin-acme-relance@.service`, pour `recharger` et
    `redemarrer`.
- **Les sockets** : `Accept=yes`, `MaxConnections=1`, `root:fluid-ng-acme` en `0660` : seul l'agent s'y connecte. Les
  chemins sont `/run/fluid-ng-admin-acme-gestes/gestes.sock` et `/run/fluid-ng-admin-acme-gestes/relance.sock`.
- **Les services** : `User=zimbra`. Une instance par connexion lit une demande, la fait, répond, puis sort.
  - La connexion est l'entrée et la sortie de l'instance (`StandardInput=socket`), et ses erreurs vont au journal.
  - `CollectMode=inactive-or-failed` : une instance finie, même en échec, est déchargée. Pour la relance, c'est
    dès que ses démons l'ont quittée.
  - `TimeoutStopSec` : 330 s pour les gestes, car un geste arrêté pendant un déploiement fait encore son retour
    en arrière. 45 s pour la relance, qui arrête l'outil en cours, puis lit l'état des démons.
  - `RuntimeMaxSec` : 660 s pour les gestes (300 s, puis 300 s de retour) et 700 s pour la relance (600 s, puis
    30 s pour lire l'état). Ce n'est qu'un filet : les bornes sont celles du binaire, et les dépasser est une
    faute.
  - Un seul binaire, `fluid-ng-admin-acme-gestes` (`cmd/admin-acme-gestes`), sur la seule bibliothèque standard.
    L'unité lui donne son jeu (`-jeu gestes` ou `-jeu relance`), et il refuse tout geste hors de ce jeu.
  - L'agent n'envoie qu'un geste à la fois, les deux sockets confondus.
  - L'agent attend la réponse pendant la borne du geste, plus le retour en arrière pour `deployer`, `revenir` et
    `auto-signe` (300 s), plus la lecture de l'état pour `redemarrer` (30 s), plus 15 s : le démarrage de
    l'instance, la sortie de deux outils arrêtés à une borne, et la réponse. Cela fait 25 s pour `demande` et
    `etat`, 45 s pour `domaines`, 75 s pour `recharger`, 615 s pour `deployer`, `revenir` et `auto-signe`, et 645 s
    pour `redemarrer`. C'est toujours moins que le `RuntimeMaxSec` de l'unité, et un essai les compare aux unités.
  - Un geste envoyé est attendu jusqu'au bout, même si la demande de la console a pris fin : le suivant ne doit
    pas tourner à côté de lui.
  - Un geste qui ne répond pas dans ce délai est une faute, et son instance peut tourner encore. L'agent n'envoie
    alors plus aucun geste pendant `RuntimeMaxSec` plus `TimeoutStopSec`, comptés depuis l'envoi : 990 s pour les
    gestes, 745 s pour la relance. systemd a alors arrêté l'instance. La console dit jusqu'à quelle heure.
  - Une demande que les gestes n'ont pas lue en entier n'a pas tourné : la connexion a été fermée avec des octets
    non lus (ECONNRESET), ou avant que l'agent écrive (EPIPE). systemd le fait au-delà de `MaxConnections=1`, tant
    qu'il compte encore l'instance qui vient de répondre : deux gestes à quelques millisecondes l'un de l'autre,
    comme `etat` puis `demande` d'un renouvellement automatique, peuvent y tomber. L'agent renvoie alors la même
    demande après 20 ms, puis après une pause deux fois plus longue à chaque fois, tant que l'envoi suivant tombe
    dans les 5 s qui suivent le premier : le geste garde sa borne et 10 s de marge. Ensuite, il dit que le geste
    n'a pas été lu, et les gestes restent ouverts. La faute d'un geste renvoyé se compte depuis son dernier envoi.
  - Pour que cela tienne, l'agent n'envoie rien après la demande, pas même un saut de ligne, et jamais plus de
    64 Kio : les gestes lisent tout ce qu'il envoie. Une connexion fermée après la lecture de la demande, sans
    réponse, ne repart jamais : le geste a pu tourner.
- **Le magasin** : `StateDirectory=fluid-ng-admin-acme-gestes`, à zimbra, en `0700`, pour l'unité des gestes
  seulement. La relance n'y touche pas. Il garde :
  - `attente/` : les clés qui attendent leur certificat, 24 h au plus ;
  - `precedents/` : les deux derniers jeux commerciaux remplacés, avec leur clé, sans compter celui qui est en
    service (§ 4.4) ;
  - `retour/` : le temps d'un `auto-signe`, l'auto-signé qu'il remplace, avec sa clé (§ 6.8).

| Geste | Entrée | Ce qu'il lance | Borne |
|---|---|---|---|
| `demande` | noms, taille de clé | rien de Zimbra : une clé RSA, puis la CSR, en Go, dans `attente/` | 10 s |
| `deployer` | id de la clé, certificat, chaîne | § 4.2 : copie du précédent, `zmcertmgr deploycrt comm <cert> <chaîne>`, retour en arrière sur échec | 300 s, plus 300 s pour le retour |
| `revenir` | empreinte d'un précédent | § 4.4 : copie de ce qui est en service, `zmcertmgr deploycrt comm` avec les fichiers de ce précédent, et le même retour en arrière | 300 s, plus 300 s pour le retour |
| `auto-signe` | noms, jours, taille de clé | § 6.8 : copie de ce qui est en service, `zmcertmgr createcrt -new -days <n> -subjectAltNames <noms séparés par des virgules> -keysize <taille>`, puis `zmcertmgr deploycrt self` (V5 ; `createcrt` ne prend pas `self`), retour en arrière sur échec | 300 s, plus 300 s pour le retour |
| `recharger` | — | `zmproxyctl reload`, puis `sudo -n /opt/zimbra/libexec/zmpostfix reload`, ou `sudo -n /opt/zimbra/common/sbin/postfix reload` sans cet enveloppeur (V12, § 6.10) | 60 s |
| `redemarrer` | — | `ldap restart`, puis `zmmailboxdctl restart` (§ 6.10) | 600 s |
| `domaines` | — | `zmprov -l gad`. Une ligne qui n'est pas un nom DNS en minuscules est écartée et comptée ; une sortie de plus de 64 Kio est refusée plutôt que coupée | 30 s |
| `etat` | — | rien : lit le jeu commercial en service, dit si sa clé va avec son certificat (sinon, une demande commerciale attend) et s'il peut être copié comme précédent | 10 s |

- **Les règles des gestes :**
  - des arguments, jamais un shell ; des chemins absolus sous `/opt/zimbra/bin`, avec une seule exception :
    `/usr/bin/sudo -n <l'outil du MTA> reload`, où l'outil est `/opt/zimbra/libexec/zmpostfix` quand il est là (le sudoers du
    produit ne permet à zimbra que celui-là, et refuse `postfix` : c'est « la seule voie de zimbra vers postfix »), sinon
    `/opt/zimbra/common/sbin/postfix`, que le sudoers d'un Zimbra d'origine permet à zimbra (V12) ;
    l'environnement dit plus bas ;
  - des noms qui suivent la règle du parcours commercial (des noms DNS en minuscules, sans joker), 100 au plus ;
  - des PEM lus strictement : un bloc qui n'est pas `CERTIFICATE` est refusé ;
  - une réponse sans aucune clé. Pour la sortie des commandes, 4 Kio au plus, sans aucune ligne qui contient
    `PRIVATE KEY` ni un bloc PEM ;
  - un verrou sur le magasin, en plus de `MaxConnections=1` ;
  - à la borne, dans le jeu des gestes, l'outil est arrêté avec tout ce qu'il a lancé (son groupe de processus) :
    rien d'un `deploycrt` arrêté ne tourne à côté du retour en arrière. La relance n'arrête que l'outil, parce que
    les démons qu'il relance pourraient être de son groupe.
- **Ce que supportent les outils de Zimbra** (établi, V6, sur une VM d'essai, chaque outil lancé dans une unité en
  `User=zimbra`, sans shell) :
  - sudo, sans terminal, marche avec le sudoers de Zimbra (`!requiretty`). Il casse sous toute option qui pose
    `NoNewPrivileges`. V6 en a essayé quatorze : `NoNewPrivileges` elle-même, `RestrictSUIDSGID`,
    `PrivateDevices`, les `ProtectKernel…`, `ProtectClock`, `ProtectHostname`, `RestrictNamespaces`,
    `RestrictRealtime`, `LockPersonality`, `SystemCallArchitectures`, `RestrictAddressFamilies` et
    `SystemCallFilter`. Il casse aussi sous un `CapabilityBoundingSet=` vide, qui casse nginx de plus ;
  - `MemoryDenyWriteExecute` casse Java, donc zmlocalconfig, et par lui tout le reste ;
  - `ProtectSystem`, `full` comme `strict`, casse postalias, même avec `ReadWritePaths` ;
  - passent : `ProtectHome`, `PrivateTmp`, `ProtectControlGroups`, `PrivateIPC` et `UMask=0027`.
- **Ce qu'un démon relancé hérite de l'unité** (établi, V6) :
  - sous le `KillMode` par défaut, systemd le tue à la fin de l'unité : slapd après `ldap restart`, mailboxd après
    `zmmailboxdctl restart`, amavisd et saslauthd après `zmmtactl reload`. LDAP et SOAP tombent, et le code de retour
    est 0 ;
  - sous `KillMode=process`, il survit et répond. Mais il garde l'espace de montage et d'IPC de l'unité, et il vit
    dans son groupe de contrôle. Avec `PrivateTmp`, son `/tmp` est un répertoire que systemd a supprimé à la fin de
    l'unité.
- **D'où les deux bacs à sable** :
  - **les gestes** : `ProtectHome=yes`, `PrivateTmp=yes`, `ProtectControlGroups=yes`, `PrivateIPC=yes`,
    `UMask=0027`, et le `KillMode` par défaut. Ces gestes ne relancent rien. Un processus qui survivrait au geste
    serait tué avec l'unité ;
  - **la relance** : aucune option qui crée un espace de noms, et aucune de celles qui cassent sudo. Il ne lui reste
    que `UMask=0027` et `KillMode=process`. Son garde-fou est son interface : deux gestes sans aucune entrée, et un
    socket ouvert au seul agent. Les démons qu'elle relance vivent ensuite dans le groupe de contrôle de son
    instance, qui reste chargée et inactive.

  Les démons hors de `zimbra.service`, c'est déjà l'état ordinaire d'un serveur Zimbra : après un
  `su - zimbra -c 'zmcontrol restart'` à la main, ils vivent dans la session de l'administrateur (V6 l'a relevé
  pour nginx et mailboxd).
- **L'arrêt et le démarrage de la machine après une relance** (établi, V13) :
  - à l'arrêt, `zimbra.service` lance `zmcontrol stop`, qui arrête lui-même les démons restés dans l'instance de
    relance, dans son ordre et proprement : slapd, mailboxd, amavisd et saslauthd écrivent leur arrêt ordinaire.
    systemd n'en tue aucun, et le journal de l'instance inactive ne dit rien ;
  - au démarrage, tout revient, par `zimbra.service` ;
  - après un second `redemarrer`, l'instance du premier est vide et déchargée : les instances ne s'empilent pas ;
  - non établi : une instance neuve qui prendrait le nom d'une instance qui garde encore ses démons (A22). La
    relance s'en garde : avant tout geste, elle lit son groupe de contrôle (`/proc/self/cgroup`, puis le
    `cgroup.procs` de la hiérarchie unifiée). Elle refuse, sans rien lancer, s'il tient un autre processus
    qu'elle, s'il ne la tient pas, ou s'il ne se lit pas.
- **Écarté** : relancer par `zimbra.service`. Cette unité est générée depuis le script d'init de Zimbra
  (`Type=forking`, `KillMode=process`), et elle ne connaît que Zimbra entier : un redémarrage couperait tout,
  au-delà de LDAP et de mailboxd, et il faudrait root. Ce n'est pas essayé. C'était le repli d'un arrêt
  qui ne serait pas propre, et V13 montre un arrêt propre.
- **Écarté aussi** : passer par des unités de Zimbra par service. La 10.1 n'en pose aucune (établi, V13) : il n'y
  a que `zimbra.service`, générée par `systemd-sysv-generator`. La relance n'a donc aucun droit à demander sur
  `systemctl`.
- **L'environnement**, le même pour les deux unités : celui que donne systemd (`HOME=/opt/zimbra`, `LANG=C.UTF-8`,
  un `PATH` sans `/opt/zimbra/bin`, d'où les chemins absolus), plus `PERLLIB` et `PERL5LIB`, aux valeurs du shell de
  connexion de zimbra :
  `/opt/zimbra/common/lib/perl5/x86_64-linux-gnu-thread-multi:/opt/zimbra/common/lib/perl5`. zmmtactl en a besoin
  (établi, V6) : sans elles, amavisd ne repart pas, et `zmmtactl reload` rend 0 en écrivant « failed. ». Les gestes
  n'en ont pas besoin, mais `deploycrt` n'a été éprouvé qu'avec elles. La relance ne lance plus zmmtactl (§ 6.10),
  et les garde aussi.
- **Un code de retour 0 ne prouve rien** (établi, V6 : `zmmtactl reload` sans les chemins Perl, `ldap restart` sous
  le `KillMode` par défaut). Après chaque étape de `redemarrer`, la relance lit donc l'état par l'outil du démon :
  - `ldap status` après LDAP ;
  - `zmmailboxdctl status` après mailboxd.

  Une étape dont le démon ne tourne pas arrête le geste, comme un échec. L'alerte dit alors l'état qui en résulte,
  démon par démon, lu dans un délai à part de 30 s, au-delà de la borne du geste. V6 a lu `ldap status` et
  `zmmailboxdctl status`. Le MTA n'est plus redémarré (§ 6.10) : ce que V13 a lu de `zmmtactl status`,
  `zmamavisdctl status` et `zmsaslauthdctl status` ne sert plus. Après `recharger` comme après `redemarrer`, c'est
  la vérification des ports qui dit si chaque service sert le nouveau certificat (§ 6.11).
- **La sortie des commandes.** Chaque commande reçoit `/dev/null` en entrée, et un tube du geste en sortie. Un démon
  relancé peut garder ce tube ouvert. Une fois la commande sortie, le geste attend sa sortie 5 s au plus, puis ferme
  (`exec.Cmd.WaitDelay`). C'est une précaution : V6 lançait ses commandes par `systemd-run --pipe`, qui ne montre pas
  si les démons gardent leur sortie.

### 3.4 La route du défi

`/etc/fluid-ng/nginx.d/fluid-ng-admin-acme.http.conf` et `/etc/fluid-ng/nginx.d/fluid-ng-admin-acme.https.conf`, le même
contenu :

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

- **Les deux ports** (`*.http.conf` et `*.https.conf`), dans le bloc par défaut et ceux des domaines. Le `^~` passe
  devant le `location /` de Zimbra et devant ses expressions régulières. Un nom sans bloc à lui tombe dans le bloc
  par défaut, qui a la route.
- **Selon le mode du proxy** (`zimbraReverseProxyMailMode`). C'est établi par V1, sur une VM d'essai :
  - en `http` et `both`, la route est servie sur le port 80 ;
  - en `redirect` et `mixed`, le fichier du mode redirige au niveau du `server`, avant tout `location`. Le port 80
    rend 302 vers `https://<Host>/<même chemin>`, avec `?zminitmode=http` en plus en `mixed`. Le nom demandé est
    gardé. La route de `*.https.conf` répond alors sur 443.
  - en `https`, rien n'écoute sur 80. HTTP-01 est alors impossible. Depuis la 0.8.7, la console le dit (A17) :
    - elle lit le mode en valeur effective, celle du serveur ou à défaut la globale ;
    - en `https`, la carte des contrôles dit que rien n'écoute sur le port 80, et renvoie aux réglages TLS du
      serveur pour le passer en `redirect` ;
    - ni les contrôles ni « Commander de nouveau » ne sont offerts ; l'auto-signé et le parcours commercial le
      restent ;
    - un mode que la console ne lit pas ne bloque rien : la sonde de la route (§ 5.3) reste la garde, et un refus
      de la route en `https` en nomme la cause.

    Jusqu'à la 0.8.6, la console ne lisait pas ce mode : les contrôles tombaient sur la sonde, sans dire pourquoi.
    `fluid-ng-admin-config status` le dit aussi : `route_acme=sans-port-80` quand les deux fichiers sont posés et que
    rien n'écoute sur le port 80 (§ 9).
- **Let's Encrypt et la redirection.** Selon sa documentation, Let's Encrypt suit les redirections vers http ou
  https, sur 80 ou 443, sans vérifier le certificat de la cible. Le certificat servi sur 443 peut donc être
  l'auto-signé ou celui qui expire. C'est supposé ici, et A20 le confirme (§ 13.3), puis l'environnement d'essai.
- **Les gabarits de Zimbra ne sont pas touchés.** Un correctif de `mode-redirect` et `mode-mixed` laisserait passer
  le chemin du défi sur 80. Mais une mise à jour de Zimbra remplace ces fichiers, et la route sur 443 suffit.
- **Ce que répond l'agent.** Il ne répond qu'à `GET /.well-known/acme-challenge/<jeton>` :
  - pour le jeton d'une commande en cours, ou d'une sonde (§ 5.3) ;
  - et quand `Host` est l'un des noms de cette commande.

  Sinon, c'est 404. Il sert au plus 64 requêtes par seconde. Les paramètres de l'adresse sont ignorés : le
  `?zminitmode=http` du mode `mixed` ne change rien.
- **La pose de la route** : `fluid-ng-admin-config install` pose les deux fichiers, `remove` les retire, puis chacun lance
  `zmproxyctl reload`, comme pour la route de la console. `install` vérifie `nginx -t` : un `location` identique
  dans un gabarit de Zimbra le ferait échouer.

### 3.5 Qui parle à qui

| De | À | Par | Pour |
|---|---|---|---|
| le navigateur | la console | le proxy, sur 9071, puis `admin.sock` | les pages |
| la console | l'agent | `console.sock` (groupe fluid-ng-admin) | l'état et les demandes, avec le jeton de l'administrateur |
| l'agent | mailboxd, 127.0.0.1:7071 | HTTPS, ca.pem et le système | `CheckRight` sur le jeton reçu |
| l'agent | Let's Encrypt | HTTPS 443 | ACME |
| Let's Encrypt | l'agent | le port 80 du proxy, puis `defi.sock` | le défi HTTP-01 |
| l'agent | les gestes | `gestes.sock` | la clé, le déploiement, l'auto-signé, les domaines, l'état |
| l'agent | la relance | `relance.sock` | le rechargement, le redémarrage |
| l'agent | les ports du serveur, 127.0.0.1 | TLS | ce que sert chaque port |
| l'agent | LDAP, 389 et 636, à une adresse de la machine | STARTTLS sur 389, TLS sur 636 | ce que sert LDAP |
| les gestes | zmcertmgr, zmprov | exec, sous zimbra | les gestes |
| la relance | zmproxyctl, `zmpostfix` (ou `postfix`) par sudo, `ldap`, zmmailboxdctl | exec, sous zimbra | les gestes |

### 3.6 Deux écarts aux principes de la console

1. **« La console agit avec le jeton de l'administrateur connecté, jamais avec un compte de service. »**
   - **Pour les gestes d'un administrateur, la règle tient.** L'agent soumet son jeton à Zimbra avant d'agir, comme
     fluid-ng-eas pour les appareils.
   - **Le renouvellement automatique agit sans personne.** Il refait ce qu'un administrateur a décidé : le mode,
     que la commande propose en automatique, et la règle des noms, avec les noms saisis et décochés. Le journal
     d'audit garde qui l'a décidé, et quand. Un certificat de l'agent obtenu avant la 0.8.4 passe en automatique
     sans administrateur, au passage de l'état (§ 3.2) : c'est la règle par défaut, et le journal de l'agent le dit.
   - **Aucun compte de service n'est créé**, et l'agent ne détient aucun secret de Zimbra.
   - **Écarté** : un compte technique comme celui de l'exporteur, avec `generateCSR` et `installCertificate`. Ce
     serait un secret de plus, utilisable depuis tout réseau d'administration, pour rien : le rechargement demande
     zimbra de toute façon.
2. **« Un seul point d'entrée vers Zimbra : l'API d'administration. »**
   - **Les gestes lancent zmcertmgr et les scripts de contrôle sur la machine, sous zimbra.** InstallCert ne recharge
     rien et demande un jeton. Les gestes sont le seul moyen de recharger et de redémarrer, et l'agent passe par eux
     pour tout changement de certificat.
   - **Le parcours commercial de la 0.7 reste** sur l'API. Il offre le rechargement après coup (§ 6.9).

### 3.7 Ce que la console demande à l'agent

- **En HTTP sur `console.sock`**, comme pour fluid-ng-eas. Chaque demande porte le jeton de l'administrateur dans
  `X-Admin-Token`, et rien d'autre ne désigne l'administrateur (§ 7). Sans jeton, ou avec un jeton que Zimbra refuse,
  l'agent répond 401 sans rien lire ni rien faire. Ce refus suffit à dire que l'agent répond : aucune route n'est
  ouverte sans jeton, pas même la santé (§ 10).
- **L'agent tire l'id de la commande** et le rend dans `X-Commande`. Chaque ligne de la demande le porte
  (`commande`, § 7), et l'audit de la console le garde.
- **Les routes**, à ce jour :

  | Route | Droits (§ 7) | Ce qu'elle fait |
  |---|---|---|
  | `GET /etat` | lire | rend l'état : `{"fenetre": {"heure": 3, "duree": 1}}`, le redémarrage qui attend la fenêtre (`redemarrage`, § 6.10), l'enregistrement du certificat de l'agent (`renouvellement`, § 6.5) et la dernière action lancée en arrière-plan : commande, renouvellement seul, redémarrage, auto-signé, retrait ou rechargement (`operation`, § 6.3, § 6.5, § 6.10) |
  | `GET /evenements` | lire | les 50 dernières lignes du journal (§ 7), la plus récente d'abord : `{"evenements": [ … ], "illisibles": 0}`. L'agent lit au plus les 256 derniers Kio du fichier, sans suivre de lien, et n'en rend que les lignes entières ; une ligne qui n'est pas du journal est comptée dans `illisibles`, sans être rendue |
  | `GET /certificats` | lire | ce qu'un retrait mettrait en service (§ 6.7) : `{"deploye": {…}, "precedents": [{…}], "autosigne": {"noms": ["…"]}}`, ou `"autosigne": {"message": "…"}` quand les noms du déployé ne vont pas à un auto-signé. Elle ne lance que le geste `etat`, sous le verrou des actions (`occupe` pendant une autre), et rend les champs des certificats, rien de leur clé. Un échec du geste : 502 `gestes`. Une lecture réussie n'écrit rien |
  | `PUT /fenetre` | agir | `{"heure": 3, "duree": 1}` : la fenêtre (§ 6.10), de 0 à 23 h, pour 1 à 4 h |
  | `PUT /mode` | agir | `{"mode": "automatique"}` ou `{"mode": "manuel"}` : le mode du certificat de l'agent (§ 6.5). « À la main » est pris dès qu'il y a un enregistrement ; « automatique », seulement quand le certificat de l'agent est en service, ni en dérive ni retiré |
  | `GET /compte?environnement=essai` | lire | le compte (§ 6.1) : enregistré, ou les conditions du moment à accepter |
  | `POST /compte` | agir | `{"environnement": "essai", "conditions": "https://…", "contact": "cert@…"}` : l'enregistre |
  | `POST /controles` | agir | `{"environnement": "essai", "noms": ["…"], "taille": 2048}` : les contrôles avant une commande, et leur récapitulatif (§ 6.3), avec les noms qui changent par rapport au certificat déployé (`changements`, § 6.4) |
  | `POST /obtenir` | agir | `{"recapitulatif": "<id>", "noms": ["…"], "mode": "automatique"}` : la commande, sur le récapitulatif des contrôles et les noms choisis (§ 6.3), avec le mode du certificat, `automatique` ou `manuel` (§ 6.5). Elle répond 202 avec l'opération, et se suit dans `GET /etat` |
  | `POST /essai` | agir | le même corps, sans `mode`, qu'il refuse : l'essai à blanc (§ 6.2) |
  | `POST /renouveler` | agir | le même corps, `mode` compris : le renouvellement à la main (§ 6.4), le chemin d'« Obtenir » sous sa propre action. 202 et l'opération |
  | `POST /redemarrer` | agir | `{}` : « Maintenant », le redémarrage de LDAP et de mailboxd (§ 6.10), qu'un redémarrage attende la fenêtre ou non. Il répond 202 avec l'opération, comme `POST /obtenir` |
  | `POST /autosigne` | agir | `{"noms": ["…"], "jours": 365, "taille": 2048}` : pose un auto-signé, le nom du serveur en tête (§ 6.8). 202 et l'opération |
  | `POST /retirer` | agir | `{"vers": "precedent", "empreinte": "<SHA-256>"}` remet ce précédent ; `{"vers": "auto-signe", "jours": 365, "taille": 2048}` pose un auto-signé aux noms du déployé (§ 6.7). 202 et l'opération |
  | `POST /recharger` | agir | `{}` : recharge le proxy et le MTA sur le certificat déployé, et laisse à la fenêtre ce que LDAP et mailboxd servent encore (§ 6.9). 202 et l'opération |

  Une autre méthode reçoit 405 et une autre route 404, sans que Zimbra soit interrogé. Une demande fait au plus 4 Kio :
  un seul objet JSON, sans champ inconnu.
- **Un refus** est un objet JSON : `raison` ; `droit`, quand il en manque un ; `message`, en français.

  | Code | `raison` | Quand |
  |---|---|---|
  | 401 | `session` | pas de jeton, ou Zimbra le refuse : il faut se reconnecter |
  | 403 | `droit` | il manque `droit` sur le serveur, ou Zimbra refuse de le vérifier pour ce jeton, qui n'est pas celui d'un administrateur (`service.PERM_DENIED`). Le refus est écrit au journal, avec le compte nommé par Zimbra |
  | 502 | `zimbra` | les droits n'ont pas pu être vérifiés : rien n'est fait |
  | 400 | `requete` | la demande n'est pas de celles que l'agent prend |
  | 409 | `occupe` | une autre action est en cours. Une action à la fois : la seconde n'attend pas |
  | 409 | `conditions` | les conditions acceptées ne sont plus celles du moment, données dans `conditions` (§ 6.1) |
  | 409 | `compte` | aucun compte n'est enregistré pour l'environnement (§ 6.1) |
  | 409 | `noms` | le nom du serveur ne passe pas la règle (§ 5.2) : rien ne peut être commandé. Pour un retrait vers un auto-signé, le geste `etat` ne donne pas tous les noms du déployé, ou ils ne vont pas à un auto-signé (§ 6.7) : rien n'est fait |
  | 409 | `precedent` | l'empreinte d'un retrait n'est pas un précédent que les gestes gardent (§ 6.7) : rien n'est fait |
  | 409 | `route` | la sonde locale du nom du serveur échoue (§ 5.3) : rien ne peut être commandé |
  | 409 | `recapitulatif` | le récapitulatif n'est pas dans l'agent : échu, remplacé par d'autres contrôles, déjà servi, ou perdu à une relance. Il faut refaire les contrôles (§ 6.3) |
  | 409 | `limite` | la limite du § 6.4 est atteinte pour les noms choisis |
  | 409 | `mode` | le mode ne se pose pas (§ 6.5) : aucun certificat de l'agent n'est enregistré ; ou, pour « automatique », le certificat en service n'est pas le dernier de l'agent, ou il est retiré |
  | 409 | `derive` | le certificat que sert 443 n'est pas le dernier de l'agent : le renouvellement automatique est suspendu (§ 6.5). Aucune route ne le rend : il se lit dans `operation` et au journal |
  | 502 | `gestes` | un geste a échoué, ou a rendu ce que l'agent ne prend pas ; `message` dit ce qu'il a répondu |
  | 502 | `acme` | l'annuaire ne répond pas, ou refuse ; `message` dit ce qu'il a répondu |
  | 502 | `chaine` | le certificat rendu, ou sa chaîne, n'est pas ce qui était demandé (§ 4.3, § 6.3) : rien n'est déployé |
  | 502 | `verification` | des ports servent encore l'ancien certificat après le second rechargement, ou après un redémarrage ; ou rien n'a pu être comparé, ou LDAP n'a pas été lu (§ 6.3, § 6.10, § 6.11) |
  | 503 | `defis` | le serveur de défis en sert trop déjà (§ 6.3) : rien n'est commandé |
  | 500 | `etat` | l'état de l'agent ne se lit ou ne s'écrit pas |
  | 500 | `lecture` | le journal ne se lit pas : ses lignes ne sont pas rendues, et l'agent continue |
  | 503 | `journal` | le journal ne s'écrit plus : l'agent s'arrête |
  | 503 | `arret` | l'agent s'arrête pendant une action en arrière-plan, avant son geste : l'étape en cours est coupée, ou le geste n'est pas parti, et rien ne suit. Le message ne reprend pas l'erreur de l'appel coupé, qui accuserait l'autorité ou les gestes (§ 6.3) |

  Une action lancée en arrière-plan a déjà répondu 202 : son échec se lit dans `operation`, par `GET /etat`, avec la
  même `raison` et le même `message`. Pour `POST /autosigne`, `/retirer` et `/recharger`, seuls le jeton, les droits,
  le corps (400), le verrou (`occupe`) et la ligne `demande` (`journal`) sont refusés avant le 202. Ainsi `precedent`
  et `noms`, pour un retrait, se lisent dans `operation` : c'est le geste `etat`, après le 202, qui les décide.
- **Rien sans trace.** Une action écrit sa ligne `demande` avant de toucher à quoi que ce soit, puis sa ligne `fin`,
  avec son résultat. Une ligne qui ne s'écrit pas arrête tout, quelle qu'en soit la cause : une écriture qui échoue,
  ou une ligne que l'écrivain refuse (§ 7).
  - L'action n'a pas lieu, ou s'arrête là. La console reçoit 503 (`journal`), et le message dit si rien n'est fait.
  - L'agent ne laisse plus rien passer, puis s'arrête. Il le dit en sortie d'erreur, et sort avec le code 1.
  - Une rotation qui échoue l'arrête de même : plus rien ne s'écrirait après elle.

  La copie dans journald reste à part : son échec n'arrête pas l'agent, et le fichier tient chaque ligne.

## 4. La clé, le certificat et le précédent

### 4.1 La clé

- **La clé naît sous zimbra, par le geste `demande`.**
  - C'est une clé RSA de 2048 bits par défaut, ou de 3072 ou 4096, comme au parcours commercial.
  - Une clé EC P-256 est prise partout par Zimbra (établi, V8) : zmcertmgr, nginx, Postfix, Jetty, imapd et slapd.
    La 0.8 ne l'offre pourtant pas. Zimbra ne sert qu'un certificat par écoute : un client trop ancien pour ECDSA
    ne trouverait pas de RSA à côté, et aucun client extérieur n'a été éprouvé.
  - Elle attend dans `attente/<id>.key`, en `0600`, jusqu'au déploiement, ou 24 h au plus.
- **La CSR est faite par les gestes**, en Go (`crypto/x509`), avec les noms demandés. L'agent vérifie que ses noms
  sont ceux de la commande.
- **Pourquoi pas GenCSR.** GenCSR remplace tout de suite la clé, dans l'annuaire et dans `commercial.key`. Si la
  commande échouait ensuite, le serveur garderait une clé qui ne va avec aucun certificat déployé. Avec les gestes,
  rien de Zimbra ne change avant que le certificat soit là.
- **Une clé neuve à chaque commande**, renouvellement compris : une clé vit au plus la durée d'un certificat.

### 4.2 Le déploiement

Le geste `deployer`, dans l'ordre :

1. **Il vérifie le certificat**, comme le parcours commercial :
   - il porte la clé publique de `attente/<id>` ;
   - il est valable maintenant, fait pour un serveur (`serverAuth`), et ses noms sont ceux de la demande ;
   - chacun des autres certificats est signé par le suivant, jusqu'à la racine (§ 4.3).
2. **Il copie le jeu commercial en service**, s'il y en a un : `commercial.crt`, sa chaîne et `commercial.key`.
   - La copie va dans `precedents/<empreinte>/` : le certificat seul, sa chaîne et sa clé.
   - Le jeu n'est copié que s'il est en service et que Zimbra peut le servir :
     - son certificat est celui que tient la copie du proxy, `/opt/zimbra/conf/nginx.crt`, que `deploycrt`
       écrit (V2). Un jeu commercial qu'un `deploycrt self` a remplacé n'est donc pas un précédent ;
     - sa clé va avec le certificat ;
     - sa chaîne mène à une racine qui se signe elle-même, et elle vaut maintenant.
   - Les deux derniers jeux sont gardés, sans compter celui qui est en service (§ 4.4).
3. **Une demande commerciale en attente est perdue.** Si `commercial.key` ne va plus avec `commercial.crt`, c'est
   qu'un GenCSR attend la réponse d'une autorité. Le déploiement remplace cette clé, et la demande ne sert plus.
   L'agent le voit avant la seconde confirmation, par le geste `etat` : la console le dit avant de demander
   l'accord.
4. **Il pose la clé et lance le déploiement.**
   - La clé va dans `commercial.key`, avec le propriétaire et le mode que zmcertmgr y laisse. S'il n'y en a pas,
     en zimbra:zimbra `0640`, comme les autres clés de Zimbra : `deploycrt` la prend ainsi, et `verifycrt` la
     rapproche du certificat avant de copier (V2).
   - Le certificat et la chaîne vont dans le répertoire temporaire privé des gestes.
   - Puis `zmcertmgr deploycrt comm <certificat> <chaîne>`, **toujours avec ses fichiers**.
5. **Sur un échec de zmcertmgr, il revient au jeu d'avant.**
   - Il remet d'abord ce que tenait `commercial.key`, ou l'efface s'il n'y en avait pas. Une demande commerciale
     en attente reste donc entière.
   - Puis il redéploie avec ses fichiers le jeu copié à l'étape 2, s'il y en a un. Sinon, il redéploie
     l'auto-signé en place, par `deploycrt self` seul (établi, V5).
   - Ce retour a son propre délai, 300 s, au-delà de la borne du geste : un `deploycrt` arrêté à la borne laisse
     un jeu à moitié posé. L'agent attend la borne, puis ce délai.
   - Le journal de l'agent dit l'échec et le jeu revenu.
6. **Le proxy et le MTA se rechargent**, par le geste `recharger`. LDAP et mailboxd attendent la fenêtre (§ 6.10).
7. **Il efface `attente/<id>.key`.** La clé vit désormais là où zmcertmgr la met : `commercial.key`, l'annuaire et
   les copies des services.

### 4.3 La chaîne et sa racine

- **Zimbra veut la chaîne jusqu'à une racine qui se signe elle-même** (établi, `verifycrtchain`). Le parcours
  commercial le vérifie déjà. Pour la forme d'ACME, V2 l'a montré : `verifycrtchain` prend l'intermédiaire puis la
  racine, et aussi l'ordre inverse ; il refuse l'intermédiaire seul.
- **Ce que le déploiement fait de la chaîne** (V2) : `/opt/zimbra/conf/ca` reçoit l'intermédiaire et la racine. Le
  magasin de confiance de mailboxd ne reçoit que le premier certificat de la chaîne, l'intermédiaire. `deploycrt` le
  dit lui-même : « restart mailboxd to use the imported certificate ».
- **ACME rend le certificat et ses intermédiaires, sans la racine.** L'agent la complète par la racine du magasin du
  système qui signe le dernier intermédiaire. S'il n'y en a aucune, il refuse, et rien n'est déployé.
- **Pour les essais**, `acme.conf` peut nommer un fichier de racines en plus (clé `racines`), écrit à la main :
  `install` ne pose `acme.conf` que s'il manque, et ne le réécrit jamais. C'est pour la racine de Pebble ou de
  l'environnement d'essai de Let's Encrypt. Son empreinte va au journal.
- **La chaîne est celle de Let's Encrypt par défaut.** Aucun autre choix n'est offert.

### 4.4 Le précédent

- **« Revenir au précédent »** : remettre en service un jeu commercial que l'agent a remplacé, par un déploiement,
  un auto-signé ou un autre retour.
  - Il faut que les gestes l'aient, avec sa clé, et qu'il soit encore valable 7 jours au moins.
  - La console montre ses noms, son émetteur et son expiration.
- **Ce n'est pas** un certificat posé à la main par les outils de Zimbra après le déploiement de l'agent : l'agent le
  voit comme une dérive (§ 6.5).
- **Si le précédent était un auto-signé**, revenir, c'est poser un auto-signé neuf aux mêmes noms (§ 6.8). La console
  le dit en ces mots.
- **Le geste `revenir`** suit les étapes 2, 4 et 5 du § 4.2 :
  - il copie d'abord le jeu en service, aux mêmes conditions que `deployer` : il devient un précédent ;
  - puis la clé du précédent dans `commercial.key`, `deploycrt comm` avec ses fichiers, et le même retour en arrière ;
  - il refuse le certificat déjà en service.
- **La garde** : les deux derniers jeux, sans compter celui qui est en service.
  - Après `revenir`, le magasin garde la copie du jeu remis. `etat` ne la montre pas : ce n'est plus un précédent.
    Elle sert de nouveau quand un autre geste le remplace.
  - Après un déploiement qui échoue et revient au jeu d'avant, c'est pareil : la copie de ce jeu reste, sans être
    montrée.
  - Chaque copie est effacée à son expiration, et toutes à la purge du paquet.

## 5. Les noms du certificat

### 5.1 Le nom du serveur, toujours

- **Le nom du serveur est toujours le premier nom** (`zimbraServiceHostname`, `-zimbra-nom`). Les services de Zimbra
  et la console joignent mailboxd sous ce nom et le vérifient.
- **Il doit donc mener au serveur depuis Internet.** Sinon, Let's Encrypt n'est pas possible en 0.8, faute de
  DNS-01, et la console le dit.
- **La console propose d'autres noms** :
  - les `zimbraPublicServiceHostname` des domaines qui diffèrent du nom du serveur ;
  - les `autodiscover.<domaine>` ;
  - des noms que l'administrateur saisit ;
  - les `autoconfig.<domaine>`, en dernier : ils ne prennent que la place qui reste des 100 noms d'un certificat.

  Chacun passe la même règle (§ 5.2, § 5.3).

### 5.2 La règle « pointe sur le serveur »

- **Les candidats**, dans cet ordre : le nom du serveur, `autodiscover.<domaine>` pour chaque domaine de l'installation (geste `domaines`), les noms saisis, puis `autoconfig.<domaine>` pour chaque domaine. L'ordre décide qui passe les bornes que les noms partagent (100 noms, les questions de la vue publique, la durée de la règle) : un nom que le certificat porte déjà, et dont un téléphone dépend, ne sort pas pour un nom neuf, d'où les `autoconfig` en dernier. À la reprise d'un état de la version 1, un `autoconfig` qui pointe est décoché (comme tout nom qui pointe depuis la dernière commande, § 3.2).
- **Un nom pointe sur le serveur** si trois conditions tiennent, après les CNAME :
  - il a au moins une adresse A ou AAAA ;
  - toutes ses adresses sont publiques ;
  - toutes ses adresses sont parmi celles du nom du serveur.

  Toutes, dans les deux familles : Let's Encrypt peut valider par l'une ou par l'autre.
- **Une adresse publique** est hors des plages que l'IANA dit non joignables depuis l'Internet public. Ce sont
  `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, la boucle locale, le lien local, `fc00::/7`,
  les plages de documentation et les autres plages spéciales. S'y ajoutent la multidiffusion, les plages
  réservées et les préfixes de NAT64.
  - Un candidat qui a une adresse non publique est écarté : « <adresse> n'est pas une adresse publique ».
    Let's Encrypt ne pourrait pas le valider, et toute la commande échouerait avec lui.
  - Le nom du serveur passe le même contrôle, avant toute commande.
  - Dans la vue publique, une adresse non publique du nom du serveur veut dire que Let's Encrypt ne pourra pas
    valider. La console le dit, et rien n'est commandé.
  - Dans la vue interne seule, la console le dit aussi, mais sans conclure : un DNS interne donne souvent
    l'adresse privée du serveur, quand le DNS public a la bonne. À la main, l'administrateur décide. En
    automatique, la commande part avec le nom du serveur seul.
  - Sur le banc d'essai seulement (§ 13.3), `--plages-publiques` tient en plus pour publiques les plages privées
    qu'on lui donne, pour la règle et pour la vue publique. Ce sont au plus quatre plages, chacune dans
    `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10` ou `fc00::/7`, sous leur forme réduite. Elle
    ne va qu'avec `--dns-racines` : sans les racines du banc, la vue publique est celle de l'Internet, où une plage
    privée n'est jamais publique. La ligne de démarrage du journal les nomme.
- **Deux vues du DNS.**
  - **La vue publique** est celle de Let's Encrypt. L'agent résout les deux noms lui-même, depuis les serveurs
    racine, de délégation en délégation, jusqu'aux serveurs qui font autorité. Il ne passe ni par `/etc/hosts` ni
    par un DNS interne. Quand elle répond, c'est elle qui décide.
  - **La comparaison se fait dans une seule vue.** La vue publique décide pour un candidat quand elle a répondu
    pour lui et pour le nom du serveur. Sinon, la vue interne décide, contre les adresses du serveur dans la vue
    interne.
  - **La vue interne** passe par les serveurs du système (ci-dessous). Elle décide quand la vue publique n'a pas
    répondu, par exemple quand le pare-feu ne laisse sortir le port 53 que vers les serveurs internes. La liste
    le dit : « vue interne seulement ».
  - Quand les deux répondent et diffèrent pour un nom, la liste montre les deux. C'est le cas d'un DNS interne qui
    répond autrement que le DNS public.
- **La vue publique, en détail** (le même client DNS, `dnsmessage`) :
  - les adresses des treize serveurs racine sont écrites dans le code, d'après le fichier des racines de l'IANA.
    Dans le banc d'essai (§ 13.3), l'option `--dns-racines` les remplace par `pebble-challtestsrv`. Celui-ci
    répond lui-même pour tout nom, sans marquer ses réponses comme faisant autorité (lu dans sa source) : les
    réponses des racines données par l'option comptent donc telles quelles ;
  - une délégation n'est suivie que vers une zone qui contient le nom demandé et que contient la zone courante ;
  - une adresse de colle n'est prise que pour un serveur de la zone qui répond : c'est la règle d'usage du
    bailliage.
    - C'est le cas de com : ses serveurs sont sous `gtld-servers.net`, hors de com, et la racine donne leur colle.
    - Une colle hors de la zone qui répond est refusée : org n'est pas cru pour `ns2.example.net`.
    - La colle ne sert qu'à joindre les serveurs de cette délégation. Elle n'est pas apprise comme l'adresse du
      nom du serveur.
    - Jusqu'à la 0.8.6, seule la colle d'un serveur de la zone déléguée était prise. Les serveurs de com passaient
      donc sans colle, et la marche tournait sans poser de question jusqu'au délai de la vue. Aucun nom sous com
      ni net n'avait de réponse publique.
  - un serveur sans colle est résolu à son tour, de la même façon :
    - un serveur sans colle qui est dans la zone déléguée ne peut pas être joint, et il est laissé de côté ;
    - un serveur dont la résolution est déjà en cours n'est pas repris. Cela arrête deux zones dont les serveurs
      sont l'un chez l'autre ;
    - chaque résolution coûte une question du nom, même quand elle part d'une zone déjà connue. Aucune marche ne
      se fait sans question, et la borne des 64 questions l'arrête ;
    - passé le délai, la marche rend l'erreur du délai ;
  - un serveur d'une délégation dont l'adresse n'est pas publique n'est pas interrogé ;
  - une réponse qui fait autorité n'est lue que pour les noms de sa zone. Un alias vers une autre zone est demandé
    à cette zone, en partant de la plus proche déjà connue ;
  - les délégations apprises servent aux noms suivants de la même commande ;
  - seule une réponse qui fait autorité compte. Un serveur qui ne fait pas autorité, ou qui se tait, laisse la
    place au suivant de la même délégation ;
  - **un nom absent est une réponse** (0.8.7) :
    - un NXDOMAIN qui fait autorité, pour le nom demandé lui-même et sans alias, veut dire « le nom n'existe pas
      dans le DNS ». AAAA n'est alors pas demandé, et un nom absent ne coûte qu'une question à sa zone ;
    - le code d'un NXDOMAIN est celui du dernier nom de la chaîne (RFC 6604). Un alias vers un nom absent veut
      donc dire « aucune adresse A ni AAAA », comme un nom sans adresse ;
    - la vue publique a répondu : c'est elle qui décide. Un candidat absent du DNS public est écarté même si la
      vue interne lui donne une adresse. Un nom du serveur absent du DNS public arrête la commande, comme un nom
      sans adresse ;
    - jusqu'à la 0.8.6, un nom absent donnait « aucune adresse A ni AAAA », et AAAA était demandé quand même ;
  - les adresses IPv4 des serveurs passent d'abord, puis les IPv6, quatre au plus de chaque famille par zone.
    Un port 53 fermé coûte alors 12 s par famille, et non 39 s pour les treize racines ;
  - les bornes : 3 s par question, huit CNAME, seize délégations, 64 questions par nom, et 1 024 questions par
    commande, tous noms ensemble ;
  - chaque vue a 2 min pour toute la commande, et elle pose les questions de huit noms à la fois.
    - Depuis la 0.8.7, chaque vue fait sa propre suite, sous son propre délai : le nom du serveur, puis les
      candidats. La vue publique ne pose les candidats que si elle a répondu pour le nom du serveur.
    - Aucune vue n'attend l'autre, et la règle dure ce que dure la plus lente. Jusqu'à la 0.8.6, une vue muette
      pouvait laisser l'autre sans le temps de juger les candidats ;
  - **une borne par nom, dans la vue publique seulement : 30 s** (0.8.7). Une zone dont tous les serveurs se taisent
    coûte quatre serveurs × 3 s par famille, soit 24 s pour A, et une erreur sur A rend la main sans poser AAAA.
    Une descente qui répond coûte quelques millisecondes. Les 30 s laissent donc la zone du nom essayer tous ses
    serveurs :
    - elle garde un nom dont les quatre serveurs IPv4 se taisent avant qu'un serveur IPv6 réponde, pour A puis
      pour AAAA : huit questions sans réponse, 24 s ;
    - elle coupe un nom dont A et AAAA attendent chacun derrière cinq serveurs muets ou plus ;
    - elle coupe aussi une descente qui doit d'abord résoudre des serveurs sans colle à travers une autre zone
      muette ;
    - un nom coupé n'a pas de réponse de la vue publique, et la vue interne décide pour lui ;
    - la vue interne n'a pas de borne par nom : ses constantes la bornent déjà, à 36 s au pire (deux tours, trois
      serveurs, 3 s par question, deux types). Une borne plus courte couperait une réponse qui n'arrive qu'au
      second tour ;
  - passé le délai d'une vue, ou la borne d'un nom, un nom que la vue publique n'a pas vu passe à la vue interne.
    Un nom qu'aucune vue n'a vu est écarté, avec l'erreur de chaque vue, coupée à 120 caractères. Par exemple :
    « le DNS n'a pas répondu (vue publique : pas de réponse en 30 s ; vue interne : pas de réponse en 2 min) ».
    Cela borne une commande dont les noms mènent à des serveurs lents ;
  - DNSSEC n'est pas validé. Un domaine au DNSSEC cassé passe la règle et échoue chez Let's Encrypt, et l'échec
    de la commande le dit ;
  - **ce que ça ouvre** : le port 53, en UDP et en TCP, vers toute adresse publique (§ 3.2).
    - Rien de neuf pour la fuite de données : l'agent peut déjà poser n'importe quelle question au DNS du système,
      qui la relaie aux mêmes serveurs.
    - Ce qui change : l'agent ouvre lui-même des connexions vers ces serveurs. Un pare-feu qui ne laisse sortir
      le 53 que vers les serveurs internes fait taire la vue publique, et la vue interne prend la suite.
- **La vue interne : le DNS seul, sans `/etc/hosts`.** Derrière un NAT, le nom du serveur est souvent dans
  `/etc/hosts` avec son adresse privée, alors que `autodiscover.<domaine>` n'a que l'adresse publique. Par le
  résolveur du système, le nom serait écarté à tort. L'agent interroge donc lui-même les serveurs DNS pour les
  deux noms, avec
  `golang.org/x/net/dns/dnsmessage` (x/net est déjà une dépendance du module) :
  - les serveurs sont ceux de `/etc/resolv.conf`, dans l'ordre, trois au plus, hors de la boucle locale
    (`127.0.0.0/8`, `::1`). Un serveur local a souvent tout le jeu d'un résolveur, `/etc/hosts` compris :
    l'interroger reviendrait au résolveur du système. C'est le cas du relais de systemd-resolved, `127.0.0.53`
    (`ReadEtcHosts=yes` par défaut), et c'est aussi celui de dnsmasq ;
  - sans serveur hors de la boucle locale, ce sont ceux de `/run/systemd/resolve/resolv.conf`, ceux que
    systemd-resolved interroge lui-même, hors de la boucle locale aussi. `127.0.0.54`, son relais sans
    traitement local, n'est pas pris : il n'existe pas sur toutes les versions, et la page de systemd ne dit pas
    s'il lit `/etc/hosts` ;
  - sans aucun de ceux-là, en dernier recours, les serveurs locaux de `/etc/resolv.conf`. Un cache local est
    parfois le seul serveur nommé (supposé : la VM de V10 n'en avait pas). Ne rien conclure empêcherait alors
    toute commande, le nom du serveur compris. Les noms sont alors vus par un serveur qui peut lire `/etc/hosts`,
    et la liste le dit. Le plus souvent, un tel serveur fait écarter un nom à tort, ce qui ne coûte que ce nom :
    le nom du serveur entre toujours dans la commande. Un nom gardé à tort ferait échouer la commande, et la sonde
    publique le montre avant (§ 5.3) ;
  - sans aucun serveur, la règle ne conclut pas, et elle le dit ;
  - pour chaque nom, A et AAAA, après les CNAME, huit au plus. Une réponse tronquée est reprise en TCP. Un
    serveur muet, ou qui rend SERVFAIL ou REFUSED, laisse la place au suivant ;
  - un NXDOMAIN se lit comme dans la vue publique (0.8.7). Pour le nom demandé lui-même, sans alias, il veut dire
    « le nom n'existe pas dans le DNS », et AAAA n'est pas demandé. Après un alias, il veut dire « aucune adresse A
    ni AAAA » ;
  - une famille sans réponse n'est jamais lue comme vide. Pour un candidat, le nom est écarté : « le DNS n'a pas
    répondu », avec l'erreur de chaque vue. Pour le nom du serveur, rien n'est commandé.

  **Établi par V10**, sur une VM d'essai sous Ubuntu 22.04 :
  - `/etc/resolv.conf` n'y nomme que `127.0.0.53`, et `/etc/hosts` y nomme le serveur ;
  - `127.0.0.53` rend le nom du serveur depuis `/etc/hosts`, alors que le serveur amont dit NXDOMAIN. Une ligne
    posée dans `/etc/hosts` change sa réponse en moins de 2 s ;
  - le serveur de `/run/systemd/resolve/resolv.conf`, lui, répond comme le DNS.

  Sur une telle machine, la règle prend donc ce serveur-là : c'est la deuxième branche ci-dessus. Un DNS interne qui
  répond autrement que le DNS public, c'est la vue publique qui le montre (ci-dessus).
- **Puis la sonde** (§ 5.3).
- **Seuls les noms qui passent** entrent dans la commande.
  - À la main, l'administrateur voit la liste avec, pour chaque nom écarté, la raison, et il peut en décocher.
  - En automatique (0.8.4), la règle décide à chaque renouvellement, sur les candidats : le nom du serveur, les
    `autodiscover.<domaine>`, les noms saisis à la commande et les `autoconfig.<domaine>` (dans cet ordre). Un nom qu'un administrateur a décoché reste dehors,
    même s'il passe la règle : il ne revient que si un administrateur le recoche, par une nouvelle commande
    (§ 6.5). Quand la vue publique n'a pas répondu, la règle ne garde que le nom du serveur, parce que la vue
    interne peut différer de celle de Let's Encrypt. C'est aussi le cas quand les noms ne sont vus que par un
    serveur local (le dernier recours ci-dessus). Une commande ACME est tout ou rien : un autodiscover gardé à tort
    la ferait échouer, et le renouvellement du certificat du serveur avec elle.
  - Quand la vue publique est muette, la console le dit : le port 53 ne sort sans doute pas vers l'Internet, les
    noms sont vus par le DNS interne seulement, et en automatique les noms autodiscover attendent que la vue
    publique réponde. À la main, ils restent proposés, avec « vue interne seulement ».
- **Ce qui répond sous ce nom.** C'est l'Autodiscover de Zimbra, par le proxy. Avec le nom dans le certificat, un
  téléphone qui demande `https://autodiscover.<domaine>/Autodiscover/Autodiscover.xml` a sa réponse sans alerte de
  certificat. La réponse donne l'adresse d'ActiveSync sur 443, aux comptes qui ont la synchronisation mobile
  (établi, V9).
- **`autoconfig.<domaine>`** (Thunderbird) : le proxy y répond par une réponse fixe (le bloc de configuration de messagerie de `fluid-ng-front`, quand `-clients` donne `imap=` et `smtp=`), et le client exige pour ce nom un certificat valide (draft « Autoconfiguration », § 4.1.1) : le nom entre dans le certificat sous la même règle que `autodiscover`, quand il pointe sur le serveur.

### 5.3 La sonde

Avant chaque commande, pour chaque nom :

1. **La sonde locale** : `GET http://127.0.0.1/.well-known/acme-challenge/<sonde>`, avec `Host: <nom>`. Elle doit
   rendre la valeur de la sonde : la route passe bien par nginx jusqu'à l'agent. Si elle échoue pour le nom du serveur,
   rien n'est commandé, parce que la route manque. Pour un autre nom, c'est ce nom qui n'entre pas dans la commande :
   il n'est pas proposé, avec la raison de la sonde.
   - **La redirection des modes `redirect` et `mixed`** (§ 3.4) : la sonde en suit une, une seule, et seulement vers
     `https://<nom>/<même chemin>`, avec ou sans paramètres. Elle la joint à la même adresse, sur 443, avec le nom
     en SNI et en `Host`.
     - Le port 443, s'il est écrit, est accepté. Un identifiant, un fragment ou un autre port font échouer la sonde.
     - La requête suivante est refaite sur `https://<nom>/<chemin>`, avec les paramètres reçus : son `Host` est le
       nom seul.
   - Elle ne vérifie pas le certificat. Elle ne lit que la valeur de sa propre sonde, et le certificat servi peut
     être celui qu'on remplace.
   - Toute autre redirection est un échec, qui est dit.
2. **La sonde publique** : la même requête, vers `http://<nom>/`, avec la même redirection. Elle vise les
   adresses du nom dans la vue publique (§ 5.2), ou dans la vue interne si la publique n'a pas répondu. Un NAT
   qui ne reboucle pas la fait échouer alors que Let's Encrypt réussirait : elle n'est qu'indicative, et la
   console la montre.
   - Elle ne joint que les adresses du nom du serveur (§ 3.2), jamais la boucle locale ni une adresse de lien
     local. Si le nom n'en a aucune, rien n'est demandé, et la console le dit.
   - Elle les essaie l'une après l'autre. Elle ne passe à la suivante que si la connexion échoue : une adresse qui
     a mal répondu donne le résultat.

**Les bornes :**
- une sonde est faite de 32 octets aléatoires : 16 pour le jeton, 16 pour la valeur ;
- elle vit 60 s, n'est servie que pour son nom, et elle est retirée dès sa réponse ;
- 10 s pour chaque adresse, la redirection comprise ;
- une réponse de 1 Kio au plus ;
- 8 noms sondés à la fois.

Seul un 200 qui porte la valeur exacte réussit. Un 404 dit que la route ne mène pas à l'agent. Tout autre code est
donné tel quel.

### 5.4 Un nom qui cesse de pointer

- **La règle est rejouée à chaque renouvellement.** Un nom qui ne pointe plus sort du certificat : sinon, toute la
  commande échouerait. Le journal le dit.
- **Le nom du serveur ne sort jamais.** S'il échoue, le renouvellement échoue, et la console prévient.
- **Un nom qui se met à pointer** entre au renouvellement suivant en automatique, sauf si un administrateur l'a
  décoché : il reste alors dehors jusqu'à ce qu'un administrateur le recoche (§ 6.5). À la main, il est proposé.

### 5.5 Les bornes

- **Des noms DNS**, selon la règle `dnsName` du parcours commercial, et sans joker : HTTP-01 n'en valide pas.
- **100 noms au plus**, la limite de Let's Encrypt. Au-delà, la console dit lesquels restent dehors. Un certificat
  par domaine viendra en 0.9.

## 6. Les parcours

### 6.0 Obtenir un certificat, de bout en bout

Tant que le certificat que le serveur présente aux navigateurs est auto-signé (celui du proxy, ou à défaut tous ceux
que `zmcertmgr` donne), la page de l'agent ouvre sur une carte « Obtenir un certificat », et la page des domaines, par
laquelle la console s'ouvre, le signale d'une ligne discrète avec le lien. La console lit ce certificat comme la page
des certificats le lit, sans l'agent ; pour la page des domaines, la lecture est celle de l'administrateur connecté, faite au plus
une fois toutes les 5 minutes, et un droit manquant ou une lecture qui échoue ne montrent simplement rien.

Le parcours enchaîne les gestes existants, sans en ajouter à l'agent :

1. Un premier écran : le nom du serveur, les conditions de Let's Encrypt à accepter (case à cocher et lien) quand le
   compte de l'environnement n'existe pas encore, et un repli « Options » (environnement d'essai, taille de clé, autres
   noms, contact). Sans changer une option : production, RSA 2048, aucun autre nom, aucun contact.
2. « Continuer » demande la confirmation par mot de passe, **une fois**, avec un résumé de ce qui va être fait. Dans la
   même requête, la console enregistre le compte s'il manque, puis lance les contrôles, et montre le récapitulatif.
3. La commande sur le récapitulatif passe sans redemander le mot de passe, tant que la dernière confirmation a moins de
   5 minutes (`confirmWindow`, inchangée) ; au-delà, elle le redemande, et le récapitulatif le dit.
4. À la fin d'une commande, la page de l'agent dit ce que ses contrôles ont vu sur les ports (`ports` de l'opération) :
   ceux qui présentent le nouveau certificat, ceux qui ne le présentent pas avec leur erreur, ou « aucun port vu » quand
   aucun n'a été vérifié ; les ports écartés ne sont pas cités. Elle dit ce qui ne l'aura qu'au redémarrage (LDAP et
   mailboxd), et donne les boutons « Redémarrer maintenant » et « Recharger le proxy et le MTA » : ce sont les gestes
   des § 6.10, avec leur confirmation et leur audit. Quand la commande s'arrête sur la raison `verification` avec un
   certificat en place (un port présente encore l'ancien), la même carte a pour titre « Certificat en place, pas
   présenté partout », liste ces ports et met « Recharger » en bouton principal. Elle vaut aussi quand le
   rechargement lui-même échoue après le déploiement (étape `reload`, sans retour arrière) : sans port vérifié, son
   titre dit que le rechargement n'est pas allé au bout, et aucun port n'est mis en cause.

Les droits, les règles des noms et le journal ne changent pas : le compte, les contrôles et la commande écrivent chacun
leurs lignes d'intention et de résultat (`certificate.acme.account`, `certificate.acme.checks`, puis l'action de
la commande), comme depuis leurs pages.

### Ce qui prend du temps

**La lecture des certificats** (`zmcertmgr`, une vingtaine de secondes sur une vraie machine) se fait hors de la
requête de la page, avec une limite de 2 minutes, une seule à la fois pour une connexion et un serveur : une seconde
page la rejoint. La page l'attend 700 ms, puis s'affiche avec « Lecture des certificats… » ; htmx charge alors la
partie qui manque (`…/certificats/lecture`, `…/letsencrypt/certificats`, `…/certificats/autosigne`,
`…/commercial/remplace`), avec les mêmes contrôles de droit que la page. Sur la liste, les compteurs ne disent que ce
qui est lu, et « tout est valide » attend tous les serveurs. Une lecture montrée est oubliée, une lecture finie que
rien n'a montrée l'est après 30 s, et une commande qui peut changer un certificat jette celle qui est en cours : la
console n'en garde aucun. Sans JavaScript, un lien (`?wait=1`) fait attendre la page. Une lecture qui échoue laisse
sur la page de l'agent un lien vers « Obtenir un certificat ».

**Les boutons lents** s'arrêtent au clic et disent ce qu'on attend. Pendant « Continuer » et « Contrôler », la requête
reste une seule requête ; à côté du formulaire, htmx lit chaque seconde `…/letsencrypt/etapes`, qui liste les lignes
du journal de l'agent pour le compte et les contrôles de cet administrateur depuis l'envoi, jusqu'à la ligne de fin
ou 3 minutes. Aucun script de la console.

**En haut de la page de l'agent**, sous le titre : l'opération en cours avec ses étapes, puis sa fin. Pour
« Obtenir » et « Renouveler », la carte de fin, ou une carte d'échec avec l'étape, le message et ce qu'est devenu le
certificat en service ; « il n'a pas changé » n'est dit que sans certificat obtenu ni retour arrière. Les autres
actions finies y restent 10 minutes. Le suivi toutes les 2 s reprend ce haut avec `#suivi` (`hx-select-oob`).

**Ce que dit l'agent** est en anglais. La console écrit ses codes en mots, retire les renvois à cette documentation,
et dit un échec qu'elle reconnaît dans la langue de l'administrateur, le texte d'origine sous « détails ». Le port 80
n'est nommé que pour une validation HTTP dont la connexion n'a pas abouti (délai, refus, pare-feu) ; toute autre
réponse est « Let's Encrypt a refusé ». La sonde des contrôles part du serveur et ne voit pas un pare-feu placé
devant : le récapitulatif le dit.


### 6.1 Le compte (B7)

- **Un compte par environnement**, production et essai. Sa clé EC P-256 est faite par l'agent et gardée en `0600`
  dans son état. Elle n'est jamais au journal, jamais montrée.
- **À la première fois**, la console montre :
  - l'adresse des conditions du moment, lue dans l'annuaire (`meta.termsOfService`), avec une case à cocher ;
  - l'adresse de contact, facultative et vide par défaut : la console ne propose aucune adresse, qui pourrait ne pas
    exister. L'agent accepte un contact vide (le compte est alors enregistré sans contact). Let's Encrypt n'envoie plus d'avis d'expiration depuis juin 2025 : l'échéance se surveille
    chez nous (§ 6.5).
- **Les conditions acceptées doivent être celles du moment.** L'agent n'enregistre le compte que si l'adresse acceptée
  est celle de l'annuaire au moment de l'enregistrement. Sinon, il montre la nouvelle.
  - Il relit l'annuaire à chaque demande, et compare avant de faire la clé : un refus ne laisse rien derrière lui.
  - Un annuaire qui ne donne pas de conditions n'enregistre rien : l'agent n'accepte que des conditions qu'un
    administrateur a vues.
- **La clé** est dans `compte-production.key` ou `compte-essai.key`, à côté de `etat.json`, et l'adresse du compte
  dans l'état. Un fichier de clé que l'agent ne reconnaît pas est une erreur, jamais remplacé : une clé neuve ferait
  un compte neuf. Le fichier ne suit aucun lien. Il naît d'un coup, sans écraser un fichier qui serait apparu entre
  temps.
- **Un second enregistrement**, avec la même clé, retrouve le compte que l'annuaire connaît déjà.
- **Les annuaires** viennent de `acme.conf` (§ 9), en lignes `clé = valeur` : `annuaire_production`,
  `annuaire_essai`, et `racines` pour les essais (§ 4.3). Une autre clé, une clé donnée deux fois ou une adresse
  qui n'est pas en `https://` arrêtent l'agent au démarrage. La ligne de démarrage du journal nomme les deux
  annuaires, et le fichier des racines avec son empreinte.
- **Le réseau du compte** ne joint que l'hôte et le port de l'annuaire (§ 3.2). Une adresse ailleurs, donnée par
  l'annuaire, est refusée. Un 5xx ou un 429 est repris trois fois, à 1, 2 puis 4 s, ou après le `Retry-After`
  jusqu'à 10 s. Puis l'agent rend l'erreur. Une demande sur le compte dure au plus 2 min.
- **Au journal** : l'adresse des conditions, le contact, l'administrateur et la date, à l'audit comme au journal de
  l'agent.
- **Si Let's Encrypt demande plus tard une action** (`userActionRequired`), les renouvellements sont suspendus. La
  console montre l'adresse, et un administrateur accepte de nouveau.

### 6.2 L'essai à blanc

« Essayer d'abord » fait toute la commande contre l'environnement d'essai de Let's Encrypt, aux mêmes noms, sans rien
déployer.
- Il montre quels noms passent la validation.
- Il ne compte pas dans les limites de la production.
- Le certificat d'essai est jeté.
- La console le propose avant la première commande, sans l'exiger.
- **Dans l'agent** (`POST /essai`), il prend le même corps qu'« Obtenir », sur le même récapitulatif. Il va toujours
  à l'environnement d'essai, dont le compte doit être enregistré (§ 6.1), avec la taille de clé du récapitulatif.
- Il laisse le récapitulatif : « Obtenir » le prend ensuite, dans ses 10 min.
- Il s'arrête après la chaîne : ni historique, ni déploiement, ni rechargement. La clé que `demande` a faite n'est
  pas déployée : elle attend 24 h dans `attente/`, puis part (§ 4.1).

### 6.3 Obtenir (B1)

1. **Les contrôles d'abord :**
   - le port 80 du proxy est ouvert ;
   - la route est là ;
   - la règle des noms et les sondes (§ 5).
2. **Le récapitulatif**, puis la seconde confirmation. Il donne :
   - les noms, et pour chaque nom écarté, la raison ;
   - l'environnement et la taille de clé ;
   - le mode choisi, automatique ou à la main, « automatique » coché d'office, sauf pour l'essai à blanc (0.8.4 :
     jusqu'à la 0.8.3, tout est à la main) ;
   - le certificat remplacé, et la demande commerciale en attente qui serait perdue (§ 4.2) ;
   - ce qui se recharge tout de suite ; quand LDAP et mailboxd redémarrent, dans la fenêtre ou maintenant,
     au choix ; et ce que ce redémarrage coupe. Si le certificat qu'ils servent encore expire avant la prochaine
     fenêtre, « maintenant » est proposé d'abord : l'administrateur est là. La garde du § 6.10 ne joue alors qu'en
     cas d'échec, et pour le renouvellement automatique.
3. **Puis la chaîne des gestes** :
   - `demande` ;
   - la commande, ses défis et la finalisation avec la CSR. La finalisation passe par `CreateCertFromOrder`, qui
     attend ensuite sur l'adresse de la commande, comme le veut la RFC 8555 (§ 7.4) ;
   - la chaîne, puis `deployer`, puis `recharger` ;
   - la vérification (§ 6.11) ;
   - `redemarrer`, dans la fenêtre ou maintenant.

- **Les contrôles, dans l'agent** (`POST /controles`). Ils ne changent rien, et durent 5 min au plus :
  - le compte de l'environnement doit être enregistré (§ 6.1). Sinon, rien n'est demandé (`compte`) ;
  - le geste `domaines`, puis la règle des noms (§ 5.2), sur le nom du serveur, les `autodiscover.<domaine>`, les noms saisis et les
    `autoconfig.<domaine>`, 100 au plus ;
  - les sondes (§ 5.3), pour les noms que la règle garde. Le port 80 fermé, en mode `https`, fait échouer la sonde
    locale du nom du serveur (`route`). Depuis la 0.8.7, la console n'offre pas les contrôles dans ce mode (§ 3.4) ;
  - le geste `etat` ;
  - en production, la limite du § 6.4, comptée sur les noms proposés.

  Une ligne au journal par étape : `demande`, `domaines`, `noms`, `sondes`, `etat`, puis `fin`. Une étape ne commence
  qu'après la ligne de la précédente. Depuis la 0.8.7, la ligne `noms` porte aussi les phrases de la règle, celle
  d'une vue publique muette comprise : le récapitulatif qui les porte ne s'affiche pas quand une sonde échoue.
- **Une demande que la console ferme avant la fin** arrête les contrôles à l'étape en cours (0.8.7). C'est le cas
  quand l'administrateur quitte la page.
  - Cette étape et `fin` le disent, avec la raison `fermee` : « la console a fermé la demande avant la fin des
    contrôles ».
  - Ni le DNS ni la route ne sont mis en cause, et rien n'est sondé après.
  - Le renouvellement automatique, qui n'a pas de console en face, n'est pas concerné.
- **Un arrêt de l'agent pendant les contrôles du renouvellement automatique** (§ 6.5) les coupe à l'étape en
  cours, et le dit tel (0.8.8).
  - Cette étape porte la raison `arret`, comme dans la commande : « l'agent s'arrête : l'étape en cours est coupée,
    et rien ne suit ». `fin` porte la même raison, et dit que l'essai n'est pas compté : il est rendu.
  - Ni l'une ni l'autre ne reprend l'erreur de l'appel coupé, qui mettrait en cause le DNS ou la route.
  - Une étape qui échoue pour sa propre raison à l'instant où l'agent s'arrête dit l'arrêt, et non cette raison.
    C'est une course de quelques instants, et l'essai est rendu de toute façon.
- **Pendant les contrôles, la page le dit** (0.8.7) : « Contrôles en cours… », sous le formulaire, dont le bouton
  attend. La page attend le récapitulatif, et la quitter arrête les contrôles.
- **Le récapitulatif** donne :
  - l'environnement et la taille de clé ;
  - chaque nom, avec son verdict, la vue qui a décidé, les adresses de chaque vue, et les deux sondes d'un nom gardé ;
  - les phrases de la règle, et les lignes de zmprov écartées ;
  - la limite, si elle est atteinte, avec la date où une commande redevient possible ;
  - ce que lit `etat` : le jeu commercial, le certificat déployé, les précédents, sans lui (§ 4.4) ;
  - les noms qui changent par rapport au certificat déployé (`changements`, § 6.4) ;
  - la fenêtre, le début de la prochaine, et la fin du certificat que LDAP et mailboxd servent encore. C'est celui
    d'un redémarrage en attente, sinon le certificat déployé. S'il finit avant la prochaine fenêtre,
    `maintenant_d_abord` le dit.

  Les phrases qui ne changent pas, ce que prend le rechargement et ce que coupe le redémarrage, sont celles de la
  console. Le récapitulatif est gardé dans l'agent 10 min, sous son id, pour « Obtenir » ou « Renouveler » (§ 6.4).
  Il n'y en a qu'un à la fois, de nouveaux contrôles le remplacent, et une relance de l'agent le perd. Une commande
  lancée le prend ; un refus avant elle, et l'essai à blanc, le laissent.
- **La commande, dans l'agent.** Elle se fait pour les noms et la CSR de `demande`, avec le compte de l'environnement
  (§ 6.1). L'agent n'y fait jamais de clé de compte : sans compte enregistré, il refuse (`compte`). L'adresse du
  compte, gardée dans l'état, sert d'identifiant (`kid`), et le compte n'est pas recherché chez l'autorité.
  - **La CSR** doit être un seul bloc PEM, signé, pour exactement les noms de la commande, sans adresse IP ni
    courriel. Sinon, rien n'est commandé (`gestes`).
  - **Chaque autorisation** doit porter un des noms de la commande, et un nom n'en a qu'une. Une autorisation déjà
    valide n'a rien à faire. Pour une autorisation en attente, l'agent sert la réponse de son défi HTTP-01, pour ce
    nom seul, par le serveur de `defi.sock` (§ 3.4), puis il accepte le défi. Une autorisation sans défi HTTP-01, ou
    dans un autre état, est une erreur (`acme`). Les réponses sont retirées à la fin de la commande, quelle qu'elle
    soit.
  - **Le certificat rendu** doit porter la clé de la CSR et exactement ses noms. Il doit être valable maintenant, et
    fait pour un serveur (`serverAuth`). Sinon, il est refusé (`chaine`).
  - **La chaîne** est complétée par sa racine (§ 4.3). Celle-ci vient du magasin du système
    (`/etc/ssl/certs/ca-certificates.crt`) et du fichier des racines en plus. Les deux sont relus à chaque commande :
    une mise à jour du magasin compte sans relancer l'agent.
  - **Une commande dure au plus 5 min**, défis compris, et les réponses ne sont servies que pendant ce temps. Le
    serveur de défis tient au plus 400 réponses à la fois. Plein, il fait refuser la commande (`defis`).
  - **Une ligne au journal par étape** : `commande`, un `defi` par nom, `finalisation` avec l'empreinte du
    certificat, puis `chaine`. Une étape ne commence qu'après la ligne de la précédente. Si une ligne ne s'écrit
    pas, la commande s'arrête là, et l'agent aussi (§ 3.7).
- **« Obtenir », dans l'agent** (`POST /obtenir`, `{"recapitulatif": "<id>", "noms": ["…"], "mode": "automatique"}`).
  - **Avant de répondre**, l'agent vérifie :
    - le mode : `automatique` ou `manuel`, toujours donné (`requete`) ;
    - le récapitulatif : celui de l'agent, et non échu (`recapitulatif`) ;
    - les noms choisis : 1 à 100, des noms qu'il propose, chacun une fois, et le nom du serveur en est (§ 5.1). Ils
      gardent l'ordre du récapitulatif ;
    - le compte de l'environnement (`compte`) ;
    - en production, la limite du § 6.4, comptée de nouveau sur les noms choisis (`limite`).

    L'environnement et la taille de clé sont ceux du récapitulatif. Un refus a sa ligne `fin`, après la ligne
    `demande`.
  - **Puis il répond 202**, avec l'opération. La commande continue en arrière-plan, et garde le verrou des actions
    jusqu'à sa fin : une autre action reçoit 409 (`occupe`).
  - **Une ligne par étape** :
    - `cle` : le geste `demande`, et l'id de la clé en attente ;
    - les étapes de la commande, ci-dessus ;
    - en production, `historique` : le certificat compté pour la limite, avant tout déploiement ;
    - `avant` : ce que servent les ports du rechargement (§ 6.11) ;
    - `deploiement` : le geste `deployer`, et le jeu gardé comme précédent, ou ce qu'un échec a remis (§ 4.2). Un
      déploiement réussi écrit ensuite l'enregistrement du nouveau certificat (§ 6.5) ;
    - `attente` : le redémarrage de LDAP et de mailboxd laissé à la fenêtre (§ 6.10), avec l'empreinte du
      certificat déployé, qu'il attend après le redémarrage (§ 6.11). Un redémarrage qui attend déjà garde sa date,
      son essai et la fin du certificat que LDAP et mailboxd servent encore ; il attend désormais le nouveau ;
    - `rechargement` et `verification`, deux fois si un port sert encore l'ancien (§ 6.11) ;
    - puis `fin`.
  - **« Maintenant »** n'est pas dans la commande : c'est l'action du § 6.10, une fois la commande finie.
  - **Un arrêt de l'agent**, tant que `deployer` n'est pas envoyé, coupe l'étape en cours, sans attendre sa fin :
    un appel à l'autorité est annulé, un geste qui n'est pas parti ne part pas, et aucune étape ne suit. L'étape
    coupée et `fin` le disent avec la raison `arret` (§ 3.7). Une commande coupée reste chez l'autorité, qui la
    laisse expirer, et la clé attend 24 h dans `attente/` (§ 4.1). Une fois `deployer` envoyé, le rechargement et
    la vérification vont à leur fin, et l'agent les attend avant de s'arrêter.

- **Le suivi.** La requête de la console revient tout de suite (202). La page lit l'état de l'agent toutes les 2 s
  (htmx). `operation` y donne l'étape en cours, puis le résultat, avec la raison et le message d'un échec. Elle donne
  aussi l'empreinte du certificat, le précédent gardé, ou ce qu'un échec du déploiement a remis, et les ports
  vérifiés.
- **Le résultat attend dans l'agent**, pas dans la session : il survit à une relance de la console. Il tient en
  mémoire jusqu'à la commande suivante : une relance de l'agent le perd, et le journal le garde.
- **La durée** est de quelques dizaines de secondes à deux minutes. `deploycrt` en prend 8 (V2), et le reste va à
  la commande et à ses défis.

### 6.4 Renouveler à la main (B2)

- **C'est le même parcours qu'« Obtenir »**, avec la règle des noms rejouée. Les noms qui changent sont montrés.
- **Dans l'agent** (`POST /renouveler`), le corps d'« Obtenir », sur le récapitulatif des contrôles : les mêmes
  vérifications avant le 202, les mêmes étapes et les mêmes lignes, sous l'action `certificate.acme.renew`. Le
  récapitulatif sert une seule commande, « Obtenir » ou « Renouveler » ; l'essai à blanc le laisse à l'une ou à
  l'autre.
- **Aucun refus propre au renouvellement.** Seul le nom de l'action diffère, au journal de l'agent et dans l'audit de
  la console (§ 7). La console n'offre « Renouveler » que sur un certificat de Let's Encrypt en service. Jusqu'à la
  0.8.3, l'agent ne sait pas dire que le certificat déployé est l'un des siens : l'historique ne garde que 7 jours.
  Depuis la 0.8.4, son enregistrement le dit (§ 6.5), et « Renouveler » reste offert sur tout certificat de Let's
  Encrypt en service : la commande fait un nouvel enregistrement, avec le mode choisi.
- **Les noms qui changent** sont dans le récapitulatif des contrôles (`changements`), par rapport au certificat que
  le geste `etat` dit déployé, sans casse :
  - `entrent` : les noms proposés que le déployé ne porte pas ;
  - `sortent` : les noms du déployé qui ne sont pas proposés : la règle ou la sonde les écarte, ou ils ne sont plus
    donnés (§ 5.4) ;
  - `incomplet` : `etat` compte des noms du déployé sans les lister, au-delà de 100 ; ce qui entre et ce qui sort
    n'est alors pas tout connu.

  Sans certificat déployé, rien n'est dit. La ligne `fin` des contrôles en donne le nombre. Le calcul est fait à
  chaque contrôle : c'est la console qui le montre quand l'administrateur renouvelle.
- **Il est refusé si l'agent a déjà obtenu 4 certificats pour le même jeu de noms en 7 jours glissants.** Let's
  Encrypt en permet 5, rendus un toutes les 34 h : à 4 en 7 jours, il en reste toujours un, pour un renouvellement
  qui ne peut pas attendre. Le message dit quand le renouvellement redevient possible.
- **La limite joue aussi sur « Obtenir »**, quand le jeu de noms est celui de certificats déjà obtenus. Les contrôles
  la comptent sur les noms proposés, et le récapitulatif le dit, avec la date. Décocher un nom change le jeu :
  « Obtenir » la compte de nouveau, sur les noms choisis.
- **Elle ne compte que la production.** L'historique ne tient que les certificats de production : les commandes
  d'essai et l'essai à blanc n'y entrent pas, et la limite ne les refuse pas.
- **Le jeu de noms se compare sans casse, sans ordre ni répétition.** L'agent compte ses propres certificats. Un
  certificat obtenu par un autre outil pour les mêmes noms n'y est pas, alors que Let's Encrypt le compte, quel que
  soit le compte qui l'a commandé.

### 6.5 Le renouvellement automatique (B2, 0.8.4)

- **Automatique par défaut, à la main au choix de l'administrateur**, certificat par certificat. Le mode se choisit à
  la commande, où « automatique » est coché d'office (§ 6.3), et il se change ensuite (`PUT /mode`, § 3.7). Un
  certificat de l'agent obtenu avant la 0.8.4 passe en automatique au passage de l'état en version 2 (§ 3.2), et la
  page le montre.
- **L'enregistrement.** Après chaque déploiement réussi d'une commande de production ou d'essai, l'essai à blanc
  excepté, l'agent écrit dans son état l'enregistrement du nouveau certificat (`renouvellement`) : son empreinte,
  son environnement, sa taille de clé, ses noms, son début et sa fin ; le mode, qui l'a choisi et quand ; les noms
  saisis et les noms décochés ; l'échéance, la prochaine veille, les échecs et la prochaine reprise.
  - Il est écrit avant l'étape `attente`. S'il ne s'écrit pas, la ligne `deploiement` le dit, et l'opération finit en
    erreur `etat` : le certificat sert, seul son renouvellement manque.
  - Il n'y en a qu'un : celui du dernier certificat de l'agent.
  - Celui que fait le passage de la version 1 (§ 3.2) porte en plus la date du passage (`repris`). Ses noms saisis
    et décochés s'établissent à son premier renouvellement, et la ligne `choix` les dit. Le certificat de ce
    renouvellement a un enregistrement neuf, sans `repris`.
- **Quand.** À 2/3 de la durée de vie (de `notBefore` à `notAfter`), plus un délai tiré au hasard entre 0 et 1/60 de
  cette durée. Pour 90 jours, c'est entre 0 et 36 h.
  - L'échéance est tirée à chaque déploiement de l'agent, dans les deux modes, et dite dans la ligne `fin` de la
    commande. À la main, la page dit « à renouveler à partir du … » ; en automatique, « renouvellement prévu le … ».
  - Passer en automatique garde l'échéance tirée. Si elle est passée, le renouvellement part au tour suivant.
  - Au passage de l'état en version 2 (§ 3.2), une échéance déjà passée est tirée de nouveau, au hasard, entre 1 h
    et 24 h après le passage, et jamais au-delà de la moitié de la validité qui reste : quand cette moitié est plus
    courte que 24 h, elle borne le tirage. L'échéance ne tombe jamais moins d'une heure après le passage : quand
    cette moitié est plus courte qu'une heure, elle tombe à 1 h. Un certificat déjà expiré prend 1 h aussi, et la
    page dit qu'il est expiré. Le renouvellement part ainsi après l'intervention de mise à jour et, sauf pour un
    certificat presque échu ou échu, bien avant l'expiration. Les notes de version le disent.
  - L'échéance n'est donc pas bornée par la fin du certificat : celle d'un certificat expiré tombe après elle, et
    l'agent la prend telle quelle en relisant son état.
- **La minuterie** est celle de la fenêtre (§ 6.10).
  - Elle lit l'échéance et les reprises chaque minute, et ne prend le verrou des actions que lorsque l'une est
    passée.
  - Toutes les 12 h, à 1 h près, elle regarde la dérive (ci-dessous) : la page la montre sans attendre l'échéance.
    L'instant de la prochaine veille est tiré et gardé dans l'enregistrement.
  - Elle n'agit que pour un certificat en automatique, ni en dérive ni retiré. À la main, elle ne fait rien : ni
    renouvellement, ni veille, et le port 443 n'est pas lu.
  - La veille prend le verrou comme le renouvellement. Un 443 muet ou en erreur n'y est ni une dérive ni un échec :
    rien n'est compté, et la veille suivante relit.
  - Dans un tour, le redémarrage en attente passe d'abord, puis le renouvellement. Chacun prend le verrou à part, et
    le second passe son tour si le premier tourne encore, ou si une autre action est en cours.
- **Le renouvellement seul** suit le chemin d'« Obtenir » (§ 6.3), sous l'action `certificate.acme.renew`, sans
  administrateur : sa `commande` est tirée par l'agent (§ 7).
  - Sa ligne `demande` dit qu'il est une décision prise seule, avec l'échéance, et qui a choisi le mode automatique,
    et quand.
  - Puis la dérive (étape `derive`), les contrôles du § 6.3 sous la même action (`domaines`, `noms`, `sondes`,
    `etat`), le choix des noms et la limite en production (§ 6.4) (étape `choix`), et les étapes d'une commande, de
    `cle` à `fin`.
  - Le redémarrage de LDAP et de mailboxd est laissé à la fenêtre, sous la garde de l'expiration (§ 6.10) : pas de
    « maintenant » sans administrateur.
  - `GET /etat` le suit dans `operation`, comme une commande.
- **Les noms.** Les candidats sont le nom du serveur, les `autodiscover.<domaine>`, les noms saisis, puis les `autoconfig.<domaine>` à la commande,
  qui redeviennent candidats à chaque renouvellement. La règle les juge de nouveau à chaque fois (§ 5.2, § 5.4).
  - Ne partent que les noms que la vue publique a conclus. Le nom du serveur part toujours, seul s'il n'est lui-même
    vu que par la vue interne ou par un serveur local (§ 5.2). La sonde publique reste indicative : elle n'écarte
    rien.
  - Un nom qu'un administrateur a décoché au récapitulatif reste dehors, même s'il passe la règle. Il ne revient que
    si un administrateur le recoche, par une nouvelle commande.
  - Un nom qui se met à pointer, et qu'aucun administrateur n'a décoché, entre (§ 5.4).
  - La ligne `choix` dit les noms choisis, ceux qui entrent et ceux qui sortent par rapport au certificat de
    l'agent, les décochés laissés dehors, et les noms vus sans la vue publique.
- **Les reprises après un échec** :
  - 1 h, 2 h, 4 h, puis 8 h, puis toutes les 12 h. L'écart d'une heure au moins tient la limite des validations
    manquées (§ 8) ;
  - l'essai est compté dans l'état avant de partir, comme celui du redémarrage (§ 6.10) : une panne au milieu ne le
    relance pas avant sa reprise. Si l'état ne s'écrit pas, rien ne part. Si l'agent s'arrête avant le premier
    geste, l'essai est rendu. Un succès remet les échecs à zéro ;
  - un compte absent pour l'environnement (§ 6.1), la limite atteinte (§ 6.4), ou un 443 muet ou en erreur : un
    échec, avec sa reprise ;
  - à moins de 7 jours de l'expiration, chaque échec est signalé en tête de la page et au journal : une ligne
    `certificate.acme.renew`, étape `alerte`, résultat `erreur`, code `expiration` ;
  - l'alerte `CertificatExpire` de la supervision, à 20, 10 et 5 jours, reste l'alarme du dehors.
- **La dérive, avant chaque renouvellement et à chaque veille.** Le certificat que sert 443 (TLS sur 127.0.0.1, avec
  le nom du serveur en SNI) doit être le dernier de l'agent.
  - Il y a dérive quand 443 répond avec une autre empreinte. Un 443 muet ou en erreur n'est pas une dérive : c'est
    un échec, avec sa reprise.
  - L'agent ne dit rien de la cause, qu'il ne connaît pas : un certificat posé hors de l'agent, par le parcours
    commercial par exemple (§ 6.9), ou un déploiement de l'agent que le proxy n'a pas repris. Sa ligne et la page
    disent seulement que 443 ne sert pas le dernier certificat de l'agent, avec l'empreinte lue.
  - La dérive est écrite dans l'enregistrement (l'heure et l'empreinte lue), dite une fois au journal (étape
    `derive`, résultat `refuse`, code `derive`), et montrée sur la page. Le renouvellement automatique est
    suspendu : plus rien n'est tenté.
  - Un administrateur choisit : « Commander de nouveau » (les contrôles, puis « Obtenir » ou « Renouveler »), qui
    fait un nouvel enregistrement ; ou « Laisser », qui passe le certificat à la main.
- **Retiré.** Un retrait ou un auto-signé réussis arrêtent le renouvellement du certificat (§ 6.7). Une nouvelle
  commande fait un nouvel enregistrement.
- **Ce qui est repris** d'un renouvellement à l'autre : le mode, la taille de clé et la règle des noms, avec les noms
  saisis et décochés. Jamais la clé.

### 6.6 ARI (sans version fixée)

- **La fenêtre conseillée.** `GET renewalInfo/<id>`, sans signature, donne une fenêtre de renouvellement. L'agent y
  tire un instant au hasard.
  - Si la fenêtre tombe avant les 2/3, elle l'emporte : un incident chez Let's Encrypt avance les renouvellements.
  - Si l'appel échoue, la règle des 2/3 reste.
- **Le champ `replaces` n'est pas envoyé.** Dans `newOrder`, il dispense des limites un renouvellement coordonné. La
  version épinglée de `golang.org/x/crypto/acme`, la 0.59.0, ne permet pas de le poser. Pour un serveur, les limites
  ne sont pas atteintes.
- **La 0.59.0 n'a pas `renewalInfo` non plus** : elle ne lit pas son adresse dans l'annuaire, et n'a pas d'appel
  pour elle. La version qui portera ARI lira l'adresse et fera le `GET` elle-même, ou attendra une version qui les
  a.

### 6.7 Retirer (B3)

- **Deux choix**, chacun montré avec ce qui servira ensuite :
  1. le précédent (§ 4.4), s'il y en a un, avec ses noms, son émetteur et son expiration ;
  2. un auto-signé aux mêmes noms (§ 6.8).
- **La route** : `POST /retirer` (§ 3.7), sous l'action `certificate.acme.withdraw`. Le geste `etat` vient d'abord, et
  décide :
  - vers le précédent : l'empreinte doit être celle d'un précédent qu'`etat` liste. Sinon, le retrait est refusé
    (`precedent`), sans autre geste. Le geste `revenir` (§ 4.4) le remet, avec ses noms, et refuse lui-même un
    précédent à moins de 7 jours de sa fin. S'il dit avoir remis une autre empreinte, c'est une erreur, et rien
    n'est rechargé ;
  - vers un auto-signé : aux noms du déployé, qu'`etat` donne, le nom du serveur en tête, comme au § 6.8. Si `etat`
    ne les donne pas tous, ou s'ils ne vont pas à un auto-signé (un joker, par exemple), le retrait est refusé
    (`noms`), sans autre geste. La durée et la taille de clé sont celles du § 6.8.
- **Les lignes** sont celles du § 6.8, l'étape du geste nommée `retrait`.
- **La console** le montre sur une page à part, atteinte par « Retirer » sur la page Let's Encrypt, et lue par
  `GET /certificats` (§ 3.7) : chaque lecture lance le geste `etat`, et la page Let's Encrypt ne la fait pas à chaque
  vue. Elle montre le déployé, chaque précédent avec « Remettre ce précédent », ou sans bouton quand il finit dans
  moins de 7 jours, et l'auto-signé aux noms du déployé, avec sa durée et sa taille. Sans précédent, elle le dit avec
  la phrase du § 4.4. À l'envoi, la console relit `GET /certificats` et refuse d'abord ce que l'agent refuserait ;
  la seconde confirmation dit ce qui servira. L'agent refait son `etat` après le 202, et c'est lui qui décide.
- **Ensuite :**
  - le renouvellement s'arrête pour ce certificat, qui passe à « retiré » : l'heure est écrite dans son
    enregistrement une fois le geste de dépôt réussi, et un auto-signé posé par `POST /autosigne` fait de même. Sans
    enregistrement, rien n'est écrit. « Retiré » n'existe qu'à partir de la 0.8.4 (§ 6.5) : jusqu'à la 0.8.3, rien
    ne renouvelle seul ;
  - le compte reste ;
  - le certificat n'est pas révoqué chez Let's Encrypt. La révocation sert à une clé compromise, et elle n'est pas
    dans la 0.8.
- **Le proxy et le MTA** se rechargent tout de suite. LDAP et mailboxd redémarrent dans la fenêtre, ou maintenant.

### 6.8 Poser un auto-signé (B6)

- **Toujours offert**, avec ou sans ACME, sur le serveur de la console. L'administrateur choisit :
  - les noms : celui du serveur, et d'autres ;
  - la durée, 365 jours par défaut, de 1 à 3650 ;
  - la taille de clé.
- **La route** : `POST /autosigne` (§ 3.7), sous l'action `certificate.self_signed`.
  - Le nom du serveur est toujours le premier, ajouté s'il manque. Chaque nom vient une fois, sans casse ni joker,
    100 au plus. La règle des noms (§ 5.2) ne joue pas : aucune autorité ne les valide.
  - Une durée ou une taille absente prend sa valeur par défaut : 365 jours, 2048 bits.
- **Les lignes**, dans cet ordre :
  - `demande` : les noms, la durée et la taille ;
  - `etat` : ce que le geste `etat` dit déployé (§ 4.2) ;
  - `avant` : ce que servent les ports du rechargement (§ 6.11) ;
  - `autosigne` : le geste, avec l'empreinte du nouveau certificat, et le jeu gardé comme précédent ; ou, sur un
    échec, ce qui est revenu. Un geste qui ne rend pas l'empreinte de ce qu'il a mis en service est en erreur :
    rien n'est rechargé, et « Recharger » (§ 6.9) le fera ;
  - `attente` : le redémarrage de LDAP et de mailboxd laissé à la fenêtre (§ 6.10), qui attend le nouveau
    certificat. Il garde la fin du certificat qui était déployé, que LDAP et mailboxd servent encore ; sans
    déployé lu, celle du nouveau. Un redémarrage qui attend déjà garde sa date et sa fin, comme au § 6.3 ;
  - `rechargement` et `verification`, deux fois si un port sert encore l'ancien (§ 6.11) ;
  - puis `fin`.

  Comme pour « Obtenir », un arrêt de l'agent coupe l'étape en cours tant que le geste n'est pas parti, et le
  geste ne part pas (`arret`, § 3.7). Une fois parti, l'attente, le rechargement et la vérification vont à leur
  fin, et l'agent les attend.
- **Les gestes** : `zmcertmgr createcrt -new -days <n> -subjectAltNames <noms> -keysize <taille>`, puis
  `zmcertmgr deploycrt self`, puis `recharger`, et `redemarrer` dans la fenêtre ou maintenant (établi, V5) :
  - `createcrt` ne prend pas `self`, et la 10.1 le refuse ;
  - `-keysize` est pris ;
  - le nom du serveur peut aller en tête des noms : zmcertmgr l'y met déjà, et il ne le double pas.
- **`createcrt` écrit déjà dans l'annuaire** (établi, V5). Il pose la clé neuve dans `zimbraSSLPrivateKey` du
  serveur, et il remplace `server.crt` et `server.key`. Jusqu'à `deploycrt self`, l'annuaire tient donc l'ancien
  certificat avec une clé qui ne va pas avec lui. Un échec à ce moment laisserait l'écart.
- **Le geste revient donc à ce qui était en service** sur un échec, comme `deployer` (§ 4.2) :
  - avant `createcrt`, il copie ce qui est en service :
    - un jeu commercial en service, selon la règle du § 4.2, va dans `precedents/`, comme pour un déploiement ;
    - sinon, l'auto-signé en service : `server.crt` et `server.key`, si le premier certificat de `nginx.crt` est
      `server.crt` et que la clé va avec. Ils vont dans `retour/`, le temps du geste, puis ils sont effacés ;
    - sinon, rien n'est copié. Le geste se fait quand même, puisque l'auto-signé est le recours de tous les
      autres, et la réponse dit qu'il n'y a rien vers quoi revenir ;
  - sur un échec de `createcrt` ou de `deploycrt self`, il redéploie ce qu'il a copié, dans les 300 s du retour.
    C'est `deploycrt comm` avec ses fichiers pour le jeu commercial. Pour l'auto-signé, il récrit `server.crt` et
    `server.key`, sans changer leur propriétaire ni leur mode, puis lance `deploycrt self` ;
  - la réponse et le journal de l'agent disent l'échec, puis ce qui est revenu ;
  - ce retour n'est éprouvé que contre les faux outils (§ 13.1). Sur un vrai Zimbra, il reste à provoquer (A9).
- **Chaque `createcrt` laisse une copie de `ssl/zimbra`**, clés comprises, dans
  `/opt/zimbra/ssl/zimbra.<AAAAMMJJhhmmss>` (établi, V5). C'est zmcertmgr qui la fait, comme lorsqu'un
  administrateur lance `createcrt` à la main. Le geste ne la retire pas : elle reste sous `/opt/zimbra/ssl`, à
  zimbra comme les originaux, et les gestes n'effacent rien de ce que zmcertmgr pose.
- **`commercial/` reste tel quel**, octet pour octet (établi, V5). `nginx.crt` tient ensuite l'auto-signé : le jeu
  commercial n'est plus en service (§ 4.2). `/opt/zimbra/conf/ca` garde la chaîne du jeu commercial à côté de
  ca.pem.
- **Si ACME est actif**, c'est un retrait (choix 2 du § 6.7), et la console le dit.
- **Il est signé par l'autorité de Zimbra** (ca.pem), à laquelle la console fait déjà confiance : elle joint toujours
  mailboxd.

### 6.9 Après un certificat commercial (0.7)

- **Le parcours commercial reste** sur l'API.
- **Après son `InstallCert`, la page offre :**
  - « Recharger le proxy et le MTA maintenant » ;
  - LDAP et mailboxd dans la prochaine fenêtre, ou maintenant.

  Les deux passent par l'agent. La phrase « le certificat sert après `zmcontrol restart` » devient donc fausse, et
  la page dit ce qui est vrai : le déploiement mène à la page Let's Encrypt, qui offre les deux. Sans l'agent
  (`-acme` vide, ou son socket absent), la console garde la phrase de la 0.7.
- **« Recharger »** est `POST /recharger` (§ 3.7), sous l'action `certificate.reload`. Ses lignes :
  - `demande`, puis `etat` : le certificat que le geste `etat` dit déployé est l'attendu. Sans déployé lisible,
    rien n'est rechargé (`gestes`), puisque rien ne se comparerait ;
  - `avant`, puis `rechargement` et `verification`, deux fois si un port sert encore l'ancien (§ 6.11) ;
  - `attente` : l'agent lit les ports du redémarrage (§ 6.11), LDAP aux adresses de la machine. Rien n'attend la
    fenêtre seulement si LDAP a été lu et qu'aucun port lu ne sert un autre certificat. Sinon, le redémarrage est
    laissé à la fenêtre (§ 6.10), et il attend le déployé :
    - avec la fin la plus proche des certificats que ces ports servent encore, pour la garde de l'expiration ;
    - si aucun port lu ne sert autre chose, mais que LDAP n'a pas été lu, avec la fin du déployé. Ne pas savoir ce
      que sert LDAP ne vaut pas « à jour » : un redémarrage de nuit coûte une minute de mailboxd, un LDAP qui sert
      un certificat échu le coupe (§ 6.10). La ligne le dit ;
  - puis `fin`.

  L'attente est lue même après un rechargement qui échoue : l'échec est le résultat, et ce que LDAP et mailboxd
  servent encore est laissé à la fenêtre quand même. Commencé, le rechargement va à sa fin, même si l'agent
  s'arrête : il ne coupe rien. « Maintenant » reste `POST /redemarrer`.
- **Si ACME était actif**, l'agent voit une dérive (§ 6.5).

### 6.10 Le rechargement et la fenêtre (B4)

- **`recharger`, dès le déploiement**, lance `zmproxyctl reload`, puis `postfix reload` par sudo. Chacun prend
  moins d'une seconde, sans coupure :
  - 443, 993, 995 et 9071 servent ensuite le nouveau certificat, ainsi que 143 et 110 par STARTTLS (établi, V2) ;
  - 25, 465 et 587 aussi, dès le reload de Postfix (établi, V12). master, amavisd et saslauthd gardent leur pid, et
    le courrier passe dans la seconde. Sans ce reload, la bascule du MTA viendrait au fil des smtpd neufs, en 100 s
    environ sans trafic, à un instant qui n'est pas sûr.
- **Le reste garde l'ancien certificat jusqu'à son redémarrage** (établi, V2, V4 et V5) :
  - LDAP (389), alors que `slapd.crt` tient déjà le nouveau ;
  - mailboxd : 7071, 7073 et 8443, et IMAP et POP par mailboxd (7993, 7995, 7143, 7110).
- **`redemarrer`, dans la fenêtre**, lance dans cet ordre :
  1. `ldap restart`, en 4 s. LDAP sert ensuite le nouveau certificat ;
  2. `zmmailboxdctl restart`. Sans lui, quand l'autorité du nouveau certificat est neuve pour mailboxd, il n'ouvre
     plus de connexion LDAP et SOAP tombe (V4). La cause supposée, non établie : il ne relit son magasin de
     confiance qu'au démarrage. La coupure de mailboxd dure 35 à 40 s (V3) : le webmail, IMAP et POP par mailboxd,
     SOAP et la console Classic.

  C'est un seul geste, parce que `ldap restart` sans `zmmailboxdctl restart` casse mailboxd. Un échec arrête le
  geste à l'étape en cause : l'agent le dit et alerte, sans retour en arrière, qui demanderait le même redémarrage.
  Le MTA n'y est plus : `zmmtactl reload`, qui y était, prenait 71 s (V2) et relançait amavisd et saslauthd, alors
  que le reload de Postfix suffit (V12).
- **La fenêtre** :
  - 03:00 à 04:00 par défaut, à l'heure locale du serveur. Le réglage donne l'heure de début et une durée de 1 à 4 h,
    chaque nuit ;
  - un seul essai par fenêtre ;
  - un bouton « Maintenant », avec sa confirmation, qui dit ce qui sera coupé ;
  - `zmmailboxdctl restart quick` coupe deux fois moins longtemps (16 à 20 s, V3). Il ne sera pris que si un
    déploiement suivi d'un `quick` seul sert le nouveau certificat sur 7071 et 8443 : non établi (V3), et ni V5 ni
    V8 ne l'ont essayé.
- **Un ancien certificat près de son expiration.** Un certificat échu servi par LDAP coupe les connexions LDAP
  neuves de mailboxd, et l'empêche de redémarrer : plus de webmail, d'IMAP, de POP ni de remise des messages (V4).
  Tant que l'ancien certificat sert encore sur un port :
  - à moins de 3 jours de son expiration, chaque fenêtre manquée est une alerte, sur la page et au journal ;
  - à moins de 24 h, l'agent lance `redemarrer` sans attendre la fenêtre, une seule fois, et son journal le garde
    parmi les décisions prises seules (§ 7). Une coupure d'une minute coûte moins qu'un serveur arrêté. S'il
    échoue, c'est une alerte, sans nouvel essai hors de la fenêtre ;
  - une fenêtre compte dès qu'elle finit après le déploiement. Après un déploiement fait pendant la fenêtre, le
    redémarrage y est essayé dans ce qu'il en reste ;
  - l'alerte d'une fenêtre n'est dite qu'une fois. Après un arrêt de l'agent, seule la dernière fenêtre manquée en
    donne une ;
  - l'essai hors de la fenêtre est à part : l'échec d'un essai dans la fenêtre ne l'empêche pas, et lui n'empêche
    pas la fenêtre suivante. Il attend la fin d'une fenêtre déjà essayée.
- **Aucune tâche à poser** : c'est l'agent qui tient la minuterie.
  - Elle lit l'état au démarrage de l'agent, puis chaque minute : un changement de la fenêtre compte à la minute
    suivante. Sans redémarrage en attente, ni échéance, reprise ou veille passée (§ 6.5), elle ne prend pas le
    verrou des actions.
  - Quand une autre action est en cours, elle passe son tour : rien n'est marqué, et la minute suivante réessaie
    dans la même fenêtre.
  - L'essai est marqué dans l'état avant le geste : une panne au milieu ne le refait pas. Si l'état ne s'écrit pas,
    rien n'est lancé. Si l'agent s'arrête avant que le geste parte, l'essai est rendu.
  - Une alerte est une ligne `certificate.restart`, étape `alerte`, résultat `erreur`, avec le code `expiration`
    pour une fenêtre manquée, ou `etat` quand l'état ne se lit ou ne s'écrit pas. Chacune est dite une fois tant
    qu'elle dure.
  - Ses lignes n'ont pas d'administrateur : leur `commande` est tirée par l'agent. Le redémarrage forcé dit dans sa
    ligne `demande` qu'il est une décision prise seule, avec la fin du certificat.
- **« Maintenant »** (`POST /redemarrer`, § 3.7) lance le même redémarrage tout de suite, qu'un redémarrage attende
  ou non. Il ne compte ni comme l'essai de la fenêtre, ni comme celui de la garde.
- **Chaque redémarrage**, de la fenêtre, forcé ou « Maintenant », suit le même chemin, sous l'action
  `certificate.restart` : `demande`, `avant` (les ports lus avant le geste), `redemarrage` (le geste),
  `verification` (§ 6.11), puis `fin`. Le geste parti, la vérification et la fin vont à leur terme, même si l'agent
  s'arrête, et l'agent les attend. `GET /etat` le suit dans `operation`, même lancé par la minuterie.
- **Ce qui reste en attente.** Le redémarrage en attente est effacé une fois le geste allé à son terme, quand
  aucun port compté ne sert autre chose que le certificat attendu.
  - Après un geste qui échoue, ou un port qui ne donne toujours aucun certificat au bout des lectures (§ 6.11), il
    reste : la fenêtre suivante le reprend, et la garde de l'expiration le surveille toujours.
  - Un port qui répond avec un autre certificat que l'attendu, seul ou à côté d'un port muet, est dit en erreur, sans
    garder le redémarrage : un nouveau redémarrage n'y changerait rien. C'est le cas d'un certificat posé hors de
    l'agent après son dernier déploiement. La garde de l'expiration ne surveille alors plus rien : le certificat
    servi n'est pas celui de l'agent (0.8.6).
  - LDAP qui n'a pu être lu, ni avant le geste ni après (aucune adresse de la machine, ou aucun certificat servi),
    est dit en erreur, sans garder le redémarrage : un nouvel essai couperait mailboxd sans mieux lire LDAP.

### 6.11 La vérification

- **Ce que l'agent vérifie**, après chaque rechargement et chaque redémarrage de mailboxd. Il ouvre TLS sur 127.0.0.1,
  avec le nom du serveur en SNI, et compare l'empreinte de ce que sert chaque port :
  - après `recharger` : 443, 9071, 993, 995 et 465, directement, puis 143, 110, 25 et 587 par STARTTLS ;
  - après `redemarrer` : 389 par STARTTLS et 636 directement, à une adresse de la machine ; 7071, 7073, 8443, 7993
    et 7995 directement ; 7143 et 7110 par STARTTLS.

  Chaque port est lu avant le geste, puis après. Un port qui ne donnait pas de certificat avant le geste n'est pas
  compté : 636, quand rien ne le sert. Un port qui n'a pas été lu avant compte. LDAP est composé à toutes les adresses
  de la machine à la fois (0.8.8). La première connexion faite est lue, bonne ou mauvaise ; les autres compositions
  sont annulées, et une connexion faite malgré tout est fermée. Si aucune ne se fait, l'erreur dite est celle de la
  dernière adresse. Une adresse muette ne cache donc plus une bonne adresse placée derrière elle, et des adresses
  muettes ne coûtent qu'une fois la borne du port. Ces adresses sont relues à chaque redémarrage. Ce qu'un serveur
  dit avant TLS est borné (1 Kio par ligne, 64 lignes, 4 Kio pour la réponse de LDAP), et chaque port a 5 s, de la
  connexion à la fin de la poignée de main, LDAP compris, quel que soit le nombre de ses adresses. L'agent lit le
  certificat servi, il ne le juge pas : seule l'empreinte compte.
- **Le certificat attendu après `recharger`** est celui que le geste d'avant vient de mettre en service (`deployer`,
  `auto-signe` ou `revenir`) ; pour « Recharger » seul (§ 6.9), celui que le geste `etat` dit déployé.
- **Le certificat attendu après `redemarrer`** est celui du dernier déploiement, que le redémarrage en attente garde
  (`certificat`). Sans lui, un redémarrage laissé par un agent plus ancien ou « Maintenant » sans redémarrage en
  attente, c'est celui que sert 443 avant le geste : le proxy est rechargé à chaque déploiement. Si 443 ne sert rien,
  rien n'est comparé, et la vérification le dit en erreur.
- **Le résultat**, port par port, va sur la page et au journal. Dans `operation`, chaque port vérifié donne `port`,
  `empreinte` et `fin` (la fin du certificat servi) ou `erreur`, puis `ok` s'il sert l'attendu, et `ecarte` s'il
  n'est pas compté.
- **Juste après `recharger`**, un port peut servir encore l'ancien certificat. L'agent relit donc les ports toutes
  les 2 s tant qu'un port compté ne sert pas le nouveau, une nouvelle lecture partant au plus 15 s après la
  première. La ligne `verification` du journal dit combien de fois ils ont été lus (« ports lus 3 fois »).
- **Un port qui sert encore l'ancien** au bout de ces 15 s a droit à un second rechargement, puis aux mêmes
  lectures. Une lecture prend au plus 5 s par port : de `deployer` à la fin, un déploiement prend au plus 885 s, ce
  que l'arrêt de l'agent attend (`TimeoutStopSec=930s`). Après `redemarrer`, il n'y a pas de second essai dans la
  même fenêtre. Au-delà, c'est une alerte, sans retour en arrière : le nouveau certificat est valable, et revenir
  demanderait aussi un redémarrage.
- **Juste après `redemarrer`**, mailboxd n'écoute pas encore : `zmmailboxdctl status` le dit en marche quelques
  secondes avant qu'il ouvre ses ports (V3 : 7071 sert de nouveau 4 s après la fin de `zmmailboxdctl restart`, 8443
  9 s après). Après un geste allé à son terme, l'agent relit donc les ports toutes les 2 s tant qu'un port compté ne
  donne aucun certificat, une nouvelle lecture partant au plus 180 s après la première. La comparaison est celle de
  la dernière lecture, et la ligne `verification` dit combien de fois les ports ont été lus.
  - Seuls les ports muets sont attendus : redémarré, un service garde le certificat qu'il a lu à son démarrage, et
    attendre qu'il en change ne ferait que retarder l'erreur.
  - Après un geste qui échoue, une seule lecture : mailboxd peut ne pas tourner, et le redémarrage reste en attente
    de toute façon.
  - Le geste (645 s au plus), les lectures (180 s) et la dernière (45 s) font 870 s au plus : l'arrêt de l'agent
    les attend aussi (0.8.6).

## 7. Les droits, les confirmations et le journal

- **Lire** le panneau ACME de la page : l'agent vérifie `getCertificateInfo` sur le serveur, avec le jeton de
  l'administrateur.
- **Agir** : le compte, l'essai, obtenir, renouveler, le mode, retirer, l'auto-signé, la fenêtre, recharger, et
  redémarrer maintenant.
  - Il faut `generateCSR` et `installCertificate` sur le serveur : ce sont les droits que Zimbra exige pour GenCSR et
    InstallCert.
  - L'agent vérifie les deux par `CheckRight`, l'administrateur désigné par son id.
  - Un refus nomme le droit qui manque.
- **La vérification**, à chaque demande de la console :
  - l'agent demande d'abord à Zimbra à qui est le jeton (`GetInfo`). Il désigne l'administrateur par l'id que
    Zimbra lui rend, jamais par un nom reçu de la console. Le nom sert au journal ;
  - puis un `CheckRight` par droit, sur le serveur désigné par son nom, dans l'ordre. Le premier refus arrête ;
  - un jeton échu ou refusé demande de se reconnecter. Toute autre réponse, ou aucune, arrête la demande : rien n'est
    fait sans un oui de Zimbra ;
  - l'agent ne joint que 127.0.0.1 sur le port d'administration (7071), et vérifie le certificat de mailboxd pour
    le nom du serveur, contre les autorités du système et `ca.pem` ;
  - 10 s pour toute la vérification, et 1 Mio par réponse au plus.
- **La seconde confirmation**, avec un récapitulatif, précède chaque action. Les contrôles (§ 6.3) n'en demandent
  pas : ils ne changent rien, et leur récapitulatif est ce que la commande confirme.
- **L'audit de la console** :
  - les actions : `certificate.acme.account`, `certificate.acme.checks`, `certificate.acme.try`,
    `certificate.acme.obtain`, `certificate.acme.renew`, `certificate.acme.mode`, `certificate.acme.withdraw`,
    `certificate.self_signed`, `certificate.reload`, `certificate.window`, `certificate.restart` ;
  - chacune avec l'environnement : le compte avec les conditions et le contact ; les contrôles avec la taille de clé
    et les noms saisis ; une commande avec la taille de clé, l'id du récapitulatif, les noms choisis et, pour
    « Obtenir » et « Renouveler », le mode et l'empreinte du certificat déployé avant elle ; un changement de mode
    avec le mode d'avant et le nouveau ;
  - une commande est écrite quand l'agent la prend (202) : comment elle finit, et l'empreinte obtenue, c'est la ligne
    `fin` du journal de l'agent, sous la même `commande`, que la page montre ;
  - dans `apres`, l'id que l'agent donne à la demande (`commande`, l'en-tête `X-Commande`), que portent aussi les
    lignes de son journal. Les contrôles y ajoutent l'id du récapitulatif et les noms proposés ;
  - une lecture de la page que l'agent refuse, ou qui échoue : `certificate.state`, une ligne pour la page, avec la
    `raison` de l'agent dans le code (`acme.droit`, `acme.lecture`…). Une lecture réussie n'y est pas : la page se
    relit pendant qu'une action tourne.
- **Le journal de l'agent** :
  - chaque étape d'une commande ;
  - chaque geste et son résultat ;
  - chaque décision prise seule : l'échéance tirée, les noms ajoutés ou retirés, une dérive, une reprise, le
    passage en automatique d'un certificat obtenu avant la 0.8.4 (§ 3.2).

  Jamais une clé, ni un jeton, ni la sortie entière de zmcertmgr. La page montre ses 50 dernières lignes, par
  `GET /evenements` (§ 3.7). Une lecture, de l'état ou des lignes, n'y écrit rien ; son refus faute d'un droit, si.
  La console les range par opération (la `commande`) : une rangée, avec son résultat, et ses lignes à déplier. Quand le
  certificat est posé et que la suite a échoué, la rangée le dit, et propose de recharger si c'est le dernier geste.
- **Ses lignes**, dans cet ordre, un champ vide omis :

  | Champ | Contenu |
  |---|---|
  | `t` | heure UTC, à la milliseconde |
  | `id` | identifiant de la ligne, aléatoire |
  | `prec` | empreinte SHA-256 de la ligne précédente |
  | `commande` | la demande de la console à laquelle la ligne appartient, ou l'id que la minuterie tire (§ 6.5, § 6.10) |
  | `admin` | nom et id de l'administrateur, tels que Zimbra les a rendus (`GetInfo`) ; absent des lignes de la minuterie |
  | `action` | ce qui est fait ; `journal.resume` et `journal.join` comme dans l'audit de la console |
  | `etape` | une étape d'une commande, un geste |
  | `environnement` | `production` ou `essai` |
  | `noms` | les noms du certificat |
  | `certificat` | l'empreinte SHA-256 d'un certificat, qui est public |
  | `resultat`, `code` | `ok`, `refuse` ou `erreur`, et le code de l'erreur |
  | `detail` | un résumé, au plus 2048 octets |
  | `duree_ms` | durée |

- **Ce que l'écrivain refuse.** Une ligne qui porte « PRIVATE KEY » dans l'un de ses champs n'est écrite ni au
  fichier ni dans journald : l'appelant reçoit l'erreur, et l'agent s'arrête (§ 3.7). Elle est refusée, pas
  masquée, pour que le défaut se voie. Un détail plus long que 2048 octets est coupé sur un caractère et marqué
  « […] ». Un jeton ou une sortie entière n'ont pas de forme qui les distingue : c'est à l'appelant de ne pas les
  donner.
- **Dans journald** :
  - `SYSLOG_IDENTIFIER=fluid-ng-admin-acme` ;
  - `MESSAGE` : « acme », l'action, puis l'étape et le résultat s'ils sont posés ;
  - `PRIORITY` : 4 pour un refus ou une erreur, 6 sinon ;
  - `FLUIDNG_ACME_ID`, `FLUIDNG_ACME_ACTION`, `FLUIDNG_ACME_EMPREINTE` (celle de la ligne) et `FLUIDNG_ACME_PREC` ;
  - s'ils sont posés : `FLUIDNG_ACME_COMMANDE`, `_ETAPE`, `_RESULTAT`, `_CODE`, `_ENVIRONNEMENT`, `_NOMS` (séparés par
    une espace), `_CERTIFICAT` et `_ADMIN` (le nom) ;
  - la ligne entière en dernier, dans `FLUIDNG_ACME_LIGNE`. Trop grande pour un datagramme, elle laisse sa place à
    `FLUIDNG_ACME_LIGNE_OMISE`, et les autres champs restent.

  `journalctl -u fluid-ng-admin-acme FLUIDNG_ACME_ACTION=<action>` trouve ainsi les lignes d'une action. Hors de systemd,
  chaque ligne va au journal du processus. Les entrées écrites avant le renommage en Fluid-NG portent l'ancien nom
  des champs, `ZCSNG_ACME_*`, et l'ancien identifiant `zcs-ng-admin-acme` ; le journal chaîné, qui fait foi, ne change pas.

## 8. Les limites de Let's Encrypt, et ce que l'agent s'interdit

D'après la documentation de Let's Encrypt, à relire au moment du code. Les deux premières lignes sont relues le
2026-11-29 :

| Limite | Ce que fait l'agent |
|---|---|
| 5 certificats par jeu exact de noms, en 7 jours, rendus un toutes les 34 h, quel que soit le compte | 4 certificats au plus, à la main ou en automatique (§ 6.4) |
| 5 validations manquées par nom et par compte, en une heure, rendues une toutes les 12 min | les sondes avant la commande ; des reprises espacées d'une heure au moins |
| 300 commandes par compte en 3 h, 50 certificats par domaine enregistré et par semaine | hors d'atteinte pour un serveur |
| 100 noms par certificat | § 5.5 |
| la validation se fait depuis plusieurs points d'Internet | le port 80 doit être ouvert à tous, pas à une adresse |

- **L'agent ne commande jamais en production** sans l'action confirmée d'un administrateur, ou un renouvellement en
  mode automatique.
- **Il ne fait qu'une commande à la fois.**

## 9. Le paquet

- **Ce qui s'ajoute au paquet fluid-ng-admin**, à la même version :
  - les binaires `fluid-ng-admin-acme` et `fluid-ng-admin-acme-gestes` ;
  - les unités `fluid-ng-admin-acme.service` et `fluid-ng-admin-acme.socket` (`console.sock`),
    `fluid-ng-admin-acme-defi.socket`, `fluid-ng-admin-acme-gestes.socket`, `fluid-ng-admin-acme-gestes@.service`,
    `fluid-ng-admin-acme-relance.socket` et `fluid-ng-admin-acme-relance@.service` ;
  - l'utilisateur `fluid-ng-acme`, créé par `postinst` : système, son propre groupe, sans répertoire ni shell ;
  - la route du défi (§ 3.4), un modèle (`/usr/lib/fluid-ng-admin/fluid-ng-admin-acme.defi.conf`) posé sous deux noms
    dans `/etc/fluid-ng/nginx.d` : `fluid-ng-admin-acme.http.conf` (port 80) et `fluid-ng-admin-acme.https.conf`
    (port 443) ;
  - le modèle de `/etc/fluid-ng-admin/acme.conf`, sans secret : les annuaires de production et d'essai, et en
    commentaire la clé `racines`, pour les essais. Les réglages de la console, comme la fenêtre, sont dans l'état
    de l'agent ;
  - le journal de l'agent, `/var/log/fluid-ng/admin-acme/acme.jsonl` : un second bloc de rotation, avec la même
    rétention et les verbes `-acme` de `fluid-ng-admin-journal`.
- **`fluid-ng-admin-config`** :
  - `install` vérifie d'abord, en plus : les points d'inclusion `*.http.conf` et `*.https.conf` des gabarits web, et
    l'utilisateur `fluid-ng-acme`. Il refuse en 3 avant de rien toucher, console comprise. Le message nomme le point qui
    manque et dit la sortie : mettre la GA de Fluid-NG à jour avec `install.sh` ;
  - puis il pose les deux routes du défi, et `acme.conf` s'il manque : une réinstallation ou une mise à jour garde
    celui qui est en place. Il prépare le journal de l'agent, met les quatre sockets et l'agent en service, et
    vérifie la santé de l'agent sous `fluid-ng-acme`. Si l'agent ne répond pas, il sort en 5 et remet l'état d'avant ;
  - une relance de l'agent attend la fin d'un déploiement en cours (`TimeoutStopSec=930s`). Une mise à jour peut
    donc durer jusqu'à 15 min de plus, et la sortie le dit ;
  - `status` gagne cinq lignes : `acme` (l'agent répond), `gestes` et `relance` (leurs sockets), `route_acme`
    et `journal_acme_ajout_seul`. Il sort en 0 si tout est en place, journaux compris, en 3 si rien de la console ni
    de l'agent ne l'est, et en 1 sinon. `route_acme` vaut :
    - `oui` quand les deux routes sont posées et que quelque chose écoute sur le port 80 ;
    - `sans-port-80` quand les deux routes sont posées mais que rien n'écoute sur le port 80, comme avec le proxy en
      mode `https` (0.8.7). L'écoute se lit dans `/proc/net/tcp` et `tcp6` : une ligne au port local `0050` et à
      l'état `0A` (LISTEN). Ce n'est pas la preuve que le défi passe : c'est la sonde locale des contrôles (§ 5.3) ;
    - `partielle` pour une seule des deux routes, `non` pour aucune ;
  - `remove` arrête la console, puis l'agent et ses deux sockets (un déploiement en cours va d'abord au bout), puis
    les gestes et la relance. Il retire les trois routes et recharge nginx une fois. `acme.conf` et les deux
    journaux restent ;
  - la purge efface `/etc/fluid-ng-admin`, `acme.conf` compris, et les deux états : celui de l'agent (les clés des
    comptes) et celui des gestes (les précédents). Puis elle retire les deux utilisateurs. Le journal de l'agent
    reste, et elle le dit.
- **`verifier.py`** gagne ses règles :
  - l'unité de l'agent a son `StateDirectory`, celle de la console toujours aucun ;
  - l'unité de l'agent et ses deux sockets : chaque option avec sa valeur ;
  - les modes des sockets ;
  - `User=zimbra` et l'environnement Perl pour les gestes et la relance ;
  - les options des deux bacs à sable (§ 3.3). Pour la relance, `KillMode=process`, et aucune option qui crée un
    espace de noms ou pose `NoNewPrivileges` ;
  - pour les quatre unités des gestes et de la relance, une liste exacte d'options : une option absente, ou hors
    de la liste, est une anomalie ;
  - aucun drop-in, et aucune unité hors de celles du paquet : un fichier de `unit.d/` réécrirait les options
    vérifiées ;
  - la route du défi, le modèle d'`acme.conf` et chaque bloc de rotation, à l'identique.
- **La mise à jour depuis la 0.7.5** ne change rien à l'unité de la console. Les nouvelles unités suivent la règle
  d'aujourd'hui : une mise à jour relance un module actif, jamais un module coupé.
- **La dépendance** : `golang.org/x/crypto` v0.59.0 (2026-11-11), pour `acme` seul, vendorée. Ses cinq fichiers ne
  lient que la bibliothèque standard. Elle n'a fait monter aucun module : `golang.org/x/net` v0.63.0 la demandait
  déjà. `ci.sh` passe `govulncheck` sur `cmd/admin-acme` comme sur `cmd/admin`, et les essais de
  l'agent sous `-race`.

## 10. Si on le vole

- **L'agent (`fluid-ng-acme`).** Le voleur obtient :
  - la clé du compte. Elle permet de commander pour nos noms, mais seulement en passant la validation, donc en tenant
    le port 80 du serveur. Elle permet aussi de révoquer nos certificats, ce qui couperait le service ;
  - les gestes. Il peut poser un auto-signé, recharger le proxy et le MTA, ou redémarrer LDAP et mailboxd, ce qui
    coupe aussi le service. Pour déployer, il lui faudrait un certificat valable pour une clé des gestes.

  Il ne lit aucune clé de certificat ni aucune session d'administrateur, et ne joint pas l'API d'administration
  sans jeton.
- **Les gestes et la relance** tournent sous zimbra, qui a déjà tout cela. Rien de plus.
- **`defi.sock`** n'est ouvert qu'à nginx, sous zimbra.
- **`console.sock`** n'est ouvert qu'à la console. Sans jeton qu'accepte Zimbra, aucune demande n'aboutit, pas même
  une lecture.

## 11. Le découpage en versions

| Version | Contenu |
|---|---|
| 0.8.0 | l'agent, les gestes, la route ; le compte ; l'essai à blanc ; obtenir ; renouveler à la main ; retirer ; poser un auto-signé ; `autodiscover.<domaine>` ; le rechargement du proxy et du MTA dès le déploiement, et la fenêtre de LDAP et de mailboxd ; la vérification ; le rechargement offert après un certificat commercial |
| 0.8.1 | des correctifs, sans rien de nouveau : `revenir` garde le jeu qu'il remplace (§ 4.4) ; les ports relus pendant 15 s après un rechargement (§ 6.11) ; l'arrêt de l'agent pendant une étape, qui la coupe et le dit (§ 6.3) |
| 0.8.2 | rien pour les certificats : deux corrections de la console, les administrateurs globaux sur « Droits globaux » (`console.md`) et la santé du webmail lue sur son socket (`conception.md`) |
| 0.8.3 | rien pour les certificats : les cartes de sept pages de la console l'une sous l'autre, en une colonne ; la démonstration pose ses certificats en jours du calendrier, et la page ne compte plus un jour de trop autour d'un changement d'heure ; le nouvel administrateur délégué en un geste, compte, domaines, classes de service, plafond de quota et second facteur, sur un récapitulatif (`console.md`) |
| 0.8.4 | le renouvellement automatique, par défaut : le mode par certificat, les 2/3, la minuterie et la veille, les reprises, la dérive, la règle des noms à chaque renouvellement avec les noms saisis et décochés ; l'état de l'agent en version 2, sans retour à la 0.8.3 (§ 3.2) |
| 0.8.5 | rien pour les certificats : ActiveSync ouvert ou fermé depuis la console, pour un compte et pour une classe de service (`console.md`) |
| 0.8.6 | deux correctifs : une demande que les gestes ferment sans l'avoir lue repart (§ 3.3) ; après un redémarrage, les ports sont relus jusqu'à ce que mailboxd réponde, et un port qui sert un autre certificat ne garde plus le redémarrage en attente (§ 6.10, § 6.11) |
| 0.8.7 | les correctifs de la mise en production : la vue publique joint les noms sous com et net, un nom absent est une réponse, chaque vue sous son propre délai, une borne de 30 s par nom dans la vue publique (§ 5.2) ; une demande fermée par la console arrête les contrôles (§ 6.3) ; le mode `https` du proxy dit par la console et par `status` (§ 3.4, § 9) ; « Contrôles en cours… » et les certificats en service sur la page (`console.md`) |
| 0.8.8 | des correctifs : un arrêt de l'agent pendant les contrôles du renouvellement automatique se dit tel (§ 6.3, § 6.5) ; LDAP composé à toutes les adresses de la machine à la fois, sous la borne du port (§ 6.11) ; l'audit de la console écrit les valeurs propres d'un compte, d'un domaine, d'un serveur et de la configuration (`console.md`) |
| 0.9 | plusieurs serveurs, un certificat par domaine (SNI) |
| sans version fixée | ARI (§ 6.6) |

Par rapport au découpage retenu en novembre :
- **le rechargement passe de la 0.8.2 à la 0.8.0** : l'essai a montré qu'il suffit pour le proxy et le MTA, et la
  demande est que le proxy prenne le certificat sans geste ;
- **le retrait, l'auto-signé et autodiscover** entrent dans la 0.8.0 ;
- **le mode par certificat** va avec le renouvellement automatique ;
- **la 0.8.1 ne porte que des correctifs**, ceux de l'essai contre l'autorité de test de Let's Encrypt et des essais
  de la 0.8.0 sur une VM d'essai : le renouvellement automatique passe en 0.8.2, et ARI en 0.8.3 ;
- **la 0.8.2 ne touche pas aux certificats** : elle porte deux corrections de la console, et le renouvellement
  automatique passe en 0.8.3, ARI en 0.8.4 ;
- **la 0.8.3 ne touche pas non plus aux certificats** : elle porte la console en une colonne et l'administrateur
  délégué en un geste, et le renouvellement automatique passe en 0.8.4, ARI en 0.8.5 ;
- **la 0.8.5 ne touche pas aux certificats** : elle porte ActiveSync dans la console, et ARI n'a plus de version
  fixée ;
- **la 0.8.6 ne porte que des correctifs** : celui des gestes (§ 3.3), et celui de la vérification après un
  redémarrage (§ 6.10, § 6.11) ;
- **la 0.8.7 porte les correctifs de la mise en production**, et deux ajouts de la page qui les accompagnent :
  l'indicateur des contrôles et la carte des certificats en service.

## 12. À vérifier sur une VM avant le code

| | Question | Ce qui en dépend |
|---|---|---|
| V1 | Dans chaque mode de `zimbraReverseProxyMailMode`, un `GET http://<nom>/.well-known/acme-challenge/x` atteint-il la route avant toute redirection, dans le bloc par défaut et dans ceux des domaines ? En mode `https`, le port 80 est-il fermé ? | la route (§ 3.4), **bloquant** |
| V2 | Une clé posée dans `commercial.key` par les gestes, puis `deploycrt comm <cert> <chaîne>`. La chaîne a la forme de celle d'ACME : un intermédiaire, puis la racine ajoutée depuis un fichier (§ 4.3), d'une autorité d'essai à deux niveaux faite sur la VM. `verifycrtchain` prend-il cette chaîne ? Le déploiement passe-t-il, que tient l'annuaire après, et 443, 993, 995, 9071, 25, 465 et 587 servent-ils la nouvelle empreinte après `recharger` ? | le déploiement (§ 4.2) et la chaîne (§ 4.3), **bloquant** |
| V3 | Après `deploycrt`, `zmmailboxdctl restart`, puis `restart quick` : 7071 et 8443 servent-ils la nouvelle empreinte, et en combien de temps ? | la fenêtre (§ 6.10) |
| V4 | Que servent LDAP (389 en STARTTLS, 636) et imapd après un déploiement ? Que faut-il pour qu'ils prennent le nouveau certificat ? Que coûte l'expiration de l'ancien s'ils le gardent ? | la fenêtre, **bloquant** : peut-être un redémarrage de plus |
| V5 | Sous zimbra, `createcrt self -new -days … -subjectAltNames …` puis `deploycrt self` : le résultat, ce que tient l'annuaire, et le retour à l'auto-signé quand aucun précédent n'existe. `-keysize` est-il pris, et le nom du serveur est-il en double dans les noms ? `nginx.crt` tient-il ensuite l'auto-signé, et `commercial/` reste-t-il tel quel ? | l'auto-signé, le retour en arrière, le jeu en service (§ 4.2) |
| V6 | Les gestes sous systemd en `User=zimbra`, sans shell de connexion : quel environnement zmcertmgr, zmproxyctl, zmmtactl, zmmailboxdctl et `ldap` demandent-ils ? Quelles options du bac à sable restent compatibles avec sudo et `zmmailboxdmgr` ? | l'unité des gestes, **bloquant** |
| V7 | Les vraies chaînes d'ACME complétées par leur racine (Pebble d'abord, puis l'environnement d'essai de Let's Encrypt) : `verifycrtchain` les prend-il comme celle de V2 ? Elle se joue avec A2 | confirme § 4.3 ; un refus arrête le déploiement, et rien n'est déployé |
| V8 | Une clé EC P-256 : zmcertmgr, Jetty, nginx et Postfix la prennent-ils ? | la taille de clé (§ 4.1). Sans réponse : RSA seulement |
| V9 | Avec le nom dans le certificat, un POST à `https://autodiscover.<domaine>/Autodiscover/Autodiscover.xml` pour un compte du domaine rend-il l'adresse d'ActiveSync sur 443 ? | l'intérêt du nom (§ 5.2) |
| V10 | Le nom du serveur est-il dans `/etc/hosts`, et avec quelle adresse ? `/etc/resolv.conf` ne nomme-t-il que `127.0.0.53`, ou un cache local (dnsmasq, unbound) ? Que donnent pour lui le résolveur du système, `dig @127.0.0.53`, et `dig` vers les serveurs de `/run/systemd/resolve/resolv.conf` ? | la règle des noms (§ 5.2) |
| V11 | Depuis le serveur d'essai, l'agent joint-il le port 53 des serveurs racine et de ceux qui font autorité ? La vue publique d'un nom d'essai est-elle celle de `dig +trace` ? | la vue publique (§ 5.2) ; sans le port 53, la vue interne seule |
| V12 | Sous zimbra, après un `deploycrt`, `sudo /opt/zimbra/common/sbin/postfix reload` seul : le sudoers de Zimbra le permet-il ? 25, 465 et 587 servent-ils la nouvelle empreinte, et en combien de temps ? amavisd et saslauthd restent-ils en marche ? | le MTA dès le déploiement (§ 6.10) ; sans réponse, il reste dans la fenêtre |
| V13 | Après un `redemarrer` par l'unité de relance, l'arrêt puis le démarrage de la machine. `zimbra.service` arrête-t-il les démons restés dans l'instance de relance, et proprement : journaux de slapd et de mailboxd, aucun processus tué par systemd avant son arrêt ? Tout revient-il au démarrage, dans `zimbra.service` ? Après un second `redemarrer`, la première instance est-elle vide ? Quelles unités systemd la 10.1 pose-t-elle pour Zimbra, natives ou générées ? | l'unité de relance (§ 3.3), **bloquant**. Un arrêt qui n'est pas propre ramène la relance à la conception |

Ce que les vérifications ont rendu :
- V1 : la route va sur les deux ports, et la sonde suit la redirection (§ 3.4, § 5.3) ;
- V2, V3 et V4 : la chaîne et le déploiement tiennent (§ 4.2, § 4.3), et chaque service prend le nouveau
  certificat à son rechargement ou à son redémarrage (§ 6.10) ;
- V5 : `createcrt` ne prend pas `self`, et il laisse dans l'annuaire une clé qui ne va pas avec le certificat
  jusqu'à `deploycrt self`. D'où le retour en arrière de l'auto-signé (§ 6.8) ;
- V6 : deux unités, et un code de retour qui ne prouve rien (§ 3.3) ;
- V8 : Zimbra prend une clé EC P-256 partout, et la 0.8 reste en RSA (§ 4.1) ;
- V9 : avec son nom dans le certificat, autodiscover rend l'adresse d'ActiveSync sur 443 (§ 5.2) ;
- V10 : elle confirme le choix des serveurs de la vue interne (§ 5.2) ;
- V12 : `postfix reload` seul fait basculer le MTA, qui passe dans `recharger` (§ 6.10). **Établi sur un Zimbra d'origine** avec `postfix reload`, puis **refait sur le produit**, dont le sudoers ne laisse à zimbra que `zmpostfix`, avec `sudo -n /opt/zimbra/libexec/zmpostfix reload` : après une émission, l'étape du journal de l'agent vaut 0 (« zmproxyctl reload : 0 ; sudo -n …/zmpostfix reload : 0 », environ une seconde), les ports 25 (STARTTLS), 465 et 587 servent la nouvelle empreinte comme le 443, et les pids du maître de postfix, d'amavisd et de saslauthd sont ceux d'avant ;
- V13 : après une relance, l'arrêt de la machine est propre et tout revient au démarrage, et la 10.1 ne pose que
  `zimbra.service` (§ 3.3).

Il ne reste que V7, qui ne bloque pas. V1, V2, V4, V6 et V13 pouvaient changer la conception, et V5 l'a changée :
l'auto-signé revient en arrière. V12 a fait ce que le § 6.10 prévoyait pour le MTA. V2 porte aussi la forme de la
chaîne, parce qu'un refus de `verifycrtchain` rendrait tout déploiement impossible : V7 ne fait plus que confirmer
sur les vraies chaînes.

## 13. Le plan d'essais

### 13.1 Sur le poste

Un paquet à la fois, sans réseau. Aucun échange ACME réel : ceux-là vont sur une VM (§ 13.3).

- **`internal/acme` (l'agent)** :
  - l'ordonnancement : les 2/3, le délai tiré, les reprises, la veille, la dérive et l'ARI, contre une horloge
    injectée ;
  - un tour de la minuterie (0.8.4) : rien de passé, et aucun verrou pris ; une autre action en cours, et rien de
    compté ; l'échéance passée, et le renouvellement seul, un nouvel enregistrement, les échecs remis à zéro ; une
    dérive, et le renouvellement suspendu, une ligne neutre, plus rien ensuite ; 443 muet, et un échec avec sa
    reprise ; à moins de 7 jours, une alerte à chaque échec ; une panne après l'essai compté, et rien avant la reprise ;
    un arrêt avant le premier geste, et l'essai rendu ; un arrêt pendant la règle des noms ou les sondes, dit
    « l'agent s'arrête » et non par l'erreur de l'appel coupé, et l'essai rendu (0.8.8) ; à la main ou retiré, et
    rien ;
  - les noms en automatique : les saisis gardés, les décochés dehors, un nom qui se met à pointer, la vue publique
    muette, et leur ligne ; la limite en production ;
  - `PUT /mode` : les droits, `occupe`, les trois refus `mode`, « à la main » dans une dérive ; `mode` exigé par
    « Obtenir » et « Renouveler », refusé par l'essai ; l'enregistrement après `deployer` et pas avant, ni pour
    l'essai à blanc ; « retiré » après un retrait et un auto-signé ;
  - l'état : la version 3 refusée ; une version 1 avec un certificat de l'agent en service, reconnu par une ligne
    d'un fichier tourné du journal, passe en version 2, en automatique, avec une échéance ; une version 1 avec un
    certificat au-delà de ses 2/3 : l'échéance tombe entre 1 h et 24 h après le passage, et aucune commande ne
    part à la minute suivante ; la même avec moins de 48 h de validité : la moitié de ce qui reste borne
    l'échéance ; avec moins de 2 h, puis avec un certificat expiré : l'échéance à 1 h, aucune commande à la minute
    suivante, et pour l'expiré, la page le dit ; une version 1 avec un
    nom décoché et un nom saisi : le premier renouvellement redemande les noms du certificat, et établit les
    deux ; un certificat que le journal ne connaît pas : rien n'est enregistré ; 443 muet : la version 1 reste,
    et le tour suivant réessaie ;
  - la règle des noms, contre un résolveur factice ;
  - le client DNS, contre un faux serveur en mémoire : plusieurs adresses, des CNAME, une réponse tronquée reprise
    en TCP, un serveur muet puis le suivant, SERVFAIL, NXDOMAIN, une famille sans réponse ; le choix des serveurs :
    la boucle locale écartée, puis les serveurs de systemd-resolved, puis les serveurs locaux en dernier recours ;
  - la vue publique, contre de faux serveurs racine, de délégation et d'autorité, en mémoire : une colle hors de la
    zone refusée, un serveur sans colle, un CNAME vers une autre zone, un NXDOMAIN qui fait autorité, une réponse
    sans autorité, les bornes. S'y ajoutent un serveur qui ment sur l'identifiant ou sur la question, un paquet à
    boucle de compression, un paquet trop grand, une adresse hors de la zone dans une réponse, un serveur non
    public, deux zones dont les serveurs sont l'un chez l'autre, le budget de la commande et le délai de chaque
    vue ;
  - la table des adresses publiques. Les autres essais tiennent pour publiques les plages de documentation, les
    seules qu'ils emploient ;
  - la sonde ;
  - le complément de la chaîne par sa racine ;
  - les limites (§ 6.4) ;
  - la garde de l'expiration (§ 6.10) : l'alerte à 3 jours, et `redemarrer` hors de la fenêtre à moins de 24 h,
    une seule fois, même après un échec, contre une horloge injectée ;
  - la vérification après `redemarrer` (0.8.6) : mailboxd muet à la première lecture, relu jusqu'à ce qu'il
    réponde ; un port qui ne répond jamais garde le redémarrage en attente ; un port qui sert un autre certificat,
    seul ou à côté d'un port muet, l'efface, dans la fenêtre comme après « Maintenant » ; le pire, du geste à la
    fin, sous le `TimeoutStopSec` de l'agent ;
  - la vérification, contre de faux serveurs en mémoire : TLS direct, STARTTLS de SMTP (STARTTLS absent de l'EHLO,
    refusé), d'IMAP (lignes non marquées avant la réponse, refus) et de POP3, StartTLS de LDAP (succès, refus, autre
    message, mauvais élément, longueur au-delà de la borne), LDAP à la seconde adresse de la machine ; LDAP à deux
    adresses (0.8.8) : deux muettes composées sous la même échéance, une bonne composée pendant qu'une muette
    attend encore, seule la première connexion lue, et chaque composition finie et chaque connexion fermée au
    retour ; un serveur qui parle avant TLS, une ligne trop longue, un serveur muet borné par le délai ; les ports
    écartés et ceux qui servent l'ancien ;
  - l'état qui survit à une relance ;
  - le `Dialer`, qui refuse les destinations interdites. Pour la vérification : rien hors de 127.0.0.1, et LDAP
    seulement aux adresses de la machine ;
  - le serveur de défi : un jeton inconnu, un `Host` étranger, une méthode autre que GET ;
  - le client des gestes, contre de faux sockets : chaque geste vers le socket de son jeu, la relance qui ne
    reçoit que le nom du geste, un seul geste à la fois sur les deux sockets, un geste attendu au-delà de la fin
    de sa demande, un refus qui laisse les gestes ouverts, un geste sans réponse qui les ferme jusqu'au
    plafond de son unité ; sous Linux, une demande fermée sans être lue, qui repart, jusqu'à 5 s, et une faute
    comptée depuis le dernier envoi (0.8.6) ; une connexion fermée après la lecture, qui ne repart jamais ; rien
    envoyé après la demande, et une demande trop longue gardée.
- **`internal/acmegestes`** :
  - chaque geste contre de faux zmcertmgr, zmproxyctl, sudo, zmmailboxdctl et `ldap`, qui écrivent leurs
    arguments ;
  - l'ordre de `redemarrer`, et son arrêt à l'étape qui échoue ;
  - une étape qui rend 0 alors que l'état dit son démon arrêté : `redemarrer` s'arrête là, et dit l'état de chaque
    démon ;
  - le jeu de chaque unité : un geste hors du jeu est refusé ;
  - la relance seule dans son groupe : un autre processus dans le groupe, un groupe qui ne la tient pas, une
    hiérarchie sans groupe unifié ou un chemin qui remonte, et rien n'est lancé ;
  - une commande qui laisse un enfant tenir sa sortie : le geste rend la main 5 s après la fin de la commande ;
  - jamais `deploycrt comm` sans fichiers ;
  - le retour en arrière sur un échec, vers le jeu d'avant ou l'auto-signé, et `commercial.key` remis ;
  - l'auto-signé qui échoue à `createcrt` ou à `deploycrt self` : le retour vers le jeu commercial en service, ou
    vers l'auto-signé qu'il remplaçait, `retour/` vidé ensuite ; et le cas où rien n'est en service ;
  - `recharger` : `zmproxyctl reload`, puis `zmpostfix reload` (ou `postfix reload` sans l'enveloppeur) par sudo avec ses arguments exacts, et l'arrêt à
    l'étape qui échoue ;
  - un `deploycrt` qui ne rend pas la main : arrêté à la borne avec l'enfant qu'il a lancé, puis le retour ;
  - la copie du précédent, gardée seulement si le jeu est en service, que la clé va avec le certificat et que la
    chaîne vaut ; par `deployer`, `auto-signe` et `revenir` ; les deux derniers gardés, sans compter le jeu en
    service, que `etat` ne montre pas ; les échus effacés ;
  - la demande commerciale en attente, vue, et gardée sur un échec ;
  - les bornes de temps, et l'attente de l'agent pour chaque geste, comparée au `RuntimeMaxSec` des unités ;
  - le filtre de la sortie : `PRIVATE KEY`, un bloc PEM ;
  - le verrou.
- **`internal/console`** : le panneau, les droits (refus nommé), la seconde confirmation, l'audit, et un agent
  absent (la page le dit).
- **Sur une VM d'essai** : `go vet`, `go test -race` et la suite entière, sur la tête exacte de chaque remise de
  code.

### 13.2 Le paquet, en conteneur

`verifier.py`, sur le `.deb` :
- les unités et leurs options, une à une, et les sockets avec leurs modes ;
- les options des deux bacs à sable, et l'environnement Perl ;
- la route du défi, le modèle d'`acme.conf` et chaque bloc de rotation, à l'identique ;
- `postinst`, `prerm` et `postrm`.

`essai-conteneur.sh`, le paquet installé dans un conteneur jetable, avec l'agent réel sous fluid-ng-acme :
- les points d'inclusion des ports 80 et 443 : sans eux, `install` refuse en 3 et dit la sortie ;
- l'utilisateur, les sockets, leurs propriétaires et leurs modes ;
- qui entre où : la console seule dans `console.sock`, zimbra seul dans `defi.sock`, l'agent seul chez les gestes
  et la relance ;
- les routes du défi et `acme.conf`, que la réinstallation garde ;
- `install`, `status` et `remove`, un agent qui ne démarre pas (état d'avant remis), la mise à jour ;
- le journal de l'agent en ajout seul, sa chaîne, sa rotation et sa rétention ;
- la purge.

Il ne montre ni ACME, ni Zimbra, ni le bac à sable : l'agent n'y reçoit aucune demande, et la doublure de systemctl
n'applique pas les options de l'unité. C'est le travail du § 13.3.

### 13.3 Sur une VM d'essai, contre Pebble

- **Le banc**, sur la VM du serveur, en boucle locale seule :
  - Pebble et `pebble-challtestsrv`, d'une version publiée depuis 8 jours au moins. Ils tournent sous un
    utilisateur sans droits, dans des unités transitoires qu'aucun démarrage ne relance ;
  - Pebble écoute sur `127.0.0.1:14000` (l'annuaire) et `127.0.0.1:15000` (sa gestion) ; challtestsrv sur
    `127.0.0.1:8053` (le DNS) et `127.0.0.1:8055` (sa gestion). Ses autres serveurs sont coupés : son DoH prendrait
    le port 8443 de Zimbra ;
  - challtestsrv donne aux noms d'essai l'adresse de la VM. Pebble les résout par lui, et valide sur le port 80, par
    le proxy de Zimbra ;
  - l'agent joint l'annuaire de Pebble en boucle locale : c'est l'hôte de l'annuaire configuré (`annuaire_essai`
    dans `acme.conf`), que son `Dialer` permet sur son port (§ 3.2). Le drop-in du banc ne touche pas au réseau de
    son unité ;
  - la vue publique de l'agent interroge challtestsrv à la place des serveurs racine (`--dns-racines`) ;
  - l'adresse de la VM est privée. Une option du banc, `--plages-publiques`, tient pour publique la plage de ce
    réseau, et elle seule. Sans elle, la règle écarterait tous les noms, celui du serveur compris. Le drop-in du
    banc la pose, comme `--dns-racines`. Pour A21, l'adresse privée de l'autodiscover est hors de cette plage ;
  - sa racine va dans le fichier que nomme `racines`, avec l'autorité de son certificat TLS. Le banc écrit
    `annuaire_essai` et `racines` dans `acme.conf`, à la main, et `install` garde ce fichier. Pebble refait sa
    racine à chaque démarrage : le fichier de racines est refait après lui ;
  - la console et l'agent font aussi confiance à cette racine, pour joindre mailboxd après la fenêtre : un drop-in
    du banc leur donne un fichier qui tient ca.pem et la racine de Pebble (`-zimbra-ca` pour la console).
- **Le serveur** : un serveur Zimbra de la GA en cours, avec fluid-ng-admin 0.8.0, et les noms sous `example.org`.

| Cas | Attendu |
|---|---|
| A1 | Le compte : conditions acceptées, contact, journal ; refus si l'adresse des conditions a changé entre l'affichage et l'enregistrement |
| A2 | Obtenir : la commande, le déploiement ; 443, 993, 995, 9071, 143, 110, 25, 465 et 587 servent la nouvelle empreinte dès `recharger`, sans redémarrage ; zmcertmgr toujours lancé avec ses fichiers (arguments relevés) |
| A3 | La fenêtre : `redemarrer` dans la fenêtre ; ensuite 389, 7071, 7073, 8443, 7993, 7995, 7143 et 7110 servent la nouvelle empreinte, SOAP répond et la console joint mailboxd ; « Maintenant ». La racine de Pebble est inconnue de mailboxd : c'est le cas où `ldap restart` seul le casserait. En 0.8.6 : après un déploiement par l'agent qui laisse le redémarrage en attente, la fenêtre réglée sur l'heure en cours ; `verification` réussie, les ports lus plus d'une fois ; plus rien en attente, et aucun second redémarrage |
| A4 | autodiscover : deux domaines, l'un pointe et l'autre non (challtestsrv) ; seul le premier entre ; le second entre au renouvellement suivant quand il se met à pointer, et en sort quand il cesse |
| A5 | La sonde locale échoue (route retirée) : rien n'est commandé, la raison est dite |
| A6 | Un défi refusé par Pebble : l'échec est dit, rien n'est déployé, l'ancien certificat sert toujours |
| A7 | `deploycrt` qui échoue (faux certificat refusé) : le retour au précédent, puis les ports servent le précédent |
| A8 | Retirer vers le précédent, puis vers l'auto-signé ; la console joint toujours mailboxd |
| A9 | Poser un auto-signé sans ACME ; puis avec ACME actif (c'est un retrait) ; l'annuaire et `nginx.crt` tiennent ensuite l'auto-signé et sa clé, `retour/` est vide. Puis un échec provoqué après `createcrt`, s'il se provoque : l'annuaire et `nginx.crt` reviennent à ce qui était en service |
| A10 | Renouveler à la main ; le refus au 5e certificat du même jeu en 7 jours |
| A11 | Une demande commerciale en attente : la console prévient avant la confirmation |
| A12 | 0.8.4 : des certificats de quelques heures (la durée se règle dans Pebble) ; le renouvellement aux 2/3, seul ; les reprises quand Pebble est coupé |
| A13 | 0.8.4 : un certificat commercial posé par le parcours 0.7 : la dérive, le renouvellement suspendu ; « Laisser » passe à la main ; « Commander de nouveau » fait un nouvel enregistrement |
| A14 | Avec ARI (§ 6.6) : l'ARI de Pebble, si sa version le sert ; sinon, le repli sur les 2/3 |
| A15 | La relance de l'agent au milieu d'une commande : l'état se reprend, ni double commande ni clé orpheline au-delà de 24 h |
| A16 | Les droits : un admin délégué sans `installCertificate` est refusé, et le droit est nommé |
| A17 | Le mode `https` du proxy : la console dit que HTTP-01 est impossible, et n'offre ni les contrôles ni « Commander de nouveau » ; l'auto-signé reste offert ; `fluid-ng-admin-config status` dit `route_acme=sans-port-80` et sort en 1. Puis le mode `redirect` : les contrôles reviennent, et `status` dit `route_acme=oui` (0.8.7) |
| A18 | Le parcours commercial de la 0.7, puis « Recharger maintenant » |
| A19 | `systemd-analyze security` des quatre unités (la console, l'agent, les gestes et la relance) ; le `Dialer`, qui refuse une destination hors de l'annuaire |
| A20 | Les modes `redirect` et `mixed` du proxy : la validation suit la redirection jusqu'à la route sur 443, avec l'auto-signé servi sur 443 ; la sonde locale aussi. Si la version de Pebble ne suit pas les redirections, ce cas va à l'environnement d'essai de Let's Encrypt (§ 13.4) |
| A21 | Les adresses non publiques : un autodiscover qui ne mène qu'à une adresse privée est écarté, avec la raison ; le nom du serveur à une adresse privée dans la vue publique : rien n'est commandé, et la console le dit. La vue publique muette (le banc bloque le port 53) : la vue interne prend la suite, et la liste le dit |
| A22 | Les gestes dans leurs vraies unités. `deployer` sous le bac à sable des gestes. `redemarrer` par la relance : slapd et mailboxd tournent ensuite, dans le groupe de contrôle de l'instance, avec le `/tmp` du système. `recharger` par la relance : `sudo -n` passe dans l'unité, 25, 465 et 587 basculent, et amavisd et saslauthd gardent leur pid. Un nom d'instance de relance peut-il revenir pendant que l'instance qui le portait garde ses démons, par exemple après un redémarrage du socket, et la relance refuse-t-elle alors, sans rien lancer ? |
| A23 | 0.8.4 : la mise à jour depuis la 0.8.3, avec un certificat de l'agent en service : il passe en automatique, avec une échéance, et la page le dit ; au-delà de ses 2/3, aucune commande ne part pendant l'intervention, et le renouvellement vient entre 1 h et 24 h après ; puis avec un certificat posé hors de l'agent : rien n'est enregistré |
| A24 | 0.8.6 : un redémarrage en attente, puis un autre auto-signé posé hors de l'agent (`zmcertmgr createcrt -new`, puis `deploycrt self`, sans rechargement) ; la fenêtre réglée sur l'heure en cours : `verification` et `fin` en erreur, les ports servant l'autre certificat ; plus rien en attente, et aucun redémarrage à la fenêtre suivante |

A12 et A13 se jouent par [`essais/admin-vm.py`](../../essais/admin-vm.py) `--renouvellement UNITE`
([essais-vm.md](essais-vm.md)), sur l'installation d'essai ci-dessus, avec une durée de vie de 5 à 12 h dans le
profil de Pebble. Le deuxième certificat doit vivre encore à sa reprise, une heure après son échéance : sinon, LDAP
servirait un certificat expiré (§ 6.10). Pour la même raison, la coupure ne fait qu'un échec : un deuxième de suite
reporterait l'essai suivant de deux heures encore. Ils durent environ deux fois cette durée, plus une heure et quart.
Couper Pebble, c'est geler son unité (SIGSTOP), puis la dégeler : arrêté puis relancé, il oublierait le compte de
l'agent et referait sa racine. À la fin, un auto-signé posé par la console retire le certificat de l'agent : aucun
certificat de quelques heures ne reste à expirer sur LDAP. La console, SOAP et IMAP servent les certificats de Pebble :
`--ca` est donc obligatoire, un fichier qui tient ca.pem et la racine de Pebble. La racine du certificat commercial
d'A13 s'y ajoute dès qu'il est signé.

### 13.4 Contre l'environnement d'essai de Let's Encrypt

Après A1 à A11 conformes, sur une VM joignable d'Internet :
- l'essai à blanc ;
- obtenir, puis renouveler à la main ;
- autodiscover, avec un nom qui pointe et un qui ne pointe pas ;
- en mode `redirect` du proxy, la validation par la redirection vers 443 ;
- retirer.

Aucune demande à la production de Let's Encrypt dans ces essais.

## 14. Hors de ce lot

- **Les défis DNS-01 et TLS-ALPN-01**, et les jokers.
- **La révocation.**
- **Les autres autorités ACME.**
- **Les certificats courts** : le profil classique est retenu.
- **Plusieurs serveurs, et un certificat par domaine** : c'est la 0.9. L'état de l'agent tient une liste de
  certificats, chacun avec son serveur, pour ne pas la fermer.
