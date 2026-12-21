# Iso-Classic : ce que Zimbra Classic fait, et où en est le front

État au 9 novembre 2026, branche `integration` (2738a23). L'inventaire de départ est celui de la
branche `iso-classic` (b442b77) : chaque fonction de Classic, lue dans les sources du client web
(`zm-web-client`), avec sa source, sa priorité et ce qu'elle demande au serveur. Cette page dit,
pour chacune :

- **faite**, avec ses commits ; les essais sur un vrai Zimbra sont dans `essais/reel/` ;
- **prévue** dans la série 10, dans l'ordre de ses lots ;
- **écartée**, avec sa raison, pour qu'on puisse en rappeler une.

Une règle vaut pour toute la série : un réglage qui fait sortir des données du serveur suit le
drapeau de la classe de service qui le gouverne. Le front le refuse, dans le traitement de la
requête, si ce drapeau est faux ou illisible, comme pour le transfert automatique et le partage
avec l'extérieur.

## 1. Fait

### Les dix indispensables

| Fonction | Commits |
|---|---|
| Agir sur un message précis d'une conversation | f430a86 |
| Recherches enregistrées, dans la colonne | bf985bb |
| Coller ou insérer une image dans le corps | 4dde1de |
| Éditeur HTML complet (police, taille, couleurs, listes, tableau, source…) | 381818d, 60367f5, 9297dc8, 7635719 |
| Impression d'un message ou d'une conversation avec ses en-têtes | 4b9922f |
| Menu d'une adresse (écrire, ses mails, contacts, filtre, copier) | 502c065, b2cde87 |
| Changer son mot de passe, en session et à la connexion | d05f903 |
| Rappels de l'agenda à l'écran, avec report et fermeture | cfee1b8 |
| Accusés de lecture : en demander, y répondre selon le réglage | aaf9338 |
| Liste par message, sans conversations | 9262f58 |

### Courrier

| Fonction | Commits |
|---|---|
| Transférer en pièce jointe, rediriger, modifier comme nouveau | 60be820 |
| Lire un message joint (.eml) sous le corps, avec ses pièces et ses propres messages joints | d365915, d4765a9 |
| Vider un dossier personnel, ses sous-dossiers gardés | 6eaa7dd |
| Marquer tous les mails lus d'une étiquette | 0ad6502 |
| Afficher la conversation depuis la liste par message | 017946c |
| Priorité haute ou basse, et son affichage | 419151a |
| Créer un rendez-vous depuis un mail | abfe6b6 |
| Carte d'une personne au survol de son adresse | 882eef3 |
| Une pièce .ics ajoutée à l'agenda, une pièce .vcf aux contacts | 2844804 |
| Numéros de téléphone et dates cliquables | 6b0e8dc |
| Toutes les pièces jointes en une archive | be2fcb7 |
| Choisir les destinataires dans le carnet | ba8925a |
| Police, taille et couleur par défaut du compte | 264312f |
| Rappel de pièce jointe oubliée (zimlet de Classic) | a8cf521 |
| Filtres de recherche à cliquer ; opérateurs de taille, d'état, de type | d2302fd, e07b041 |
| Surligner les termes cherchés | 435e456 |
| Tri de la liste, gardé par dossier | 4a4d7a8 |
| Raccourcis : modules, non lu suivant, tout cocher, indésirable, imprimer | 3fb1588 |
| Déplacer un dossier, par son menu ou en le glissant | 6e1e85b |
| Les neuf couleurs de Classic ; une couleur libre affichée telle quelle | 4cf1f11 |
| La couleur des dossiers dans les colonnes | 777752d |
| Choisir la couleur d'un dossier ou d'une étiquette | a97b7a3 |
| Sélection à la souris : ⌘-clic, Maj-clic, Maj+flèches | 272b17c, 1551608 |

### Préférences

