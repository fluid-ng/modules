# Console d'administration : mise en route

Première tranche, 2026-11-08 : domaines, comptes (état, mot de passe, alias, classe de service, quota) et classes de
service. Le pourquoi est dans [la conception](conception.md).

Sur la fiche d'une classe de service, la politique de mot de passe (longueur minimale, durée de vie, blocage après
des échecs) et la double authentification (proposée, exigée) passent par la seconde confirmation, comme leurs
équivalents de la configuration globale : affaiblir toute une classe d'un clic ne passe pas sans le code. ActiveSync
aussi, qui ouvre à toute la classe un accès par mot de passe ([plus bas](#activesync-dun-compte-et-de-sa-classe)).
Le reste de la classe s'écrit aussitôt.

## Droits

Lot 6, 2026-11-08. « Droits » sur la fiche d'un domaine ou d'une classe de service, et « Droits globaux » dans le
menu d'un administrateur global : qui tient quel droit sur cet objet (`GetGrantsRequest`), et les formulaires pour
accorder (`GrantRightRequest`) et retirer (`RevokeRightRequest`).

- **Le serveur juge.** Il refuse un bénéficiaire qui n'est ni administrateur délégué ni groupe d'administrateurs,
  un droit qui ne s'accorde pas sur ce type d'objet, ou un administrateur qui n'a pas le droit d'accorder. La
  console dit ces refus en français et montre la réponse du serveur en détail. Voir la liste demande `viewGrants`
  sur l'objet : sans lui, le lien « Droits » n'apparaît pas. `viewGrants` n'est pas un droit prédéfini mais la
  lecture de `zimbraACE` : la console le lit dans les attributs que le serveur laisse lire (`getAttrs` de
  `GetEffectiveRightsRequest`). Un administrateur de domaine le tient ainsi par `getDomain`.
- **Ce que la console ajoute, et qui ne fait que restreindre** : seul un administrateur global peut donner le droit
  de déléguer ; les bénéficiaires proposés sont un administrateur délégué ou un groupe d'administrateurs ; pas de
  droit sur les sous-domaines.
- **Les administrateurs globaux sur « Droits globaux »** : un administrateur global a tous les droits par sa qualité
  (`zimbraIsAdminAccount`), aucun par un droit accordé un par un ; le tableau des droits accordés ne le montre donc
  jamais. L'écran le dit au-dessus du tableau. Pour un administrateur global, il liste aussi les administrateurs
  globaux (la recherche de la liste des administrateurs, `SearchDirectory`), chacun avec un lien vers sa fiche. Un
  administrateur délégué qui atteint cet écran voit la phrase, sans la liste. Une liste qui ne se lit pas dit
  pourquoi à sa place ; le reste de l'écran s'affiche.
- **Seconde confirmation** : quand le dernier code accepté par le serveur date de plus de 5 minutes, l'action
  attend le mot de passe et un nouveau code. La console refait la connexion en deux étapes pour le compte de la
  session, révoque aussitôt le jeton obtenu, et ne garde ni le mot de passe ni le code. Le formulaire de
  confirmation reprend les champs de l'action, rien d'autre. Un mauvais code ne change rien ; les essais comptent
  dans le limiteur des connexions.
- **Au journal** : `confirmation` (ok ou refus, avec le motif), puis `right.grant` ou `right.revoke`, avec le
  bénéficiaire, le droit et ses modificateurs dès l'intention.

Le formulaire « Accorder un droit » a deux listes. La première propose les droits des rôles de la conception
(§ 3.2). « Autre droit » ouvre la seconde : les droits d'administration que le serveur déclare pour ce type de cible
(`GetAllRightsRequest`, la liste de `zmprov gar`), chacun avec sa description dans la langue de l'administrateur
quand le serveur l'a. Un champ de recherche la filtre : chaque mot cherché doit être dans le nom ou la
description, sans tenir compte des accents ni de la casse. Avec JavaScript, la liste se filtre pendant la frappe,
sans rien écrire au journal ; sans JavaScript, le bouton « Chercher » rouvre l'écran des droits filtré, « Autre
droit » choisi. Il n'y a plus de nom à taper : un droit qui n'est dans aucune des deux listes est refusé par la
console, avant le serveur. Les droits sur un attribut (`set.account.…`, `get.server.…`) ne sont pas déclarés par le
serveur et ne sont dans aucune liste : ils viennent des modèles de rôle ; le tableau les montre, en mots quand la
console les connaît, et les retire. Quand la liste du serveur ne se lit pas, l'écran le dit à sa place, et seuls
les droits de la première liste s'accordent.

**Ouvrir la fiche d'un compte** (`GetAccountRequest`) demande deux choses : `getAccountInfo`, pour le trouver par
son nom (la défense contre la récolte des comptes), et le droit de lire au moins un de ses attributs : `getAccount`
les donne tous, un droit `get.` ou `set.` sur un attribut en donne un (un droit d'écriture vaut lecture du même
attribut). Le modèle « Assistance » ouvre ainsi la fiche par ses deux droits `set.` ; `getAccountInfo` seul ne
l'ouvre pas. Le mot de passe se change ensuite par `SetPasswordRequest` et l'identifiant du compte :
`setAccountPassword` seul. Pour un délégué, Zimbra dit « can not access account » quel que soit le droit qui
manque : la page refusée dit ce qu'il faut, y compris `crossDomainAdmin` pour un droit tenu par une liste d'un
autre domaine.

**Changer son propre mot de passe.** Zimbra met fin, avec le changement, à tous les jetons du compte, celui de
l'administrateur compris. La console écrit `account.password` réussi dès que `SetPasswordRequest` l'est, ferme sa
session (`sign_out`, « own password changed ») et affiche la page de connexion, qui dit pourquoi. Le compte est
reconnu par son identifiant, quelle que soit l'adresse tapée (alias, casse). La fiche de son propre compte ne
propose pas « devra le changer à sa prochaine connexion » : la console n'ouvre pas à un mot de passe à changer.
Une erreur sur le changement lui-même n'est jamais notée réussie.

## Administrateurs et rôles

Lot 7, 2026-11-08, tranche 2 de la conception (§ 4). « Administrateurs » dans le menu, pour tout administrateur :
le serveur ne montre à chacun que ce que ses droits lui laissent voir.

- **La liste** (`SearchDirectory`) : les comptes administrateurs, global ou délégué, avec l'état de leur second
  facteur (actif chez le compte, exigé par le serveur, classe de service comprise) ; puis les rôles, c'est-à-dire
  les groupes marqués `zimbraIsAdminGroup`.
- **La fiche d'un administrateur** : ses rôles (`GetAccountMembership`, « par » quand il en est membre par un autre
  groupe), les droits qu'il tient, directement ou par un rôle (`GetGrantsRequest` par bénéficiaire, `all="1"`),
  chacun avec un lien vers l'écran des droits de sa cible, et ses **droits effectifs** sur un domaine, une classe
  de service ou au niveau global (`GetEffectiveRightsRequest` avec un `grantee` : le serveur exige
  `checkRightUsr`). Chaque partie que le serveur refuse le dit à sa place ; le reste de la fiche s'affiche. La
  fiche est au journal (`administrator.view`). Le bouton « Administration » de la fiche d'un compte y mène.
- **La fiche d'un rôle** (`GetDistributionList`) : ses membres, quand le serveur les montre, et les droits qu'il
  tient. Un groupe sans `zimbraIsAdminGroup` est signalé : ses droits sont suspendus.
- **Nommer un administrateur délégué**, ou lui retirer cette qualité : `ModifyAccount` sur
  `zimbraIsDelegatedAdminAccount`, après la même seconde confirmation que les droits. Un administrateur global peut
  exiger dans la même requête le second facteur du compte (`zimbraFeatureTwoFactorAuthRequired`, et
  `zimbraFeatureTwoFactorAuthAvailable` s'il manque), comme la conception le demande pour tout administrateur
  (§ 2.2) ; un délégué ne le peut pas, et le serveur refuserait toute la requête. Au journal : `confirmation`,
  puis `administrator.name` ou `administrator.remove`, avec les attributs avant et après.
- **Ce que la console refuse d'elle-même** : nommer ou démettre un administrateur global. Elle ne touche pas à
  `zimbraIsAdminAccount` ; c'est `zmprov` qui le fait, pour les deux ou trois personnes de la conception (§ 3.2).
- **Retirer la qualité ne retire pas les droits** : ils restent accordés, suspendus, et reviennent si le compte
  est de nouveau nommé (conception, § 9.3, n° 20 et 21). La fiche le dit.
- **La règle d'exploitation** : un compte qui a des droits au-delà de son propre domaine vit dans un domaine où
  aucun autre délégué n'a de droits, sinon un autre administrateur de ce domaine pourrait prendre sa place, et ces
  droits avec. La fiche d'un administrateur délégué, ou d'un compte qui garde des droits suspendus, et la
  confirmation qui le nomme, l'avertissent quand le compte tient un droit hors de son domaine (sur un autre domaine
  ou une de ses entrées, au niveau global, sur un serveur ou une classe, hors des droits de zimlets et de classes
  que reçoit tout admin de domaine) alors qu'un autre compte ou un groupe tient un droit sur son domaine. C'est un
  avertissement, pas un refus ; il demande de lire les droits du domaine, et ne paraît pas sans eux.

### Donner, retirer, créer un rôle

- **Donner un rôle**, c'est ajouter le compte au groupe (`AddDistributionListMember`) ; le **retirer**, c'est l'en
  sortir (`RemoveDistributionListMember`). Depuis la fiche du rôle (« Donner ce rôle à », « Retirer » sur chaque
  membre) ou depuis celle de l'administrateur (« Donner un rôle », parmi ceux que le serveur liste, et « Retirer »
  sur chaque rôle tenu directement). Un rôle se donne à un compte existant ; la confirmation prévient quand ce
  compte n'est pas administrateur délégué (le rôle ne lui donnera rien tant qu'il n'est pas nommé), ou quand le
  groupe n'est pas marqué rôle. Les membres d'un groupe dynamique viennent d'une requête : la console n'y touche pas.
- **Créer un rôle** (« Nouveau rôle », pour un administrateur global) : `CreateDistributionList` avec
  `zimbraIsAdminGroup=TRUE`, `zimbraHideInGal=TRUE` et `zimbraMailStatus=disabled` (un rôle n'est pas une liste de
  diffusion), puis un `GrantRight` par droit du modèle choisi, sur le domaine indiqué ou au niveau global : Admin
  de domaine, Assistance, Listes, Supervision (conception, § 3.2), ou aucun. Les classes de service d'un admin de
  domaine s'accordent ensuite sur l'écran des droits de chaque classe, et les files d'attente restent à part. Le
  modèle Admin de domaine accorde aussi, sur le domaine, les cinq droits de la remise à zéro du second facteur
  (voir plus bas). Le domaine est lu avant toute création ; si le serveur refuse un droit en route, le rôle reste, la page dit
  lesquels sont partis, et les suivants ne partent pas.
- **Même seconde confirmation** que les droits. Au journal : `confirmation`, puis `role.give` ou `role.remove`
  avec les membres avant et après, ou `role.create` avec les attributs et les droits prévus dès l'intention, puis
  un `right.grant` par droit, chacun avec son intention avant l'appel.

### Nouvel administrateur délégué, en un geste

« Nouvel administrateur délégué », sur la page des administrateurs, pour un administrateur global seulement : un
délégué n'a pas le bouton, et la console lui répond 403 avant de rien demander au serveur. Le parcours crée des
rôles et leur accorde des droits, ce qu'un délégué ne ferait qu'avec `canDelegate` ; le serveur l'arrêterait à
mi-chemin.

- **Le formulaire**, en deux temps. D'abord le compte, existant ou nouveau (adresse, nom affiché, classe de service,
  mot de passe à changer à la première connexion), les domaines qu'il administrera, cochés parmi ceux du serveur, et
  « Exiger son second facteur », cochée d'avance. « Suivant » montre ensuite ses classes de service et son plafond
  de quota, préremplis d'après les domaines cochés (ci-dessous) ; changer les domaines les remplit de nouveau. Rien
  n'est fait avant le récapitulatif.
- **Ses classes de service.** Une case par classe du serveur, avec son quota et les domaines dont elle est la classe
  par défaut. Sont cochées d'avance la classe par défaut de chaque domaine coché (`default` quand le domaine n'en
  nomme pas) et celles qu'il tient déjà. Sur chaque classe cochée, il reçoit `domainAdminCosRights`, à son compte et
  non au rôle du domaine, que d'autres partagent : `getCos`, `listCos` et `assignCos`, les trois dont la console se
  sert (donner la classe à un compte ou en faire la classe par défaut d'un domaine, la voir dans la liste, lire ses
  réglages sur les écrans des sessions et du renvoi). Une classe qu'il tient et qui n'est plus cochée lui est
  retirée. Il ne change jamais les réglages d'une classe : elle est partagée entre les domaines.
