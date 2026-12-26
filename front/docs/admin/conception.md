# Console d'administration : conception

Lot 2 du chantier, 2026-11-08. Elle s'appuie sur [l'étude](etude.md). « Établi » : lu dans la source.
« À vérifier » : à confirmer sur la VM FOSS (section « Essais »).

## Résumé

- **Un binaire `fluid-ng-admin`** (`cmd/admin`), dans ce dépôt, à côté du front, avec ses propres paquets Go
  (`internal/admin`, `internal/console`). Il se publie sous son propre paquet Debian et sa propre unité systemd.
- **Le serveur reste juge.** La console agit avec le jeton de l'administrateur connecté, jamais avec un compte de
  service. Elle n'ajoute aucun droit. Elle n'en retire que trois choses, et elle le dit : pas de session sans
  second facteur, pas de compte système, et une seconde confirmation avant de toucher aux droits.
- **Un seul point d'entrée vers Zimbra** : l'API d'administration de mailboxd, sur le port d'administration. En
  multiserveur, mailboxd relaie lui-même.
- **Le jeton Zimbra ne quitte pas la console.** Le navigateur ne reçoit qu'un identifiant de session aléatoire, à
  la différence du front.
- **Un journal d'audit à nous**, en lignes JSON chaînées par empreinte, en ajout seul, avec une copie dans le
  journal système.
- **Un exporteur Prometheus à nous**, qui s'identifie comme un administrateur délégué ne pouvant que lire les
  statistiques.

## 1. Architecture

### 1.1 Où vit la console : dans ce dépôt

**Recommandation : `cmd/admin` dans `fluid-ng-front`.** Deux binaires, un dépôt.

Pourquoi :
- **Ce qu'on partage est du code de sécurité.** Le client SOAP (`internal/zimbra` : délais, `X-Forwarded-For`,
  traduction des fautes), la protection CSRF, le limiteur de connexions, la connexion en deux étapes, les en-têtes
  de sécurité. Les dupliquer dans un autre dépôt, c'est corriger deux fois chaque faille, et en oublier une. Go
  interdit d'importer un paquet `internal` d'un autre module : un second dépôt obligerait à publier ces paquets
  comme une bibliothèque, avec sa propre version et sa propre CI.