| Fonction | Commits |
|---|---|
| Fuseau horaire du compte, et dates des mails dans ce fuseau | 85e3ba8, dca9e64 |
| Transfert automatique, avec ou sans copie locale | 179c3a1 |
| Avis de nouveau mail : bureau, son, titre de l'onglet | 3338a03 |
| Marquer comme lu : tout de suite, après un délai, jamais | 4024690 |
| Expéditeurs bloqués et autorisés | dc9ef77 |
| Réponse automatique : message pour l'extérieur, blocage de l'agenda | 0a3d8e1 |
| Délégués : envoyer en mon nom ou de ma part | d2a4820 |
| Comptes externes POP et IMAP | c670553, 52f405d, 99cf3cd |
| Préférences d'agenda : vue, premier jour, heures de travail, rappel, durée, agenda, refusés, semaines | 97da0f7, 9123530 |
| Exporter et importer le compte (archive `tgz`) | 2da97e5 |
| Appliquer un filtre aux mails d'un dossier : confirmation, lots de 100 sous la borne du serveur | c69ff83, f5ff9ff, cef9044 |

### Contacts

| Fonction | Commits |
|---|---|
| Fiche complète (adresses, téléphones, sites, dates, champs libres) | 659e396 |
| Import et export CSV | 531ba06 |
| Listes de distribution : membres, abonnement, propriétaire | 619326a |
| Étiquettes sur les contacts | 29206fe |
| Photo du contact : vue, ajoutée, changée, retirée | 2f110a8 |
| Photos de l'annuaire | 72142af |
| Imprimer une fiche ou un carnet | 351def6 |
| Plusieurs fiches à la fois : écrire, imprimer, étiqueter, déplacer, supprimer | 4e23b83 |
| Ajouter des fiches à un groupe, existant ou nouveau | cbb47ab |
| Les mails d'un contact depuis sa fiche | e4895fc |

### Agenda

| Fonction | Commits |
|---|---|
| Salles et équipement : chercher, réserver, conflits | e1870dd, 52f405d, c1c6a82 |
| Semaine de travail | 97da0f7 |
| Planificateur et créneaux libres pour tous | b56ff26 |
| Importer et exporter un agenda (ICS) | 6a2174b |
| S'abonner à un agenda externe (iCal) | 70a8e70 |
| Transférer une invitation | 7a8749c, d23e81b |
| Écrire à l'organisateur ou aux participants | de1aa14 |
| Pièces jointes d'un rendez-vous | 7d87fc9 |
| Imprimer une période, avec les options de Classic | d042330 |
| Participants facultatifs | 76cde61 |
| Répondre avec un mot, ou sans prévenir l'organisateur | 66ca694 |
| Dupliquer un rendez-vous | 2bb15b7 |
| Étiquettes sur les rendez-vous | 96cd15b |
| Proposer un autre horaire (invité) | 9927168 |
| Accepter ou refuser une proposition d'horaire (organisateur) | 710bf03 |
| Renvoyer l'invitation aux participants | 1da974a |
| Qui peut voir mes disponibilités, qui peut m'inviter | dc4cb01, 584c86f |
| Invitations : ajoutées d'elles-mêmes, refus à qui ne peut pas inviter, copie à d'autres adresses | 0fe82fd |
| Exclure un agenda du libre/occupé | 9bbd734 |

### Tâches, fichiers, partages

