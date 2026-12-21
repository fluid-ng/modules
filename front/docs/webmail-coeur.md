# Le webmail sur le cœur de Fluid-NG

Le front lit le courrier de Zimbra (`-zimbra`), ou, depuis cette version, celui du cœur de Fluid-NG (`-core`). Les deux
sources s'excluent, et avec `-demo` : le front en veut une, pas plus.

## Brancher le front sur le cœur

```
front -core /run/fluid-ng/web.sock
```

- `-core` est le chemin **absolu** de la prise Unix que le cœur garde pour le webmail (`ZCSNG_WEB_SOCKET` chez le cœur).
  Le cœur la crée avec le groupe `ZCSNG_WEB_GROUP` : l'utilisateur qui fait tourner le front doit en être membre.
- Le cœur veut l'adresse du navigateur à chaque appel (il compte les essais et les verrous par elle). Le front la lui
  donne, y compris pour une adresse de boucle locale (derrière nginx, avec `-proxy`).
- `/healthz/zimbra` et `-sante` interrogent le cœur, et disent la même chose qu'avec Zimbra.
- Les adresses de la Session JMAP (appel, téléchargement, flux d'événements) sont bâties sur l'adresse publique du cœur :
  sur la prise, le front n'en garde que le chemin.

## Ce que le webmail lit au cœur

| Geste | Comment |
|---|---|
| Connexion, code du second facteur, déconnexion | l'échange du cœur (`/auth/login`, `/auth/code`, `/auth/logout`) ; le jeton reste côté front |
| Mot de passe, second facteur, mots de passe d'application, codes de secours | l'API du compte ; trois gestes demandent le mot de passe et le code de nouveau (preuve récente) |
| Dossiers, droits, non lus, espace, identité | `Mailbox/get`, `Quota/get`, `Identity/get` |
| Liste d'un dossier | `Email/query` en fils, ou en messages, puis `Thread/get` : le décompte et le non lu d'un fil sont ceux de son dossier (corbeille et indésirables à part) |
| Conversation, message | `Thread/get`, `Email/get` : les messages non lus et le dernier s'ouvrent, les autres restent repliés |
| Recherche | la ligne du webmail traduite en filtre `Email/query` |
| Pièce jointe, message original | le téléchargement de la Session |
| Changements | la source d'événements du cœur (`closeafter=state`, un ping toutes les 30 s) |

### La recherche

`de:`, `à:`, `cc:`, `bcc:`, `objet:`, `dans:` (un dossier par son nom, son chemin ou son rôle), `avant:`, `après:`,
`taille:`, `a:pj`, `est:…` (lu, non lu, suivi, répondu, transféré, brouillon), les mots simples (texte), `NOT` et le
moins. La corbeille et les indésirables ne sont cherchés que si la ligne nomme un dossier.

Ce que le webmail ne traduit pas encore en condition du cœur, il le dit (« pas offert à ce compte ») au lieu de l'oublier :
une étiquette (le cœur a des étiquettes, `Tag/*`, que le front ne lit pas encore), un genre de pièce jointe (`pj:`),
`est:invitation`, `est:envoye`, `est:recu`, les opérateurs de Zimbra (`is:`, `has:`…), `OR` en capitales et les
parenthèses hors des guillemets. Une ligne que le cœur refuse (plus de 32 mots, un texte de plus de
1024 octets) se dit « trop longue ou non comprise ».

**Le début d'un mot n'est pas cherché** : « agricol » ne trouve pas « agricole ». Le cœur lit les mots de son index
entiers.

### Les limites de la lecture

- Un corps de plus de 512 Kio est lu coupé, et dit coupé.
- Le cœur donne au plus `maxObjectsInGet` objets à la fois (500 par défaut, lu dans la Session) : une page de dossier ou
  une conversation plus longues se lisent par morceaux. Les corps se lisent par quatre messages, et une réponse du cœur
  de plus de 64 Mio est une erreur dite, jamais une réponse tronquée.
- Le cœur garde huit flux d'événements ouverts au plus par compte, et le front douze par compte : au-delà, un onglet se
  passe des nouvelles en direct, sans erreur.
- Le front ne lit pas encore, et ces champs restent vides : l'importance d'un message, ses étiquettes (le cœur offre
  `Tag/get` et les mots-clés ; l'importance se lit dans les en-têtes qu'il donne), les messages joints, l'invitation et le
  partage reçus. Un message d'invitation s'affiche comme un message ordinaire.

## Ce qui n'est pas encore offert

Tout ce qui n'est pas dans le tableau (écrire et envoyer, classer, supprimer, l'agenda, les contacts, les fichiers, les
réglages autres que ceux de la sécurité) répond « pas offert à ce compte » : la source dit non, la
page le dit, ce n'est pas une panne et rien n'est journalisé comme telle, sauf les lignes qui disent qu'un accès reste ouvert dans le compte (une application connectée qu'on n'a pas pu retirer). Ouvrir un message ne le marque pas lu : le cœur n'offre pas encore ce geste, le message reste non lu. Les partages auxquels le compte est abonné se lisent,
comme ses propres dossiers (section suivante).

