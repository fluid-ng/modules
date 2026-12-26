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
| Identités et signatures (réglages « Personas » et « Signatures ») | `Identity/get` et `Identity/set` : voir « Les identités » |
| Liste d'un dossier | `Email/query` en fils, ou en messages, puis `Thread/get` : le décompte et le non lu d'un fil sont ceux de son dossier (corbeille et indésirables à part) |
| Conversation, message | `Thread/get`, `Email/get` : les messages non lus et le dernier s'ouvrent, les autres restent repliés |
| Recherche | la ligne du webmail traduite en filtre `Email/query` |
| Écrire, envoyer, classer, marquer, supprimer | `Email/set`, `EmailSubmission/set` et `Mailbox/set` : un brouillon est écrit dans Brouillons, un envoi retenu se reprend, les accusés de lecture et la marque répondu/transféré suivent |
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

### L'agenda

Le front lit et écrit les agendas du compte et ceux qu'on partage avec lui, leurs évènements et les occurrences d'une série (JMAP Calendars du cœur).
Le cœur étend 400 jours au plus, pour un agenda à la fois, et donne au plus `maxObjectsInGet` objets : le front interroge par agenda, par fenêtre
de 360 jours et par page.

- **Le fuseau horaire** est celui des préférences du cœur (réglable dans Réglages › Général), sinon celui de l'agenda par défaut, sinon celui du
  **serveur du front**. Ce dernier se lit dans la variable `TZ` du service (un nom de la base, `Europe/Paris`), et vaut UTC quand elle manque : un
  fuseau réglé seulement par le système (le lien `localtime`) n'est pas lu. Pour que les comptes sans fuseau lisent leur agenda à l'heure de Paris, il faut donc `Environment=TZ=Europe/Paris` dans
  l'unité du front.
- **Le premier jour de la semaine** vient de la langue et du pays de la personne (CLDR 49), sans réglage : lundi en français, dimanche en
  anglais des États-Unis.