| Fonction | Commits |
|---|---|
| Rappel d'une tâche | 34aa91f |
| Trier les tâches | e08674e |
| Étiquettes sur les tâches | 0322d12 |
| Plusieurs tâches à la fois : terminer, imprimer, étiqueter, déplacer, supprimer | 6d0738d |
| Pièces jointes d'une tâche, et celles du mail d'origine | 18fea36 |
| Imprimer une tâche ou une liste | 351def6 |
| Envoyer le lien d'un fichier, y compris d'un partage reçu | c9bd596, 9764729 |
| Étiquettes sur les fichiers | a2a8ca9 |
| Partage public d'un agenda ou d'un dossier de fichiers | 5741a5a |
| Vue d'ensemble des partages donnés : modifier, renvoyer, retirer | cd5b36b |
| Droit de voir les éléments privés : affiché et gardé, pas offert | 502de6d |
| Retirer les pièces jointes d'un message reçu | 80fa16d |
| Transférer toute la conversation | f6813f3, 60fd2fc |
| Joindre un mail ou un contact à la rédaction | 0a9730f |
| Développer une liste de distribution parmi les destinataires | cca25cd, a2a0cc8 |
| Un dossier sans vue dans les dossiers du courrier | ed41032 |
| Avis de nouveau mail par message, sous la classe de service | ea93916, 2b70269 |
| Ce qui s'ouvre après une suppression (suivant, précédent, selon la lecture) | 352dc38 |
| Copie dans Envoyés ; messages qu'on s'envoie | 2837a75 |
| Ordre des messages d'une conversation, comme le compte le dit | 1298ab9 |
| Copie de ce qu'on envoie pour un autre (délégués) | a0e549e |
| Place de la signature dans une réponse | eaf58f2 |
| Carte de visite jointe à une signature, du carnet « Contacts » | a17f689, ac8fb8b |
| Toujours afficher les images distantes ; jamais d'emblée dans Indésirables | 1379d54 |
| Citation d'une réponse et d'un transfert, comme le compte le dit | 6b9b735 |
| Arrêt seul de la réponse automatique et du transfert, non offerts | 43a7cdc |
| Accès POP et IMAP du compte | a9bbd9c |
| Heures de début et de fin de la réponse automatique | 5c2c5cc |
| Rappel de la réponse automatique à la connexion | 21cce18 |
| Plusieurs fichiers en un zip | 3dc5b9b |
| Plusieurs fichiers à la fois : étiqueter, déplacer, supprimer, au-delà du zip | 79bbccf |
| Supprimer une version d'un fichier | 5f26b1c |
| Fichiers : extraire, enregistrer, annuler l'extraction (le verrou de Classic) | f53d553 ; plusieurs fichiers depuis la sélection : 63bd198 |
| Imprimer un rendez-vous ; voir l'original d'un rendez-vous et d'une tâche | 0af6663 |
| Agendas : tout cocher, tout décocher | 9a53f0c |
| Recherche enregistrée : modifier sa requête, la déplacer | 8f972ea |
| Transférer une seule date d'une série | 7a8749c ; preuve réelle T114 en 1e7a126 |
| Note de version à l'enregistrement | 95f0062 |
| Refuser un partage reçu, avec ou sans mail au propriétaire | d94a7cf |
| Un mot dans l'avis d'un nouveau partage, ou aucun mail | 502dd9e, 1ef04d7 |
| Réglages › Contacts : ajout automatique des destinataires | 9599664 |
| Réglages › Contacts : saisie automatique sur l'annuaire et les carnets partagés | 9ec4684 |
| Réglages › Général : dossiers à explorer (indésirables, corbeille, partagés) | 98e1acb |

## 2. Série 11 : prévu, dans l'ordre des lots

Chaque point a son essai, une ligne dans la section « À essayer » du CHANGELOG et un essai réel.
La série 10 est faite ; le résumé des rendez-vous du jour est écarté (section 3). La série 11 vient
d'une revue des barres d'outils, des menus et des menus contextuels de Classic 10.1.20, comparés au
front : les écarts que ce document ne nommait pas, classés du plus quotidien au plus rare
(10 novembre 2026).

**C. Plus rares**
Le lot C est fait.

**Hors parité, en attente**
- Montrer, et fermer, les partages qui exposent le libre/occupé d'un agenda : au-delà de Classic.
- Un résumé des rendez-vous du jour montré dans le front, sans mail : fonction nouvelle.
- Replier des sous-arbres dans la colonne : un compte qui a des centaines de dossiers voudra
  peut-être le faire. « Tout développer » reviendrait avec (voir la section 4).

## 3. Écartés, avec leur raison

À titre provisoire : chacun peut être rappelé.

