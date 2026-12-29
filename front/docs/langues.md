# Langues : allemand, italien, espagnol

Les programmes parlent anglais (les textes du code) et français (`internal/i18n/locales/fr.json`). Une langue de
plus est un fichier de plus dans `internal/i18n/locales/` : `de.json`, `it.json`, `es.json`. Une clé sans
traduction s'affiche en anglais, de sorte qu'une langue peut être livrée écran par écran.

## Langues cachées

Tant qu'une personne dont c'est la langue n'a pas relu les textes, la langue est un **brouillon** : elle
figure dans la liste `drafts` de `internal/i18n/brouillons.go`. Une langue brouillon n'est choisie ni par
l'en-tête Accept-Language du navigateur, ni proposée au réglage de la langue, et un compte dont la
préférence enregistrée la nomme a l'anglais (le réglage garde la valeur telle quelle).

Pour la relire sur un serveur d'essai, lancer le front avec `-language-drafts` (éteint d'office, à ne pas
mettre en service) : les trois langues sont alors choisies et proposées comme les autres.

Lever la marque se fait langue par langue, par un commit qui retire son code de la liste `drafts` et dont le
message dit qui a relu les textes.

## État

Ce sont des **premiers jets**. Aucune de ces trois langues n'a été relue par une personne dont c'est la
langue. Les textes sont écrits d'après l'usage courant des clients de messagerie, sans reprise d'une
traduction existante. Même mot pour la même chose partout ; ton de l'interface : la forme de politesse
(« Sie », « Lei » ou l'impératif de politesse, « usted »), comme le « vous » du français.

| Écran | Allemand | Italien | Espagnol |
|---|---|---|---|
| Connexion (identifiant, mot de passe, code à deux facteurs, mot de passe à changer, codes de secours) | premier jet | premier jet | premier jet |
| Courrier : la barre, la liste des messages, la lecture, la rédaction (textes des pages et des scripts) | premier jet | premier jet | premier jet |
| Réglages, agenda, contacts, fichiers, tâches, profils des clients (textes des pages et des scripts) | premier jet | premier jet | premier jet |
| Messages que le serveur compose pour ces écrans : confirmations, refus, noms des jours et des mois, tris, règles de tri, invitations, import et export, titres des réglages | premier jet | premier jet | premier jet |
| Le reste du webmail : centre d’aide, fuseaux horaires, sécurité du compte, applications connectées, comptes externes, mots de passe, import d’archives | premier jet | premier jet | premier jet |
| Console d'administration, passerelle des applications, commandes | premier jet | premier jet | premier jet |

## À relire en priorité par une personne dont c'est la langue

Les textes qui engagent la personne : ils ne doivent pas être compris de travers.

- Double authentification : « Two-factor authentication », « Two-factor authentication is on. Write these
  codes down now… », « Backup codes », « A backup code works too. », « This account needs it before it
  opens. », « Scan this code with your application, or enter the key in it. », « Do not ask for a code again
  on this browser ».
- Changement de mot de passe : « Password to change », « It has expired, or your administrator asks you to
  change it. Choose a new one to sign in. », « Change and sign in ».

## Choix de vocabulaire à confirmer

- Allemand : « Backup-Codes » pour les codes de secours ; « Passwort » ; « Anmeldung » / « Anmelden ».
- Italien : « Codici di riserva » ; « Accesso » / « Accedi » ; « Password » (mot usuel en italien).
- Espagnol : « Códigos de respaldo » ; « Inicio de sesión » / « Iniciar sesión » ; « Contraseña ».

## Ajouter un écran

1. Lister les clés de l'écran dans les modèles (`internal/web/templates/`).
2. Ajouter, dans chaque fichier de langue, la traduction de chacune, clés triées. `go test ./internal/i18n/...`
   vérifie que le JSON est sain et que chaque traduction garde les mêmes `%s`, `%d` et mots entre accents
   graves que sa clé.
3. Marquer ci-dessus les textes qui engagent.

## Points relevés pour la personne qui relira

- Allemand : « In diesem Browser » plutôt que « Auf diesem Browser » ; « Adresse » seul peut se lire comme
  une adresse postale, « E-Mail-Adresse » serait plus sûr.
- Italien : les boutons sont à l'impératif familier (« Accedi », « Cambia », « Continua ») et les phrases à
  l'infinitif de politesse ; choisir une seule forme et aligner le tout.

## Ce que le premier jet couvre

Toutes les clés que le français traduit : webmail, console, passerelle et commandes. Une langue qui sort
de la liste `drafts` doit les avoir toutes : `internal/i18n/complet_test.go` échoue sinon. Une clé ajoutée
pendant qu'une langue est cachée s'affiche en anglais dans celle-ci, et se traduit avant de la montrer.

Dans la console, `-language-drafts` (éteint d'office) ne change la langue de personne : il ajoute au menu
de l'administrateur global une page « Langues », où chaque brouillon est nommé comme tel, pour choisir la
langue de sa seule session.

À relire d'abord : les confirmations de suppression définitive, le texte « Le message n'est pas parti… »,
les réglages de l'accusé de lecture, la redirection d'un message, et dans la console les confirmations des
gestes qui retirent un accès, un rôle ou des données, ainsi que les phrases composées à l'affichage.

## Choix de vocabulaire de la console, à confirmer

- Allemand : « Zugang » (la porte du MCP), « Berechtigung » (autorisation), « Stapel » (lot), « Dienstklasse »
  (classe de service), « Delegierter » (administrateur délégué).
- Italien : « accesso » (porte), « autorizzazione », « lotto », « Amministratore di dominio ».
- Espagnol : « puerta » (porte), « autorización », « lote », « diario » (journal), « pasarela » (passerelle).

## Points relevés sur le courrier

- Italien : « la sessione è scaduta » (et non « la connessione ») pour une session de connexion expirée, déjà corrigé.
- Espagnol : « acuse de recibo » peut se lire comme une remise de courrier ; « confirmación de lectura » est
  plus sûr pour les confirmations de lecture (dix textes), à trancher par la personne qui relit.
  « El mensaje no se envió » remplace « no salió », déjà corrigé.
- Allemand : « ohne Umweg über den Papierkorb », déjà corrigé.
- Les noms des jours et des mois ont trois formes chacun (en toutes lettres, abrégée, initiale) et se lisent dans des phrases
  composées : « Do. », « giovedì », « Jue. » sont à vérifier dans l'agenda et les tâches.