- **L'écriture** n'envoie que ce que la personne a changé (un patch de l'évènement) ; une date d'une série se change ou se retire par
  son identifiant propre, et le cœur la pose en exception de la série. Le déplacement vers l'agenda d'un autre compte copie l'évènement
  là et détruit l'original. **Le cœur n'envoie pas encore les invitations** : les participants sont gardés dans l'évènement, sans en être
  prévenus, et les pages le disent avant le geste (le formulaire, la confirmation d'une suppression).
- **Répondre** à une invitation d'un évènement qui est dans l'agenda change la réponse du participant du compte, pour l'évènement ou pour une date ;
  elle n'est envoyée à personne, et la page le dit (pas de mot ni de silence offerts). Un message qui porte un fichier d'agenda garde son fichier, avec
  une ligne qui dit que répondre à l'invitation depuis le webmail n'est pas encore offert.
- **Partager un agenda** donne à un compte ou à une liste, ou à tout le domaine, la lecture (libre/occupé et évènements) ou l'écriture ;
  le droit de gérer n'est jamais donné.
- Le rappel d'un évènement s'écrit et se lit (une alerte), mais il n'est pas délivré : la fenêtre des rappels n'est pas offerte.
- Pas offerts, dits comme tels : les invitations reçues par courrier (y répondre depuis le message) et leur envoi, les disponibilités, les ressources, les
  abonnements, les tâches, les heures de travail, les pièces jointes d'un évènement, les étiquettes d'un évènement, « hors du bureau »
  (JSCalendar n'a pas ce mot).

### Les contacts émis

Le cœur ajoute lui-même, à chaque envoi, une carte par adresse nouvelle écrite par le compte, au carnet que nomment ses préférences (`autoAddEmailed` et
`emailedAddressBookId`) ; le webmail ne fait que lire et écrire l'option. Ce carnet est le « 13 » de Classic, sauf s'il est le carnet par défaut, qui reste
le « 7 ». L'option se lit active seulement si son carnet existe : le cœur l'oublie quand la personne le détruit, et rien ne s'ajoute plus. L'activer nomme
le carnet des préférences, ou en crée un au nom de sa langue ; la désactiver garde le carnet et ce qu'il contient. Les complétions de l'annuaire et des
partages ne sont pas offertes.

### Les contacts en CSV

Le cœur ne lit ni n'écrit de CSV : le webmail convertit lui-même, entre le fichier et les cartes qu'il lit et écrit déjà. Trois formats sont offerts, en
lecture et en écriture : celui de Zimbra (`zimbra-csv`), Thunderbird et Outlook 2003 ; les autres noms de Classic ne sont pas proposés, plutôt qu'un
fichier faux. Ce que la conversion garde :

- Les en-têtes sont lus en français et en anglais, et écrits dans la langue du compte (le français, sinon l'anglais). Les tables sont dans
  `internal/mail/csv_colonnes.txt` : celles du serveur Zimbra (Zimbra 10.1.21, GA 2444, relevées sur les exports en anglais et en français, qui sont dans
  `internal/mail/testdata/csv`) et les colonnes qu'écrit Thunderbird 162.0 (`AddrBookUtils.sys.mjs`, `importMsgs.properties`, Mozilla, MPL-2.0 ; en français et en
  anglais britannique, pas en anglais américain : un fichier de Thunderbird américain n'est reconnu que par les en-têtes qu'il a en commun). La table d'Outlook est celle
  du serveur (avec « Country/Region » d'Outlook 2007 et suivants), pas vérifiée sur un fichier qu'Outlook a écrit ; sa colonne « Name » / « Nom », que le serveur découpe, est laissée de côté. Le format et la langue sont ceux de la table dont la première ligne porte le plus d'en-têtes connus, et il faut au moins une colonne de nom
  (« Notes » ou « Email » ne suffisent pas). Un en-tête est comparé en NFC, sans casse, l'apostrophe typographique droite et les blancs ramenés à un.
- Un en-tête qui vient deux fois dans un fichier (« Ville », « Nom », « Titre ») se reconnaît à son rang parmi les mêmes : le premier est le premier de la table, le
  deuxième le deuxième. C'est juste pour un fichier entier ; pour un fichier coupé, le premier « Titre » est le préfixe de la personne (Outlook), et un fichier qui n'a que le groupe
  professionnel voit sa « Ville » lue comme celle du domicile. C'est la règle de Classic (`ContactCSV.toContact` : chaque en-tête prend la première colonne de la table, de même nom, qui n'a pas encore servi).
- Les colonnes laissées de côté sont dites après l'import : celles qu'une table connaît et que la fiche n'a pas (« Divers 1 »), et celles qu'aucune table ne connaît, par leurs
  noms (dix au plus, soixante caractères chacun, sans caractère de contrôle ni de direction), avec leur nombre ; les noms ne voyagent pas dans l'adresse de la page, qui ne porte que le nombre et un identifiant, lu une fois, par le compte qui a fait l'import. Un fichier d'une seule colonne connue et de plus de dix colonnes inconnues est refusé (une colonne connue et dix inconnues sont lues).
  Une ligne qui ne dit rien de connu est comptée parmi les refusées. Le séparateur est la virgule, ou le point-virgule des tableurs français (compté hors
  des guillemets sur la première ligne : c'est un écart à Classic, qui ne le lit pas). Dix mille lignes au plus. Une rue de plusieurs lignes est écrite entière dans sa première colonne, comme le fait le serveur.
- À l'export, Thunderbird est écrit avec la table du serveur, pas celle de Thunderbird 162 : le fichier doit repasser par Classic, qui lit celle-là. Thunderbird 162 écrit
  ses propres mots, que le webmail lit sans les écrire. Comment Thunderbird apparie les en-têtes à son propre import n'a pas été relevé : un export en français peut demander de faire
  l'appariement à la main dans Thunderbird.
- Les cartes sont créées par le cœur, autant à la fois qu'une requête en tient ; une carte refusée est comptée, les autres restent, et la page dit les nombres comme
  pour un fichier vCard. Une carte qui, seule, dépasse une requête est comptée refusée.
- À l'export, le fichier est en UTF-8 avec une marque d'ordre des octets (un tableur ne lit pas les accents sans elle) et des fins de ligne CRLF ; les groupes ne
  sont pas écrits, et un champ que le format n'a pas n'a pas de colonne. Ce n'est pas une sauvegarde : la vCard en est une.
- Une cellule qui commence par `=`, `+`, `-`, `@`, une tabulation ou un retour chariot reçoit une apostrophe, pour qu'un tableur ne l'exécute pas comme
  une formule ; un numéro de téléphone n'en reçoit pas. À l'import, l'apostrophe que le webmail a mise est retirée.

## Les identités

Sur le cœur, un persona est une identité du compte (RFC 8621, 6) : une adresse d'envoi, un nom affiché, une adresse de réponse, une copie cachée (`bcc`) et **une** signature, en HTML et en texte. Les réglages le disent en parlant d'identités, et n'offrent que ce que le cœur garde : pas de nom propre au persona, pas de choix entre signatures, pas de choix automatique par adresse ou par dossier, pas de carte de visite, pas d'image dans la signature (le cœur n'a pas de Fichiers).

- **L'adresse** se donne à la création et ne change plus (le cœur la refuse en modification) ; elle s'affiche, sans champ à modifier. Une adresse dont le compte n'a pas le droit d'envoyer est refusée par le cœur, et la page le dit. L'identité du compte (celle de son adresse principale, que le cœur déclare non supprimable) ne se supprime pas ; l'adresse de connexion peut être un alias, elle n'y change rien.
- **À l'enregistrement**, le front n'envoie que ce qui a changé (le nom, l'adresse de réponse) ; la signature et la copie cachée ne sont jamais réécrites par la page d'une identité.
- **La signature** est celle de l'identité : le front la nettoie, la garde en HTML, en tire le texte lui-même (le cœur ne le fait pas) et dit en octets la limite du cœur (64 Kio, pour chaque forme) avant l'appel. Une signature sans identité n'existe pas ; vider la signature la vide, l'identité reste.
- **La copie cachée** de l'identité se pose à la rédaction d'un message neuf, d'une réponse ou d'un transfert, à part des destinataires tapés (un badge qui se retire) ; changer d'expéditeur retire celle de l'identité quittée, jamais une adresse tapée à la main. Un brouillon rouvert garde le Cci avec lequel il a été enregistré : une adresse qu'on avait retirée n'y revient pas. Une adresse déjà en À, Cc ou Cci n'est pas ajoutée deux fois. La réponse rapide du panneau de lecture envoie aussi cette copie, sans la montrer : elle fait partie de l'identité d'où part la réponse.
- **Les adresses d'envoi** offertes à la rédaction sont celles des identités, l'adresse principale d'abord ; le front les relit à chaque rédaction.

## L'absence

La réponse automatique est la `VacationResponse` du compte (RFC 8621, 8) : un objet `singleton`, mis à jour seulement. Le webmail l'écrit comme un message et ses dates ; ce que le cœur n'a pas n'est pas offert (message distinct pour l'extérieur du domaine, blocage de l'agenda, rappel enregistrable).

- **Qui reçoit la réponse** : le cœur la donne à chaque expéditeur une fois par période (7 jours par défaut), jamais à un message automatique, d'une liste ou indésirable, et seulement si l'adresse du compte est en À ou Cc ; au plus 60 par heure.
- **Les dates** : `fromDate` incluse, `toDate` **exclue**, en UTC. Un jour entier va de son premier instant à celui du lendemain, cherché sur le calendrier du fuseau du compte (jamais 24 heures plus tard, ni par `time.Date`, qui place un minuit sauté sur la veille). À la lecture, des dates qui sont toutes deux des premiers instants d'un jour sont des jours entiers, et le dernier jour est celui de l'instant juste avant `toDate` ; sinon ce sont des heures. Une seule date se lit comme les deux : un début à 17 h est en heures ; pour l'enregistrer, la page demande les deux dates et les deux heures (ou « Toute la journée »). Un changement de fuseau relit les mêmes instants à d'autres heures.
- **Le message** : `textBody`, 64 Kio au plus (compté en octets, fins de ligne normalisées, avant l'appel) ; `htmlBody` est écrit à `null` (le cœur ne nettoie pas le HTML et ne l'affiche jamais ici) : un message mis en forme par un autre client se lit en texte et l'enregistrement le remplace. Sans texte ni HTML, le cœur enverrait une réponse vide : la page refuse une réponse active sans message. Le `subject` n'est jamais écrit ; celui qu'un autre client a posé reste, sinon le cœur met « Auto: » et le sujet reçu.
- **Seulement ce qui a changé** est envoyé ; un enregistrement qui ne change rien n'écrit rien, et le cœur ne vide la liste des expéditeurs déjà répondus que si la réponse recommence à répondre à tous.
- **Le rappel à la connexion** se lit dans la même requête que l'espace (`VacationResponse/get` avec `Quota/get`) ; une erreur de la méthode le laisse éteint sans faire échouer la connexion. Il suit la période, chaque borne seule, et offre de couper la réponse, non de ne plus rappeler.

## Les règles de tri

Sur le cœur, les filtres du webmail sont le **script Sieve** du compte (RFC 9661 sur RFC 5228) : le script **actif** est celui que la livraison lit, avant d'écrire le message. Le webmail l'écrit sous une seule forme, une règle par bloc, dans l'ordre :

```
# fluid-ng:rules 1
require ["fileinto", "mailbox", "imap4flags"];

# rule:[Nom de la règle]
if allof (header :contains "subject" "facture", address :domain :is "from" "banque.example") {
    addflag ["\\Flagged"];
    fileinto :create "INBOX/Clients/Banque";
    stop;
}
```

- **Les marques** (suivi, lu, étiquette) s'écrivent par `addflag`, **avant** le `fileinto` ou le `keep` de la même règle, qui n'ont jamais de `:flags` : les drapeaux d'un message sont une seule variable (RFC 5232, 5), et chaque copie du message en prend le tout, les marques de la règle et celles des règles déjà passées. Un `:flags` les remplacerait : la marque « lu » d'une règle serait perdue par la règle suivante qui classe.
- **Ce qui est offert** : les conditions sur de, à, cc, à-ou-cc (avec le domaine ou la partie locale), l'objet, un en-tête, le corps (contient), la taille, l'envoi en masse, la liste de diffusion, « est un accusé de lecture » (le type du message, `report-type=disposition-notification`, sans guillemets : une valeur entre guillemets n'est pas reconnue) ; contient / est / motif, la négation, la casse ; toutes ou au moins une. Les actions : classer dans un dossier, poser une étiquette (son mot-clé), marquer suivi, marquer lu, garder aussi dans la boîte de réception, supprimer, arrêter. Une règle **désactivée** garde son test derrière un `false` (`allof (false, …)`), relisible comme toute règle.
- **Ce qui ne l'est pas** : l'envoi (le cœur n'a qu'un jeu de règles, à l'arrivée) ; la redirection (le cœur n'a rien pour l'envoyer ; la page lira `maxNumberRedirects` dans la capacité le jour où il vaudra plus de 0) ; les conditions sur la date, le carnet d'adresses, une invitation, la pièce jointe, le Cci, la priorité ; l'action « haute priorité » ; **appliquer une règle aux messages qui sont déjà là** (le cœur ne rejoue pas un script). Le **courrier indésirable n'est pas filtré** : le message y va sans passer par les règles.
- **Ce qui est écrit ailleurs reste intact** : le lecteur découpe le script en blocs du premier niveau. Un bloc que l'écran ne représente pas (une commande seule, un `if` avec `elsif` ou `else`, une condition que le modèle n'a pas) devient une règle « avancée » : elle se déplace et se supprime, **son texte reste, au caractère près**, avec ses commentaires. Un bloc sans nom, ou dont le nom est déjà pris (comparé sans casse), reçoit « Règle N » dans la langue de la session, écrit à la première écriture. **Les commentaires placés dans le bloc d'une règle reconnue se gardent tant que la règle n'est pas changée** ; une règle changée par la page est réécrite sous la forme de l'écran, sans eux. Un script que le lecteur ne sait pas découper n'est pas modifié : la page le dit, ses règles continuent de s'appliquer. Un script actif écrit ailleurs est **repris** (marqueur posé à la première écriture) ; sans script actif, le webmail fait le sien, « fluid-ng », et l'active.
- **Les dossiers** : une règle nomme son dossier **par son nom** (`Parent/Enfant`, la boîte de réception `INBOX`) avec `:create`, jamais par son identifiant. *Pourquoi* : sur le cœur, supprimer un dossier le met à la Corbeille **sans changer son identifiant** ; un `:mailboxid` y classerait en silence, et le vidage de la Corbeille détruirait le courrier. Un nom ne désigne pas un dossier de la Corbeille ni du courrier indésirable : un dossier qui y est a un autre parent, le nom n'est plus trouvé, et `:create` en fait un neuf, hors de la Corbeille. Un dossier **absent**, sans `:create`, mettrait tout le script en erreur : un script en erreur n'est appliqué **du tout** (le message va en boîte de réception, sans drapeau). Le webmail écrit donc toujours `:create`.
- **Les gestes du webmail suivent les règles** : renommer ou déplacer un dossier réécrit son nom (et celui de ses sous-dossiers) dans les règles ; le mettre à la Corbeille, le détruire ou le déplacer sous un dossier de la Corbeille ou du courrier indésirable **arrête** les règles qui y classent, et la page le dit ; le restaurer ne les remet pas en marche. Un renommage fait par un autre client laisse la règle sur l'ancien nom, que la règle recréera : la page montre « ce dossier n'est pas l'un des vôtres, ou il est à la corbeille ». Si le geste réussit mais que les règles n'ont pas pu être mises à jour, la page le dit.
- **Écrire** : le contenu d'un script est un blob (téléversé, puis `SieveScript/set` avec son `blobId` et, au besoin, `onSuccessActivateScript`) ; le script est relu juste avant l'écriture, et refusé si un autre l'a changé entre-temps. **La fenêtre entre la lecture de la page et l'envoi du formulaire reste ouverte** : un geste fait sur une page restée ouverte s'applique sur le script tel qu'il est à ce moment-là, par le nom de la règle. Les bornes (64 Kio, 16 scripts) sont dites avant l'appel. **Aucune annonce** n'est faite au geste d'un dossier : la page des règles montre la règle éteinte, avec la ligne « dossier absent ».
- **`lastError`** (le cœur le garde sur un script en erreur, sous sa propre capacité `sieveerrors`) n'est demandé que si la session l'offre ; la page le dit en tête de la liste.

## Les réglages de lecture et d'écriture

Le cœur ne garde pour le webmail que six réglages, ceux de ses préférences (`Preferences`) : le format d'un nouveau message (HTML ou texte), la réponse dans le format du message auquel on répond, le fuseau, la liste des expéditeurs de confiance, et l'ajout des adresses écrites au carnet. La page « Général » ne montre que ce qui tient là-dessus ; le reste des cartes, que Zimbra gardait, n'y est pas, et leur formulaire est refusé.

- **Le format des nouveaux messages** est celui du cœur. La case « rappel d'une pièce jointe oubliée » n'y est pas : le cœur n'a pas ce réglage.
- **Les expéditeurs de confiance** sont la liste du cœur. Une adresse ou un domaine y entre ; le cœur l'écrit sous sa forme normale (le domaine en étiquettes ASCII), et le webmail compare l'expéditeur de la même façon : `a@bücher.example` est reconnu par `xn--bcher-kva.example`, et la page montre le domaine avec ses accents. Un domaine ne vaut pas pour ses sous-domaines. Les images d'un message du courrier indésirable restent bloquées, de confiance ou non. Le cœur n'a pas de réglage « toujours afficher les images » : la carte n'y est pas. Le webmail relit la liste au plus toutes les trente secondes ; un changement fait par un autre client s'y montre à ce délai.
- **Les accusés de lecture** : le cœur n'a pas de réglage et n'en envoie pas de lui-même. Le webmail demande toujours avant d'envoyer, et ne le fait que sur le geste de la personne ; la carte le dit, sans choix.
- **La copie dans « Envoyés »** est toujours faite par le cœur : la carte « Envoi » n'y est pas.
- Le webmail ne garde rien d'autre sur le compte : ni l'ordre des conversations, ni le regroupement, ni la citation, ni l'archivage, ni les raccourcis. Ils attendent un endroit où les garder.

## Les points d'accroche des plugins

Le webmail appelle, par la prise du cœur et avec la session de l'usager, `GET /api/v1/hooks?accountId=…&type=Email` (la liste des points offerts au compte) et `POST /api/v1/hooks/{plugin}/{hook}` (l'appel, `Accept: text/event-stream, application/json`). Le front ne se fie pas à ce que le cœur lui rend : il vérifie le plugin et le point (`^[A-Za-z0-9_-]{1,64}$`) avant d'écrire l'adresse, borne les octets lus (le flux entier, une ligne, une réponse en JSON) avant de les décoder, et rejuge chaque bloc.
- **Rien ne paraît** tant que le cœur ne sert pas la liste (404 : « pas offert », gardé une minute) ou ne liste aucun point : le bouton « Plugins » et le panneau demandent un point `panel` sans message, l'entrée du menu « Plus » un point offert sur un message. La liste est gardée par session, compte et type (le consentement est celui de l'usager).
- **Les erreurs** se lisent par le membre `code` du problème (RFC 9457), sinon par le statut (400 : requête refusée ; 403 : compte que la session ne liste pas, `account_not_listed`, avec son message ; 404 : point inconnu ; 429 : trop d'appels, `Retry-After` plafonné ; 502 : plugin indisponible ; 504 : délai) ; le `detail` n'est jamais montré. Un 401 est la session à refaire. Après l'ouverture du flux, une erreur arrive en événement `problem`.
- **Les liens vers des messages** d'un bloc se résolvent dans le compte de l'objet de l'appel (une boîte partagée comprise), une fois chacun, par morceaux de `maxObjectsInGet` ; un message absent ou d'un autre compte reste du texte.

## Ce qui n'est pas encore offert

Le tableau du début dit ce que le webmail **lit**. Il écrit aussi, sur le cœur : les gestes sur les messages et les dossiers
(classer, marquer, supprimer, déplacer), les brouillons (écrits dans le dossier Brouillons, un à la fois), l'envoi, avec les
pièces jointes du message, les accusés de lecture, l'envoi retenu que le cœur tient (`HOLDFOR`) et qu'on reprend, la marque
« répondu » ou « transféré », les étiquettes (lues, posées, créées, gérées), les contacts (lecture, écriture, vCard, CSV,
carnets, annuaire), l'agenda (section suivante) et les partages donnés (carnets et dossiers, avec leurs droits, sans courrier).
Tout ce qui reste (les réglages autres que ceux de la sécurité et ceux dits ci-dessus, les messages joints, l'invitation reçue,
les fichiers de Zimbra) répond « pas offert à ce compte » : la source dit non, la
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