| Fonction | Raison |
|---|---|
| Adresse de récupération du mot de passe | Hors série (décision du 9 novembre 2026) ; statut dans l'édition libre non vérifié |
| Code de double authentification par courriel | Hors série (décision du 9 novembre 2026) |
| Agenda externe en CalDAV | Hors série (décision du 9 novembre 2026) ; l'abonnement iCal est fait |
| Dossier abonné à un flux RSS ou Atom | Le serveur de boîtes va lui-même chercher, à intervalle, l'adresse donnée : à décider avec l'exploitation, comme les comptes externes |
| Durée de conservation par dossier | Statut dans l'édition libre non vérifié |
| Carnet d'adresses hiérarchique (HAB) | Statut dans l'édition libre non vérifié |
| Restaurer des objets supprimés (dumpster) | Statut dans l'édition libre non vérifié |
| Langue de l'interface | Tout le texte du front est à traduire avant d'offrir le choix |
| Police et taille de l'interface, case de sélection | Le front a son thème et sa densité, réglés dans le navigateur |
| Volet de lecture en bas ou désactivé | La mise en page du front tient en colonnes, et en pleine largeur sur téléphone |
| Regrouper la liste par date, expéditeur, taille, priorité | La liste du front défile en continu ; un tri existe |
| Rechercher et remplacer dans la rédaction | Peu d'usage pour un mail ; le navigateur cherche déjà |
| Raccourcis personnalisés vers un dossier, une étiquette ou une recherche | Absents de Classic 10.1.20 : sa page Préférences › Raccourcis ne fait que lister et imprimer les raccourcis (`ZmShortcutsPage._createControls`), sa section `SHORTCUTS` n'a aucun réglage (`ZmPreferencesApp`), et `zimbraPrefShortcuts`, déclaré, n'est ni lu ni écrit. Seul reste le commentaire de la classe, d'une version ancienne. L'aide du front liste déjà ses raccourcis |
| Rappels d'agenda par courriel ou SMS, avec code de vérification | Demande un envoi de code et un numéro vérifié : hors de la portée d'un réglage |
| Vue « Libre/Occupé » de plusieurs personnes | Désactivée par défaut côté serveur (`zimbraFeatureFreeBusyViewEnabled`) ; le planificateur montre les disponibilités |
| Envoyer un lien vers mes disponibilités | Peu d'usage ; le planificateur sert à proposer un créneau |
| Fuseau horaire par rendez-vous | Le front écrit dans le fuseau du compte ; un fuseau par rendez-vous change toute la saisie |
| Recherche initiale | Le front ouvre toujours la boîte de réception, par son adresse |
| Durées de conservation de la boîte (réception, envoyés, corbeille) | Réglage d'administration plus que de personne, borné par la classe de service |
| Partage avec un groupe ou un domaine | La boîte de dialogue de Classic ne le propose pas ; son usage n'est pas vérifié |
| Résumé des rendez-vous du jour | Classic l'envoie par mail, chaque matin, au compte lui-même, par la zimlet `com_zimbra_apptsummary`, que la distribution ne livre pas : sur la GA.8, elle n'est ni dans `/opt/zimbra/zimlets`, ni dans l'annuaire LDAP, ni parmi les zimlets de la classe de service `default`. Classic ne l'envoie donc pas ici, et le front n'envoie aucun mail de lui-même. Un résumé montré dans le front serait une fonction nouvelle, pas de la parité (décision du 10 novembre 2026) |
| Préférences › Mobiles (appareils ActiveSync : voir, suspendre, effacer à distance) | Classic ne l'affiche que si la synchronisation mobile est offerte, ce que l'édition libre ne fait pas. Le module ActiveSync de Fluid-NG (`fluid-ng-eas`) prévoit l'effacement à distance : la page viendra avec lui, pas avec la condition de Classic (décision du 10 novembre 2026) |
| Vider un carnet, un agenda, une liste de tâches ou un dossier de fichiers | Classic ne l'offre pas : « Vider le dossier » figure dans la liste des actions de ces arbres (`_getActionMenuOps`), mais leur `resetOperations` ne le rend visible que sur la corbeille (`setVisibleIfExists(…, nId == ZmFolder.ID_TRASH)` dans `ZmAddrBookTreeController.js` l. 120 et `ZmCalendarTreeController.js` l. 190 ; `isTrash` dans `ZmTaskTreeController.js` l. 105 et `ZmBriefcaseTreeController.js` l. 93, Classic 10.1.20). Le front vide déjà la corbeille de chaque module. On ne va pas au-delà de Classic sur une action irréversible (décision du 10 novembre 2026) |
| Couper le son d'une conversation | Classic 10 ne l'offre plus : l'action n'est dans aucune barre ni aucun menu, son raccourci ne fait rien, la liste ne marque pas une conversation coupée. Le front créerait un état qu'on ne voit pas et qu'on ne peut défaire depuis Classic. Pour mémoire, le serveur 10.1 l'applique (`ConvActionRequest` `op=mute`, drapeau « ( ») : une réponse arrive alors lue, dans la boîte de réception (décision du 9 novembre 2026) |

## 4. Ce que le front fait autrement, à ne pas copier