- **Son plafond de quota** (`zimbraDomainAdminMaxMailQuota`, sur son compte), en Mo. Il se préremplit avec le plafond
  qu'il a déjà, sinon avec le plus grand quota des classes cochées ; il reste vide si l'une d'elles est sans limite.
  Vide, la console ne pose rien, et il ne pourra changer le quota d'aucun compte. Avec un plafond N, il donne un
  quota de moins que N. « Sans limite » (0, tout quota, sans limite comprise) ne se coche jamais d'office : c'est à
  l'administrateur global de la cocher. 0 tapé dans le champ est refusé, comme un plafond et la case à la fois.
- **Le rôle de chaque domaine.** Le rôle d'un domaine D est un groupe d'administrateurs statique qui tient
  `domainAdminRights` sur D sans refus (lu dans les droits de D) et rien au-delà de D, lu dans ses droits et dans
  ceux des groupes dont il est membre (`GetGrantsRequest` par bénéficiaire, `all="1"`) : un droit sur D (pas ses
  sous-domaines), sur une entrée de D, ou, au niveau global, les droits globaux du modèle Admin de domaine. Un
  droit qu'il peut déléguer, un refus au niveau global, un droit sur un autre domaine, une classe ou un serveur
  l'écartent ; le récapitulatif dit pourquoi. Un seul rôle de D : il est réutilisé, et reçoit les droits du modèle
  qui lui manquent (le récapitulatif nomme ses autres membres, qui les reçoivent aussi). Plusieurs : la console prend
  `admin-domaine@D` s'il en est, sinon elle s'arrête et les nomme. Aucun : elle crée `admin-domaine@D` avec les
  droits du modèle, comme « Nouveau rôle » ; une adresse déjà prise par un compte ou un autre groupe l'arrête. Un
  rôle qui refuse explicitement un droit du modèle l'arrête aussi : la console ne change pas un refus.
- **Le récapitulatif est la seule confirmation.** Il s'affiche toujours et dit chaque étape, dans l'ordre : créer
  le compte, le nommer délégué (et exiger son second facteur), puis pour chaque domaine créer le rôle, accorder les
  droits, donner le rôle ; enfin accorder ou retirer ses classes, et poser son plafond. Il dit aussi ce qu'il ne
  pourra pas donner (aucune classe, la classe par défaut d'un domaine qui n'est pas parmi les siennes, aucun
  plafond), et la carte « Hors de portée » le complète (ci-dessous). Il prévient quand le second facteur n'est pas exigé (la console refusera l'entrée tant
  qu'il n'en a pas un) et quand le compte tiendra des droits hors de son domaine alors que d'autres l'administrent
  (la règle d'exploitation ci-dessus, calculée sur les droits à venir). Sur cette page se saisissent le mot de
  passe initial d'un nouveau compte, deux fois, et, quand le dernier code date de plus de 5 minutes, le mot de passe
  et un code de l'administrateur. Le mot de passe du nouveau compte ne voyage jamais en champ caché et ne s'affiche
  jamais ; le journal note seulement `set`. « Modifier » ramène au formulaire, rempli.
- **Avant d'agir**, la console relit tout : si le plan n'est plus celui du récapitulatif (un rôle créé, un membre
  ajouté entre-temps), elle remontre le récapitulatif, relu, et n'agit pas (409).
- **L'exécution** : `CreateAccount`, `ModifyAccount` (`zimbraIsDelegatedAdminAccount`, et le second facteur),
  puis pour chaque domaine `CreateDistributionList`, un `GrantRight` par droit, `AddDistributionListMember`, puis
  un `GrantRight` ou un `RevokeRight` par classe, et `ModifyAccount` pour le plafond. Au journal, sous le même
  identifiant de requête, l'événement de chaque geste : `account.create`, `administrator.name`, `role.create`,
  `right.grant`, `role.give`, `right.revoke`, `administrator.ceiling`. Au premier refus, tout s'arrête : la page
  dit, étape par étape, ce qui est fait, ce qui est refusé, ce qui n'est pas parti, et rien n'est défait. Un refus
  à la première étape laisse le récapitulatif, pour corriger et recommencer.
- **Ensuite** : un nouveau délégué active son second facteur dans le webmail, puis entre dans la console. Un compte
  qui administre déjà les domaines cochés, par leurs rôles, n'a rien à faire : la console le dit.

### Les domaines d'un délégué

La fiche d'un administrateur délégué (`/administrateurs/{compte}`) a une carte « Domaines administrés » : les
domaines où il tient `domainAdminRights`, accordé, par un rôle ou directement, lus dans ses droits et ceux de ses
groupes. Les gestes sont ceux d'un administrateur global ; un délégué voit la liste, sans formulaire, et la console
lui répond 403 avant de rien demander au serveur.

- **Ajouter un domaine** : le parcours ci-dessus, sur ce compte et ce domaine. Son récapitulatif est la seule
  confirmation, et son bouton dit « Confirmer ».
- **Retirer** un domaine D. Un récapitulatif s'affiche toujours, et dit chaque étape :
  - lui retirer le rôle de D (`RemoveDistributionListMember`, `role.remove` au journal), quand ce rôle n'administre
    que D, selon la règle du rôle réutilisé ;
  - révoquer chacun des droits du modèle Admin de domaine qu'il tient directement sur D (`RevokeRight`,
    `right.revoke`).

  Un rôle qui tient aussi autre chose que D n'est jamais touché, ni un rôle qu'il tient par un autre groupe, ni un
  groupe dynamique : le récapitulatif dit qu'il garde D par ce rôle. Ses autres droits directs sur D, hors du modèle,
  restent, et le récapitulatif les nomme. Quand rien ne peut être retiré, la fiche dit pourquoi (409). Comme pour le
  parcours, la console relit le plan avant d'agir (409 s'il a changé), demande le mot de passe et un code quand le
  dernier code date de plus de 5 minutes, et s'arrête au premier refus sans rien défaire.
- **Le dernier domaine retiré**, le compte reste administrateur délégué, sans rien à administrer : le
  récapitulatif le dit d'avance, et la fiche propose « Retirer la qualité ». Ses classes de service et son plafond
  ne servaient que ses domaines : le même récapitulatif les lui retire, sans rien laisser derrière.

### Les classes et le plafond d'un délégué

La fiche d'un administrateur délégué a une carte « Classes et plafond » : les classes où il tient
`domainAdminCosRights` à son compte, et son plafond de quota, dit en clair (aucun, N, ou sans limite). Le
formulaire est celui du parcours, pour un administrateur global seulement ; un délégué voit la carte sans
formulaire, quand le serveur lui laisse lire ces droits, et la console lui répond 403 avant de rien demander au
serveur.

- **Changer ses cases ou son plafond** : dès qu'il y a quelque chose à changer, un récapitulatif dit chaque
  `GrantRight`, chaque `RevokeRight` et le `ModifyAccount` du plafond ; c'est la seule confirmation, comme pour les
  domaines. Rien à changer : la fiche le dit, et rien ne part.
- **Retirer la qualité** révoque aussi ses classes, une à une (`right.revoke`), puis efface sa qualité et son
  plafond dans la même requête (`administrator.remove`) ; ses autres droits restent, suspendus. Seul un
  administrateur global le fait pour un compte qui tient des classes ou un plafond, ou dont la console ne peut lire
  les droits : rien ne doit rester derrière.
- **La carte « Hors de portée d'un administrateur de domaine »**, sur sa fiche et au récapitulatif, dit ce qu'il ne
  règle pas, d'après ce que le serveur a répondu à un délégué sur une machine d'essai. L'administrateur global garde
  l'état d'un domaine, son nombre maximal de comptes et son quota total, une partie des réglages de sécurité d'un
  compte, l'antispam et l'antivirus, les filtres imposés, les limites du serveur partagé, les préférences que règle
  la classe, et les fonctions que Fluid-NG ne sert pas. Personne ne délègue les drapeaux d'administrateur et les
  droits, son propre plafond et l'exigence de son second facteur, l'emplacement d'une boîte, une partie des adresses
  d'un compte, les secrets, l'authentification, ce qui est hors du domaine, ni les réglages d'une classe.
- **Sur les écrans d'un domaine et d'un compte**, un délégué ne voit dans la liste des classes que les siennes. Quand
  la classe par défaut du domaine, ou celle du compte, n'en est pas, l'écran la montre en lecture seule et dit
  pourquoi ; l'enregistrement de l'écran la laisse telle qu'elle est, au lieu de la remplacer par une autre.

## Services

Tranche 3 de la conception (§ 4). « Services » dans le menu : l'état des services de chaque serveur, tel que le
serveur de supervision le relève toutes les deux minutes (`GetServiceStatusRequest`, `zmstatuslog` sur l'hôte de
`zimbraLogHostname`). La console lit ce relevé, elle n'en fait pas d'autre.

- Les services arrêtés d'abord, et un compte en tête de page. Un relevé de plus de 10 minutes est signalé
  (« relevé ancien ») et **ne compte pas** dans « arrêtés » : il dit « on ne sait pas », pas « arrêté ». Quand le
  dernier relevé d'un serveur de l'annuaire est ancien, la console l'écrit sur le serveur et dans le bandeau
  (« relevé interrompu depuis N min ») : c'est le relevé lui-même qui s'est arrêté, et cela se voit.
  Un service arrêté lu il y a moins de 10 minutes reste une panne et se compte.
- Un hôte du relevé qu'aucun serveur de l'annuaire ne porte est montré à part, avec « hôte absent de l'annuaire »,
  et n'est compté dans rien (ni dans « arrêtés », ni dans le bandeau, ni dans la date du dernier relevé). La console
  cherche l'hôte dans la liste des serveurs ; s'il n'y est pas (la liste ne contient que les serveurs que
  l'administrateur peut lister), elle le demande par son nom, et seule la réponse « serveur inconnu » le met à part.
  Sans le droit de lister les serveurs, ou quand la réponse est autre, seule l'ancienneté du relevé filtre.
- Le serveur ne garde que les serveurs sur lesquels l'administrateur a `getServiceStatus` (rôle Supervision de la
  conception, § 3.2), sans refus : la page le dit quand il n'en reste aucun.
- Quand le serveur ne peut pas lire l'état (`zimbraLogHostname` non réglé, journal arrêté), la page montre sa
  réponse telle quelle.

## Files d'attente

« Files d'attente » dans le menu : les serveurs qui font tourner le MTA, lus dans l'annuaire
(`GetAllServersRequest`, service `mta`), jamais « ce serveur » (conception, § 7). mailboxd lit les files sur le MTA,
par SSH ; la console ne parle qu'à mailboxd.

- **Lire** : le nombre de messages de chaque file (`GetMailQueueInfoRequest`), puis une file page par page
  (`GetMailQueueRequest`), avec le résumé du serveur (domaines destinataires, raisons, expéditeurs) : un clic sur
  une ligne du résumé filtre sur la valeur que le serveur a lui-même indexée. Le serveur lit une file en tâche de
  fond (`zmqstat` par son gestionnaire à distance) et vide d'abord son index : la console la fait relire sur
  « Relire la file », ou sur la première page quand la dernière lecture a plus de deux minutes, jamais à chaque
  visite, qui montrerait une page vide le temps de la lecture. Pendant une lecture, la page le dit ; une lecture
  demandée pendant une autre est refusée par le serveur, et la file se lit alors telle qu'elle est.
- **Une lecture qui ne finit jamais.** Quand la commande de lecture échoue (connexion SSH au MTA, `zmqstat` qui sort
  en erreur, par exemple s'il ne trouve plus le fichier de raison d'un message parti pendant sa lecture, ou commande
  coupée après `zimbra_remote_cmd_channel_timeout_min`, 10 minutes par défaut), le serveur continue de dire qu'il
  lit la file, sert l'index de la dernière lecture finie (vide s'il n'y en a pas eu), donne l'heure courante pour
  heure de lecture, et refuse toute nouvelle lecture (`ALREADY_IN_PROGRESS`), jusqu'au redémarrage de mailboxd. Les
  nombres de la page du serveur (`GetMailQueueInfoRequest`, lu à chaque fois) restent justes, et s'écartent de la
  liste. Le serveur ne dit pas depuis quand il lit : la console le compte, file par file, depuis la première réponse
  qui le lui dit (une console relancée recompte), et l'oublie dès qu'une réponse dit la lecture finie. Passé 15
  minutes, la page dit que la lecture a sans doute échoué, où le voir (`mailbox.log`), et le remède : redémarrer
  mailboxd (`zmmailboxdctl restart`), avec le nom du serveur s'il y en a plusieurs ; une action sur un message
  absent de la dernière lecture le dit de même. Jusqu'à la 0.6.3, la page
  disait seulement « le serveur la lit encore », sans fin, avec l'heure courante pour heure de lecture, et « Relire la
  file » ne changeait rien. Pendant une lecture, la console ne montre plus d'heure de lecture.