## Les dossiers partagés

La Session du cœur liste, après le compte propre, chaque compte qui partage avec lui quelque chose à quoi il est abonné, ou
dont une ligne couvre tout le compte (RFC 9670, 1.4) : son nom est l'adresse du propriétaire. Un compte listé donne tous les
dossiers que le compte y voit, abonné ou non ; le webmail ne montre que ceux auxquels il est abonné (les autres sont dans la
page des partages reçus), après les dossiers du compte : la racine de chaque
partage (un dossier abonné dont le parent n'est pas abonné, ou que le cœur dit sans parent) porte le nom du dossier, ses sous-dossiers en dessous, avec le propriétaire
et les droits que donne `myRights`. Les identifiants d'un partage s'écrivent `compte:identifiant` (dossier, conversation,
message) : le front n'a qu'une chaîne par objet, et le cœur veut le compte de chaque appel. Lire la liste d'un dossier
partagé, ouvrir une conversation ou un message, télécharger une pièce jointe ou l'original se font dans le compte du
partage ; un compte que la Session ne liste pas n'est pas trouvé, sans que le cœur soit interrogé. La recherche et les
messages suivis ne couvrent que le compte propre. Le cœur ne donne ni quota ni identité pour un compte partagé : ils
restent ceux du compte propre.

Les partages que le compte n'a pas encore acceptés se lisent dans l'annuaire du cœur (`Principal/get` sans identifiants : le
principal d'un compte qui partage donne ce compte, abonné ou non), puis un `Mailbox/get` par compte dit les dossiers que le
compte y voit (ceux où il a le droit de lire) et s'il y est abonné. Ajouter un partage est un `Mailbox/set` qui met
`isSubscribed` : la Session liste alors le compte. L'annuaire est lu d'un coup, jusqu'à `maxObjectsInGet` principaux (500 par
défaut) ; au-delà, la page des partages reçus reste vide (le journal dit que l'annuaire est trop long), et le geste d'ajouter un partage, qui ne lit que le compte du propriétaire, marche encore. Un propriétaire que l'annuaire cache à ce compte n'est pas rendu : ses partages ne sont jamais listés. Ajouter un partage abonne le dossier seul, pas ses sous-dossiers.

Limites connues des dossiers partagés : la corbeille et les indésirables d'un partage ne sont pas écartés de ses conversations
comme ceux du compte propre ; et l'identifiant d'événement s'allonge d'environ 54 caractères par compte partagé, au-delà de 8
comptes il dépasse ce que le front accepte en retour d'une page, qui perd seulement le rattrapage à sa réouverture. Les appels
au cœur se coupent en requêtes de `maxCallsInRequest` appels (64 par défaut).

## L'essai de bout en bout

`essais/navigateur/coeur-parcours.json` joue, à la sonde WebKit, sur un front lancé avec `-core` : le mot de passe, le code,
la boîte de réception, l'ouverture d'un message, une recherche, une ligne que le front refuse avant le cœur (une étiquette), une ligne que le cœur
refuse (plus de 32 mots), la déconnexion. Il se
paramètre par `{{COMPTE}}`, `{{MOT_DE_PASSE}}`, `{{CODE}}` (le code du moment du compte d'essai, à calculer juste avant) et
`{{MOT}}` (un mot que le courrier du compte contient). Le compte d'essai a un second facteur et du courrier.