- **Palette ⌘K** au lieu de la barre de recherche et des menus en cascade.
- **Annulation de l'envoi** pendant 10 s, et **annulation des gestes**.
- **Archiver** (E) vers un dossier Archives.
- **Correcteur orthographique du navigateur**, au lieu de `CheckSpellingRequest`.
- **Suppression définitive depuis la corbeille seulement.**
- **Raccourcis à la Gmail**, complétés des gestes de Classic qui manquaient.
- **Liens partout** : une ligne est une adresse ; pas de « nouvelle fenêtre ».
- **Mise en page pour téléphone**, et **ActiveSync** à part.
- **Mises à jour en direct** par SSE.
- **Lecture plus sûre** : HTML nettoyé par le front, cadre isolé, images bloquées par défaut,
  liens trompeurs marqués.
- **Préférences d'apparence locales** au navigateur.
- **Pas de zimlets** : leurs fonctions utiles sont reprises directement.
- **Défilement continu** au lieu d'une taille de page.
- **Citation : la valeur du compte seule**, comme Classic, et non celle d'une identité. Le serveur
  garde aussi `zimbraPrefReplyIncludeOriginalText` et `zimbraPrefForwardIncludeOriginalText` par
  identité, dépréciés là depuis Zimbra 5 : Classic ne les lit pas (`ZmIdentity.js` n'a pas de
  champ pour eux ; `ZmComposeView._setBody` prend `REPLY_INCLUDE_WHAT`, `REPLY_USE_PREFIX` et
  `REPLY_INCLUDE_HEADERS`, que `ZmSettings.js` tire de la seule préférence du compte), et le front
  non plus. `includeBody`, le défaut du serveur, déprécié depuis 6.0.6, se lit comme
  `includeBodyAndHeaders`, comme dans Classic (`ZmSetting.INC_BODY`, `ZmMailApp.INC_MAP`).
- **IMAP offert comme dans Classic** : la case suit la présence de `zimbraPrefImapEnabled`, et non
  `zimbraImapEnabled`, que le compte ne peut pas lire (sans le drapeau accountInfo). C'est une
  exception à la règle qui veut qu'un réglage qui fait sortir des données suive le drapeau de la
  classe de service, refusé s'il est illisible : sur Zimbra 10.1.21, un client IMAP ou POP n'entre
  qu'avec la fonction et la préférence toutes deux vraies (mesuré le 9 novembre 2026, connexions
  IMAPS et POP3S), si bien que la case seule n'ouvre rien. POP suit `zimbraPop3Enabled`, lisible,
  et refusé s'il est faux ou illisible.
- **Rappel d'absence** : un bandeau au-dessus de la liste, une fois par connexion, au lieu de la
  boîte de dialogue de Classic ; la carte de la réponse automatique a en plus une case « Me le
  rappeler à chaque connexion », seul moyen de défaire « Ne plus me le rappeler » sans
  administrateur. Une réponse que la classe de service n'offre plus se rappelle quand même, pour
  l'arrêter.
- **Arrêt seul** : quand la classe de service n'offre plus l'avis par message, la réponse
  automatique ou le transfert, et qu'ils sont encore réglés, le front montre ce qui est réglé et
  propose seulement de l'arrêter, là où Classic cache le réglage.
- **Transfert sous ses en-têtes** : une ligne « ----- Mail transféré ----- » les ouvre, en HTML
  comme en texte, là où Classic met en HTML un trait (`<hr id="zwchr">`) que les clients
  prennent pour le début d'une citation et replient ; un mail transféré reste ainsi ouvert à la
  lecture. Une réponse garde le trait de Classic.
- **Étiquettes d'un rendez-vous** : sur sa fiche et en pastilles dans la vue Liste ; dans la
  semaine, le jour et le mois, le rendez-vous garde la couleur de son agenda, sans l'icône
  d'étiquette que Classic y ajoute, qu'un rendez-vous d'une demi-heure n'a pas la place de
  montrer.
- **Couleur libre affichée, pas proposée** : une couleur libre (`rgb`), posée par Classic (« Plus
  de couleurs ») ou par un autre client, s'affiche telle quelle dans les pastilles et se garde
  quand on renomme, mais le front n'en propose pas la saisie, seulement les neuf couleurs de
  Classic. Ces neuf couleurs ont chacune une teinte choisie pour rester lisible en clair comme en
  sombre ; une couleur libre n'en a qu'une, qui peut disparaître dans l'un des deux thèmes (un
  jaune pâle sur fond clair, un bleu nuit sur fond sombre). Pour la même raison, elle n'est
  jamais une couleur de texte, et les blocs de la grille de l'agenda prennent la plus proche
  des neuf.