- **Relancer ou supprimer un message** (`MailQueueActionRequest`, par identifiant) : la console relit d'abord le
  message sur le serveur et le montre (expéditeur, destinataires, raison) ; puis la seconde confirmation, comme
  pour les droits. Un message que le serveur n'a pas (ou pas encore, s'il relit la file) n'est ni montré ni
  touché : « plus dans la file », ou « le serveur relit la file : réessayez ». Le journal porte `queue.requeue` ou `queue.delete`, avec le message dès l'intention.
- **Retenir ou libérer un message** (`MailQueueActionRequest`, par identifiant, `postsuper -h` et `-H`) : même chemin
  que relancer et supprimer, avec le message montré puis la seconde confirmation. « Retenir » s'offre sur les
  files des messages arrivés, en cours d'envoi et en attente ; « Libérer », sur la seule file des messages retenus.
  La console refuse l'autre cas (400, rien d'envoyé). Un message retenu n'est plus remis et n'expire pas ; libéré, il
  passe dans la file des messages en attente, pour une nouvelle tentative, et peut de nouveau expirer. Le journal
  porte `queue.hold` ou `queue.release`.
- **Relancer toute la file** (`MailQueueFlushRequest`, `postqueue -f`) : même chemin, au journal
  `queue.requeue_all` avec le nombre de messages en attente.
- **Jamais `ALL`** : le serveur lit l'identifiant `ALL` comme toute la file (`RemoteMailQueue.action`). La console
  n'envoie qu'un identifiant de message Postfix (6 à 32 lettres et chiffres), un seul à la fois, et refuse tout le
  reste avant d'appeler le serveur.
- **Le droit** : lire une file demande déjà `manageMailQueue`, qui permet aussi de supprimer. La FOSS n'a pas de
  droit de lecture seule sur les files : un rôle « voir les files » n'est pas possible.
- Quand mailboxd ne joint pas le MTA, la page montre sa réponse telle quelle.

## Sessions et verrou d'un compte

« Sessions et verrou » sur la fiche d'un compte : qui est connecté, si des échecs de connexion ont bloqué le compte,
le débloquer, fermer ses sessions.

- **Le verrou** : l'état du compte (`lockout` quand les échecs l'ont bloqué), la date du blocage, les échecs récents
  (`zimbraPasswordLockoutFailureTime`) et la politique de verrouillage. La politique est celle du compte quand il la
  porte, sinon celle de sa classe de service (la sienne, ou celle par défaut du domaine). La console lit les comptes
  sans l'héritage de leur classe (`applyCos` à faux, pour que la fiche distingue les valeurs propres) : elle
  l'applique ici, et dit quand elle ne peut pas lire les classes.
- **Débloquer** (`ModifyAccountRequest`) : remet `zimbraAccountStatus` à `active`. Le serveur oublie alors de
  lui-même les échecs : son rappel `AccountStatus` efface `zimbraPasswordLockoutFailureTime` et
  `zimbraPasswordLockoutLockedTime`. Seulement sur un compte en `lockout` ; les autres états se changent sur la
  fiche. Au journal, `account.unlock`, avec l'état, le nombre d'échecs et la date du blocage dès l'intention.
- **Fermer ses sessions** : la FOSS n'a pas de requête qui ferme la session d'un autre compte. La console augmente
  `zimbraAuthTokenValidityValue` de un. Chaque requête compare sa valeur au jeton, comme après un changement de mot
  de passe : webmail, front et applications s'arrêtent à leur prochaine requête. Ce qui s'authentifie par mot de
  passe (IMAP, POP) n'est pas coupé : pour cela, il faut changer le mot de passe. L'attribut est modifiable par un
  administrateur délégué du domaine. Sur son propre compte, la console ferme aussi sa propre session et renvoie à
  la connexion. Au journal, `account.sessions.close`, avec la valeur avant et après : c'est un compteur, pas un
  secret, il n'est pas masqué.
- **Sessions ouvertes** (`GetSessionsRequest`, types `soap`, `imap` et `admin`) : celles du mailboxd qui répond
  à la console. En multiserveur, celles d'un autre serveur de boîtes n'y sont pas ; celles d'imapd, le service IMAP
  à part de mailboxd quand il est installé, non plus. La page le dit seulement quand c'est le cas, ou
  quand l'administrateur, délégué, ne peut pas lister les serveurs : la console ne sait alors pas s'il y en a d'autres.
  `GetSessions` ne filtre pas par compte : la console lit toutes les sessions d'un type, au plus 20 000, et garde celles du compte. Le serveur
  demande `getSessions` sur ce serveur : sans ce droit, la partie le dit à sa place. Une session fermée peut rester
  listée jusqu'à son expiration, sans plus rien ouvrir. La consultation est au journal
  (`account.sessions.view`).
- Pas de seconde confirmation : ce sont des modifications d'un compte, comme celles de sa fiche.

## Transfert d'un compte

La carte « Transfert » de la fiche d'un compte, comme l'onglet de Classic, par `ModifyAccountRequest` :

- **L'utilisateur peut transférer son courrier** (`zimbraFeatureMailForwardingEnabled`) : « celle de la classe »
  laisse l'attribut vide. La carte dit la valeur de la classe du compte, ou de celle de son domaine, quand elle la
  lit.
- **Transférer à** (`zimbraPrefMailForwardingAddress`) : des adresses séparées par des virgules, que l'utilisateur
  voit et change dans ses préférences. La console en accepte 100, en 4 096 caractères, les bornes par défaut du
  serveur, qui les vérifie de nouveau.
- **Ne pas garder de copie dans la boîte** (`zimbraPrefMailLocalDeliveryDisabled`) : refusé quand il ne reste
  aucune adresse de transfert, ni de l'utilisateur ni cachée : le courrier n'irait nulle part.
- **Transfert caché** (`zimbraMailForwardingAddress`) : une adresse par ligne, que l'utilisateur ne voit pas. La
  fiche le montre à qui lit le compte. Ajouter une adresse passe par un récapitulatif, qui dit que le courrier du
  compte part aussi vers elle sans que l'utilisateur le voie, puis par la seconde confirmation (5 minutes). En
  retirer une ne demande rien de plus.
- Sur le compte d'un administrateur, tout changement de la carte passe par la seconde confirmation.
- Au journal, `account.forwarding`, avec les quatre attributs avant et après, qu'ils aient changé ou non.
- Le rôle « Admin de domaine » tient les quatre attributs : un délégué a la même carte. Un champ dont il ne peut pas
  poser l'attribut est grisé ; sans aucun, la carte se lit seulement.

## Second facteur d'un compte

La carte « Second facteur » de la fiche d'un compte, pour l'utilisateur qui a perdu son téléphone : elle paraît
quand le compte a un second facteur, ou des données qui en restent (`GetAccount` dit qu'elles existent, jamais leur
valeur), et que l'administrateur tient sur le compte les cinq droits que demande la requête.