- **Une seule chaîne** : la même CI, la même veille des dépendances (bluemonday et goldmark, que la console
  n'importe pas : Go ne les lie pas dans son binaire), la même règle des 8 jours, la même publication.
- **Ce qui doit rester séparé l'est quand même** : binaire, paquet, unité systemd, utilisateur système, adresse
  d'écoute, cookies et chemin sont distincts. Le front et la console peuvent tourner sur des machines différentes.

Ce qu'on accepte : un dépôt nommé « front » qui contient aussi la console, et des versions publiées ensemble. Le
renommage final du produit (`zcs-ng-<module>`) réglera le nom.

### 1.2 Découpage

| Paquet | Rôle |
|---|---|
| `cmd/admin` | options, lecture des secrets dans des fichiers, démarrage |
| `internal/admin` | le modèle (domaine, compte, COS, droit, grant), l'interface `Directory` que la console appelle, les erreurs |
| `internal/admin/demo` | un annuaire en mémoire, pour la démo et les essais d'interface |
| `internal/zimbra` | en plus du client actuel : `AdminClient` (`/service/admin/soap/`) et l'implémentation de `Directory` par SOAP |
| `internal/console` | pages, fragments htmx, session, audit, gabarits et ressources |

**Partage avec le front, sans toucher à son code pendant que les deux branches avancent** : la console ajoute
des fichiers, elle ne modifie pas ceux du front. CSRF, limiteur et en-têtes sont d'abord repris dans
`internal/console`. Ils seront mis en commun dans un paquet unique (`internal/httpsec`) juste après la fusion de
`admin` dans `courrier`. htmx est copié tel quel, et un test vérifie que les deux copies sont identiques à l'octet
près : une mise à jour ne pourra pas en oublier une.

## 2. Point d'entrée et authentification

### 2.1 Les chemins

```
navigateur ──HTTPS──▶ nginx de Zimbra, port 9071, /ngadmin/ ──▶ fluid-ng-admin (socket /run/fluid-ng-admin/admin.sock)
                                                                   │
                                                                   └──HTTPS──▶ mailboxd :7071 /service/admin/soap/
```

- **Publication** : derrière le nginx de Zimbra, sur le port d'administration du proxy (9071), sous `/ngadmin/`.
  Le pare-feu de l'installeur n'ouvre déjà 7071 et 9071 qu'à `ADMIN_NETWORKS`. Il faut un point d'inclusion de
  plus dans nos gabarits nginx, `/etc/fluid-ng/nginx.d/*.admin.conf` dans le bloc du port 9071, à côté de ceux
  du 443 et du 80 : c'est au chantier de l'installeur de l'ajouter. Le patch est prêt, voir
  [le paquet](paquet.md#la-route-et-le-point-dinclusion).
- **Écoute** : aucun port TCP. La console prend un socket Unix que systemd tient, ouvert au seul groupe zimbra
  ([le paquet](paquet.md#lunité)).
- **Vers Zimbra** : `AdminClient` parle à `https://127.0.0.1:7071`. Zimbra tient 127.0.0.1 pour une adresse de
  confiance (`RemoteIP.TrustedIPs.isLocalhost`, établi) : l'en-tête `X-Forwarded-For` qu'envoie la console y est
  donc pris en compte, et `audit.log` comme le filtre des échecs de connexion voient l'adresse de
  l'administrateur, pas celle de la console. Le certificat est vérifié contre le nom du serveur
  (`-zimbra-nom`), même en local, et sa chaîne contre l'union des autorités du système et de
  `-zimbra-ca` (`ca.pem` de Zimbra, d'habitude). La console atteint donc mailboxd que son certificat
  soit auto-signé par Zimbra ou émis par une autorité publique (Let's Encrypt), et continue de
  l'atteindre quand il bascule de l'un à l'autre, sans reconfiguration. En contrepartie, la confiance
  n'est plus réservée à la seule autorité de Zimbra ; le nom reste épinglé dans tous les cas.
  - *Risque résiduel* : l'union élargit les émetteurs de confiance, si bien qu'un certificat public
    valide pour le nom du serveur (joker compris) serait accepté sur `127.0.0.1:7071` par un compte
    local qui occuperait le port. Le nom épinglé limite la portée. Une parade plus étroite, pour plus
    tard (pas faite ici) : joindre à `ca.pem` la seule chaîne commerciale que `zmcertmgr` pose dans
    `/opt/zimbra/conf/ca` (`commercial_ca_*.crt`), au lieu de tout le magasin du système.
  - `--zimbra-ca ""` ne tient que jusqu'au prochain `install`/`configure` sans l'option, qui reprend
    `ca.pem` quand il existe ; avec l'union, c'est sans conséquence (le système valide la chaîne).
- **Liveness** : `GET /healthz`, hors préfixe, comme le front.

### 2.2 Connexion : la double authentification est exigée

Protocole établi dans `service/admin/Auth.java` :
1. `AuthRequest` (`urn:zimbraAdmin`) avec le compte et le mot de passe.
2. Si le compte a le 2FA, la réponse porte `twoFactorAuthRequired=true` et un jeton provisoire, qui n'ouvre rien.
3. `AuthRequest` avec `account`, `authToken` (`verifyAccount=1`) et `twoFactorCode` : jeton définitif.

Ce que fait la console :
- **Si l'étape 1 donne directement un jeton définitif**, le compte n'a pas de second facteur actif. La console
  invalide aussitôt ce jeton (`EndSessionRequest`, `logoff`), n'ouvre pas de session, et l'écrit dans le
  journal (« refusé : sans second facteur »). Elle n'a besoin de rien savoir de l'extension (Maldua ou Network) :
  seule la forme de la réponse compte.
- **`account.TWO_FACTOR_SETUP_REQUIRED`** : le compte doit d'abord activer son second facteur. La console renvoie
  vers le webmail, qui sait déjà le faire (`enrolAtLogin` du front).
- **Pas d'appareil de confiance** pour un administrateur. L'`AuthRequest` admin n'en gère pas, et la console
  n'en propose pas.
- **Comptes refusés quoi qu'il arrive** : `zimbraIsSystemAccount=TRUE` (dont le compte de l'exporteur, § 4).
- **Côté serveur, la même exigence**, pour que la console ne soit pas la seule barrière :
  `zimbraFeatureTwoFactorAuthRequired=TRUE` sur chaque compte d'administrateur, ou sur leur COS. Un admin de domaine
  ne peut pas le retirer : l'attribut n'est pas dans `setDomainAdminAccountAndCalendarResourceAttrs` (établi).
- Limiteur par adresse et par compte, comme le front ; Zimbra garde son propre verrouillage.

Puis la console demande à Zimbra qui est connecté (`GetInfoRequest`, que le servlet d'administration sert aussi,
établi dans `web.xml.production`), avec ce jeton. L'identité du journal vient donc du serveur, jamais d'un champ
saisi ou d'un cookie.

### 2.3 Session

- **Gardée côté console, en mémoire** : identifiant aléatoire de 32 octets ↔ {jeton Zimbra, identifiant et nom
  de l'administrateur, global ou délégué, adresse, heure de connexion, dernière activité}.
- Le navigateur ne reçoit que l'identifiant : cookie `HttpOnly`, `Secure`, `SameSite=Strict`, chemin
  `/ngadmin/`, distinct de ceux du front. Un vol de cookie par une faille XSS du webmail ne donne pas le jeton
  d'administration, et le jeton ne se rejoue pas directement sur 7071.
- **Expiration** : 30 minutes sans activité, 8 heures au plus (en dessous des 12 heures par défaut de
  `zimbraAdminAuthTokenLifetime`). La déconnexion invalide aussi le jeton chez Zimbra.
- **Seconde confirmation** du code avant les actions sur les droits (octroi, retrait, création d'un
  administrateur) quand le dernier code date de plus de 5 minutes. Le code est contrôlé par Zimbra : une nouvelle
  connexion en deux étapes, dont seul le résultat compte. Il faut donc redonner le mot de passe avec le code :
  avec un jeton définitif, `service/admin/Auth.java` ignore `twoFactorCode` et rend un nouveau jeton sans rien
  vérifier, si bien qu'un code seul ne prouverait rien. Le compte est celui de la session, jamais un champ du
  formulaire ; le jeton obtenu est révoqué aussitôt (lot 6, écran des droits). Les gestes destructeurs ont leur
  propre fenêtre, de 15 minutes, que la connexion n'ouvre pas (§ 4.3).
- Redémarrer la console déconnecte les administrateurs. C'est acceptable pour une console d'administration, et
  c'est le prix d'un jeton qui ne sort jamais.
- CSRF : un jeton dérivé de la session, et le double envoi seulement pour la connexion. CSP stricte :
  `default-src 'self'`, aucun script en ligne, `frame-ancestors 'none'`.

## 3. Rôles et droits

### 3.1 Principe

Aucune couche de droits à nous. La console :
- lit les droits effectifs (`GetAllEffectiveRights` à la connexion, `GetEffectiveRights` sur chaque objet) pour
  n'afficher que ce qui est permis ;
- envoie la requête, et affiche le refus du serveur (`service.PERM_DENIED`) comme une réponse normale, en le
  journalisant ;
- ne refuse en plus que les trois cas du § 2.2 et du § 2.3, qui restreignent et n'élargissent jamais.

### 3.2 Les rôles : des groupes d'administrateurs

Un rôle est une liste de distribution marquée `zimbraIsAdminGroup=TRUE`, qui porte des grants. Donner un rôle,
c'est ajouter quelqu'un au groupe ; le retirer, c'est l'en sortir. Les grants ne bougent pas, et
`GetGrants` sur la cible montre qui peut quoi.

Rôles proposés par la console, construits avec les droits de la FOSS :

| Rôle | Grants, sur quelle cible | Ce qu'il peut |
|---|---|---|
| Administrateur global | `zimbraIsAdminAccount=TRUE` (pas un groupe) | tout ; à réserver à deux ou trois personnes |
| Admin de domaine | `domainAdminRights` sur le domaine ; `domainAdminCosRights` sur les COS permises ; `domainAdminZimletRights` sur le grant global ; depuis la 0.7.5, les cinq droits du second facteur sur le domaine (§ 4.4) | comptes, alias, listes et ressources de ses domaines ; remettre à zéro le second facteur de leurs comptes |
| Assistance | `setAccountPassword`, `listAccount`, `getAccountInfo`, `set.account.zimbraAccountStatus`, `set.account.zimbraPasswordMustChange` sur le domaine | réinitialiser un mot de passe, débloquer un compte |
| Listes | `domainAdminDistributionListRights` sur le domaine | gérer les listes |
| Supervision | `getServerStats`, `getServiceStatus`, `listServer` sur le grant global | voir l'état des services et les tableaux Grafana |
| Files d'attente | `mailQueueRights` sur les serveurs | voir, retenir, libérer et **supprimer** des messages en file |

`mailQueueRights` est à part : `manageMailQueue` permet aussi de supprimer des messages. Il ne fait pas partie de
la supervision.

Le droit de déléguer (`+`) n'est donné par la console qu'à un administrateur global qui le demande
explicitement.

## 4. Écrans prioritaires

| Tranche | Écrans |
|---|---|
| 1 (lot 3) | domaines : liste, création, fiche (état, quota du domaine, limites de comptes) ; comptes : liste et recherche par domaine, création, fiche (état, mot de passe, alias, COS, quota) ; COS : liste, fiche (fonctions et quotas principaux), copie |
| 2 | administrateurs et rôles, grants d'un objet, droits effectifs ; listes de distribution ; ressources ; lecture du journal d'audit ; état du second facteur des comptes |
| 3 | supervision : état des services, files d'attente, lien vers Grafana ; serveurs ; réglages globaux ; certificats |
| 4 | le reste de Classic : GAL, authentification externe, hôtes virtuels, zimlets, rétention |

Tranche 2, état au lot 7 : les grants d'un objet et leur octroi (lot 6) ; les administrateurs et les rôles, les
droits effectifs d'un administrateur, le nommage d'un administrateur délégué, et les rôles donnés, retirés et créés
(lot 7, [console.md](console.md#administrateurs-et-rôles)).

Tranche 3, dans l'ordre demandé pour un jour de migration : l'état des services (lot 8,
[console.md](console.md#services)), puis les files d'attente ([console.md](console.md#files-dattente)), puis les
sessions et verrous d'un compte ([console.md](console.md#sessions-et-verrou-dun-compte)), qui n'étaient pas dans
ce tableau ; puis les serveurs ([console.md](console.md#serveurs)) et les réglages globaux
([console.md](console.md#réglages-globaux)) ; les certificats, en lecture d'abord, puis le certificat commercial du serveur de la console
([console.md](console.md#le-certificat-commercial)) ; puis le lien vers Grafana (§ 6.3), qui est un chantier à part. La politique de mot de passe n'est pas dans la configuration globale de la FOSS, mais dans la
classe de service. Les files demandent `manageMailQueue` pour être seulement lues : la FOSS n'a pas de droit de lecture
seule sur les files (`GetMailQueueInfo`, `GetMailQueue` et `MailQueueAction` vérifient tous trois ce droit).

Chaque fiche ne réécrit que ce qui a changé : on relit l'objet, on compare, on n'envoie que la différence
(`ModifyAccount` remplace les valeurs des attributs qu'on lui donne). C'est aussi ce qui alimente l'« avant » et
l'« après » du journal.

### 4.1 À venir : les appareils ActiveSync et leur effacement à distance

Demandé par le mainteneur : l'effacement à distance des téléphones ActiveSync, « en option dans le domaine ». Le côté EAS
(module `zcs-ng-eas`, lot zcsng9) tient un registre des appareils par compte, `Provision` et `RemoteWipe`, et un
réglage par domaine ; il fixera l'interface que la console appelle. **Rien n'est codé avant elle.** Ce que la console
offrira :

- **Les appareils d'un compte**, sur sa fiche : modèle, dernier contact, état (provisionné, effacement demandé,
  effacé), comme le registre les donne. Une lecture, au journal (`appareils.consultation`).
- **Effacer un appareil** : l'effacement complet, nommé sans détour : « le téléphone revient à l'état d'usine, sans
  retour possible ». Un récapitulatif, puis la réauthentification des gestes destructeurs, mot de passe et code,
  valable 15 minutes (§ 4.3) ; l'intention au journal avant l'appel (`appareil.effacer`, avec le compte,
  l'identifiant de l'appareil et le type d'effacement), puis le résultat. Un effacement demandé se dit sur la
  fiche, jusqu'à ce que l'appareil l'accuse.
- **« Compte seul »** (seules les données de la messagerie quittent l'appareil) est montré, marqué « nécessite une
  montée de protocole », et ne peut pas être demandé : il exige ActiveSync 16.1 du serveur comme de l'appareil
  (MS-ASPROV, 2.2.2.1), et le module parle 14.1. Choix du mainteneur : l'effacement complet tout de suite, « compte seul »
  après une montée en 16.1. L'interface d'EAS portera les deux types.
- **Le réglage du domaine** : l'effacement permis ou non pour ses comptes, sur la fiche du domaine, avec la seconde
  confirmation et l'avant et l'après au journal. Sans lui, le bouton n'apparaît pas, et l'interface d'EAS refuse de
  toute façon.

Le serveur reste juge (§ 3.1) : c'est EAS qui accepte ou refuse chaque effacement, la console demande et affiche.

**Fait** (2026-11-09) : les pages sont décrites dans [la console](console.md#appareils-activesync). Les trois
questions ci-dessous ont été tranchées : EAS juge par `CheckRight` de Zimbra, avec le jeton de
l'administrateur, `modifyAccount` sur le compte et `modifyDomain` sur le domaine (1) ; la console l'appelle sur un
socket local d'EAS ouvert à son seul groupe, que nginx ne publie pas (2) ; l'option du domaine vit dans le stockage
d'EAS (3). La 0.7.5 change le droit vérifié pour un compte et pour la lecture du réglage du domaine : un admin de
domaine gère les téléphones de ses comptes (§ 4.4, E1).

Les questions telles qu'elles se posaient :

1. **Qui juge le droit d'effacer** : la FOSS n'a pas de droit d'administration pour les appareils. EAS pourrait
   vérifier le jeton d'administration de la console et un droit de Zimbra sur le compte, à choisir, ou un attribut du
   domaine que seul un administrateur global pose.
2. **Par où la console l'appelle** : SOAP de mailboxd, si EAS y ajoute ses requêtes, ou une interface d'EAS en local,
   avec le jeton de l'administrateur ; jamais un compte de service.
3. **Où vit le réglage du domaine** : un attribut de Zimbra (une extension du schéma LDAP) ou le stockage d'EAS.

### 4.2 L'état des modules Fluid-NG

Demandé (2026-11-09) après la relecture de la console contre la GA.7. La page des services ne montre
que les services de Zimbra (`GetServiceStatus`) : « zimbra » = Webmail Classic, « service » = Services web. Elle ne
montre aucun module Fluid-NG — le webmail (`fluid-ng-front`), EAS, le correcteur (`fluid-ng-spell`), l'exporteur — qui ont
pourtant chacun leur unité systemd et un point de santé. Un petit panneau « modules Fluid-NG » les montrerait, **en
direct**, utile même là où la supervision n'est pas installée ; le détail (séries, historique) reste aux tableaux de
la supervision (§ 6). Conçu d'abord, puis codé en 0.7.0 (voir les décisions en fin de section).

**La contrainte, d'abord : aucun privilège nouveau.** La console tourne en `fluid-ng-admin`, et son unité a
`IPAddressDeny=any` avec `IPAddressAllow=localhost`, `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`. Elle atteint
donc la boucle locale et les sockets de fichiers, **jamais une adresse publique**. Elle ne doit **ni** rejoindre le
groupe `zimbra`, **ni** lancer `<module>-config status` (qui est root). Chaque module se lit avec ce qu'elle a déjà,
ou ne se lit pas.

Module par module :

| Module | Point de santé | La console l'atteint-elle sans privilège nouveau ? | L'unité du module l'autorise |
|---|---|---|---|
| EAS | `/run/fluid-ng-eas/admin.sock` (AF_UNIX) | **Oui** : elle y est déjà branchée (`-eas`). Aujourd'hui elle sait seulement que le socket existe (`Available()`) | socket au groupe `fluid-ng-admin`, 0660 : la console est de ce groupe |
| exporteur | `127.0.0.1:10062` | **Oui** : boucle locale, permise par son unité | `ListenStream=127.0.0.1:10062`, `IPAddressAllow=localhost` |
| correcteur | `127.0.0.1:7780` | **Oui** : boucle locale | à confirmer : son unité sert bien la boucle locale (il y écoute déjà) |
| webmail | `/run/fluid-ng-front/sante.sock` (AF_UNIX, `fluid-ng-front-sante.socket`; devenu `health.sock`, voir [noms-internes.md](noms-internes.md)) : `/healthz` et `/healthz/zimbra`, rien d'autre | **Oui** : option `-webmail`, son défaut en code ; l'unité de la console ne change pas | socket au groupe `fluid-ng-admin`, 0660 ; `fluid-ng-front-config install` l'active si ce groupe existe |

Ce que chaque ligne implique :

- **EAS** : le signal immédiat, sans un octet de code nouveau côté EAS, est « le socket est là » (`Available()`). Pour
  un vrai « il répond », la console enverrait un GET léger **sur le socket qu'elle a déjà** — une petite route de
  santé d'EAS, sans jeton d'administrateur ni `CheckRight`, à demander côté EAS. Aucun privilège nouveau : c'est le
  même socket, le même groupe.
- **exporteur** : un GET sur `127.0.0.1:10062`. Il sert `/metrics` ; l'interroger juste pour la vivacité est lourd, et
  une route `/healthz` légère (comme celle du front et de la console) serait préférable — à ajouter à l'exporteur. À
  défaut, une simple connexion TCP réussie dit que le point d'écoute de systemd répond.
- **correcteur** : un GET sur `127.0.0.1:7780`. À confirmer avec l'empaqueteur de `fluid-ng-spell` : expose-t-il une
  route de santé ? Sinon, une connexion TCP réussie suffit comme premier signal.
- **webmail** : le socket de santé que le webmail ouvre au groupe `fluid-ng-admin`, comme EAS. Il n'y sert que `/healthz`
  et `/healthz/zimbra`, sans session. Son `/healthz` principal reste hors du préfixe et non publié par nginx : la
  console ne passe pas par lui.

**Ce qui n'est pas lisible ne se devine pas.** Un module que la console ne peut pas joindre le dit (« socket absent »,
« non joignable d'ici », « non indiqué à la console »), avec la commande exacte à lancer sur le serveur
(`<module>-config status`, ou `systemctl status <unité>`), jamais « en panne » ni « actif » supposé. De même si un GET
échoue par refus réseau : la console dit « non joignable d'ici », pas « en panne ».

**Un ménage lié** : à la GA.7, `fluid-ng-spell-config install` (et `zm-build` à la mise à jour) retire le service
`spell` de zmcontrol (`-zimbraServiceEnabled spell -zimbraServiceInstalled spell`). Le libellé `serviceLabels["spell"]`
de la page des services devient alors du code mort. **Mais** la console peut gérer des serveurs encore sous
`zimbra-spell` : y retirer le libellé y afficherait le nom brut `spell` au lieu de « Correcteur d'orthographe ». À
retirer donc seulement quand la GA.7 est le plancher ; d'ici là, le garder ne coûte rien.

**Décidé (2026-11-09), et mis en œuvre** (`internal/console/modules.go`, page `/modules`,
réservée aux administrateurs globaux) :

1. **La version** : **0.7.0**. La 0.6.9 reste le seul correctif C54 (grantee), rejouée au prochain passage EAS ; l'état des modules part à part.
2. **EAS** : d'abord `Available()` (0.7.0), affiché « socket présent » ; depuis la **0.7.1**, un `GET /healthz` léger sur le socket d'administration (sans jeton ni `CheckRight`), servi par zcs-ng-eas depuis zcsng10 : l'affichage passe à **« répond »** (ou « ne répond pas » si le socket est là sans réponse, « socket absent » sinon).
3. **exporteur et correcteur** : une **simple connexion TCP** sur la boucle locale, affichée **« écoute »** (pas « en bonne santé »). Pas de `GET /metrics` (il lance `postqueue` à chaque appel). Une route `/healthz` dédiée viendra à leur prochaine version (notée pour l'exporteur et pour l'empaqueteur de `fluid-ng-spell`).
4. **webmail** : jusqu'à la 0.8.1, « non vérifiable d'ici ». Depuis la **0.8.2**, un `GET /healthz` sur son socket de santé (`/run/fluid-ng-front/sante.sock`, devenu `health.sock` : [noms-internes.md](noms-internes.md) ; option `-webmail`) : **« répond »**, « ne répond pas » ou « socket absent », comme EAS. Puis `GET /healthz/zimbra`, borné à 3 s par la console, en seconde étiquette : **« joint Zimbra »** ; « ne joint pas Zimbra », avec l'erreur du webmail ; « Zimbra : sans réponse à temps » ; ou « Zimbra : non lu ». Le webmail attend Zimbra jusqu'à 10 s et garde sa réponse 5 s : un Zimbra injoignable se lit donc souvent « sans réponse à temps », et « Actualiser » peut donner la réponse. La commande montrée est `fluid-ng-front-config status`, dont la ligne `sante_console=` dit si le socket est actif ; une console installée après le webmail demande de relancer `fluid-ng-front-config install`. L'unité de la console ne change pas : son groupe ouvre le socket, et AF_UNIX y est permis.

Chaque sonde ne touche que la boucle locale ou un socket de fichiers : `dialLoopback` refuse en code toute adresse non locale, comme l'unité le refuse déjà (`IPAddressAllow=localhost`). Un seul vert (« atteint ») ; tout le reste est neutre (« à vérifier »), jamais un rouge « en panne ». En démonstration, l'exporteur, le correcteur et le webmail sont simulés (« écoute », « répond » et « joint Zimbra »), EAS est réel (socket du mode démo) : la page se voit sur `127.0.0.1:7098`.

### 4.3 Supprimer des comptes, renommer un compte, supprimer un domaine

Oublié des tranches ci-dessus : la console ne supprimait ni ne renommait un compte, et ne supprimait pas un domaine.
Établi dans zm-mailbox 10.1.21.

**Ce que fait le serveur.**
- `DeleteAccountRequest` (`id`), relayée au serveur de la boîte, demande `deleteAccount` sur le compte. Le compte
  passe en maintenance, sa boîte est effacée, puis son entrée de l'annuaire ; il quitte ses listes, ses alias sont
  effacés, les droits qui lui étaient accordés sont retirés (`DeleteAccount.java`, `LdapProvisioning.deleteAccount`).
- `DeleteCalendarResourceRequest` (`id`) fait de même pour une ressource (`deleteCalendarResource`) ;
  `DeleteDistributionListRequest` (`id`) supprime une liste, statique ou dynamique (`deleteDistributionList` ou
  `deleteGroup`).
- `RemoveAccountAliasRequest` et `RemoveDistributionListAliasRequest` (`id`, `alias`) retirent un alias ; le serveur
  demande `deleteAlias` sur le domaine de l'alias, et retire même un alias dont la cible n'existe plus.
- `RenameAccountRequest` (`id`, `newName`) demande `renameAccount` sur le compte et `createAccount` dans le domaine
  de la nouvelle adresse. La boîte et les listes suivent. L'ancienne adresse n'est pas gardée ; vers un autre
  domaine, les alias du domaine d'origine y passent avec leur partie locale (`LdapProvisioning.renameAccount`).
- `DeleteDomainRequest` (`id`) demande `deleteDomain`. Le serveur refuse un domaine qui garde une entrée : compte,
  alias, liste ou ressource (`account.DOMAIN_NOT_EMPTY`, avec quelques entrées nommées). Les domaines alias vides
  qui le visent partent avec lui ; s'il était le domaine par défaut, `zimbraDefaultDomainName` est vidé.
- `SearchDirectoryRequest` liste tout ce que tient un domaine, de chaque type ; un alias y vient avec sa cible
  (`targetName`, `type`). Au-delà de `maxResults`, le serveur refuse la recherche.
- `domainAdminRights` donne `deleteAccount` et `renameAccount` sur les comptes du domaine, pas `deleteDomain`.
- Un administrateur délégué ne touche jamais au compte d'un administrateur global, quels que soient ses droits
  (`HardRules`). La console ne supprime pas le compte de la session.

**La réauthentification des gestes destructeurs.** Supprimer des comptes, supprimer un domaine, effacer un appareil
(§ 4.1) demandent le mot de passe et le code ; une fois donnés, ils valent **15 minutes** pour ces gestes, dans
cette session. La règle était « à chaque fois » ; elle a changé le 27 novembre : supprimer
les dix comptes d'un client qui s'en va ne doit pas demander dix fois le mot de passe. Les garde-fous :
- la fenêtre ne s'ouvre que par un mot de passe et un code donnés à une confirmation ; **la connexion ne l'ouvre
  pas** ;
- elle court à partir de ce moment et **ne s'allonge pas** à l'usage ;
- elle finit avec la session (déconnexion, 30 minutes sans activité) ;
- elle ne dispense pas de la confirmation propre au geste (le nombre de comptes, le nom du domaine), demandée
  chaque fois ;
- la fenêtre de 5 minutes des droits (§ 2.3) ne change pas ; un code donné à l'une vaut pour l'autre, la connexion
  n'ouvre que la première.
Risque laissé : un navigateur laissé ouvert dans les 15 minutes qui suivent une confirmation permet de supprimer
en retapant seulement un nombre ou un nom.

**Supprimer des comptes, en lot.** Un compte seul suit le même chemin, comme un lot de un.
1. Dans la liste des comptes d'un domaine, et dans ses résultats de recherche, une case par compte et « Supprimer
   la sélection ». Sur la fiche d'un compte, « Supprimer ce compte ».
2. Une page récapitulative relit chaque compte et le montre : adresse, alias, qualité d'administrateur. Elle écarte,
   en disant pourquoi et sans rien envoyer :
   - **son propre compte** : un autre administrateur le fera. Ce refus couvre le dernier administrateur global :
     seul un global supprime un global (`HardRules`), et lui-même reste ;
   - **un compte technique** (`zimbraIsSystemAccount`) : la GAL, l'antispam, la quarantaine, l'exporteur (§ 6.2).
     Le supprimer arrête un service sans que la page le montre ; `zmprov da` le fait, en connaissance de cause ;
   - un compte introuvable.
   Le lot reste du côté de la console, en mémoire, rattaché à la session, avec l'identifiant de chaque compte : le
   formulaire ne porte que l'identifiant du lot. Un formulaire ne peut donc pas y glisser un compte que la page n'a
   pas montré, et un compte supprimé puis recréé sous la même adresse entre-temps n'est pas touché.
3. Une seule confirmation pour tout le lot : le nombre de comptes retapé ; puis la réauthentification, si sa fenêtre
   est fermée.
4. Le lot tourne sur la console, un compte après l'autre, avec le jeton de l'administrateur ; fermer le navigateur
   ne l'arrête pas. La page du lot se recharge seule jusqu'à la fin et dit, compte par compte : supprimé, refusé
   (avec la raison du serveur), ou non tenté. Un échec n'arrête pas le lot ; « Arrêter » l'arrête entre deux
   comptes. Un lot à la fois par session. Redémarrer la console l'arrête aussi, comme elle ferme les sessions : le
   journal dit où il en était.
5. Au journal, pour chaque compte, l'intention avant l'appel (`account.delete`, `DeleteAccount`, la cible avec son
   identifiant ; dans `avant`, les alias, le serveur de la boîte et la qualité d'administrateur), puis le résultat,
   les deux avec l'identifiant du lot (`lot`). Arrêter un lot s'y écrit (`batch.stop`).
6. Les sessions de la console ouvertes par un compte supprimé sont fermées.

Risque laissé : deux administrateurs globaux qui se suppriment l'un l'autre au même instant ne laissent aucun
global. La console ne sérialise pas ces appels ; `zmprov`, sous le compte zimbra, en recrée un.

**Supprimer un domaine, et ce qu'il contient.** Pour le client qui s'en va ; un domaine vide suit le même chemin.
1. Une carte sur la fiche du domaine, quand `deleteDomain` est tenu.
2. Le récapitulatif liste le domaine (`SearchDirectoryRequest`, tous les types) et dit combien de comptes et de
   boîtes partent, de ressources, de listes, d'alias ; il nomme les alias qui visent un compte ou une liste d'un
   autre domaine (cette cible perd une adresse), et les domaines alias qui visent celui-ci. Il dit si c'est le
   domaine par défaut du serveur. La console refuse, sans rien envoyer, un domaine qui tient :
   - son propre compte ;
   - un compte technique autre que les comptes de GAL du domaine lui-même (`zimbraGalAccountId`) : l'antispam, la
     quarantaine ou l'exporteur servent tout le serveur ;
   - plus de 10 000 entrées : `zmprov` le fait.
3. La confirmation : le nom du domaine retapé ; puis la réauthentification, si sa fenêtre est fermée.
4. Le lot, comme ci-dessus : les alias qui visent un autre domaine ou plus rien, les listes, les ressources, les
   comptes, puis le domaine. Le lot ne touche que les entrées du récapitulatif, par leur identifiant. Le domaine
   n'est demandé que si tout le reste est parti ; sinon il est « non tenté », et la page dit combien d'entrées
   restent. Une entrée créée depuis le récapitulatif fait refuser le domaine par le serveur, ce que la page dit.
5. Au journal, une intention et un résultat par entrée, avec l'identifiant du lot : `alias.remove`,
   `list.delete`, `resource.delete`, `account.delete`, puis `domain.delete`.

**Renommer un compte.** Une carte sur la fiche, quand `renameAccount` est tenu : la nouvelle adresse complète, et
une case « garder l'ancienne adresse comme alias », cochée d'office : sans elle, le courrier adressé à l'ancienne
est refusé. La console refuse son propre compte : la session et la seconde confirmation se font sous cette adresse.
Le compte d'un administrateur demande la seconde confirmation, comme ses autres changements (§ 4) ; un renommage se
défait par un autre. Au journal : `account.rename`, `RenameAccount` (et `AddAccountAlias`), l'ancienne adresse et
la nouvelle. Si l'alias est refusé après le renommage, la page dit que le compte est renommé et que l'alias manque.
Les sessions de la console ouvertes par ce compte sont fermées, leurs jetons révoqués.

**Hors de ce lot.** Les modules Fluid-NG qui gardent un état par compte, comme le registre des appareils d'EAS, ne
sont prévenus ni d'une suppression ni d'un renommage : à voir avec chacun.

### 4.4 Transfert, second facteur, et les écarts de la recette de la 0.7.3

Lot de la 0.7.5. La recette de la 0.7.3 a relevé deux manques sur la fiche d'un compte (le transfert, la remise à
zéro du second facteur) et cinq défauts (E1 à E5). Établi dans zm-mailbox 10.1.21 et dans l'extension de second
facteur que livre fluid-ng-2fa, sauf mention.

**Ce que tient déjà le rôle « Admin de domaine ».** `domainAdminRights` réunit `domainAdminAccountRights`,
`domainAdminCalendarResourceRights`, `domainAdminDistributionListRights`, `domainAdminDomainRights` et `listAlias`
(`zimbra-rights-domainadmin.xml`). Les attributs qu'il pose sur un compte sont ceux de
`setDomainAdminAccountAndCalendarResourceAttrs` (374 attributs) : `zimbraFeatureMobileSyncEnabled` et les quatre
attributs du transfert en sont ; aucun attribut du second facteur n'en est. `domainAdminDomainRights` contient
`getDomain`, pas `modifyDomain`.

#### Le transfert d'un compte

Une carte « Transfert » sur la fiche du compte, comme l'onglet de Classic, par `ModifyAccount` :
- « L'utilisateur peut transférer son courrier » : `zimbraFeatureMailForwardingEnabled`, hérité de la classe de
  service ; la carte dit la valeur de la classe, et « celle de la classe » laisse l'attribut vide ;
- « Transférer à » : `zimbraPrefMailForwardingAddress`, des adresses séparées par des virgules, que l'utilisateur
  voit et change dans ses préférences. Le serveur en borne la longueur et le nombre
  (`zimbraMailForwardingAddressMaxLength`, `zimbraMailForwardingAddressMaxNumAddrs`) ;
- « Ne pas garder de copie dans la boîte » : `zimbraPrefMailLocalDeliveryDisabled`. La console le refuse sans
  adresse de transfert : le courrier n'irait nulle part ;
- « Transfert caché » : `zimbraMailForwardingAddress`, une adresse par ligne, que l'utilisateur ne voit pas.

Le transfert caché envoie le courrier de quelqu'un ailleurs sans qu'il le sache : c'est une lecture de sa boîte. La
console le traite comme tel :
- la fiche montre à qui lit le compte qu'un transfert caché existe, et vers où ;
- ajouter une adresse au transfert caché passe par un récapitulatif qui le dit (« le courrier de X part aussi vers
  Y, sans que X le voie »), puis par la seconde confirmation des droits (§ 2.3) ;
- au journal, `account.forwarding`, `ModifyAccount`, les quatre attributs avant et après.

Le rôle « Admin de domaine » tient ces quatre attributs : un délégué y a la même carte.

*À vérifier sur la VM* : ce que chaque attribut change à la remise, en particulier le transfert de l'utilisateur
quand la fonction est coupée dans sa classe ([essais-vm.md](essais-vm.md), C69 à C72 ; C71 l'observe).

#### Remettre à zéro le second facteur

Le premier recours de l'utilisateur qui a perdu son téléphone. L'admin de domaine change déjà le mot de passe des
comptes de son domaine ; il doit aussi pouvoir remettre leur second facteur à zéro.

**La requête.** `ClearTwoFactorAuthDataRequest` (`urn:zimbraAdmin`, de l'extension) sur le compte. Elle désactive
le second facteur (`zimbraTwoFactorAuthEnabled=FALSE`) et efface le secret, les codes de secours, les mots de passe
d'application et les appareils de confiance (`zimbraTwoFactorAuthSecret`, `zimbraTwoFactorAuthScratchCodes`,
`zimbraAppSpecificPassword`, `zimbraTwoFactorAuthTrustedDevices`). Elle demande à l'administrateur le droit de poser
chacun de ces cinq attributs, contraintes comprises, comme `ModifyAccount`. `ModifyAccount` lui-même ne convient
pas : les quatre derniers sont immuables (`immutable="1"`), et le serveur refuse de les changer par cette voie, à
tout administrateur.

**Le rôle.** Le modèle « Admin de domaine » accorde en plus, sur le domaine,
`set.account.zimbraTwoFactorAuthEnabled`, `set.account.zimbraTwoFactorAuthSecret`,
`set.account.zimbraTwoFactorAuthScratchCodes`, `set.account.zimbraAppSpecificPassword` et
`set.account.zimbraTwoFactorAuthTrustedDevices`. Un rôle créé avant la 0.7.5 ne les a pas : un rôle ne garde pas le
modèle dont il vient. Sur l'écran des droits d'un domaine, un administrateur global voit donc chaque bénéficiaire
qui tient `domainAdminRights` sur ce domaine sans ces cinq droits, avec « Ajouter la remise à zéro du second
facteur » : les droits manquants, en une fois, après la seconde confirmation des droits ; au journal, un
`right.grant` par droit, comme à la création d'un rôle.

**Le geste.** Une carte « Second facteur » sur la fiche du compte, quand le compte a un second facteur ou des
données qui en restent (`GetAccount` ne rend pas leurs valeurs, seulement leur présence : `VALUE-BLOCKED`), et que
l'administrateur tient les cinq droits sur ce compte (droits effectifs) :
1. un récapitulatif dit ce qui part : le second facteur est désactivé ; le secret et les codes de secours sont
   effacés ; les mots de passe d'application aussi, si bien que les logiciels qui s'en servent (téléphone, client
   IMAP) devront en recevoir un nouveau ; les appareils de confiance sont oubliés. Si sa classe exige le second
   facteur, l'utilisateur l'enrôle de nouveau à sa prochaine connexion au webmail. Les sessions ouvertes du compte
   restent ouvertes : « Sessions et verrou » les ferme ;
2. la réauthentification des gestes destructeurs (§ 4.3), mot de passe et code, valable 15 minutes ;
3. au journal, `account.second_factor.reset`, `ClearTwoFactorAuthData`, la cible avec son identifiant ; dans
   `avant`, l'état du second facteur et la présence de chaque donnée, jamais une valeur ; puis le résultat.

**Ce que la console refuse d'elle-même.** Elle n'offre que la remise à zéro : jamais poser un secret, jamais
activer. Elle n'envoie ni `DisableTwoFactorAuthRequest` ni `ModifyAccount` sur ces attributs. Elle refuse, sans
rien envoyer :
- son propre compte : son second facteur se gère dans le webmail ;
- à un délégué, le compte d'un administrateur, global ou délégué : remettre à zéro le second facteur d'un
  administrateur puis changer son mot de passe, c'est prendre sa place, avec ses droits. Un administrateur global
  le fait.

**Ce que le rôle permet en plus, par SOAP direct.** Un délégué qui parle à mailboxd sans la console, avec son propre
jeton, peut :
- envoyer `ClearTwoFactorAuthDataRequest` sur tout compte de son domaine, celui d'un autre délégué compris, jamais
  celui d'un administrateur global (`HardRules`) ; sans récapitulatif, sans réauthentification, hors du journal de la
  console ;
- poser `zimbraTwoFactorAuthEnabled` par `ModifyAccount` : `FALSE` coupe le second facteur sans rien effacer ;
  `TRUE` le rallume, seulement là où un secret existe (le serveur refuse d'activer sans secret).

Il ne peut pas davantage : les quatre attributs immuables ne se posent pas par `ModifyAccount`, même vides ;
`DisableTwoFactorAuthRequest` écrit d'autres attributs (la méthode, l'adresse de secours) que le rôle ne tient pas ;
la remise à zéro d'une classe de service, et son état, demandent `modifyCos`, que le rôle n'a pas.

Pour l'accès aux boîtes, rien de nouveau : le rôle y entrait déjà (`adminLoginAs`) et changeait déjà les mots de
passe (`setAccountPassword`). Ce qui est nouveau, c'est la prise de place d'un autre délégué du même domaine : avec
ces deux droits et les cinq du second facteur, un délégué peut remettre à zéro le second facteur d'un autre
délégué, lui donner un mot de passe qu'il connaît, enrôler son propre téléphone, puis se connecter à la console
sous son nom, avec ses droits, ceux qu'il tient sur d'autres domaines compris. Sans ces cinq droits, le second
facteur de l'autre l'arrête.

**La règle d'exploitation.** Un compte qui a des droits au-delà de son propre domaine vit dans un domaine où aucun
autre délégué n'a de droits : un domaine des administrateurs, que seuls les administrateurs globaux administrent.
Les comptes de l'hébergeur vivent ainsi dans son propre domaine, jamais dans ceux de ses clients.

**La console la fait voir.** Sur la fiche d'un administrateur, et au moment de le nommer, un avertissement quand le
compte tient des droits hors de son domaine alors que d'autres administrent ce domaine. « Hors de son domaine » :
un droit sur un autre domaine ou sur une entrée d'un autre domaine, ou un droit global ou sur un serveur, hors des
droits de zimlets et de classes de service que reçoit tout admin de domaine (§ 3.2). « D'autres l'administrent » :
un droit sur ce domaine tenu par un autre compte, ou par un groupe. C'est un avertissement, pas un refus.

**Ce qui reste.** Deux délégués du même domaine, aux mêmes droits, peuvent prendre la place l'un de l'autre par SOAP
direct. Aucun n'y gagne de droits ; chacun peut déjà lire le courrier de l'autre (`adminLoginAs`).

#### E1 — Les appareils ActiveSync d'un délégué

Le délégué voyait le lien « Appareils ActiveSync », puis un refus : fluid-ng-eas demandait `modifyAccount` sur le
compte et `modifyDomain` sur le domaine, que le rôle « Admin de domaine » n'a pas.

**Décision : fluid-ng-eas vérifie un droit que le rôle contient déjà.** Donner au rôle `modifyAccount` ou
`modifyDomain` lui donnerait tous les attributs du compte ou du domaine, bien au-delà de ce qu'il doit faire.
- Les appareils d'un compte, la liste comme l'effacement : `set.account.zimbraFeatureMobileSyncEnabled` sur le
  compte, par `CheckRight`, qui accepte un droit d'attribut en ligne. Qui peut couper ActiveSync à un compte peut
  gérer ses appareils. Le rôle le tient.
- Le réglage du domaine : le lire demande `getDomain`, que le rôle tient ; le changer garde `modifyDomain`.
  Permettre l'effacement à distance dans un domaine reste à un administrateur global (§ 4.1) ; sans ce réglage, le
  délégué voit les appareils mais n'efface rien.
- Le refus de zcs-ng-eas nomme le droit qu'il a vérifié, et la console le cite. Un zcs-ng-eas plus ancien ne le
  nomme pas : la console dit alors seulement que les droits ne le permettent pas.
- La console ne montre le lien d'un compte qu'avec ce droit (droits effectifs), et le formulaire du réglage du
  domaine qu'avec le droit d'en poser tous les attributs. Cacher le lien ne suffisait pas seul ; il accompagne le
  droit vérifié.

Le changement est dans zcs-ng-eas 0.1.0-zcsng15, publié avec la console 0.7.5. Avec une version plus ancienne,
rien ne se casse : le délégué reste refusé, avec un message juste.

*À vérifier sur la VM* : le refus de `CheckRight` pour un délégué sur le compte d'un administrateur global
([essais-vm.md](essais-vm.md), C82 et C83).

#### E2 — « Au redémarrage du MTA »

Établi dans `zmconfigd.cf` (branche principale de Zimbra ; à confirmer en 10.1.21 dans
`/opt/zimbra/conf/zmconfigd.cf`) : zmconfigd surveille des attributs, section par section (mta, amavis, antivirus,
antispam, proxy…). Quand l'un change, il réécrit la configuration du service et le relance de lui-même (la ligne
`RESTART` de la section), à son prochain passage. La recette l'a vu : un relais posé est passé dans Postfix en 72
secondes, sans que personne ne redémarre rien. Le relais, la taille maximale d'un message, les extensions refusées,
les seuils de l'antispam et de l'antivirus, les protocoles et suites de TLS du MTA et du proxy sont de ceux-là.

La console dit donc, pour un attribut que zmconfigd surveille : « zmconfigd l'applique de lui-même, en une à deux
minutes : il n'y a rien à redémarrer. » Pour les autres, la phrase actuelle reste. La liste, relevée dans
`zmconfigd.cf`, vit dans le code, à côté de chaque champ. Les attributs dont le redémarrage vise mailboxd gardent la
phrase actuelle : la section `mailbox` nomme mailboxd, mais rien n'établit que zmconfigd le relance. *À vérifier sur
la VM* ([essais-vm.md](essais-vm.md), C77).

#### E3 — Les modules absents

La console lit `/var/lib/dpkg/status`, lisible par tous ; son unité (`ProtectSystem=strict`) le laisse lire. Aucun
privilège nouveau. Pour chaque module :
- son paquet n'est pas installé : « non installé sur ce serveur », sans sonde ni alerte ;
- il l'est : la sonde actuelle (§ 4.2), avec la version du paquet.

fluid-ng-2fa entre dans la liste : il n'a pas de démon, il vit dans mailboxd ; sa ligne dit « installé » et sa version,
sans sonde. Un paquet `fluid-ng-*` (ou `zcs-ng-*`, d'avant le renommage) que la console ne connaît pas s'affiche avec sa version et « la console n'en lit
pas l'état ». La lecture ne vaut que pour le serveur de la console, ce que la page dit.

#### E4 — Un domaine vide

Un administrateur global voit tout : une liste vide lui dit « Aucun compte. », sans parler de droits. La phrase des
droits reste pour un délégué. La règle vaut pour les autres listes (domaines, classes de service, administrateurs,
rôles).

#### E5 — Le menu d'un délégué

À la connexion d'un délégué, la console demande ses droits effectifs (`GetAllEffectiveRightsRequest`, comme le
prévoyait le § 3.1) et garde dans la session ce que le menu en tire :
- Serveurs, Certificats : `listServer` sur au moins un serveur ;
- Files d'attente : `manageMailQueue` sur au moins un serveur, puisque lire une file le demande (§ 4) ;
- Services : `getServiceStatus` sur au moins un serveur ;
- Réglages globaux : la lecture d'un attribut au moins de la configuration globale.

Une entrée dont le droit manque quitte le menu. La page reste servie à qui tape son adresse : le serveur juge, et la
page dit le droit qu'il faut. Un droit accordé pendant la session paraît à la connexion suivante. Si le serveur
refuse la requête, le menu reste entier, comme avant.

Les formulaires « Accorder un droit » (écran des droits) et « Nommer un administrateur délégué » (liste des
administrateurs, et fiche d'un compte qui ne l'est pas) ne sont proposés qu'à un administrateur global. Un délégué
qui les envoie quand même est jugé par le serveur, comme avant : il refuse un droit que le délégué ne peut pas
accorder ; nommer un compte de son domaine, il l'accepte.

### 4.5 Let's Encrypt, l'auto-signé et le rechargement (0.8)

La conception est à part : [certificats.md](certificats.md). Elle ajoute un agent, `fluid-ng-admin-acme`, qui parle à
Let's Encrypt et ne détient aucune clé de certificat, et des gestes sous zimbra, qui déploient, rechargent et
redémarrent. La console garde son bac à sable : elle ne joint toujours que la machine. Elle passe le jeton de
l'administrateur à l'agent, qui le soumet à Zimbra avant d'agir.

## 5. Journal d'audit

### 5.1 Ce qu'il garde

Une ligne JSON par événement :

| Champ | Contenu |
|---|---|
| `t` | heure UTC, à la milliseconde |
| `id` | identifiant de la requête, aléatoire |
| `prec` | empreinte SHA-256 de la ligne précédente (§ 5.3) |
| `admin` | identifiant et nom Zimbra de l'administrateur, tels que le serveur les a donnés |
| `session` | empreinte de l'identifiant de session, jamais l'identifiant lui-même |
| `ip`, `agent` | adresse du navigateur (selon `-proxy`), agent tronqué |
| `action` | verbe de la console : `account.create`, `account.password`, `domain.modify`, `right.grant`, `sign_in.refused`… |
| `soap` | requêtes envoyées à Zimbra |
| `cible` | type, identifiant et nom de l'objet |
| `avant`, `apres` | les seuls attributs touchés, avant et après ; pour un attribut multivalué, ce qui est ajouté et retiré |
| `resultat` | `ok`, `refuse` (le serveur a dit non) ou `erreur` ; avec le code de faute Zimbra |
| `duree_ms` | durée |

- **Jamais de secret** : mots de passe, jetons, codes à usage unique, clés. Pour un mot de passe, le journal dit
  `changed` (`set` à la création d'un compte), sans valeur. La liste des attributs masqués est dans le code et
  testée (`userPassword`, `zimbraAuthTokenKey`, tout attribut dont le nom contient `Password`, `Secret`, `Key` ou
  `Token`).
- **Ce qui est journalisé** : toute écriture, réussie ou refusée ; toute connexion, réussie ou non ; tout refus
  du serveur ; les lectures de données personnelles (fiche d'un compte, transferts, ouverture d'une boîte par
  `DelegateAuth`, consultation des grants). Les listes simples ne le sont pas.
- **Deux lignes par écriture** : l'intention, avant d'appeler Zimbra, puis le résultat. Si la première ligne ne
  peut pas être écrite, la console n'envoie pas la requête : elle s'arrête plutôt que d'agir sans trace.
- **Corrélation avec Zimbra** : l'identifiant de la requête part dans le `userAgent` du contexte SOAP
  (`fluid-ng-admin`, version `0.1;req=<id>`). Zimbra l'écrit dans `mailbox.log` (champ `ua`, à vérifier), et on
  retrouve, de notre ligne, celles de Zimbra.

### 5.2 Où il vit, et à qui il appartient

- `/var/log/fluid-ng/admin/audit.jsonl`, hors de `/opt/zimbra` (règle de `maintenance.md`).
- Répertoire `0750 root:fluid-ng-admin`, fichier `0660 root:fluid-ng-admin` : à root, pour que le service ne puisse
  pas en changer le mode (lot 4 ; d'abord prévu à `fluid-ng-admin` en `0640`). La console tourne sous
  l'utilisateur système `fluid-ng-admin`, sans autre droit.
- **Ajout seul** : l'unité systemd prépare le fichier en root (`ExecStartPre=+…`) et pose l'attribut ext4
  `append-only` (`chattr +a`). La console ouvre le fichier en `O_APPEND` et ne peut ni le tronquer, ni le
  réécrire, ni le supprimer. Il faut root pour retirer l'attribut. Détail et essais : [le paquet](paquet.md#le-journal-daudit).
- **Une copie dans journald** (champs structurés, même contenu), que l'exploitant peut renvoyer vers un syslog
  central. C'est elle qui protège contre une compromission de root sur la machine : la chaîne d'empreintes
  montre qu'on a touché au fichier, la copie distante dit ce qu'il contenait.
- Le transport de cette copie est `internal/journald`, partagé avec le journal de l'agent ACME
  ([certificats](certificats.md), § 3.2) : la connexion, le délai par envoi, l'attente courte quand journald ne
  lit plus, et l'encodage. La console garde ses champs. Ce qu'elle envoie n'a pas bougé d'un octet avec ce partage.

### 5.3 Intégrité

- Chaque ligne porte l'empreinte de la précédente. La première ligne d'un fichier porte celle de la dernière
  ligne du fichier précédent.
- `fluid-ng-admin audit verifier` relit la chaîne et signale la première ligne qui ne suit pas.
- Une ligne supprimée, modifiée ou insérée casse la chaîne. Une fin de fichier tronquée ne la casse pas : c'est
  la copie dans journald, et l'écart de compte entre les deux, qui le montre.
- La chaîne n'a qu'une mise en œuvre, `internal/auditchain`, partagée avec le journal de l'agent ACME
  ([certificats](certificats.md), § 3.2) : l'empreinte, le verrou de l'écrivain unique, la reprise après une ligne
  coupée, le raccord après une rotation et la vérification. Un journal écrit avant ce partage se vérifie et se
  continue tel quel : le format n'a pas bougé d'un octet.

### 5.4 Rotation et rétention

- `logrotate` en root, chaque mois : retire `+a`, renomme, recrée le fichier avec `+a`, puis envoie `SIGHUP` à la
  console, qui le rouvre et y écrit d'abord la ligne de raccord (§ 5.3). Les anciens fichiers restent en ajout
  seul, `0440`, non compressés : la vérification les lit tels quels (lot 4).
- Rétention par défaut : **12 mois**, réglable (`fluid-ng-admin-config install --retention`). C'est le haut de la
  fourchette que la CNIL recommande pour les journaux de traçabilité.
- La lecture du journal dans la console (tranche 2) demande un droit à part (rôle « Audit »), et cette lecture
  est elle-même journalisée.

### 5.5 Multiserveur

Une instance de la console écrit dans son propre fichier. Avec plusieurs instances, chacune a son fichier et sa
chaîne, et l'agrégation se fait par le syslog central. Rien n'oblige à n'avoir qu'une seule console.

## 6. Supervision : l'exporteur et son compte

### 6.1 L'exporteur

`fluid-ng-exporter`, en Go, un par serveur de boîtes :
- `GetServerStatsRequest` sur le mailboxd local, toutes les 30 secondes, traduit en métriques Prometheus
  (`zimbra_lmtp_received_messages_total`, `zimbra_soap_requests_total`, `zimbra_imap_connections`…) ;
- `GetServiceStatusRequest` pour l'état des services ;
- `fluid-ng-exporter cibles` écrit les fichiers `file_sd` de Prometheus depuis `GetAllServersRequest`
  (`zimbraServiceHostname`, `zimbraServiceEnabled`) : un fichier par serveur et par exporteur. En mono serveur, un
  seul fichier, et en multiserveur, le même mécanisme ;
- écoute sur 127.0.0.1, ou sur le réseau entre serveurs fermé par le pare-feu, jamais sur toutes les interfaces.

Les files Postfix ne passent pas par l'API d'administration : `GetMailQueueInfoRequest` exige `manageMailQueue`,
qui permet aussi de supprimer des messages. L'exporteur lit les compteurs sur le MTA lui-même
(`postqueue -j`, sans privilège si `authorized_mailq_users` le permet : à vérifier sur la VM), comme le fait
Carbonio, mais sans `sudo`.

### 6.2 Le compte technique

| | |
|---|---|
| Nom | `fluid-ng-exporter@<domaine par défaut>` (`zcs-ng-exporter@…` avant le renommage) |
| Marques | `zimbraIsDelegatedAdminAccount=TRUE`, `zimbraIsSystemAccount=TRUE`, `zimbraHideInGal=TRUE`, `zimbraMailStatus=disabled` (ne reçoit rien) |
| Grants | sur le grant global : `getServerStats`, `getServiceStatus`, `listServer`, `get.server.zimbraServiceHostname`, `get.server.zimbraServiceEnabled`. Rien d'autre |
| Second facteur | aucun : un programme ne peut pas en saisir. `zimbraIsSystemAccount` l'en dispense côté serveur (`AccountUtil.isTwoFactorAccount`, établi), et la console refuse justement les comptes système |
| Verrouillage | désactivé sur ce compte (`zimbraPasswordLockoutEnabled=FALSE`) : un secret de 256 bits ne se devine pas, et sinon n'importe qui pourrait couper la supervision en ratant dix connexions. Le filtre par adresse de Zimbra reste actif |

**Création** : par l'installeur, en root, qui lance `zmprov` sous l'utilisateur zimbra. Le secret, 32 octets
aléatoires, passe par l'entrée standard, jamais par la ligne de commande. Il est écrit dans
`/etc/fluid-ng/exporter/secret` (`0400 fluid-ng-exporter:fluid-ng-exporter`), jamais dans un journal.

**Rotation** : `fluid-ng-exporter rotation`, par une minuterie systemd tous les 30 jours et à la demande.
L'exporteur change lui-même son mot de passe par `ChangePasswordRequest` (espace `urn:zimbraAccount`, que le
servlet d'administration sert aussi). Il n'a donc besoin d'aucun droit en plus. Le nouveau secret est écrit dans
un fichier temporaire, synchronisé sur le disque, puis renommé. L'ancien n'est effacé qu'une fois la connexion
avec le nouveau réussie. Sur la COS de ce compte, `zimbraPasswordMaxAge=0` : la minuterie fixe la cadence, pas
une expiration qui couperait la supervision.

**Si on le vole** : le voleur peut, depuis un réseau qui atteint 7071 ou 9071 (`ADMIN_NETWORKS`), lire les
statistiques des serveurs (des nombres, aucune donnée personnelle), l'état des services, et le nom des serveurs
avec leurs services : la topologie. Il ne peut lire ni compte, ni domaine, ni message. Il ne peut rien modifier.
Il ne peut pas ouvrir notre console (compte système). La boîte du compte est vide et ne reçoit rien. Pour couper :
`zmprov ma fluid-ng-exporter@… zimbraAccountStatus locked` (ou `zcs-ng-exporter@…`, avant le renommage), puis rotation. Plus tard, une alerte sur toute
connexion de ce compte qui ne vient pas de 127.0.0.1, lue dans `audit.log`.

### 6.3 Grafana

Livré sans modification (AGPL-3.0). Les sources de données et nos tableaux sont posés par son mécanisme de
provisionnement (fichiers YAML et JSON). Il écoute sur 127.0.0.1, derrière la console, en mode `auth.proxy` :
la console vérifie la session et le rôle « Supervision », puis transmet le nom de l'administrateur dans l'en-tête
attendu par Grafana. Grafana n'a pas de compte local, et ne fait confiance à cet en-tête que s'il vient de
127.0.0.1.

## 7. Ce qui ne ferme pas le multiserveur

- **Un seul point d'entrée** : la console parle à un mailboxd, qui relaie vers le serveur concerné, et qui joint
  lui-même les MTA par SSH pour les files. La console n'a ni SSH ni accès direct aux autres serveurs.
- **Aucun « ce serveur »** dans le code : les serveurs se lisent dans le LDAP, et chaque écran qui dépend d'un
  serveur le demande (`zimbraMailHost` à la création d'un compte, choix du MTA pour les files).
- **L'adresse de mailboxd est un réglage** (`-zimbra`), pas une constante. En multiserveur, elle désigne un
  serveur de boîtes, ou le port 9071 du proxy.
- **Sessions en mémoire** : une instance de la console à la fois, ou plusieurs derrière une affinité de session.
  Un stockage partagé ne se justifiera que si on veut plusieurs instances sans affinité.
- **Audit** : un fichier et une chaîne par instance, agrégés par syslog (§ 5.5).
- **Exporteur** : un par serveur, cibles écrites depuis le LDAP (§ 6.1).
- **Installeur** : un rôle `admin` dans le fichier de réponses, qui pose la console sur le serveur choisi, avec
  sa route nginx sur le 9071 de ce serveur.

## 8. Maintenance et sécurité

Comme tout module (`maintenance.md` de Fluid-NG) :
- CI : tests, `go vet`, `govulncheck`, et la comparaison des deux copies de htmx ;
- aucune dépendance nouvelle : hors de la bibliothèque standard, la console ne lie que des modules que le front a
  déjà, `golang.org/x/text` et trois paquets de `golang.org/x/net/html`, et la construction le contrôle
  ([paquet.md](paquet.md#construction), « Construction ») ;
- coupure d'urgence : arrêter l'unité `fluid-ng-admin` laisse Classic en place, sur 7071 ;
- les en-têtes, le CSRF et la limitation des connexions sont testés comme ceux du front.

## 9. Essais sur la VM FOSS

À faire sur la VM GA.3, avec des comptes d'essai sur deux domaines réservés aux essais. Les
commandes `zmprov` sans `-l` passent par mailboxd : les droits s'appliquent, et les caches suivent. Avec `-l`, on
contournerait les deux.

Les tableaux ci-dessous disent quoi attendre. Les commandes à jouer, mots de passe par l'entrée standard de
`zmprov`, et l'essai de la console contre le vrai mailboxd sont dans [essais-vm.md](essais-vm.md).

### 9.1 Préparation, en administrateur global (`zmprov` sous l'utilisateur zimbra)

Mots de passe aléatoires, jamais affichés, dans un répertoire temporaire qu'on efface à la fin. Les commandes de
ce paragraphe les montrent en arguments pour la lisibilité ; [essais-vm.md](essais-vm.md) les fait passer par
l'entrée standard de `zmprov`, sans qu'aucun processus ne les reçoive en argument.

```sh
umask 077; D=$(mktemp -d)
for n in admin-a admin-b admin-c user-a1 user-a2 user-b1 exporter; do openssl rand -base64 24 > "$D/$n"; done
pw() { cat "$D/$1"; }

zmprov cd essai-a.test
zmprov cd essai-b.test
zmprov ca admin-a@essai-a.test "$(pw admin-a)" zimbraIsDelegatedAdminAccount TRUE
zmprov ca admin-b@essai-a.test "$(pw admin-b)" zimbraIsDelegatedAdminAccount TRUE
zmprov ca admin-c@essai-a.test "$(pw admin-c)" zimbraIsDelegatedAdminAccount TRUE
zmprov ca user-a1@essai-a.test "$(pw user-a1)"
zmprov ca user-a2@essai-a.test "$(pw user-a2)"
zmprov ca user-b1@essai-b.test "$(pw user-b1)"

zmprov grr domain essai-a.test usr admin-a@essai-a.test domainAdminRights
zmprov grr cos default usr admin-a@essai-a.test domainAdminCosRights
zmprov gg -t domain essai-a.test        # doit montrer le grant de admin-a

A="zmprov -a admin-a@essai-a.test -P $D/admin-a"
B="zmprov -a admin-b@essai-a.test -P $D/admin-b"
C="zmprov -a admin-c@essai-a.test -P $D/admin-c"
```

### 9.2 Essais en admin de domaine

Un refus se lit `ERROR: service.PERM_DENIED (permission denied: …)`. On note le message exact à chaque fois.

| # | Commande | Attendu |
|---|---|---|
| 1 | `$A gad` | seulement `essai-a.test` |
| 2 | `$A ca user-a3@essai-a.test "$(openssl rand -base64 24)"` | créé |
| 3 | `$A ca user-b2@essai-b.test "$(openssl rand -base64 24)"` | refus, `need right: createAccount for domain essai-b.test` |
| 4 | `$A sp user-a1@essai-a.test "$(openssl rand -base64 24)"` | accepté |
| 5 | `$A sp user-b1@essai-b.test "$(openssl rand -base64 24)"` | refus |
| 6 | `$A ma user-a1@essai-a.test zimbraIsAdminAccount TRUE` | refus, `cannot set attrs` : pas d'élévation |
| 7 | `$A ma user-a1@essai-a.test zimbraFeatureTwoFactorAuthRequired FALSE` | refus : un admin de domaine ne retire pas le 2FA |
| 8 | `$A ma user-a1@essai-a.test zimbraAccountStatus locked`, puis `active` | accepté deux fois |
| 9 | `$A ma user-a1@essai-a.test zimbraIsDelegatedAdminAccount TRUE` | accepté (l'attribut est dans ses droits) ; `user-a1` n'a pour autant aucun grant. On le remet à `FALSE` |
| 10 | `$A mcf zimbraMtaMaxMessageSize 1` | refus |
| 11 | `$A mc default zimbraMailQuota 1` | refus : il voit la COS, il ne la modifie pas |
| 12 | `zmprov ma admin-a@essai-a.test zimbraDomainAdminMaxMailQuota 104857600`, puis `$A ma user-a1@essai-a.test zimbraMailQuota 209715200` | refus, message qui cite `zimbraDomainAdminMaxMailQuota` |
| 13 | `$A ma user-a1@essai-a.test zimbraMailQuota 52428800` | accepté |

### 9.3 Refus explicite, délégation, suspension

| # | Commande | Attendu |
|---|---|---|
| 14 | `zmprov grr account user-a2@essai-a.test usr admin-a@essai-a.test -setAccountPassword`, puis `$A sp user-a2@essai-a.test "$(openssl rand -base64 24)"` | refus : le refus sur le compte l'emporte sur le droit du domaine |
| 15 | `$A sp user-a1@essai-a.test "$(openssl rand -base64 24)"` | accepté : le refus ne vise que `user-a2` |
| 16 | `$A grr domain essai-a.test usr admin-b@essai-a.test domainAdminRights` | refus : admin-a n'a pas le droit de déléguer |
| 17 | `zmprov rvr domain essai-a.test usr admin-a@essai-a.test domainAdminRights`, puis `zmprov grr domain essai-a.test usr admin-a@essai-a.test +domainAdminRights`, puis à nouveau la commande du n° 16 | **refus** : admin-a se voit refuser `setAccountPassword` sur `user-a2`, il ne peut pas donner plus qu'il n'a |
| 18 | `zmprov rvr account user-a2@essai-a.test usr admin-a@essai-a.test -setAccountPassword`, puis la commande du n° 16 | accepté |
| 19 | `$B ca user-a4@essai-a.test "$(openssl rand -base64 24)"` | créé : admin-b a reçu le droit |
| 20 | `zmprov ma admin-a@essai-a.test zimbraIsDelegatedAdminAccount FALSE`, puis `$A gad` | refus à la connexion, `not an admin account` |
| 21 | `zmprov ma admin-a@essai-a.test zimbraIsDelegatedAdminAccount TRUE`, puis `$A gad` | `essai-a.test` : les grants sont revenus sans rien refaire |

### 9.4 Groupe d'administrateurs

| # | Commande | Attendu |
|---|---|---|
| 22 | `zmprov cdl admins-a@essai-a.test zimbraIsAdminGroup TRUE`, `zmprov grr domain essai-a.test grp admins-a@essai-a.test domainAdminRights`, `zmprov adlm admins-a@essai-a.test admin-c@essai-a.test`, puis `$C ca user-a5@essai-a.test "$(openssl rand -base64 24)"` | créé : le droit vient du groupe |
| 23 | `zmprov mdl admins-a@essai-a.test zimbraIsAdminGroup FALSE`, puis `$C ca user-a6@essai-a.test "$(openssl rand -base64 24)"` | refus : les grants du groupe sont suspendus |
| 24 | `zmprov mdl admins-a@essai-a.test zimbraIsAdminGroup TRUE`, puis la commande du n° 23 | créé |

### 9.5 Entre domaines

| # | Commande | Attendu |
|---|---|---|
| 25 | `zmprov cdl liste-a@essai-a.test`, `zmprov adlm liste-a@essai-a.test user-b1@essai-b.test`, `zmprov grr dl liste-a@essai-a.test usr admin-a@essai-a.test setAccountPassword`, puis `$A sp user-b1@essai-b.test "$(openssl rand -base64 24)"` | refus : le membre est d'un autre domaine |
| 26 | `zmprov grr domain essai-b.test dom essai-a.test crossDomainAdmin`, puis la commande du n° 25 | accepté |
| 27 | `zmprov rvr domain essai-b.test dom essai-a.test crossDomainAdmin` | retiré, pour la suite |

### 9.6 Console Classic, avec de vrais clics

| # | Geste | Attendu |
|---|---|---|
| 28 | se connecter à la console Classic (7071) avec admin-a | n'apparaissent que les comptes et listes d'`essai-a.test`, et pas de réglages globaux |
| 29 | ouvrir la fiche de `user-a1` et modifier son quota au-delà de 100 Mo | refus affiché |

### 9.7 Compte de l'exporteur

```sh
zmprov ca zcs-ng-exporter@essai-a.test "$(pw exporter)" zimbraIsDelegatedAdminAccount TRUE \
  zimbraIsSystemAccount TRUE zimbraHideInGal TRUE zimbraPasswordLockoutEnabled FALSE
for r in getServerStats getServiceStatus listServer get.server.zimbraServiceHostname get.server.zimbraServiceEnabled; do
  zmprov grr global usr zcs-ng-exporter@essai-a.test "$r"
done
E="zmsoap -a zcs-ng-exporter@essai-a.test -P $D/exporter -t admin"
```

| # | Commande | Attendu |
|---|---|---|
| 30 | `$E GetServerStatsRequest` | la liste des compteurs (`lmtp_rcvd_msgs`, `soap_count`…) |
| 31 | `$E GetServiceStatusRequest` | l'état des services |
| 32 | `$E GetAllServersRequest` | les serveurs, avec seulement les attributs accordés |
| 33 | `$E GetMailQueueInfoRequest/server @name="$(zmhostname)"` | refus (`manageMailQueue`) |
| 34 | `$E GetAccountRequest/account=user-a1@essai-a.test @by=name` | refus |
| 35 | `$E GetAllDomainsRequest` | liste vide |
| 36 | `S=$(zmprov gs "$(zmhostname)" zimbraId \| awk '/^zimbraId/{print $2}')`, puis `$E ModifyServerRequest/id="$S" ../a=essai @n=description` | refus |

### 9.8 Double authentification d'un administrateur (une fois Maldua installé)

| # | Geste | Attendu |
|---|---|---|
| 37 | `zmprov ma admin-b@essai-a.test zimbraFeatureTwoFactorAuthAvailable TRUE zimbraFeatureTwoFactorAuthRequired TRUE`, puis `$B gad` | refus `account.TWO_FACTOR_SETUP_REQUIRED` |
| 38 | admin-b active son second facteur depuis le webmail, puis `zmsoap -a admin-b@essai-a.test -P $D/admin-b -t admin --totp <code> GetVersionInfoRequest` | répond |
| 39 | la même commande sans `--totp` | refus : le serveur exige le code |
| 40 | `mailbox.log` après le n° 38 | le champ `ua` montre l'agent de `zmsoap` : confirme qu'on y retrouvera celui de la console (§ 5.1) |
| 41 | `zmprov ma admin-a@essai-a.test zimbraFeatureTwoFactorAuthAvailable TRUE`, admin-a active son second facteur dans le webmail **sans** `Required`, puis `$A gad` (sans code) | **à observer** : avec Maldua, le serveur demande-t-il le code quand le 2FA est actif mais pas exigé ? (étude § 2.5) |

### 9.9 Nettoyage

```sh
for a in admin-a admin-b admin-c user-a1 user-a2 user-a3 user-a4 user-a5 user-a6 fluid-ng-exporter; do zmprov da "$a@essai-a.test"; done
zmprov da user-b1@essai-b.test
zmprov ddl admins-a@essai-a.test; zmprov ddl liste-a@essai-a.test
zmprov dd essai-a.test; zmprov dd essai-b.test
rm -rf "$D"
```

Supprimer un compte ou un groupe retire les grants dont il est le bénéficiaire (`RightCommand.revokeAllRights`
dans `LdapProvisioning`, établi). À vérifier par `zmprov gg -t global` et `zmprov gg -t cos default`, qui ne
doivent plus rien montrer des comptes d'essai.

Les numéros 12 et 13 dépendent d'un comportement établi dans `ModifyAccount.checkQuota` : sans
`zimbraDomainAdminMaxMailQuota`, un admin de domaine ne peut pas modifier un quota du tout. Le message de refus
le dit (`domain admin can only modify quota if zimbraDomainAdminMaxMailQuota is set…`).