- **Couleur d'un dossier en pastille** : Classic teinte l'icône du dossier ; le front garde l'icône
  neutre et met une pastille de la couleur après elle, comme pour une étiquette. Une couleur libre
  s'y montre telle quelle sans devenir le trait d'une icône, et chaque couleur reste lisible dans
  les deux thèmes. `zimbraPrefFolderColorEnabled` ne règle pas l'arbre de Classic, qui montre la
  couleur sans le lire : le front ne le lit pas non plus.
- **Photo sur la fiche** : « Ajouter une photo », « Changer la photo » et « Retirer la photo »
  agissent d'un coup sur la fiche ouverte, là où Classic les met dans le formulaire de
  modification et les garde jusqu'à « Enregistrer » ; un nouveau contact reçoit sa photo une fois
  créé. Une photo n'est montrée que si ses octets disent PNG, JPEG ou GIF : une photo SVG, que le
  serveur accepte comme image, ne l'est pas ; la même règle vaut pour les photos de l'annuaire.
- **Un seul nom par carnet ou dossier** : le carnet des destinataires ajoutés d'office (`Emailed Contacts`)
  s'appelle « Contacts émis » partout dans le front, dans l'arbre, l'export et le réglage « Ajouter
  les nouveaux contacts dans « Contacts émis » », là où Classic dit « Personnes contactées par
  mail » ; la liste d'adresses globale s'appelle « Annuaire », dans l'arbre comme dans « Inclure
  des adresses de l'annuaire », là où Classic dit « liste d'adresses globale (GAL) » ; le dossier
  des spams s'appelle « Indésirables », dans l'arbre comme dans « Inclure le dossier Indésirables
  dans les recherches », là où Classic dit « Spams ». Un seul nom pour un seul carnet ou dossier
  plutôt que le libellé exact de Classic.
- **Numéros et dates cliquables** : le front reconnaît les numéros français et internationaux (en
  +), qu'il appelle par `tel:` seulement, et les dates écrites en entier, en chiffres (jour en
  premier) ou en toutes lettres, avec leur heure. Il laisse en texte les dates relatives que
  Classic lit aussi (« demain », « hier », « ce jeudi », un jour nommé seul) : elles dépendent du
  jour où on les lit, et une citation les déplace. Un clic sur une date ouvre le formulaire d'un
  nouveau rendez-vous dans un nouvel onglet, le mail restant ouvert, là où Classic ouvre la vue
  du jour et met « Nouveau rendez-vous » dans le menu du clic droit. La détection est bornée sur
  un très long mail, là où Classic lit tout.
- **Tout développer : rien à développer** : Classic replie chaque dossier qui a des sous-dossiers,
  et son « Tout développer » (`ZmTreeController._expandAllListener`, `setExpanded(true, true)`)
  déplie un sous-arbre entier. Les arbres du front (dossiers, carnets, fichiers, recherches)
  montrent toujours tous leurs sous-dossiers, en retrait selon leur profondeur ; seules les
  sections de la colonne se replient (Dossiers, Partagés avec moi, Étiquettes, Recherches,
  Corbeille). Il n'y a donc rien à développer (décision du 10 novembre 2026).

- **Vider un partage : non** : « Vider ce dossier » ne vient que sur un dossier du compte, là où
  Classic l'offre aussi sur le partage d'un dossier ordinaire quand on y a les droits (sauf la
  racine, la réception, les envoyés et les brouillons de son propriétaire, bug 66656). Vider un
  partage efface sans retour le courrier de son propriétaire ; qui en a le droit peut toujours
  tout sélectionner puis supprimer, ce qui passe par la corbeille du propriétaire (décision du 10
  novembre 2026, question ouverte pour la parité complète).

## 5. À vérifier

- `ConvActionRequest` `op=mute` sur un serveur Zimbra 10 (lot A).
- Le statut dans l'édition libre de la dumpster, de la conservation par dossier et du HAB.