- **La requête** : `ClearTwoFactorAuthDataRequest` (`urn:zimbraAdmin`, de l'extension que livre fluid-ng-2fa), sur le
  compte. Elle désactive le second facteur et efface le secret, les codes de secours, les mots de passe
  d'application et les appareils de confiance. Le serveur demande le droit de poser chacun de ces cinq attributs :
  `set.account.zimbraTwoFactorAuthEnabled`, `…TwoFactorAuthSecret`, `…TwoFactorAuthScratchCodes`,
  `…AppSpecificPassword`, `…TwoFactorAuthTrustedDevices`. zcs-ng-admin 0.7.5 demande zcs-ng-2fa 0.9.5-zcsng5.
- **Le geste** : un récapitulatif dit ce qui part, et que les logiciels qui se servent d'un mot de passe
  d'application (téléphone, client IMAP) devront en recevoir un nouveau ; si le second facteur est exigé pour le
  compte, l'utilisateur l'enrôle de nouveau à sa prochaine connexion au webmail. Puis le mot de passe et un code,
  sauf si la fenêtre des gestes destructeurs est ouverte. Les sessions ouvertes du compte restent ouvertes :
  « Sessions et verrou » les ferme.
- **Au journal**, `account.second_factor.reset`, `ClearTwoFactorAuthData` : dans l'intention, l'état du second
  facteur et la liste des données présentes, par leur nom, jamais une valeur ; dans le résultat, le même état relu.
- **Ce que la console refuse d'elle-même**, sans rien envoyer : son propre compte (il se gère dans le webmail) ;
  à un délégué, le compte d'un administrateur, global ou délégué. Elle ne fait que remettre à zéro : jamais poser
  un secret ni activer, ni `DisableTwoFactorAuthRequest`, ni `ModifyAccount` sur ces attributs.
- **Les rôles d'avant** : le modèle « Admin de domaine » accorde les cinq droits sur le domaine, mais un rôle créé
  avec un modèle plus ancien ne les a pas. Sur l'écran des droits d'un domaine, un administrateur global voit chaque
  bénéficiaire qui tient `domainAdminRights` sur ce domaine sans ces droits, avec « Ajouter la remise à zéro du
  second facteur » : les droits manquants, en une fois, après la seconde confirmation ; au journal, un
  `right.grant` par droit. Un droit refusé explicitement n'est pas proposé.

## ActiveSync d'un compte et de sa classe

fluid-ng-eas, le module ActiveSync, ne laisse entrer un téléphone que si `zimbraFeatureMobileSyncEnabled` vaut `TRUE`
pour le compte : sa propre valeur, sinon celle de sa classe de service. Un attribut posé nulle part vaut `FALSE`. La
console ne change aucune valeur par défaut.

- **Sur la fiche d'une classe de service**, la case « ActiveSync », parmi les fonctions. Cochée, elle ouvre
  ActiveSync aux comptes de la classe qui n'ont pas leur propre valeur. La changer, dans un sens comme dans l'autre,
  passe par la seconde confirmation (5 minutes), comme la politique de mot de passe et la double authentification.
  Au journal, `cos.modify`, avant et après.
- **Sur la fiche d'un compte**, la carte « ActiveSync », quand fluid-ng-eas est sur le serveur, avec trois choix :
  - « hérité de la classe » laisse l'attribut vide, et dit la valeur de la classe quand la console la lit ;
  - « ouvert » et « fermé » posent la valeur du compte.

  Elle se change avec le droit de poser `zimbraFeatureMobileSyncEnabled` sur le compte, celui que demande déjà la
  page des appareils et que tient le rôle « Admin de domaine ». Sans ce droit, la carte se lit seulement, et la
  console refuse l'envoi.
- **Ouvrir passe par la seconde confirmation.** C'est tout changement qui peut ouvrir l'accès : le compte n'était
  pas ouvert, et ne sera pas fermé. Le retour à une classe que la console ne lit pas en est un. Fermer ne demande
  rien de plus, sauf sur le compte d'un administrateur, où tout changement passe par elle.
- **Fermé** : la carte le dit, et précise quand c'est par la classe. La page « Appareils ActiveSync » du compte le
  dit aussi, avec un lien vers la carte ; les appareils déjà notés y restent listés.
- Au journal, `account.activesync`, `ModifyAccount`, l'attribut avant et après.

## Appareils ActiveSync

« Appareils ActiveSync » sur la fiche d'un compte, et sur celle de son domaine, quand fluid-ng-eas, le module
ActiveSync, est sur le serveur : la console le joint sur `/run/fluid-ng-eas/admin.sock`, un socket que fluid-ng-eas ouvre
au seul groupe de la console et que nginx ne publie pas. Sans ce socket, les deux liens n'apparaissent pas.

- **Qui juge** : fluid-ng-eas, à chaque demande. La console lui passe le jeton de l'administrateur qui agit
  (`X-Admin-Token`) et son compte (`X-Admin-Account`, pour son journal à lui) ; fluid-ng-eas vérifie par `CheckRight`,
  depuis sa 0.1.0-zcsng15, le droit de poser `zimbraFeatureMobileSyncEnabled` sur le compte, que tient le rôle
  « Admin de domaine » ; sur le domaine, `getDomain` pour lire l'option d'effacement, `modifyDomain` pour la changer.
  Un refus nomme le droit vérifié, et la console le cite. Le lien d'un compte ne paraît qu'à qui tient ce droit ; le
  formulaire du domaine, qu'à qui peut modifier le domaine. La console n'a aucun droit à elle, et fluid-ng-eas aucun
  jeton à lui.
- **Les appareils d'un compte** : modèle, identifiant, première et dernière synchronisation, effacement demandé, tels
  que le registre de fluid-ng-eas les donne. La consultation est au journal (`account.devices.view`), et un
  refus aussi.
- **Effacer** : l'effacement complet, nommé « remise à l'état d'usine » : tout ce que l'appareil contient est effacé,
  pas seulement la messagerie. Un récapitulatif (l'appareil tel que fluid-ng-eas l'a à ce moment), puis le mot de passe
  et un code, sauf si la fenêtre des gestes destructeurs est ouverte (voir plus bas) : l'action ne se défait pas. Au
  journal,
  `account.device.wipe` : l'intention avant l'appel, avec les 8 premiers caractères de l'identifiant, le modèle
  et le type, puis le résultat. L'appareil s'efface à sa prochaine synchronisation, l'accuse, puis quitte la liste.
- **« Compte seul »** (seules les données de la messagerie quittent l'appareil) : montré, désactivé, « nécessite une
  montée de protocole (prévue) ». Il exige ActiveSync 16.1 ; fluid-ng-eas parle 14.1 et le refuse, et la console ne
  l'envoie jamais.
- **L'option du domaine** : sans elle, aucun effacement n'est offert ni accepté pour ses comptes. Elle est gardée par
  fluid-ng-eas, se change sous la seconde confirmation (5 minutes), avec l'avant et l'après au journal
  (`domain.remote_wipe`).
- **Les refus** se disent par leur raison : un droit qui manque, le domaine sans l'option, un appareil inconnu,
  fluid-ng-eas qui ne peut pas vérifier le droit, ou qui ne répond pas (`fluid-ng-eas-config status` : `console=oui`).

## La porte MCP et l'administrateur de domaine

La page MCP est ouverte à l'administrateur global et à l'administrateur délégué. Un délégué n'agit que sur son périmètre : la
passerelle juge chaque domaine, chaque compte et chaque accès avec **son propre jeton**, et ne rend rien de ce qui est hors de ses droits. Un
objet hors périmètre répond comme un objet qui n'existe pas (« Objet inconnu »).

Les droits que Zimbra doit lui avoir donnés :

| Le délégué veut | Droit exigé |
|---|---|
| voir son domaine dans la page | `getDomain` sur le domaine (ou `domainAdminRights`, qui donne la lecture de tous ses attributs) |
| ouvrir le domaine, le fermer, régler partages et durée | `modifyDomain` sur le domaine : il donne **tous** les attributs du domaine |
| fermer le domaine | `modifyDomain`, et le droit de **lister** ses comptes (`listAccount`, sur les comptes du domaine) |
| fermer les mots de passe d'application d'un compte, fermer ou rouvrir ce compte à MCP, retirer ses accès | le droit de poser `zimbraFeatureAppSpecificPasswordsEnabled` sur le compte, sans contrainte |

Le délégué standard (`domainAdminRights`) voit son domaine et peut lister ses comptes, mais il ne peut pas modifier le domaine ni poser cet
attribut : sans les deux octrois (`modifyDomain` sur le domaine, la pose de l'attribut sur ses comptes), il ne voit que la ligne de son
domaine. Les droits donnés à un rôle (un groupe d'administration) dont le délégué est membre comptent : c'est ainsi que la console fait ses délégués.
Ce qui ne donne rien, ce sont les droits dont la **cible** est une liste de distribution ou un groupe, et non le domaine ou ses comptes. Un domaine de plus de 5 000 comptes, ou un délégué qui tient plus de 300 objets, reçoit « Trop d'objets à juger » : réduire
son périmètre, ou faire le geste en tant qu'administrateur global.

Fermer un domaine révoque les accès de ses comptes d'aujourd'hui, même renommés depuis, et la passerelle ne le fait pour un délégué qu'en lisant
la liste de ses comptes jusqu'au bout. Un compte du domaine qu'un refus de listage lui cache n'est pas couvert par sa fermeture ; il l'est par
celle de l'administrateur global.

Le journal de la passerelle et celui de la console disent qu'un geste est celui d'un administrateur délégué (`delegue`), refus compris.

## Chercher un compte dans l'annuaire

- **Où** : le champ « Chercher un compte » du menu de gauche, ou `/recherche?q=…`. Il cherche par adresse, nom
  affiché, nom d'ouverture de session ou alias (le filtre par nom de Classic, avec le texte tapé échappé : une
  recherche ne peut pas devenir un autre filtre), dans tous les domaines que l'administrateur peut lister. Au moins
  deux caractères ; au plus 100 lignes, chacune vers la fiche du compte ; au-delà, « précisez la recherche ».
- **Ce que voit un administrateur délégué** : l'appel part avec son jeton, donc le serveur ne rend que ce qu'il peut
  lister ; la console ne garde en plus que les comptes de ses domaines (la liste de ses domaines), quoi que le serveur
  rende. « Trop de résultats » se dit d'après ce que le serveur a rendu, avant ce tri. La recherche est une lecture :
  elle n'écrit rien au journal.

## Listes de distribution

- **Où** : « Listes de distribution », sur la fiche d'un domaine, mène aux listes du domaine, 50 par page, avec une
  recherche. Un rôle (`zimbraIsAdminGroup`) y porte son étiquette et mène à sa page, sous Administrateurs. Chaque
  liste a sa page : ses membres, 100 par page, ses alias, ses propriétaires, qui peut lui écrire, et les rôles dont
  elle est membre, même par une autre liste. La lecture de cette page va au journal (`list.view`).
- **Créer une liste** (`CreateDistributionListRequest`, `list.create`) : la partie avant l'@ et le nom affiché, rien
  d'autre. Un rôle se crée sous Administrateurs.
- **Ses réglages** (`ModifyDistributionListRequest`, `list.modify`) : nom affiché, description, courrier reçu ou
  non, cachée ou non du carnet d'adresses, abonnement et désabonnement (ouvert, sur approbation, fermé, ou le
  réglage du serveur). Un réglage que l'administrateur ne peut pas changer est grisé et n'est pas envoyé ;
  `zimbraIsAdminGroup` ne l'est jamais.
- **Ses membres** : toute adresse valide, du domaine ou d'ailleurs, une par ligne (`list.member.add`) ; des cases
  pour en retirer (`list.member.remove`). Le serveur ne retire rien si l'un d'eux n'est plus membre : la console le
  dit. **La console n'imbrique pas de listes** : une liste proposée comme membre est refusée ; une liste imbriquée
  ailleurs se montre, sans case.
- **Ses alias** : ajouter, retirer (`list.alias.add`, `list.alias.remove`).
- **Ses propriétaires** : un compte ou une liste, qui gère la liste depuis le webmail. C'est le droit `ownDistList`
  sur la liste, donné ou retiré (`GrantRightRequest`, `RevokeRightRequest` ; `list.owner.add`,
  `list.owner.remove`), et le serveur juge si l'administrateur peut le donner. Toujours la seconde confirmation.
- **Qui peut écrire** : le droit `sendToDistList`, permis à tous par défaut. La carte lit ses attributions là où
  Zimbra les lit : sur la liste, sur les listes qui la contiennent, sur son domaine, sur la configuration globale ;
  chaque ligne dit d'où elle vient. Dès qu'une attribution existe, seul un expéditeur qu'une attribution permet
  écrit, et un refus seul ferme la liste à tous. Pour un expéditeur, décide la place la plus proche où une
  attribution le concerne, dans cet ordre ; à cette place, la plus précise l'emporte : une adresse ou un domaine
  extérieur, puis les membres d'une liste, les comptes d'un domaine, tout compte du serveur, tout le monde ; un
  refus ne l'emporte qu'à précision égale. « Tout le monde peut écrire » ne s'affiche que si tout a pu être lu ;
  sinon la carte nomme ce qu'elle n'a pas pu lire.
  - Ajouter (`GrantRightRequest`, `list.sender.add`), en accord ou en refus : une adresse (un compte ou une liste du
    serveur, sinon une adresse extérieure), les membres de la liste, un domaine (du serveur, sinon extérieur), tout
    compte du serveur, tout le monde. Le type suit ce que le serveur répond ; s'il ne dit pas ce qu'est l'adresse
    ou le domaine, la console ne pose rien. La première règle d'une liste sans règle lue passe par une page qui dit
    son effet, un clic sans code, ce droit ne donnant aucun pouvoir d'administration ; un accord à tout le monde
    n'y passe pas.
  - Retirer (`RevokeRightRequest`, `list.sender.remove`) : le message dit ce qui reste ailleurs, ou que la liste
    est rouverte à tous.
  - Le milter de Zimbra applique ces règles, à chaque destinataire. Il est coupé à l'installation
    (`zimbraMilterServerEnabled`), et ces règles restent alors sans effet : la carte dit qu'un serveur de messagerie
    l'a coupé, ou qu'elle ne le sait pas. La console ne l'allume pas : l'allumer demande de redémarrer le MTA.
  - La règle juge une adresse ; elle n'authentifie pas l'expéditeur.
- **Renommer** (`RenameDistributionListRequest`, `list.rename`) : la liste garde ses membres, ses propriétaires et
  ses alias. L'ancienne adresse reste un alias si la case est cochée, ce qu'elle est d'abord : sans alias, le
  courrier qui lui est adressé est refusé. L'alias est une seconde action (`list.alias.add`).
- **Supprimer** (`DeleteDistributionListRequest`, `list.delete`) : le mot de passe et un code, sauf dans la fenêtre
  des gestes destructeurs. Les alias partent avec la liste et vont au journal ; les membres restent.
- **Une liste membre d'un rôle**, même par une autre liste : les droits du rôle valent pour ses membres qui sont
  administrateurs délégués. Y ajouter un membre, ou la renommer, passe par la seconde confirmation, qui nomme les
  rôles. Si la console ne peut pas lire ces rôles, elle demande la confirmation comme pour une liste dans un rôle.
- **Ce que ces pages ne changent pas** : un rôle ; un groupe dont le serveur cache `zimbraIsAdminGroup` à
  l'administrateur, qui peut être un rôle ; un groupe dynamique, dont les membres viennent d'une requête. Leur page
  se lit, sans geste. Chaque formulaire porte l'identifiant de la liste : une liste supprimée, recréée ou renommée
  entre-temps arrête le geste, sans rien envoyer.

## Supprimer des comptes, un domaine ; renommer un compte

- **Supprimer des comptes**, en lot : des cases dans la liste des comptes d'un domaine, résultats d'une recherche
  compris, puis « Supprimer la sélection ». La sélection vaut pour la page affichée. Un compte seul, depuis sa fiche,
  est un lot de un. Le récapitulatif liste ce qui part et écarte, sans rien envoyer, son propre compte, les comptes
  techniques (`zimbraIsSystemAccount`), un compte introuvable ou que l'administrateur ne peut pas lire. Le lot est
  gardé par la console, au plus 500 comptes ; seule la session qui l'a préparé l'ouvre, et le formulaire ne porte
  que son identifiant.
- **Une seule confirmation** pour tout le lot : retaper le nombre de comptes, puis le mot de passe et un code si la
  fenêtre des gestes destructeurs n'est pas ouverte.
- **Le lot tourne dans la console**, une entrée après l'autre (`DeleteAccountRequest`) : fermer la page ne l'arrête
  pas, « Arrêter le lot » l'arrête entre deux entrées. Un échec n'arrête pas le lot. La page, relue toutes les
  2 secondes, dit pour chaque entrée : supprimé, refusé, en erreur, introuvable (supprimé entre-temps), non tenté,
  et pourquoi. Le serveur juge le droit à chaque entrée (`deleteAccount`). Les sessions d'un compte supprimé, dans
  la console, se ferment.
- **Au journal** : une intention et un résultat par entrée, avec l'identifiant du lot (`lot`, et `FLUIDNG_AUDIT_LOT`
  dans journald) ; `batch.stop` quand on l'arrête. Un journal qui ne s'écrit plus arrête le lot.
- **Supprimer un domaine** avec ce qu'il contient, pour un client qui s'en va : « Supprimer le domaine », sur sa
  fiche, pour qui tient `deleteDomain`. La console lit son contenu (`SearchDirectoryRequest`, au plus
  10 000 entrées) et refuse un domaine qui porte le compte de l'administrateur, ou un compte technique autre que ceux
  de la liste d'adresses globale du domaine (`zimbraGalAccountId`). Le récapitulatif dit combien de comptes et de
  boîtes partent, s'il s'agit du domaine par défaut, et liste les entrées. Confirmation : le nom du domaine retapé.
  L'ordre : les alias du domaine qui visent ailleurs, ou plus rien (`alias.remove`), les listes (`list.delete`),
  les ressources (`resource.delete`), les comptes (`account.delete`), puis le domaine (`domain.delete`),
  seulement si tout le reste est parti : le serveur refuse un domaine qui n'est pas vide. Les alias qui visent un
  compte ou une liste du domaine partent avec eux.
- **La fenêtre des gestes destructeurs** : le mot de passe et le code donnés pour une suppression, l'effacement
  d'un appareil ou la remise à zéro d'un second facteur valent 15 minutes pour ces gestes, dans cette session, comptées depuis la confirmation, sans
  s'allonger. La connexion ne l'ouvre pas. Elle ne remplace pas le nombre ou le nom retapé, et la seconde
  confirmation des autres actions (5 minutes) reste à part.
- **Renommer un compte** (`RenameAccountRequest`) : la nouvelle adresse, dans un domaine qui existe. L'ancienne
  reste un alias si la case est cochée, ce qu'elle est d'abord : sans alias, le courrier qui lui est adressé est
  refusé. L'alias est une seconde action (`AddAccountAliasRequest`, `account.alias.add`). Le formulaire porte
  l'identifiant du compte : si l'adresse désigne un autre compte au retour, rien n'est fait. Les sessions du compte
  dans la console se ferment et leurs jetons sont révoqués. Le compte d'un administrateur passe par la seconde
  confirmation. Au journal, `account.rename`.
- **Ce que la console refuse d'elle-même** : supprimer ou renommer son propre compte, supprimer un compte technique.

## Renommer et supprimer une classe de service

- **Renommer** (`RenameCosRequest`, `cos.rename`) : un champ « Nouveau nom » sur la page de la classe, avec le droit
  `renameCos`. La classe garde son identifiant : les comptes et les domaines qui la portent, et les droits donnés
  sur elle, la suivent. `default` et `defaultExternal` ne se renomment pas, et ne se donnent pas comme nom : Zimbra
  retrouve la classe de repli par son nom.
- **Supprimer** (`DeleteCosRequest`, `cos.delete`) : réservé à l'administrateur global qui a le droit `deleteCos` ;
  ni bouton ni route pour un délégué, dont le décompte ne couvre que ce qu'il voit et lirait « libre » une classe
  portée hors de sa vue. `default` et `defaultExternal` ne se suppriment jamais.
- **Refus tant que la classe est portée** : par un compte ou une ressource (`zimbraCOSId`, compté jusqu'à 100, puis
  « plus de 100 »), ou par un domaine, comme classe par défaut (`zimbraDomainDefaultCOSId`), comme classe par défaut
  des externes (`zimbraDomainDefaultExternalUserCOSId`) ou dans un quota de comptes par classe
  (`zimbraDomainCOSMaxAccounts`). Le refus dit combien, et quels domaines, et renvoie à leur déplacement. C'est un
  choix de sécurité de la console, non une règle de Zimbra : sans lui, les comptes retombent sur la classe par défaut
  sans qu'on le dise.
- **Le récapitulatif** dit que les droits donnés sur la classe à des administrateurs délégués (`domainAdminCosRights`)
  partent avec elle ; puis le mot de passe et un code, même juste après la connexion. Le décompte est refait dans la
  requête qui supprime, juste avant `DeleteCosRequest` ; ce qui peut encore changer entre les deux est une classe
  donnée à un compte à cet instant : Zimbra le replace alors sur la classe par défaut. Pas de verrou côté Zimbra.

## Serveurs

« Serveurs » dans le menu : les serveurs de l'annuaire (`GetAllServersRequest`), leurs services activés, et un point
d'état. La fiche d'un serveur suit les groupes de Classic : Général, Services, MTA, IMAP, POP, Volumes.

- **Le point d'état**, dans la liste et en tête de la fiche, vient du relevé de « Services » (`GetServiceStatusRequest`),
  toujours avec son libellé : vert, « tout tourne » ; rouge, « 1 arrêté » ; orange, « état inconnu », quand le relevé
  manque ou a plus de 10 minutes. Le détail (services arrêtés, âge du relevé) est au survol, et en clair sur la fiche.
  Un service installé mais désactivé ne compte pas. Un relevé en échec, refusé ou de plus de 5 secondes laisse la
  page s'afficher, avec un point orange.
- **Propre ou hérité** : la console lit le serveur deux fois (`GetServerRequest`, `applyConfig` à faux, puis à vrai)
  et dit pour chaque réglage s'il est propre au serveur ou hérité de la configuration globale (`serverInherited`),
  avec la valeur globale lue par `GetAllConfigRequest`. Vider un champ rend la valeur globale. Un attribut que le
  serveur ne laisse pas lire (`pd`) est dit « illisible », jamais lu comme vide, et n'est pas proposé.
- **Ce qui s'écrit**, en liste blanche : description et notes ; les services activés, parmi les installés ; pour le
  MTA, les relais, les réseaux de confiance, SASL, l'authentification seulement sous TLS, les serveurs SMTP de
  mailboxd, le port, le délai et le DNS ; pour IMAP et POP, le service, SSL, la connexion en clair, les fils. Ports,
  adresses d'écoute, LMTP, cible du proxy et mode web sont montrés, pas écrits ; les volumes aussi
  (`GetAllVolumesRequest`, envoyé au serveur lui-même par `targetServer`, droit `manageVolume`).
- **Seconde confirmation** pour ce qui touche à la sécurité ou à la remise : services, relais, réseaux de confiance,
  SASL, TLS seul, SSL, connexion en clair. La console montre d'abord ce qui change, avant et après, puis demande le
  mot de passe et un code, comme pour les droits. Au journal, `server.modify`, avec les valeurs propres avant et
  après (`null` : héritée).
- **Les réseaux de confiance** (`zimbraMtaMyNetworks`) relaient du courrier sans s'authentifier. La console n'y
  accepte que des réseaux en CIDR, IPv6 entre crochets comme Postfix le veut, sans bits d'hôte, et aucun plus large
  que /8 en IPv4 ou /32 en IPv6 (donc ni `0.0.0.0/0` ni `[::]/0`). Le récapitulatif dit ce que le changement ajoute
  et retire par rapport à la valeur en service ; pour revenir à la valeur globale, il faut pouvoir la lire.
- **Les services dont la console dépend** : sur le serveur auquel elle parle, elle refuse de désactiver `mailbox`,
  `ldap` et `proxy`, même confirmé ; nulle part elle ne désactive `ldap` sur le dernier serveur qui le fait tourner.
  Elle avertit quand c'est le dernier `mailbox` ou le dernier `mta` de l'annuaire. Le serveur auquel elle parle est
  `-zimbra-nom` (le paquet y met `zimbra_server_hostname`), ou l'hôte de `-zimbra` quand c'est un nom ; s'il ne
  désigne aucun serveur de l'annuaire, ou que la liste ne se lit pas, la console protège ces services sur tous.
- **La console ne redémarre rien.** Pour un attribut que zmconfigd surveille (le relais, la taille maximale d'un
  message, les extensions refusées, les seuils de l'antispam et de l'antivirus, les protocoles et suites de TLS du
  MTA et du proxy…), elle dit que zmconfigd l'applique de lui-même, en une à deux minutes. Pour les autres, elle dit
  ce que Zimbra marque `requiresRestart` (le MTA, mailboxd) ; zmcontrol ne démarre que les services activés.

## Réglages globaux

« Réglages globaux » dans le menu : la configuration globale (`GetAllConfigRequest`, `ModifyConfigRequest`), ce
que tous les serveurs appliquent sauf ceux qui ont leur propre valeur. Les groupes de Classic (Général, Pièces
jointes, MTA, IMAP, POP, Antispam et antivirus), et trois pour la sécurité : TLS, Adresses de confiance et
limites, Double authentification.

- **Liste blanche** : seuls ces réglages s'écrivent. Rien n'est au-dessus de la configuration globale : un réglage
  nécessaire ne se vide pas (seuls les relais, les extensions refusées, le préfixe du spam, les suites exclues et
  les adresses peuvent l'être). Un réglage que le serveur ne laisse pas lire est « illisible ».
- **Seconde confirmation** pour la sécurité : tout le groupe TLS (versions et suites du proxy, de mailboxd et du
  MTA, mode web du proxy, TLS vers mailboxd, noms stricts), les adresses de confiance (`zimbraMailTrustedIP`,
  `zimbraHttpThrottleSafeIPs`), les limites de connexion et du filtre anti-déni de service, le second facteur, et
  les réglages MTA, IMAP et POP déjà sensibles sur un serveur. Le récapitulatif dit ce qui change, ce qui
  affaiblit (TLSv1 ou 1.1, mots de passe en clair, TLS abandonné, suites faibles), et quels serveurs ont leur
  propre valeur et ne sont donc pas touchés. Au journal, `settings.modify`, avant et après.
- **Adresses de confiance** : mailboxd croit ces adresses sur l'adresse du client (`X-Forwarded-For`). Adresses ou
  réseaux seulement, IPv6 sans crochets, sans bits d'hôte, aucun plus large que /8 ou /32 ; le récapitulatif dit
  ce qui est ajouté et retiré.
- **Versions de TLS** : `TLSv1.2` et `TLSv1.3`, ou les anciennes avec un avertissement ; rien d'autre.
- **Ce qui se lit sans s'écrire** : l'algorithme, la longueur du code, la fenêtre et l'encodage du second facteur
  (les changer rendrait faux les codes de toutes les applications enrôlées, administrateurs compris), la console
  sur le port 9071 (`zimbraReverseProxyAdminEnabled` : elle passe par lui), le mode web de mailboxd.
- **Les mots de passe** : la FOSS n'a pas de politique de mot de passe dans la configuration globale ; elle est dans
  la classe de service (« Classes de service ») et le compte.

## Le courrier d'un domaine est-il bien reçu ?

La page d'un domaine vérifie, après son chargement, la signature DKIM, SPF, DMARC et le nom inverse du serveur. Chaque
point dit son état et le geste à faire, sans rien bloquer. Elle crée aussi la clé DKIM et montre l'enregistrement à
publier. Il faut l'agent des certificats, et ses droits sur le serveur ; créer la clé demande en plus le droit de
modifier le domaine. Détail : [courrier-recu.md](courrier-recu.md).

## Certificats

« Certificats » dans le menu : pour chaque serveur, le certificat en service de `ldap`, `mailboxd`,
`mta` et `proxy`, tel que `zmcertmgr viewdeployedcrt` le lit sur ce serveur (`GetCertRequest` de l'extension
`zm-certificate-manager`, que le serveur exécute lui-même ; droit `getCertificateInfo` sur le serveur).

- Les noms (`subjectAltName`, sinon le sujet), l'émetteur, la date d'expiration, et l'état en jours du calendrier :
  expiré, expire d'ici 20 jours (les alertes de la supervision tombent à 20, 10 et 5 jours), ou valable. Un compte en tête de
  page.
- Les serveurs sont lus ensemble : chaque lecture lance zmcertmgr quatre fois sur le serveur, ce qui prend quelques
  secondes. Un serveur qui refuse le dit à sa place.
- **imapd** : `GetCertRequest` ne lit que `ldap`, `mailboxd`, `mta` et `proxy`, alors que zmcertmgr pose aussi un
  certificat pour imapd sur chaque serveur, que le service y tourne ou non. Chaque carte le dit et renvoie à
  `zmcertmgr viewdeployedcrt imapd` ; celle d'un serveur qui fait tourner imapd ajoute que c'est le certificat de
  son IMAP. Un certificat commercial y est déployé avec les autres.
- **La chaîne n'est pas montrée** : aucune requête de la FOSS ne la rend, et la console ne joint aucun serveur hormis
  son mailboxd. Seul l'émetteur du certificat l'est.

### Le certificat commercial

« Certificat commercial », sur la carte du serveur auquel la console parle (`-zimbra-nom`), en trois temps :

1. **La demande, faite sur le serveur** (`GenCSRRequest`, type `comm`, droit `generateCSR`) : zmcertmgr y crée une clé
   RSA de 2048, 3072 ou 4096 bits, la garde sur le serveur et dans l'annuaire à la place de la précédente, et écrit la
   demande. La console ne voit jamais la clé. Le sujet ne prend que des lettres sans accent, des chiffres, des espaces
   et `. , : -` ; les noms, des noms DNS (ni joker, ni adresse), dont celui du serveur, chacun sous un suffixe public
   reconnu : Zimbra refuse un nom en `.test`, `.local` ou `.lan` (`GenCSRRequest` : `HostSpecifier`). Récapitulatif, puis seconde
   confirmation ; au journal, `certificate.csr` avec le sujet, les noms et l'empreinte de la nouvelle clé publique.
2. **La demande est montrée** pour l'autorité de certification, à copier ou télécharger : `GetCSRRequest` dit s'il y
   en a une (`getCSR`), le gestionnaire `downloadcsr` de l'extension donne le fichier.
3. **Le certificat signé et sa chaîne sont collés en PEM**, puis vérifiés par la console :
   - au plus 32 Ko, dans le formulaire seulement (un envoi de fichier est refusé) ;
   - seulement des blocs `CERTIFICATE`, sans texte autour ni en-tête ; une clé privée est refusée avant tout, et ce
     qui a été collé n'est pas réaffiché ;
   - le certificat est celui qui porte la clé publique de la demande en cours ; il est valable maintenant, fait pour
     un serveur (`serverAuth`), et nomme le serveur ;
   - les autres font sa chaîne, chacun signé par le suivant, jusqu'à une racine qui se signe elle-même : Zimbra
     l'exige. Une racine manquante est nommée ; un certificat en trop est refusé.

   Le récapitulatif donne les noms, l'émetteur, la validité, l'empreinte SHA-256, la chaîne et le certificat remplacé.
   Puis la seconde confirmation, et au journal `certificate.deploy` avec les empreintes et les dates. Un envoi
   (`/service/upload`) par certificat, sous le jeton de l'administrateur, et jamais l'identifiant d'un envoi au
   journal ni dans une erreur ; puis `InstallCertRequest` type `comm` (`installCertificate`), avec un élément
   `subject` vide : la requête l'exige, même en `comm`, où le sujet est celui du certificat. Zimbra vérifie à son tour
   la chaîne et la clé qu'il garde (`zmcertmgr verifycrtchain`, `verifycrtkey`), puis déploie.

- **Sur le serveur de la console seulement** : InstallCert écrit les fichiers envoyés dans le répertoire temporaire
  du mailboxd qui reçoit la requête, puis lance `zmcertmgr deploycrt` sur le serveur visé ; ailleurs, les fichiers
  n'y seraient pas.
- **Sans l'agent Let's Encrypt** (`-acme` vide, ou son socket absent), **la console ne redémarre rien** : le
  certificat sert après `zmcontrol restart` sur le serveur, ce que la page dit. **Avec l'agent**, la page, la
  vérification et le message du déploiement disent que le proxy et le MTA prennent le certificat à leur
  rechargement, LDAP et mailboxd à leur redémarrage, et le déploiement mène à la page Let's Encrypt, qui offre les
  deux. La réponse part dès que Zimbra a déployé ; le résultat attend dans la session jusqu'à ce qu'une page le
  montre. Si le proxy redémarre et coupe la page qui suit, la suivante le dit encore, et le journal le garde.
- `VerifyCertKeyRequest` n'est pas employée : elle prend la clé privée en paramètre.
- L'emplacement nginx de la console attend 330 s (`proxy_read_timeout`) : zmcertmgr déploie sur tous les services, et
  les contrôles de Let's Encrypt durent 5 min au plus.

### Let's Encrypt

« Let's Encrypt », sur la carte du serveur auquel la console parle (`-zimbra-nom`), à côté de « Certificat
commercial » : la page de fluid-ng-admin-acme, l'agent qui obtient et déploie les certificats de Let's Encrypt sur ce
serveur ([certificats.md](certificats.md)). La console le joint sur son socket (`-acme`, par défaut
`unix:/run/fluid-ng-admin-acme/console.sock`). Le paquet fluid-ng-admin porte l'agent, et `fluid-ng-admin-config install`
le met en service avec la console ([paquet.md](paquet.md)).

- **Qui juge** : l'agent, à chaque demande. La console lui passe le jeton de l'administrateur (`X-Admin-Token`) ;
  l'agent demande à Zimbra à qui il est, puis vérifie `getCertificateInfo` sur le serveur pour lire. La console n'a
  aucun droit à elle, et l'agent aucun jeton à lui.
- **Ce que la page montre**, lu ensemble à l'agent :
  - en tête, les certificats en service aujourd'hui (0.8.7), lus sans l'agent (plus bas, « En service
    aujourd'hui ») ;
  - puis le renouvellement du certificat de l'agent (plus bas, « Le renouvellement ») ;
  - la fenêtre des redémarrages de LDAP et de mailboxd, à l'heure du serveur, et le redémarrage qui l'attend : depuis
    quand, jusqu'à quand LDAP et mailboxd servent encore l'ancien certificat, l'empreinte attendue, un essai, une
    fenêtre manquée ;
  - la dernière opération : l'action, l'environnement, les noms, l'étape, le résultat et le message de l'agent, les
    empreintes du certificat et du précédent, un retour, et les ports vérifiés ;
  - les 50 dernières lignes du journal de l'agent, la plus récente d'abord, avec l'administrateur nommé par Zimbra.
- **Un refus** : faute d'un droit, la page le nomme (403) ; un jeton que l'agent ne prend plus ferme la session. Une
  autre erreur reste dans son bloc, et l'autre bloc se montre : un journal qui ne se lit pas, un agent qui ne répond
  pas (`systemctl status fluid-ng-admin-acme`). Le message de l'agent est montré, coupé à 512 caractères.
- **L'agent absent** (pas de socket) : la page le dit. Ailleurs que sur le serveur de la console, elle renvoie à la
  console de ce serveur (409).
- **Au journal** : une lecture refusée, ou qui échoue, sous `certificate.state` ; une lecture réussie n'y est pas.
- **Le compte**, un par environnement (« Compte de production », « Compte d'essai ») :
  - enregistré, la page dit quand, par qui, le contact et les conditions acceptées ;
  - sinon, elle montre les conditions du moment, que l'agent lit dans l'annuaire, avec une case à cocher, et propose
    le contact `cert@<domaine par défaut>`, facultatif. Sans conditions dans l'annuaire, rien ne s'enregistre ;
  - la console refuse d'abord, sans rien demander à l'agent, une case non cochée, des conditions qui ne sont pas une
    adresse `https://`, et un contact qui n'est pas une seule adresse sans nom (400) ;
  - puis la seconde confirmation, l'audit (`certificate.acme.account`), et l'agent, qui vérifie `generateCSR` et
    `installCertificate` sur le serveur. Si les conditions ont changé entre-temps, la page montre les nouvelles, la
    case décochée (409).
- **Les contrôles** (« Contrôler ») :
  - l'environnement, la taille de la clé (2048, 3072 ou 4096 bits), et d'autres noms : séparés par des fins de ligne,
    des espaces, des virgules ou des points-virgules, mis en minuscules, 100 au plus, de 253 caractères au plus, en
    ASCII (un nom accentué s'écrit sous sa forme `xn--`). La console ne juge pas les noms : la règle de l'agent le
    fait. Elle refuse une demande de plus de 4 Kio, que l'agent ne lirait pas ;
  - ils ne changent rien : pas de seconde confirmation. Ils sont à l'audit (`certificate.acme.checks`), parce qu'ils
    interrogent le DNS public et sondent la route des défis, et durent 5 min au plus ;
  - le récapitulatif montre chaque nom, son verdict, sa raison, les vues et les sondes ; les notes de la règle ; ce
    qui entre et ce qui sort par rapport au certificat déployé ; ce qui est en service ; la fenêtre et la prochaine ;
    et jusqu'à quand LDAP et mailboxd servent encore l'ancien certificat ;
  - sans compte pour l'environnement, la page renvoie au compte (409) ;
  - pendant les contrôles, la page le dit (0.8.7) : « Contrôles en cours… » sous le formulaire (`role="status"`),
    dont le bouton attend. La page attend le récapitulatif, et la quitter arrête les contrôles : l'agent le dit au
    journal ([certificats.md](certificats.md) § 6.3). Sans JavaScript, rien ne s'affiche, et la page attend de même ;
  - **le proxy en mode `https`** (0.8.7). La console lit `zimbraReverseProxyMailMode` du serveur en valeur
    effective : la sienne, ou à défaut la globale. En `https`, rien n'écoute sur le port 80, et Let's Encrypt ne
    peut pas valider par HTTP-01 :
    - la carte des contrôles le dit, et renvoie aux réglages TLS du serveur pour le passer en mode `redirect` ;
    - ni les contrôles ni « Commander de nouveau » ne sont offerts. Le compte, l'auto-signé et le certificat
      commercial le restent ;
    - un mode que la console ne lit pas ne bloque rien : la sonde de la route, par l'agent, reste la garde ;
    - un refus de la route alors que le mode est `https` en nomme la cause.
- **La commande**, sous le récapitulatif :
  - une case par nom proposé, cochée. Le nom du serveur est toujours dans le certificat : sa case est grisée ;
  - pour « Obtenir » et « Renouveler », le renouvellement du certificat ([certificats.md](certificats.md) § 6.5) :
    « automatique », coché d'office, ou « à la main ». L'essai n'en prend pas ;
  - « Essayer d'abord » fait toute la commande contre l'environnement d'essai, sans rien déployer, et demande le
    compte d'essai. Il laisse le récapitulatif pour la commande qui suit : la page Let's Encrypt le dit, tant qu'il
    est gardé, avec un lien « Reprendre le récapitulatif », toutes ses cases cochées ;
  - « Obtenir », ou « Renouveler » à sa place quand le certificat déployé est de Let's Encrypt, dans l'environnement
    du récapitulatif : l'organisation de son émetteur le dit (`Let's Encrypt`, ou `(STAGING) Let's Encrypt` en
    essai). « Obtenir » ou « Renouveler » prennent le récapitulatif : une autre commande demande d'autres contrôles ;
  - la console garde le récapitulatif dans la session, jusqu'à son échéance (10 min). Elle refuse d'abord, sans rien
    demander à l'agent, un récapitulatif qu'elle ne garde plus (409), un nom qu'il ne propose pas, « Renouveler »
    là où il n'est pas offert, des noms qui ne tiennent pas dans les 4 Kio de l'agent, et, pour « Obtenir » et
    « Renouveler », un mode qui n'est ni « automatique » ni « à la main » (400) ;
  - puis la seconde confirmation, pour les trois. Elle dit, d'après le récapitulatif : l'environnement, la taille de
    la clé et les noms ; le certificat remplacé, et une demande commerciale en attente qui serait perdue ; pour
    « Renouveler », les noms qui entrent et qui sortent ; ce qui se recharge tout de suite, et la fenêtre où LDAP et
    mailboxd redémarrent ; le mode du renouvellement ;
  - puis l'audit (`certificate.acme.try`, `certificate.acme.obtain` ou `certificate.acme.renew`, avec
    l'environnement, la taille, l'id du récapitulatif, les noms choisis et, pour « Obtenir » et « Renouveler »,
    l'empreinte du certificat remplacé et le mode), et l'agent, qui vérifie tout de nouveau ;
  - un refus de l'agent montre le récapitulatif de nouveau, avec son message ; sans compte, un lien vers lui. Un
    récapitulatif que l'agent n'a plus renvoie aux contrôles.
- **En service aujourd'hui**, carte en tête de la page (0.8.7) : ce que le serveur sert, quel qu'en soit
  l'émetteur.
  - Elle est lue comme la page Certificats la lit (`GetCertRequest`, droit `getCertificateInfo`), sans passer par
    l'agent.
  - Une ligne par certificat : les services qui le servent, ses noms, son émetteur, son expiration et son état.
    Un certificat servi par plusieurs services n'a qu'une ligne.
  - Elle est lue à chaque page entière, le retour des contrôles compris : quatre zmcertmgr de plus sur le
    serveur. Elle n'est pas relue avec le suivi.
  - Une lecture refusée, ou qui échoue, reste dans la carte, et le reste de la page s'affiche.
- **Le renouvellement**, carte qui suit : l'enregistrement que l'agent tient du dernier certificat qu'il a
  déployé ([certificats.md](certificats.md) § 6.5).
  - Elle montre le certificat (empreinte, environnement, fin, « expiré » quand elle est passée, et noms) ; le mode,
    qui l'a choisi et quand (« l'agent » pour un certificat obtenu avant la 0.8.4) ; l'échéance : « renouvellement
    prévu le … » en automatique, « à renouveler à partir du … » à la main, suspendue en dérive ; les échecs de suite,
    le prochain essai et la raison du dernier ; les noms saisis, redemandés à chaque renouvellement, et les
    décochés, laissés dehors ; pour un certificat obtenu avant la 0.8.4, la date de sa reprise. Sans
    enregistrement, elle dit qu'une commande en fait un.
  - Des échecs à moins de 7 jours de la fin s'affichent aussi en haut de la page.
  - « Passer à la main » ou « Passer en automatique » : la console relit l'enregistrement et refuse d'abord, sans
    rien demander à l'agent, un mode inconnu (400), l'absence d'enregistrement, le mode que le certificat a déjà, et
    « automatique » pour un certificat en dérive ou retiré (409). Puis la seconde confirmation, qui dit ce qui
    change ; vers l'automatique avec une échéance passée, que le renouvellement part dans la minute. Puis l'audit
    `certificate.acme.mode` (`avant` : le mode et l'empreinte ; `apres` : la commande et, quand l'agent l'a pris,
    le nouveau mode) ; puis l'agent, qui juge de nouveau. Un refus reste dans la carte, avec son message.
  - En dérive, la carte dit l'empreinte que sert le port 443, et propose « Commander de nouveau », qui mène aux
    contrôles, et, en automatique, « Laisser », qui passe le certificat à la main par le même geste. Retiré : la
    date, et « Commander de nouveau ».
  - Elle n'est pas relue avec le suivi : elle suit au rechargement de la page.
- **Le suivi** : après une commande, un rechargement, un auto-signé ou un retrait, la page montre la fenêtre, le
  redémarrage qui attend, l'opération en cours et le journal de l'agent, relus toutes les 2 s, jusqu'à la fin de
  l'opération. Les formulaires ne sont pas relus : une saisie en cours reste. L'audit dit que l'agent a pris la
  commande ; comment elle finit, c'est la ligne `fin` du journal de l'agent, sous la même `commande`. Sans
  JavaScript, rechargez la page.
- **Les délais de la console** : 15 s pour une lecture et pour une commande, que l'agent prend avant de la faire,
  40 s pour la lecture du retrait, 2 min 15 s pour le compte, 5 min 15 s pour les contrôles. Au-delà, la page dit
  que l'agent n'a pas répondu à temps (504).
- **L'audit d'une action** porte, dans `apres`, l'id que l'agent donne à la demande (`commande`, l'en-tête
  `X-Commande`) : les lignes du journal de l'agent portent le même. Les contrôles y ajoutent l'id du récapitulatif et
  les noms proposés.
- **La fenêtre, « Maintenant », « Recharger »** :
  - la fenêtre : le début, de 0 à 23 h, et la durée, de 1 à 4 h, préremplis avec la fenêtre de l'agent (03:00 pour
    1 h sans état lisible). La console refuse d'abord, sans rien demander à l'agent, ce qui n'est pas un nombre ou
    sort de ces bornes (400). L'agent répond avec la fenêtre prise, qui doit être celle demandée ;
  - « Redémarrer maintenant » redémarre LDAP, puis mailboxd, hors de la fenêtre : le service est coupé une minute
    environ, cette console comprise. La page ne suit pas ce redémarrage, puisque pendant que mailboxd redémarre, ni
    Zimbra ni l'agent ne lui répondent : elle le dit, et il faut la recharger ensuite pour en voir la fin ;
  - « Recharger le proxy et le MTA » (`zmproxyctl reload`, puis `postfix reload`, par l'agent) les met sur le
    certificat déployé, sans coupure. C'est le geste d'après un certificat commercial.
- **Le certificat auto-signé** : d'autres noms, lus comme ceux des contrôles, le nom du serveur toujours le premier ;
  la durée, 365 jours par défaut, de 1 à 3650 ; la taille de la clé. La console refuse d'abord une durée ou une
  taille hors bornes, plus de 100 noms avec celui du serveur, et une demande de plus de 4 Kio (400) ; la règle des
  noms, c'est l'agent. Signé par l'autorité de Zimbra, que les navigateurs ne reconnaissent pas, il remplace le
  certificat en service ; un jeu commercial en service est gardé comme précédent. Le proxy et le MTA le prennent tout
  de suite, LDAP et mailboxd dans la fenêtre.
- **Pour ces quatre actions** : la seconde confirmation, qui dit ce que l'action coupe ou remplace ; l'audit
  (`certificate.window` avec la fenêtre demandée, `certificate.restart`, `certificate.reload`,
  `certificate.self_signed` avec les noms, la durée et la taille) ; puis l'agent, qui vérifie `generateCSR` et
  `installCertificate` sur le serveur. L'agent ne fait qu'une action à la fois : pendant une autre, il répond
  « occupé ». Un refus de la console ou de l'agent reste dans la carte de l'action, avec ce qui a été saisi ; un
  droit manquant et une session refusée, comme ailleurs.
- **« Retirer »** mène à une page à part, qui montre ce qui servira après le retrait. Elle n'est pas lue à chaque
  vue de la page Let's Encrypt : chaque lecture lance le geste `etat` de l'agent, qui prend le verrou des actions
  (« occupé » pendant une autre). Une lecture réussie n'est pas journalisée ; un refus, une fois. La page montre :
  - le certificat déployé : son empreinte, son émetteur, sa fin et ses noms ;
  - chaque précédent que l'agent garde, avec ses noms, son émetteur et sa fin, et « Remettre ce précédent ». Un
    précédent qui finit dans moins de 7 jours est montré sans bouton : le geste `revenir` le refuserait. Le
    certificat déployé est gardé comme précédent à sa place. Sans précédent, la page dit qu'aucun n'est gardé, et
    que revenir à un auto-signé, c'est poser un auto-signé neuf aux mêmes noms ;
  - l'auto-signé aux noms du déployé, le nom du serveur en tête, sans noms à saisir : la durée et la taille de la clé,
    comme plus haut. Quand ces noms ne vont pas à un auto-signé, la page le dit avec le message de l'agent, sans
    formulaire.

  À l'envoi, la console relit ce que l'agent montre, et refuse d'abord, sans rien demander d'autre, une empreinte
  qu'il ne liste pas ou un précédent à moins de 7 jours (409), une durée ou une taille hors bornes (400), des noms
  qui ne vont pas à un auto-signé (409). Puis la seconde confirmation, qui dit ce qui servira ; l'audit
  `certificate.acme.withdraw` (`avant` : `vers`, et `empreinte`, ou `jours` et `taille`) ; l'agent, qui relit
  lui-même ce qui est en service après avoir pris la demande, et décide : son refus se lit dans la dernière
  opération de la page Let's Encrypt, où le retrait mène. Le certificat retiré n'est pas révoqué, et le compte reste.

## Démo

```sh
go run ./cmd/admin -demo -ecoute 127.0.0.1:7098 -audit /tmp/audit-demo.jsonl
```

Puis `http://127.0.0.1:7098/ngadmin/`. N'importe quel mot de passe, et le code `123456` :

| Compte | Ce qu'il montre |
|---|---|
| `admin@exemple.test` | administrateur global : tout est permis |
| `domaine@filiale.test` | administrateur délégué de `filiale.test`, quota plafonné à 100 Mo : la démo rejoue les refus du serveur |
| `assistance@exemple.test` | administrateur délégué sans droit à lui : ceux du rôle `support@exemple.test` (rôle « Assistance » de la conception) ; « Nouveau rôle » et « Donner un rôle » s'essaient sur lui |
| `sans2fa@exemple.test` | refusé : le serveur ouvrirait la session sur le seul mot de passe |
| `zcs-ng-exporter@exemple.test` | refusé : compte technique, sans second facteur |

Les droits d'un administrateur délégué de la démo viennent de ses grants, comme sur un serveur : un domaine, de
`domainAdminRights` sur lui, à son compte ou à un rôle dont il est membre, même par un groupe ; une classe de service,
de `domainAdminCosRights` sur elle ; le quota qu'il donne, de son `zimbraDomainAdminMaxMailQuota`. Un délégué fait
par « Nouvel administrateur délégué » n'entre pas dans la démo : son second facteur s'active dans le webmail, qu'elle
n'a pas ; sa fiche, jusqu'à ses « Droits effectifs », montre ce qu'il tient.

Dans `exemple.test`, `sarah.dubois` et `noah.bonnet` sont bloqués par des échecs de connexion, et
`camille.bernard` a deux sessions webmail et une IMAP : de quoi essayer « Sessions et verrou ». Deux serveurs :
`mail.exemple.test`, auquel la console parle, et `archive.exemple.test`, sans MTA ni LDAP.

Sans `-audit`, en démo, le journal ne va qu'à la sortie d'erreur.

Pour les essais dans Chrome, prendre un mot de passe aléatoire : avec un mot de passe connu comme « demo », Chrome
ouvre son alerte « mot de passe compromis », qui bloque l'onglet sans rien montrer à un agent qui le pilote.

## Contre un serveur Zimbra

```sh
fluid-ng-admin -zimbra https://127.0.0.1:7071 -zimbra-nom mail.exemple.fr -zimbra-ca /chemin/ca.pem \
  -audit /var/log/fluid-ng/admin/audit.jsonl -proxy 127.0.0.1 -ecoute 127.0.0.1:7094
```

| Option | Rôle |
|---|---|
| `-zimbra` | API d'administration de mailboxd. HTTPS, sauf vers la machine elle-même |
| `-zimbra-nom` | nom que doit porter le certificat, quand `-zimbra` désigne 127.0.0.1 |
| `-zimbra-ca` | autorité à joindre à celles du système, souvent celle de Zimbra (`ca.pem`) ; vide : seulement le système |
| `-audit` | journal d'audit ; **obligatoire** avec `-zimbra` : la console n'agit pas sans trace |
| `-proxy` | proxys de confiance (le nginx de Zimbra) : sans lui, l'adresse des administrateurs est perdue. `unix` : qui arrive par le socket |
| `-prefixe` | chemin public, `/ngadmin` par défaut |
| `-ecoute` | adresse d'écoute ; `systemd` : le socket que systemd transmet (le paquet) |
| `-sante` | demande `/healthz` à une console lancée (`unix:/chemin` ou `hôte:port`), puis s'arrête |
| `-eas` | socket de fluid-ng-eas pour la console (`unix:/run/fluid-ng-eas/admin.sock`) : les appareils ActiveSync |
| `-acme` | socket de l'agent Let's Encrypt pour la console, `unix:/run/fluid-ng-admin-acme/console.sock` par défaut ; vide : sans lui |

Installé par le paquet, tout cela est réglé : voir [le paquet](paquet.md).

En parlant à mailboxd depuis 127.0.0.1, la console fait passer l'adresse de l'administrateur dans
`X-Forwarded-For`, et Zimbra la prend en compte (adresse de confiance par défaut).

## Journal d'audit

- Une ligne JSON par événement, chacune avec l'empreinte SHA-256 de la précédente (`prec`).
- Toute écriture fait deux lignes : `intention`, avant d'appeler Zimbra, puis `resultat`. Si l'intention ne peut
  pas s'écrire, la console répond 503 et n'appelle pas Zimbra.
- **`avant` et `apres` d'une modification** d'un compte, d'un domaine, d'un serveur ou de la configuration globale
  portent les valeurs propres de l'objet : ce qui est posé sur lui, sans ce qu'il tient de sa classe de service ou de
  la configuration globale (`null` : rien de posé, la valeur est héritée). `apres` vient d'une seconde lecture de
  l'objet, faite une fois le changement passé (0.8.8). Une valeur rendue à sa classe s'écrit donc `null`, et non
  avec la valeur de la classe.
- **Une telle modification à `ok` sans `apres`** : le changement est fait, mais la seconde lecture n'a pas répondu.
  La console ne dit pas d'échec pour un changement fait, et n'écrit pas de valeur qu'elle n'a pas lue (0.8.8).
- Ailleurs, `apres` ne vient pas d'une seconde lecture :
  - la création d'un compte (`account.create`) écrit ce qui a été envoyé, le mot de passe masqué (`set`) ;
  - la modification d'une classe de service écrit la réponse de Zimbra : une classe n'hérite de rien ;
  - les gestes qui ne relisent rien, comme le déploiement d'un certificat commercial (`certificate.deploy`) ou les
    entrées d'un lot, n'ont pas d'`apres` : son absence n'y dit rien.
- Jamais de mot de passe, de jeton ni de secret : la liste des attributs masqués est testée
  (`TestSensitiveAttributes`).
- Vérifier la chaîne, du fichier le plus ancien au plus récent :

  ```sh
  fluid-ng-admin audit verifier audit.jsonl.1 audit.jsonl
  ```

- Rotation : renommer le fichier, puis envoyer `SIGHUP`. La console rouvre le fichier sous son nom et y écrit d'abord
  une ligne `journal.join` (`journal.raccord` dans les journaux plus anciens), qui porte l'empreinte de la dernière
  ligne de l'ancien. Arrêtée pendant la rotation, elle reprend la chaîne au dernier fichier tourné
  (`audit.jsonl-AAAAMMJJ-<secondes>`).
- Une ligne `console.start` à chaque démarrage, `console.stop` à l'arrêt.
- **Les noms des actions sont en anglais après la console 0.10.3**, comme les valeurs qu'elle écrit
  (`set`, `changed`, `reset`, et le détail d'une page de file : `queue deferred, from 0, filter …`). Jusqu'à la
  0.10.3 comprise, ils étaient en français : un filtre de journald (`FLUIDNG_AUDIT_ACTION=…`) ou une règle de
  supervision posés sur un ancien nom ne trouvent plus rien, et sont à reprendre avec la table ci-dessous. Les
  anciennes lignes gardent leur nom, et `audit verifier` les lit toujours. Les noms de la connexion, de la déconnexion, des
  certificats et de l'agent de certificats (`connexion`, `deconnexion`, `certificat.*`, `agent.*`), que la 0.10.3
  et la 0.11.0 écrivaient encore en français, changent à la console 0.11.1 : voir la seconde table. Ne changent pas :
  les clés des champs (`intention`, `resultat`, `avant`, `apres`…) ni les champs de journald de l'agent
  (`FLUIDNG_ACME_*`), qui suivront ensemble. Les deux lignes de la chaîne avaient changé avant,
  dès la GA 138 : `journal.join` et `journal.resume`.

  | Nom après la 0.10.3 | Nom jusqu'à la 0.10.3 |
  |---|---|
  | `account.activesync` | `compte.activesync` |
  | `account.alias.add` | `compte.alias.ajouter` |
  | `account.alias.remove` | `compte.alias.retirer` |
  | `account.create` | `compte.creer` |
  | `account.delete` | `compte.supprimer` |
  | `account.device.wipe` | `compte.appareil.effacer` |
  | `account.devices.view` | `compte.appareils.consultation` |
  | `account.forwarding` | `compte.transfert` |
  | `account.modify` | `compte.modifier` |
  | `account.password` | `compte.motdepasse` |
  | `account.rename` | `compte.renommer` |
  | `account.second_factor.reset` | `compte.second_facteur.effacer` |
  | `account.sessions.close` | `compte.sessions.fermer` |
  | `account.sessions.view` | `compte.sessions.consultation` |
  | `account.unlock` | `compte.deverrouiller` |
  | `account.view` | `compte.consultation` |
  | `administrator.ceiling` | `administrateur.plafond` |
  | `administrator.name` | `administrateur.nommer` |
  | `administrator.remove` | `administrateur.retirer` |
  | `administrator.view` | `administrateur.consultation` |
  | `alias.remove` | `alias.retirer` |
  | `batch.stop` | `lot.arreter` |
  | `console.start` | `console.demarrage` |
  | `console.stop` | `console.arret` |
  | `cos.copy` | `cos.copier` |
  | `cos.modify` | `cos.modifier` |
  | `domain.create` | `domaine.creer` |
  | `domain.delete` | `domaine.supprimer` |
  | `domain.modify` | `domaine.modifier` |
  | `domain.remote_wipe` | `domaine.effacement_distance` |
  | `list.delete` | `liste.supprimer` |
  | `queue.delete` | `file.supprimer` |
  | `queue.requeue` | `file.relancer` |
  | `queue.requeue_all` | `file.relancer_tout` |
  | `queue.view` | `file.consultation` |
  | `resource.delete` | `ressource.supprimer` |
  | `right.grant` | `droit.accorder` |
  | `right.revoke` | `droit.retirer` |
  | `rights.view` | `droits.consultation` |
  | `role.create` | `role.creer` |
  | `role.give` | `role.donner` |
  | `role.remove` | `role.retirer` |
  | `role.view` | `role.consultation` |
  | `server.modify` | `serveur.modifier` |
  | `settings.modify` | `reglages.modifier` |
  | `sign_in.refused` | `connexion.refusee` |

  Les noms que la 0.10.3 et la 0.11.0 avaient laissés en français passent à l'anglais à la console 0.11.1 (une règle
  ou un filtre posé sur l'ancien nom est à reprendre) :

  | Nom après la 0.11.0 | Nom jusqu'à la 0.11.0 |
  |---|---|
  | `agent.start` | `agent.demarrage` |
  | `agent.stop` | `agent.arret` |
  | `certificate.acme.account` | `certificat.acme.compte` |
  | `certificate.acme.checks` | `certificat.acme.controles` |
  | `certificate.acme.mode` | `certificat.acme.mode` |
  | `certificate.acme.obtain` | `certificat.acme.obtenir` |
  | `certificate.acme.renew` | `certificat.acme.renouveler` |
  | `certificate.acme.try` | `certificat.acme.essai` |
  | `certificate.acme.withdraw` | `certificat.acme.retirer` |
  | `certificate.csr` | `certificat.csr` |
  | `certificate.deploy` | `certificat.deployer` |
  | `certificate.reload` | `certificat.recharger` |
  | `certificate.restart` | `certificat.redemarrer` |
  | `certificate.self_signed` | `certificat.autosigne` |
  | `certificate.state` | `certificat.etat` |
  | `certificate.window` | `certificat.fenetre` |
  | `sign_in` | `connexion` |
  | `sign_out` | `deconnexion` |
- L'adresse de l'administrateur, au journal, est celle que nginx donne par `X-Forwarded-For`, sur le socket de la
  console. Ce socket est ouvert au compte zimbra (`SocketGroup=zimbra`) : l'adresse vaut tant que ce compte n'est pas
  compromis, et pas au-delà.
- Une écriture qui échoue (disque plein) arrête le journal : plus rien ne s'écrit, et la console n'agit plus, jusqu'à
  son redémarrage. Au démarrage, une dernière ligne coupée est terminée, et une ligne `journal.resume`
  (`journal.reprise` dans les plus anciens) reprend la chaîne à la dernière ligne entière ; `audit verifier` laisse
  passer cette paire, et le dit.
- Les lectures vont au journal, en une ligne : la fiche d'un compte (`account.view`), d'un administrateur, ses
  sessions, les droits d'un objet (`rights.view`), la fiche d'un rôle (`role.view`), la page d'une liste
  (`list.view`), et chaque page
  d'une file d'attente (`queue.view`, avec la file, la page et le filtre), qui montre expéditeurs,
  destinataires et sujets.
- Un seul écrivain : la console verrouille son journal (`flock`), une seconde console sur le même fichier refuse
  de démarrer.
- Sous systemd, chaque ligne part aussi dans journald, avec ses champs (`FLUIDNG_AUDIT_ACTION`…). Ailleurs, sur la
  sortie d'erreur.
- Ajout seul, propriétaires, rotation et rétention : posés par le paquet, voir [le paquet](paquet.md#le-journal-daudit).

## Ce que fait la console de son côté

- **Second facteur exigé** : si `AuthRequest` rend directement un jeton définitif, la console le révoque aussitôt
  (`EndSessionRequest`), n'ouvre pas de session, et l'écrit au journal.
- **Le jeton Zimbra reste dans la console** : le navigateur n'a qu'un identifiant de session aléatoire
  (`ngadmin_session`, `HttpOnly`, `SameSite=Strict`). 30 minutes d'inactivité, 8 heures au plus. Une session finie est
  retirée chaque minute, sans attendre le navigateur, et son jeton révoqué chez Zimbra ; à l'arrêt de la console,
  toutes le sont.
- **Le serveur juge** : la console lit les droits effectifs pour griser ce qui n'est pas permis, et affiche le refus
  du serveur avec sa réponse en détail.
- **Les secrets écartés dès la lecture** : la console écarte au décodage les attributs qui signent, chiffrent ou
  authentifient : la clé qui signe les jetons (`zimbraAuthTokenKey`), les clés privées de l'autorité et des
  certificats (`zimbraSslCaKey`, `zimbraSSLPrivateKey`), la clé de préauthentification, les mots de passe de
  liaison LDAP (`secretAttrs`, `internal/zimbra/admin.go`). `GetAllConfig` et `GetAllServers` n'acceptent pas de
  liste d'attributs : la console reçoit donc leur réponse entière, et en écarte ces attributs. Ils n'entrent dans
  aucun objet, ne s'affichent ni ne s'écrivent.
- **Aucune page gardée par le navigateur** : `hx-history="false"` empêche htmx de copier les pages dans
  `sessionStorage`. Cela supprime aussi les violations de CSP que WebKit signalait en clonant les contrôles de
  formulaire pour ce cache.
- **CSP stricte** : aucun script ni style en ligne, ce que vérifie un test sur les gabarits.
  WebKit signale pourtant une violation `style-src-attr` pour chaque `<select>` d'une page chargée en entier
  (pas après un échange htmx) : il le fait aussi sur une page statique qui n'a qu'un `<select>` et la même CSP.
  C'est le moteur, pas la console ; rien n'est bloqué, et les listes s'affichent normalement.
- **Le compte d'un administrateur**, global ou délégué : changer ses attributs, son transfert ou son mot de passe,
  le débloquer, fermer ses sessions passe par la seconde confirmation. Pour le mot de passe, la confirmation vient d'abord, seule,
  puis le nouveau mot de passe se saisit de nouveau : la console ne le garde pas et ne le remet jamais dans une page.
  Un délégué qui ne peut pas lire les deux marques d'un compte (`zimbraIsAdminAccount`,
  `zimbraIsDelegatedAdminAccount`) est traité comme si le compte était celui d'un administrateur.
- **Une page se lit depuis la console**, ou quand l'administrateur l'ouvre : adresse saisie, favori, lien suivi d'un
  clic depuis un autre site (`Sec-Fetch-Site`, `Sec-Fetch-Mode`, `Sec-Fetch-User`). Une page chargée comme ressource
  d'une autre (image, cadre, script, style), ou toute autre requête venue d'un autre site, reçoit un refus et un lien,
  sans que la session soit prolongée ni qu'une lecture aille au journal. Les cookies `SameSite=Strict` ne suffisent
  pas : un site ne tient pas compte du port, et le webmail sur 443 est du même site que la console sur 9071.
- **Ce qu'un formulaire envoie est du texte** : aucun caractère de contrôle, une seule ligne hors des zones de texte,
  et au plus 1 024 caractères par ligne, sinon rien ne part. Les relais (`zimbraMtaRelayHost`,
  `zimbraMtaFallbackRelayHost`) prennent la forme `hôte[:port]` ou `[hôte]:port`, et les serveurs SMTP de mailboxd
  (`zimbraSmtpHostname`) un nom d'hôte ou une adresse.
- **Le jeton CSRF d'une session** est dérivé de son identifiant, par une clé tirée au démarrage : un cookie posé par
  une autre page du même hôte ne vaut rien. Seules les pages de connexion gardent le double envoi (cookie et champ).
  Toute écriture doit venir de la console elle-même : `Sec-Fetch-Site: same-origin`, ou, d'un navigateur qui n'envoie
  pas Fetch Metadata, un en-tête `Origin` qui nomme l'hôte de la console.
- **Le limiteur des connexions** est celui du webmail (`internal/httpsec`), avec les règles de la console : 5 essais
  par couple adresse et compte en 15 minutes, 15 par adresse, 30 par compte en une heure. Plein, il ne se vide
  jamais : il retire les comptes échus, puis le moins récemment touché de ceux qui ne bloquent personne, et un compte
  arrivé à sa limite seulement s'il ne reste que ceux-là. Un nouvel essai n'attend jamais faute de place. En IPv6, la
  règle par adresse compte par /48, le couple par /64.

## Pas encore fait

- Supprimer ou renommer un rôle, changer ses attributs ; imbriquer des groupes, une liste dans une liste comprise.
- Le reste de la tranche 3 : le lien vers Grafana (conception, § 6.3) ; un certificat auto-signé, ou déployé sur un
  autre serveur que celui de la console ;
  les sessions des autres serveurs de boîtes ; les volumes et les ports des serveurs, en écriture.
- Le reste de la tranche 2 : ressources, lecture du journal d'audit dans la console.
- La mise en commun du CSRF et de l'adresse client avec le front (`internal/httpsec`, qui porte déjà le limiteur),
  et de l'écoute systemd et de `-sante` avec EAS (`cmd/admin/listen.go`).
- Le point d'inclusion `*.admin.conf` dans le zimbra-proxy de l'archive : intégré sur la branche `fluid-ng-admin` de
  Fluid-NG, pas encore dans une archive construite ([le paquet](paquet.md#la-route-et-le-point-dinclusion)).
- L'essai contre un vrai serveur : [essais-vm.md](essais-vm.md), pour la VM FOSS.
