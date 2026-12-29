# Changelog

Les modules et leurs limites sont décrits dans le [README](README.md).

## Passerelle : elle reste jointe quand Zimbra passe à un certificat public

Une passerelle installée avec le certificat signé par Zimbra ne faisait confiance qu'à cette autorité : après la pose d'un certificat public (Let's Encrypt ou autre), le service restait actif et refusait toute connexion. Elle admet maintenant les autorités du système en plus de celle que sa configuration nomme (`ca_file`), comme les autres modules. Le nom du serveur reste vérifié.

## Webmail : les numéros écrits en lien par l'expéditeur s'appellent

Un lien « tel: » d'un message reçu était retiré, son texte restant affiché. Il est maintenant gardé, à la lecture comme dans la citation d'une réponse, sous une forme stricte : des chiffres, un « + » en tête, et les séparateurs `- . ( )`. Tout autre lien d'appel reste du texte, en particulier avec « * » ou « # » : ce sont des codes de service, qu'un appui composerait. Un lien qui affiche un numéro et en compose un autre est signalé comme un lien trompeur, au volet et par la passerelle. La barre des liens montre le numéro composé.

## Allemand, espagnol et italien : la console, la passerelle et les commandes

Les trois langues ont maintenant tous les textes que le français a, webmail compris. Elles restent cachées : ce sont des premiers jets, qu'aucune personne dont c'est la langue n'a relus. Un essai refuse qu'une langue proposée manque d'un texte.

Pour les relire dans la console, l'option `-language-drafts` (éteinte d'office) donne à l'administrateur global une page « Langues » : chaque brouillon y est nommé comme tel, et le choix ne vaut que pour sa session.

## Console : la page d'un domaine dit si son courrier est bien reçu, et crée la clé DKIM

La page d'un domaine vérifie quatre points que regardent les grands fournisseurs : la signature DKIM, SPF, DMARC et le nom inverse de l'adresse du serveur. Chacun a un état en toutes lettres, le geste à faire et, s'il manque, l'enregistrement à publier. Le bloc se charge après la page et ne bloque rien.

Un domaine sans clé DKIM peut en recevoir une d'ici : la console montre ensuite le nom et la valeur de l'enregistrement TXT, chacun sur une seule ligne. L'agent des certificats fait les demandes au DNS et crée la clé ; le bouton demande aussi le droit de modifier le domaine.

## Console : le journal de l'agent, une ligne par opération

Sur la page Let's Encrypt, une commande donnait une dizaine de lignes au « Journal de l'agent ». Chaque opération tient maintenant sur une rangée : l'heure, l'action, le résultat, qui l'a demandée, et une phrase dans la langue de l'administrateur quand quelque chose a échoué. Ses étapes se déplient dans la rangée ; le texte de l'agent, en anglais, les noms et l'empreinte restent sous « détails ». Quand le certificat est en place mais que le rechargement du proxy ou du MTA a échoué, la rangée le dit au lieu d'un simple échec, et propose de recharger. L'agent et son journal ne changent pas.

## Console : « Obtenir un certificat » de bout en bout, avec un seul mot de passe

La carte « Obtenir un certificat » s'efface pendant qu'une commande tourne et quand elle a réussi, et le récapitulatif dit en français pourquoi un jeu commercial ne serait pas gardé.

Sur une installation neuve, la page Let's Encrypt de la console ne disait pas comment obtenir un certificat : le bouton principal était « Contrôler », « Obtenir » n'apparaissait qu'au récapitulatif, et il fallait d'abord un compte, caché derrière un bouton secondaire. Tant que le certificat présenté aux navigateurs est auto-signé, la page ouvre maintenant sur une carte « Obtenir un certificat » qui dit ce qui va se passer, et la page des domaines, par laquelle la console s'ouvre, le signale d'une ligne discrète avec le lien.

Le parcours enchaîne les gestes qui existaient : les conditions de Let's Encrypt à accepter si le compte manque, les contrôles, le récapitulatif, la commande. Le mot de passe est demandé une seule fois, au clic de « Continuer », avec un résumé de ce qui va être fait ; le compte, les contrôles puis la commande passent dans la fenêtre de confirmation de 5 minutes, qui ne change pas. Si l'administrateur reste plus longtemps sur le récapitulatif, la commande redemande le mot de passe, et le récapitulatif le dit. Les droits, les règles des noms et le journal d'audit ne changent pas : le compte, les contrôles et la commande écrivent chacun leurs lignes d'intention et de résultat, et l'agent n'a pas bougé.

L'environnement d'essai, la taille de clé, les autres noms et la fenêtre de redémarrage passent dans un repli « Options », sur le premier écran et sur la page. L'adresse de contact du compte est vide par défaut : la console ne propose plus `cert@` suivi du domaine par défaut, qui pouvait ne pas exister ; l'agent et Let's Encrypt acceptent un compte sans contact.

À la fin d'une commande, la page dit ce que les contrôles de l'agent ont vu : les ports qui présentent le nouveau certificat, et ceux qui ne le présentent pas, avec l'erreur ; elle ne l'affirme pas sans port vérifié. Elle dit aussi ce qui ne l'aura qu'au redémarrage (LDAP et mailboxd), et donne les boutons « Redémarrer maintenant » et « Recharger le proxy et le MTA », qui sont les gestes existants. Quand le certificat est en place mais qu'un port présente encore l'ancien, la carte le dit en titre, liste les ports et met « Recharger » en bouton principal. Il en va de même quand le rechargement du proxy ou du MTA échoue après le déploiement : la carte le dit, sans mettre un port en cause.

Les pages n'attendent plus `zmcertmgr`, qui met une vingtaine de secondes à répondre sur une vraie machine : la liste des certificats, la page Let's Encrypt, la ligne « auto-signé » de la page des domaines et le certificat remplacé avant un déploiement s'affichent au plus tard après 700 ms, avec « Lecture des certificats… », et la carte arrive ensuite. Les boutons lents répondent au clic, et pendant « Continuer » et « Contrôler » les étapes que l'agent écrit à son journal s'affichent au fil de l'eau. L'opération en cours, sa réussite ou son échec sont en haut de la page Let's Encrypt, avec ce qu'est devenu le certificat en service.

Le récapitulatif dit que le port 80 doit être ouvert depuis Internet, ce que la sonde, partie du serveur, ne voit pas. Un échec de Let's Encrypt se dit dans la langue de l'administrateur, avec le texte d'origine sous « détails » ; les codes de l'agent sont écrits en mots, et les colonnes de son journal ne coupent plus un mot, une date ou une adresse. Le texte détaillé de l'agent reste en anglais : la console ne le traduit pas et l'agent n'a pas changé.

## Console : changer son propre mot de passe ne passe plus pour une erreur

Un administrateur qui changeait son propre mot de passe y parvenait, mais se retrouvait sur la page de connexion sans un mot, et le journal d'audit notait « erreur ». Zimbra met fin à tous les jetons du compte avec le changement : la console demandait ensuite, avec un jeton mort, de poser « devra le changer à sa prochaine connexion » (case cochée d'office). La fiche de son propre compte n'a plus cette case, le journal dit « réussi », et la page de connexion dit que le mot de passe a changé et qu'il faut se reconnecter. Rien ne change pour le mot de passe d'un autre compte. La démonstration met maintenant fin aux jetons d'un compte dont le mot de passe change, comme Zimbra. *À la main* : changer son propre mot de passe dans la console d'une machine Zimbra, puis lire le journal.

## Console : un point d'état sur chaque serveur

L'étiquette « la console lui parle » disparaît de la liste des serveurs et de leur fiche : elle ne disait pas si le serveur allait bien. À sa place, un point et son libellé disent l'état de ses services, tel que Zimbra les relève : vert, « tout tourne » ; rouge, « 1 arrêté », avec le nom du service au survol et en clair sur la fiche ; orange, « état inconnu », quand le relevé manque ou a plus de 10 minutes.

Les phrases d'aide qui parlaient du « serveur auquel la console parle » (sessions, files d'attente, certificats) ne s'affichent plus quand il n'y a qu'un serveur, et nomment le serveur quand il y en a plusieurs.

## Console et passerelle MCP : le jeton de l'administrateur ne passe plus par la passerelle

Jusqu'ici, la console envoyait à la passerelle MCP le jeton Zimbra de l'administrateur, que la passerelle utilisait pour lire les droits et les comptes : une passerelle compromise pendant une requête tenait un jeton valable pour tout ce que l'administrateur peut faire. Désormais la console juge elle-même les droits de l'administrateur, global ou délégué, avec son jeton qui ne la quitte pas, puis donne à la passerelle un **ordre signé** : un geste, pour un corps de requête précis, valable 30 secondes, une seule fois. La passerelle ne garde que la clé publique, lue dans un répertoire que la console seule peut écrire ; elle ne peut pas fabriquer d'ordre, n'a plus aucun accès au port d'administration de Zimbra, et refuse toute requête qui porte encore un jeton. La console fait une paire de clés neuve à chaque démarrage, dont la clé privée ne quitte pas sa mémoire.

Chaque geste laisse trois lignes au journal de la console (l'intention, l'ordre, le résultat) et des lignes à celui de la passerelle qui portent le même identifiant d'ordre : les deux journaux se recoupent. Un journal qui ne peut pas s'écrire arrête le geste.

**La fermeture d'un domaine ne se refuse jamais.** Le premier ordre ferme le domaine tout de suite, sans rien lire ; la console lit ensuite les comptes renommés dans le domaine et les reprend par des ordres de suite, par lots. Ce qu'elle n'a pas pu lire (compte illisible, délai dépassé, ordre de suite en échec) est annoncé par son nombre, jamais par une liste, et fermer de nouveau le domaine reprend le reste. Un délégué suit le même chemin et ne lit que le nombre.

À la montée, la console et la passerelle vont ensemble : le paquet de la passerelle écrit `order_keys` (le répertoire de la clé de la console) et `order_keys_owner` dans sa configuration, la console reçoit son répertoire d'exécution et l'option `-gateway-keys`. `admin_soap`, que la passerelle utilisait pour joindre le port d'administration, reste accepté dans une configuration d'avant et n'est plus lu. Une configuration d'avant sans `order_keys` démarre : la prise répond « 503, pas de clé » jusqu'à ce que le paquet la donne. *Essai réel* : une machine Zimbra 10.1.21 au certificat à deux noms, la 157 posée d'abord, puis les binaires de cette version : le scénario complet (global : ouvrir un domaine, changer sa politique, fermer et rouvrir un compte, fermer le domaine ; délégué : liste, droits, domaine hors de sa portée) rend la même chose qu'avant, après le redémarrage de la console seule, de la passerelle seule, puis de la machine ; un domaine de 2 507 comptes ne ralentit pas la page du délégué. *À la main* : la fermeture d'un domaine avec un compte renommé dans un autre domaine, par un administrateur global puis par un délégué.

## Console : un refus qui dit sa vraie raison quand l'attribut système d'un compte est illisible

Quand la console n'exige pas le second facteur, un administrateur entre avec son mot de passe, à condition que la console puisse lire l'attribut `zimbraIsSystemAccount` de son propre compte (elle écarte ainsi les comptes techniques). Un administrateur qui n'a pas ce droit, un délégué sans droit par exemple, était refusé avec « La console exige la double authentification… », ce qui n'est pas vrai. Le refus reste, mais il dit désormais que la console ne peut pas lire cet attribut et qu'il faut demander à un administrateur global de lui en donner le droit. Même texte à la confirmation d'une action sensible ; un compte technique reconnu garde le texte des comptes techniques.

## Console, passerelle et agent des certificats : joindre Zimbra avec un certificat à plusieurs noms

Quand le certificat du port d'administration porte plusieurs noms (ou un joker), Jetty compare le nom reçu en SNI et l'en-tête Host, et répond 400 (« Host does not match SNI ») si Host est l'adresse 127.0.0.1. La console ne pouvait alors faire entrer personne, et la passerelle (courrier et authentification) et l'agent des certificats n'atteignaient plus le port. Le transport vers Zimbra pose maintenant Host = le nom donné, avec le port, par `-zimbra-name` (`server_name` pour la passerelle), le même que le SNI. Un certificat d'un seul nom n'était pas touché ; rien ne change pour lui.

## Webmail : une liste d'adresses collée devient un destinataire par adresse

Coller plusieurs adresses d'un coup dans À, Cc ou Cci en faisait un seul texte illisible, et l'envoi répondait « Ajoutez au moins un destinataire ». Le champ coupe maintenant sur la virgule, le point-virgule et le retour à la ligne, et lit « Nom <adresse> » avec son nom ; les listes copiées d'Outlook (« Dupont, Jean <j@example.org>; Martin, Paul <p@example.org> », virgules dans les noms) sont lues aussi. Ce qui n'est pas une adresse reste dans le champ, et il est dit quand d'autres adresses en sont sorties. *Essai réel* : sonde WebKit (liste collée, saisie, sortie du champ). *À la main* : coller une liste de votre carnet dans chacun des trois champs.

## Webmail : un brouillon fermé après un enregistrement automatique garde ses pièces jointes

Les fichiers joints à un message ne rejoignent le brouillon qu'à la fermeture du panneau ou à l'enregistrement demandé. Quand l'enregistrement automatique passait entre l'ajout d'un fichier et la fermeture, la croix de fermeture croyait tout enregistré et refermait le panneau : le fichier était perdu sans un mot. La croix enregistre maintenant le brouillon avec ses fichiers dès qu'il en reste à joindre. Tant que des fichiers n'ont pas rejoint le brouillon, son état le dit (« pièces jointes pas encore enregistrées »), et fermer l'onglet ou recharger la page demande d'abord confirmation, de même pendant qu'un fichier est encore en cours d'envoi.

## Webmail : un lien pour passer directement au contenu, et des champs mieux délimités

Un lien « Aller au contenu » est le premier élément que le clavier atteint sur chaque page des modules ; il n'apparaît qu'au moment où il a le focus. La liste (ou l'agenda) est désormais la zone principale de la page pour les lecteurs d'écran. Les bordures des champs de saisie sont plus marquées, en clair comme en sombre, pour qu'un champ reste repérable sans son fond.

## Webmail : contrastes et cibles de 24 pixels

Le texte orange de la réponse « Tentative » à une invitation est assombri en thème clair, et les évènements refusés ou annulés (barrés) et les règles éteintes (en italique) gardent la pleine couleur du texte, donc son contraste. Les petites croix (destinataires, étiquettes), la case des tâches, les titres repliables, les jours du mini-calendrier et quelques liens discrets atteignent 24 pixels de côté pour le clic ou le toucher, sans changer d'aspect.

## Webmail : le reste du webmail en allemand, italien et espagnol (langues toujours cachées)

Le centre d'aide, la liste des fuseaux horaires, la sécurité du compte, les applications connectées, les comptes externes, les mots de passe, l'import d'archives et ce qui restait des messages du serveur existent en allemand, italien et espagnol. Tout le webmail est donc traduit en premier jet ; seule la console d'administration reste en anglais. Les trois langues restent cachées tant qu'une personne dont c'est la langue ne les a pas relues.

## Webmail : les messages du serveur en allemand, italien et espagnol (langues toujours cachées)

Les messages que le serveur compose pour le courrier, l'agenda, les contacts, les fichiers, les tâches et les règles de tri (confirmations, refus, noms des jours et des mois, tris, invitations, import et export) existent en allemand, italien et espagnol, avec les titres des réglages (Général, Transfert, Partages, Aide). Les trois langues restent cachées tant qu'une personne dont c'est la langue ne les a pas relues. Le centre d'aide, les fuseaux horaires, la sécurité du compte, les applications connectées, les comptes externes, les mots de passe et l'import d'archives restent en anglais pour l'instant.

## Webmail : les fichiers que le serveur retire d'office, dits en clair

Le serveur retire de lui-même les plus anciens fichiers déposés et pas encore joints, quand un nouveau ne tient pas : « envoyez ou jetez-en d'abord » ne se dit donc plus. Un fichier trop gros pour le serveur dit toujours « Fichier trop gros ». Un fichier retiré avant l'enregistrement ou l'envoi du message donne « Un fichier du message n'est plus là : joignez-le de nouveau », et le message ne part jamais sans lui. Un fichier .ics ou .vcf retiré avant d'être lu dit « Le fichier n'est plus sur le serveur : envoyez-le de nouveau ». Dans la rédaction, un brouillon refusé pour une raison que le serveur donne (un fichier disparu) la dit au lieu de « Brouillon non enregistré » seul, et n'est pas retenté ; seul un serveur qui ne répond pas est retenté.

## Webmail : une adresse suspendue et la connexion pendant une coupure

Une adresse que le serveur de messagerie suspend (trop d'échecs de connexion) lit maintenant le temps à attendre, un quart d'heure, et non « dans un instant ». La page de connexion répond 503 avec Retry-After pendant une coupure, au lieu de 502.

## Webmail : pendant une coupure du serveur de messagerie, un message clair et un brouillon qui se rejoue

Quand le serveur de messagerie est coupé quelques minutes (une mise à jour), une page répondait « Le serveur de messagerie n'a pas pu répondre » avec un code 500, sans dire d'attendre. Elle répond maintenant 503 avec « Le serveur de messagerie ne répond pas. Réessayez dans un instant. » et un en-tête Retry-After. Dans la rédaction, un brouillon qui n'a pas pu être écrit est retenté tout seul (10 s, puis 20, 40 et 60 s) jusqu'à ce qu'il le soit : le texte reste à l'écran et dans la copie de secours de l'onglet, et la ligne d'état passe à « Brouillon enregistré à… » dès que le serveur revient, sans toucher une touche.

## Webmail : sur un téléphone, les pastilles de la liste passent à la ligne

Sur un écran de 320 px, les pastilles en tête de la liste (Tous, Non lus, Suivis) poussaient le bouton de tri hors de l'écran dès qu'une langue les écrivait plus longues (l'italien). Elles passent maintenant à la ligne et le bouton de tri reste visible.

## Webmail : sous 340 px, la barre d'onglets du téléphone ne garde que les icônes

Sur un très petit écran, ou une page agrandie à 400 %, les noms des onglets (en allemand, « Einstellungen » est long) se touchaient. Sous 340 px de large, la barre garde l'icône de chaque onglet ; son nom reste lu par un lecteur d'écran.

## Webmail : l'allemand, l'italien et l'espagnol, cachés tant qu'ils ne sont pas relus

L'écran de connexion existe en allemand, en italien et en espagnol, en premier jet. Ces langues sont cachées : le navigateur ne les choisit pas, le réglage de la langue ne les propose pas, et un compte dont la préférence enregistrée est l'une d'elles a l'anglais. L'option `-language-drafts`, éteinte d'office, les rend visibles sur un serveur d'essai, pour les personnes qui relisent les textes. Une langue cesse d'être cachée dans un commit à part, qui dit qui l'a relue.

## Webmail sur le cœur : le formulaire d'une règle voit un dossier fait à l'instant

Le formulaire d'une règle ne proposait pas un dossier créé ailleurs (dans Outlook, par exemple) moins de vingt secondes plus tôt : la liste des dossiers est gardée vingt secondes. Il relit maintenant les dossiers à son ouverture, page rare qu'on ouvre souvent juste après en avoir fait un. Les autres listes (la barre, le choix d'un dossier où déplacer) gardent leurs vingt secondes : le dossier y vient seul, rien n'est refusé.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : une étiquette ou un dossier fait ailleurs à l'instant se trouve

Une règle qui portait une étiquette créée par un autre client moins de vingt secondes plus tôt était refusée (« Cette étiquette n'existe plus. »), alors que le cœur la connaissait : le webmail gardait la liste des dossiers et des étiquettes de la connexion pendant vingt secondes. Quand un nom d'étiquette ou de dossier n'y est pas, il relit désormais le cœur une fois avant de refuser (règle, étiquette posée, déplacement, dossier visé par un geste). Il ne relit rien de plus quand il trouve ce qu'il cherche, et la durée de garde ne change pas.

**Sur un serveur Zimbra**, rien ne change.

## Webmail : le profil de l'iPhone en ActiveSync dit quels services le serveur tient

Le profil de l'iPhone en ActiveSync marque maintenant les services : le courrier, l'agenda, les contacts et les rappels sont activés, les notes ne le sont pas, car le serveur ne les tient pas encore. L'appareil ne propose donc plus un service vide. Les clés sont celles de la charge « Exchange ActiveSync » d'Apple (iOS 13 et suivants) ; l'utilisateur peut toujours réactiver un service dans les réglages de son appareil. Le profil du Mac et celui de l'iPhone en IMAP ne changent pas.

## Webmail sur le cœur : les réglages de l'agenda sont ceux du compte

Sur le cœur, Réglages › Agenda lit et écrit la vue d'ouverture, le premier jour de la semaine, les heures de travail, la durée d'un nouvel évènement, l'affichage des invitations refusées et les numéros de semaine : le cœur les garde pour le compte, sur tous ses appareils, et les vues du calendrier les suivent. Le premier jour reste celui de la langue tant qu'on n'en choisit pas un autre. Le rappel et l'agenda d'un nouvel évènement ne sont pas gardés par le cœur : la carte ne les demande pas. Un cœur plus ancien, qui ne donne pas ces réglages, n'offre pas la carte, et le calendrier garde sa semaine habituelle.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : l'importance d'un message se voit dans la liste

Sur le cœur, la liste des messages montre la marque « haute » ou « basse » d'un message (et d'une conversation : la plus haute de ses messages, sinon la plus basse), comme sous Zimbra. Le cœur garde les deux en-têtes qui la disent dès l'arrivée du message et les rend avec le reste de la liste : pas d'appel à part, pas d'attente. Un message d'avant la mise à jour du cœur n'a pas encore sa ligne tant que le cœur ne l'a pas posée : sa page est plus lente, pas fausse. Si le cœur ne peut pas lire un fichier pour la dire, ou ne donne pas ces en-têtes dans une liste (un cœur d'avant), la liste est relue sans la marque, entière, sans erreur.

**Sur un serveur Zimbra**, rien ne change.

## Webmail : « corps: » cherche dans le texte du message, et une recherche refusée a sa page

Sur le cœur, `corps:mot` (ou `body:mot`) cherche dans le texte des messages, comme le filtre « body » de JMAP. Une recherche que la source ne sait pas faire (un mot sans filtre sur le compte) rend désormais la page de la recherche, la requête gardée dans le champ et une phrase qui dit de l'écrire comme un texte simple ou de la laisser de côté, et non plus une page d'erreur seule.

**Sur un serveur Zimbra**, rien ne change.

## Webmail : une réunion annulée se voit dans l'agenda, et on ne lui répond plus

Une réunion annulée par son organisateur restait dans la grille de l'agenda comme n'importe quelle réunion, et sa fiche, qui disait pourtant « Cet événement est annulé », offrait encore d'accepter ou de refuser. La grille (semaine, mois, liste) la montre maintenant barrée et atténuée, à partir de l'état « annulé » que le serveur donne ; elle ne compte plus comme occupée ; sa fiche n'offre plus de réponse mais « Retirer de l'agenda ». Sur le cœur, un invité qui retire une réunion annulée n'envoie rien : l'annulation est déjà arrivée, et la retirer n'y répond pas ; l'organisateur garde l'envoi, rien ne prouve que son annulation soit partie. Pour une date d'une série, on retire la date ; la série aussi quand c'est elle qui est annulée (une date annulée seule laisse la série tenir). L'annulation se dit aussi en texte (« annulé ») dans la grille et la liste, qui n'écrit plus « À répondre » d'une réunion annulée ; la liste prend maintenant aussi les styles des réunions refusées, provisoires et à répondre, comme la grille.

## Webmail sur Zimbra : un geste sur une règle de tri vise la règle montrée

Zimbra garde deux règles de même nom, et la page retrouvait la règle d'un geste par son nom : activer, déplacer ou modifier la seconde touchait la première, et supprimer l'une retirait toutes celles de ce nom. Un formulaire resté ouvert pendant qu'une règle était changée ailleurs écrasait aussi ce changement sans rien dire, et « Modifier » ouvrait toujours la première règle du nom, si bien que la seconde ne pouvait pas être modifiée. « Appliquer » lançait côté serveur une règle désignée par son nom seul : avec deux règles du même nom, elle est maintenant refusée, avec l'invitation à en renommer une. Chaque page garde maintenant l'empreinte de la règle qu'elle a lue (son nom et son texte) : le geste vise celle-là, et il est refusé si la règle a changé depuis (« les règles ont été changées ailleurs : rechargez la page »), la saisie d'un formulaire restant à l'écran. Zimbra n'a pas d'écriture conditionnelle : la liste est relue juste avant d'être écrite, et il reste l'intervalle d'un aller-retour, pendant lequel un autre client peut encore être écrasé.

## Webmail sur le cœur : un geste sur une règle ne tombe plus sur une autre

Sur le cœur, les règles de tri sont un script, et un geste (activer, déplacer, supprimer, modifier) retrouvait sa règle par son nom. Un bloc du script sans nom reçoit « Règle N » d'après son rang : si un autre client insérait un bloc sans nom entre l'ouverture de la page et le geste, le même nom désignait un autre bloc, qui était supprimé ou changé sans rien dire. Chaque page garde maintenant l'empreinte de la règle qu'elle a lue, et le geste est refusé si la règle n'est plus la même : « les règles ont été changées ailleurs : rechargez la page ». Une règle modifiée garde ce qui a été saisi dans le formulaire. Un message qui arrive pendant ce temps ne refuse rien, et l'écriture se refait si le compte a bougé entre la lecture et l'écriture sans que le script ait changé.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : pourquoi une invitation n'est pas dans l'agenda, et y répondre quand même

Sur le cœur, une invitation que le serveur n'a pas mise dans l'agenda dit pourquoi : l'expéditeur n'a pas pu être confirmé, le message ne vient pas de l'organisateur, le serveur n'a pas eu le temps de la lire, elle ne vous invite pas, votre agenda garde une version plus récente… Là où le serveur l'accepte, la carte propose Accepter, Peut-être et Refuser : la réunion est alors mise dans l'agenda avec la réponse, et la réponse part à l'organisateur que nomme le fichier, dont l'adresse est écrite (la case « Ne pas prévenir l'organisateur » la retient). C'est le cas quand l'expéditeur n'a pas pu être confirmé ou n'est pas l'organisateur, quand le temps a manqué, et quand le serveur ne donne pas de raison (une invitation classée indésirable à tort, puis remise en réception). Pas quand le serveur refuserait chaque fois : il ne lit pas le fichier, ou l'agenda ne peut pas le garder. Le serveur juge la demande une seconde fois au clic. Une carte rouverte après un refus propose encore de répondre : le serveur n'en garde pas de trace. Un message qui annule ou répond n'est pas appelé « invitation ». Une boîte pleine est dite comme telle. Un serveur plus ancien, ou Zimbra, garde la carte telle qu'elle était.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : renvoyer une invitation

Sur le cœur, la fiche d'un événement que l'on organise propose « Renvoyer l'invitation » quand le serveur la prend en charge pour le compte. L'invitation repart aux participants que le serveur prévient : pas à l'organisateur, pas à ceux qui envoient leurs propres messages. Si l'un de ceux que le serveur prévient n'a pas d'adresse où envoyer, le serveur refuse tout et rien ne part : la page le dit. Pour une date d'une série, seule une date déjà modifiée part seule ; une autre date renvoie la série, et le bouton le dit avant le clic. Le bouton ne se presse pas deux fois. La page dit à combien de participants l'invitation est repartie : « renvoyée » veut dire que le serveur avait des destinataires à prévenir, et c'est lui seul qui sait s'ils l'ont reçue. Sans la prise en charge du serveur, le bouton n'est pas là. La proposition d'un autre horaire reste absente du cœur.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : les gestes sont complets dans l'archive et les dossiers personnels

Sur le cœur, après avoir déplacé, archivé ou jeté un message depuis l'archive ou un dossier personnel, « Annuler » est proposé, depuis le dossier comme depuis une recherche. « Annuler » remet en place ce que le geste a déplacé, la conversation entière sauf ses envois et ses brouillons, comme sur Zimbra : après un archivage ou un déplacement il ne faisait rien, il ne remettait que la corbeille. Annuler « Indésirable » retire la marque, annuler « Pas indésirable » la remet. La palette y propose « Tout marquer comme lu » et « Vider ce dossier ». Dans la palette, la touche ⇥ sur une étiquette dont le nom a un espace l'écrit entre guillemets.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : une recherche se restreint à un dossier

Sur le cœur, choisir un dossier dans les filtres de la recherche, ou l'écrire depuis la palette, rendait toujours une liste vide : le cœur lisait le terme comme du texte. Il cherche maintenant dans ce dossier, système ou personnel, archive comprise. Les dossiers d'un partage ne sont plus proposés, la recherche du cœur ne lisant que le compte. Depuis une recherche, les gestes sur une ligne d'un dossier personnel ou de l'archive ne sont plus refusés.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : « Archiver » crée le dossier d'archive au premier usage

Le cœur ne crée pas de dossier d'archive avec un compte. Sur le cœur, « Archiver » et « Envoyer et archiver » le créent maintenant au premier archivage (un dossier « Archive » avec le rôle d'archive ; si un dossier de ce nom existe déjà sans le rôle, « Archives »), puis y rangent le message. Ils ne le font que pour le compte de la personne : le courrier d'un compte partagé ne s'archive pas dans les dossiers de son propriétaire. Avant, le geste répondait qu'il n'y avait pas de dossier d'archive.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : la recherche, le petit calendrier et « Envoyer et archiver » suivent le compte

Sur le cœur, trois réglages de plus vivent dans le compte : « Inclure le dossier Indésirables dans les recherches » et « Inclure le dossier Corbeille dans les recherches » (une recherche dans tout le compte les laisse de côté tant qu'on ne le demande pas), le petit calendrier au bas des dossiers du courrier, et le bouton principal « Envoyer et archiver » d'une réponse. La carte d'archivage n'y propose que ce bouton : le cœur ne garde pas de dossier d'archive. Le petit calendrier ne parle plus de tâche quand le cœur n'en a pas, et la carte du calendrier, dont le cœur ne garde encore aucun réglage, n'est plus affichée pour refuser chaque changement.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : les menus ne montrent que ce que le cœur sait faire

Sur le cœur, le menu du haut ne propose plus « Fichiers » ni « Tâches », et le menu des Réglages ne liste plus « Comptes externes », « Transfert », « Bloqués et autorisés » ni « Import/Export » : ces pages n'avaient rien à montrer, ou disaient qu'elles ne pouvaient pas être lues. Chacune revient au menu avec le lot qui la fait fonctionner. La carte du calendrier ne dit plus qu'elle vaut aussi pour la version classique, et l'aide de la recherche ne parle plus de la syntaxe de Zimbra : le cœur n'a pas de version classique.

**Sur un serveur Zimbra**, rien ne change.

## Webmail sur le cœur : l'ordre des dossiers se règle

Sur le cœur, le menu d'un dossier personnel propose « Monter ce dossier » et « Descendre ce dossier » : il change de place parmi les dossiers du même parent, et le webmail dit sa nouvelle place une fois la page relue (« Clients » est maintenant le dossier 2 sur 3). Deux dossiers qui avaient le même numéro (le défaut) sont renumérotés d'un coup ; si les dossiers ont changé entre-temps, ils sont relus une fois et le déplacement se fait sur ce qu'ils sont devenus.

**Sur un serveur Zimbra**, rien : les dossiers restent triés par nom.

## Webmail sur le cœur : les réglages de lecture et de rédaction suivent le compte

Sur le cœur, les réglages d'affichage et de rédaction s'écrivent enfin et suivent le compte d'un poste à l'autre : images distantes (bloquées par défaut), liste par conversation ou par message, ce qui s'ouvre après une suppression, ordre des messages d'une conversation, délai avant « lu », copie dans Envoyés, signature sous la réponse, citation d'une réponse et d'un transfert, rappel de pièce jointe oubliée, réponse rapide, raccourcis d'une touche, couleur d'accent, accusés de lecture (demander ou jamais) et rappel de la réponse automatique. Le cœur borne chaque valeur. Sans copie dans Envoyés, le message est détruit une fois parti. Un cœur qui ne donne pas ces réglages garde les défauts du webmail et ne les offre pas. Avant, ces écrans disaient « pas offert ».

**Sur un serveur Zimbra**, rien : les réglages sont ceux de Zimbra, comme avant.

## Webmail sur le cœur : les destinataires se complètent

Sur le cœur, en écrivant un message, le début d'un nom ou d'une adresse propose jusqu'à huit adresses, prises dans les contacts de la personne, puis dans ceux qu'on partage avec elle, puis dans l'annuaire (les personnes et les listes : l'adresse d'une liste se propose, ses membres ne se déplient pas). Le webmail ne garde que ce dont chaque mot tapé commence un mot du nom, d'un surnom ou de l'adresse, majuscules et accents repliés, et une adresse n'est proposée qu'une fois. Une source qui répond mal ne vide pas les autres. Avant, rien ne se proposait. Le choix de compléter ou non par l'annuaire et par les partages n'existe pas : les deux sont lus. L'annuaire ne replie pas les accents : un début sans accent ne trouve pas un nom accentué.

**Sur un serveur Zimbra**, rien : la complétion est celle d'avant.

## Webmail sur le cœur : la carte d'une invitation dans le message

Sur le cœur, un message qui porte une invitation montre la carte de l'évènement que l'agenda tient (même identifiant, même organisateur) et y répond : Accepter, Peut-être ou Refuser agissent sur cet évènement, à sa date quand le fichier n'en porte qu'une. Une annulation, une version plus récente ou une réponse que dit le fichier et que l'agenda ne porte pas sont données comme la parole de l'expéditeur, nommé, sans changer la carte. Un fichier que l'agenda ne tient pas se lit seul, sans réponse ; il en va de même d'un message d'une boîte partagée, et l'évènement que le compte organise lui-même n'offre pas de réponse. Avant, le message gardait son fichier et une ligne disait que répondre n'était pas offert. Proposer une autre heure et renvoyer l'invitation restent « pas offerts ».

**Sur un serveur Zimbra**, rien : la carte et ses réponses sont celles d'avant.

## Webmail sur le cœur : les invitations de l'agenda partent

Sur le cœur, créer, déplacer, modifier ou supprimer un évènement qui a des participants envoie l'invitation, la mise à jour ou l'annulation ; répondre à une invitation envoie la réponse à l'organisateur, sauf avec « Ne pas notifier ». Un changement d'agenda seul, une étiquette, une copie ou un import n'envoient rien. Si le cœur ne sait rien envoyer, ou si un participant n'a pas d'adresse d'agenda où il écrive, le geste est refusé et rien n'est changé. Avant, les participants étaient gardés dans l'évènement sans être prévenus. Il faut un cœur qui offre `sendSchedulingMessages` (celui du 20 décembre 2026 ou plus récent).

**Sur un serveur Zimbra**, rien : Zimbra envoie lui-même ses invitations, comme avant.

## Webmail sur le cœur : un message joint se lit

Sur le cœur, un message transféré en pièce jointe (une pièce `message/rfc822`) se lit sous le message qui le porte : de qui, à qui, la date à laquelle il a été envoyé, l'objet et le corps. Avant, le bloc disait « illisible ». Ses fichiers ne sont pas offerts : le bloc dit combien il en porte, et renvoie à son `.eml`, qui les donne ; un message joint à un message joint compte pour l'un de ces fichiers.

**Sur un serveur Zimbra**, rien : le message joint s'y lisait déjà, avec ses fichiers.

## Console : le renouvellement recharge enfin le serveur de courrier

Après un déploiement ou un renouvellement, l'agent des certificats recharge le proxy, puis le serveur de courrier. Le second rechargement passait par `sudo postfix reload`, que le sudoers du produit refuse à zimbra (il ne lui laisse que l'enveloppeur `zmpostfix`) : il échouait, l'agent le disait (« Reloading the MTA failed »), et le serveur de courrier gardait l'ancien certificat en STARTTLS jusqu'à son prochain redémarrage. L'agent lance maintenant `zmpostfix reload` quand l'enveloppeur est là, et `postfix reload` sinon, comme sur un Zimbra d'origine.

## Webmail sur le cœur : l'importance d'un message

Sur le cœur, la rédaction offre l'importance « haute » ou « basse », comme sur Zimbra ; le message part avec les en-têtes `X-Priority` et `Importance`, et « normale » n'écrit rien. Avant, le choix n'était jamais offert, et ne partait donc jamais. Un message ouvert et un brouillon rouvert disent leur importance, lue dans ces en-têtes (`X-Priority` d'abord quand il est lisible, sinon `Importance`). La liste et la ligne d'une conversation ne la montrent pas encore : elles attendent que le cœur donne ces deux en-têtes dans la liste. Le cœur ne trie pas par importance, alors que le webmail le fait sous Zimbra.

**Sur un serveur Zimbra**, rien : l'importance y est un drapeau du message, offert et lu comme avant.

## Webmail sur le cœur : chercher par étiquette

Sur le cœur, la recherche comprend `tag:` (et `étiquette:`) : `tag:Planning` trouve les messages qui portent l'étiquette, `-tag:Planning` ceux qui ne la portent pas. La ligne passe au cœur comme les mots-clés de la norme (RFC 8621), sans rien de propre au cœur. Le nom se prend à la casse près, comme le cœur compare les noms ; sans cela, le même nom sans ses accents si une seule étiquette l'a, et la ligne est refusée si deux l'ont. Une étiquette que le compte n'a pas se dit (« L'étiquette « x » n'existe pas »), au lieu de ne rien trouver sans un mot (Zimbra refuse aussi cette ligne). Avant, `tag:` se disait « pas offert à ce compte ».

**Sur un serveur Zimbra**, rien : la recherche de Zimbra comprend déjà les étiquettes, et le webmail la lui passe telle quelle.

## Webmail : comptes externes, ce que la case « deux sens » promet et la limite d'essais

Sur un compte externe IMAP, la case « Synchroniser dans les deux sens » promettait aussi qu'un dossier créé dans le webmail serait créé sur le compte distant. Le webmail ne crée rien chez le compte distant, et l'essai n'y a pas vu le dossier créé : la case ne le promet plus. Elle, comme la ligne du compte une fois créé, ne promet plus que ce qui a été constaté : un message supprimé dans le webmail l'est aussi sur le compte distant, et un message déplacé vers un autre dossier de ce compte l'est là-bas.

La page des réglages dit aussi la limite des essais : tester, « Relever maintenant » et enregistrer avec un mot de passe se connectent au serveur distant, dix fois par quart d'heure au plus, pour tous les comptes externes d'un compte de messagerie ensemble (la documentation ajoute cent par adresse réseau, partagées par tous les comptes derrière la même adresse). Au-delà, la page dit dans combien de temps réessayer. La limite n'a pas changé ; seule sa mention est nouvelle.

**Sur le cœur**, rien : les comptes externes n'y sont pas offerts. Tout ce qui précède vaut sous Zimbra.

## Agent des certificats : les noms internes en anglais

Les gestes que l'agent demande à ses instances, les clés JSON de ses échanges avec la console et de son état enregistré, les mots qu'il écrit (raisons, étapes, résultats, modes, environnements), les routes de `console.sock`, les clés d'`acme.conf`, les sockets, leurs descripteurs et le binaire des gestes passent de leur nom français à leur nom anglais. L'ancien et le nouveau nom sont lus le temps de la mise à jour : la réponse d'un geste est dans la langue de la demande, la console et l'agent lisent les deux, l'agent sert les deux descripteurs du défi et de la santé, et cherche les sockets des gestes d'avant quand ceux d'aujourd'hui ne sont pas là. L'état enregistré passe à la version 3 à son premier enregistrement, et son fichier d'avant est gardé à côté (`etat.json.v1` ou `etat.json.v2`) ; l'agent d'avant refuse la version 3, et il n'y a pas de retour sans l'état d'avant. Le journal signé n'est pas réécrit, le magasin des gestes et le fichier de la clé d'un compte gardent leur nom. Les lignes d'audit portent maintenant les codes anglais (`acme.right`, `acme.account`…) : une règle de supervision posée sur un refus ou une erreur est à reprendre. Voir `docs/admin/noms-internes.md`.

## Webmail sur le cœur : les réglages de lecture et d'écriture

Sur le cœur, la page « Général » ne montre que les réglages que le cœur garde : le format des nouveaux messages (`Preferences`), lu avec le reste à la connexion, et la liste des expéditeurs de confiance. Les cartes que le cœur n'a pas (l'ordre des conversations, le regroupement, la citation, l'après-suppression, l'envoi, les images, le rappel de pièce jointe) ne sont plus montrées, et leur formulaire est refusé ; la carte des accusés de lecture dit que le webmail demande toujours. Un expéditeur de confiance dont le domaine a des accents est reconnu, que la liste le garde en étiquettes ASCII ou non, et la page le montre avec ses accents.

**Sur un serveur Zimbra** (trois changements du lot), presque rien : la page « Général » montre toutes ses cartes, comme avant. Le premier change deux détails de la liste des expéditeurs de confiance : un expéditeur dont le domaine a des accents est reconnu, que la liste le garde avec ses accents ou en `xn--`, et la liste montre chaque domaine comme on le lit, en minuscules et avec ses accents ; l'ajout accepte une valeur sans « @ » (un domaine seul), et refuse deux « @ » ou une tabulation. Le deuxième (les refus du cœur dits en toutes lettres, le format écrit seulement s'il change) : rien. Le troisième (le texte de la carte du format de rédaction) : rien, la phrase sur le rappel de pièce jointe et la version Classic y reste.

## Webmail sur le cœur : les règles de tri

Sur le cœur, les filtres du webmail sont le script Sieve du compte (`SieveScript`, RFC 9661) : le script actif, que la livraison lit avant d'écrire chaque message. Le webmail l'écrit sous une seule forme, une règle par bloc, et le relit ; ce qu'il ne représente pas (un bloc écrit ailleurs, une commande seule, un `if` avec `elsif`) reste dans le script, au caractère près, et se déplace ou se supprime comme une règle. Un script actif écrit ailleurs est repris, jamais éteint ; un script que le webmail ne sait pas découper n'est pas modifié. Une règle nomme son dossier par son nom, jamais par son identifiant, avec `:create` : sur le cœur, supprimer un dossier le met à la Corbeille sans changer son identifiant, et un identifiant y aurait classé le courrier en silence. Renommer ou déplacer un dossier suit dans les règles ; le mettre à la Corbeille, le détruire ou le déplacer sous un dossier de la Corbeille arrête les règles qui y classent, et la page le dit. Les conditions sur de, à, cc, l'objet, un en-tête, le corps, la taille, la liste, l'envoi en masse et l'accusé de lecture sont offertes, avec classer, étiqueter, marquer suivi ou lu, garder, supprimer et arrêter ; ne le sont pas, parce que le cœur n'a rien pour les dire : les règles de départ, la redirection, la date, le carnet d'adresses, les invitations, la pièce jointe, la priorité, et appliquer une règle aux messages déjà là. Le courrier indésirable n'est pas filtré ; la page le dit, et dit la dernière erreur du script quand le cœur la garde.

**Sur un serveur Zimbra** : rien. Les filtres restent les règles de Zimbra, avec les mêmes écrans ; l'écran des règles à script, la lecture de l'état du script et le nom de dossier d'une règle n'existent que sur le cœur.

## Webmail sur le cœur : l'absence (réponse automatique)

Sur le cœur, le réglage « Réponse automatique » lit et écrit la réponse du compte (`VacationResponse/get` et `/set`) : active ou non, un message et des dates. Le cœur répond à chaque expéditeur une fois par période, jamais à un automate ni à une liste. Un jour entier va du premier instant du jour local à celui du lendemain (la fin du cœur est exclusive), y compris dans un fuseau dont un changement d'heure saute minuit ; sans « Toute la journée », ce sont les deux instants. Le webmail n'écrit que le texte : un message mis en forme ailleurs se lit en texte, la page le dit, et l'enregistrement retire la mise en forme. Le sujet posé par un autre client reste. Le cœur n'a ni message distinct pour l'extérieur, ni rappel à enregistrer : ces choix n'apparaissent pas, et le rappel à la connexion, qui suit la période (chaque borne seule), offre de couper la réponse. Le blocage de l'agenda pendant l'absence n'est pas offert sur le cœur. Les jours saisis sont aussi lus par leur premier instant sur Zimbra (`DayStart`), où un minuit sauté plaçait le jour sur la veille.

**Sur un serveur Zimbra** (trois commits : la réponse automatique, l'essai de l'Info, la doc et ce journal), un seul détail : les jours d'une absence se prennent au premier instant du jour du compte, y compris dans un fuseau où le changement d'heure saute minuit, où le premier jour commençait la veille ; sinon rien, la page garde son message pour l'extérieur, son agenda et son rappel. Les deux derniers commits n'ont pas de code.

## Webmail sur le cœur : les identités et leurs signatures

Sur le cœur, les réglages « Personas » et « Signatures » portent les identités du compte (`Identity/get` et `Identity/set`) : une adresse d'envoi (donnée à la création, qui ne change plus), un nom affiché, une adresse de réponse et une signature, que le webmail nettoie, garde en HTML et dont il tire le texte. Les pages n'offrent plus ce que le cœur ne garde pas (nom du persona, choix de signatures, choix automatique par adresse ou par dossier, carte de visite). L'adresse que le cœur interdit, une signature de plus de 64 Kio (dite en octets) et un nom de plus de 256 octets sont refusés avec leur raison ; l'identité du compte ne se supprime pas. À la rédaction, les adresses d'envoi sont celles des identités, et la copie cachée d'une identité se pose sur un message neuf, une réponse ou un transfert (un badge à part, qui part avec l'expéditeur), jamais sur un brouillon rouvert.

**Sur un serveur Zimbra** : rien. Les personas et les signatures gardent leurs écrans, leurs mots et leurs gestes ; la liste des identités, l'adresse qui ne change plus et la copie cachée d'une identité n'existent que sur le cœur.

## Webmail : la page d'une erreur ne dit « supprimé ou déplacé » que pour une page introuvable

La page d'une erreur ajoutait toujours « Il a peut-être été supprimé ou déplacé depuis. », même pour un refus qui donne sa raison (un agenda sans événement à exporter, un fichier qui n'est pas un agenda). Seule une page introuvable le dit maintenant ; les autres disent leur titre seul.

## Webmail sur le cœur : l'import et l'export d'un agenda

Quand le cœur sert `CalendarEvent/parse` et `CalendarEvent/export`, le webmail sur `-core` exporte un agenda à soi en fichier iCalendar et y importe un fichier `.ics` : le fichier est déposé, lu par le cœur, puis ses événements sont créés dans l'agenda choisi, sans inviter personne, autant à la fois que le cœur le permet. Un événement dont l'UID est déjà au compte n'est pas refait : la page le dit à part (« 2 événements importés sur 5 : 2 déjà au compte, 1 non importé »). Un fichier de réponse, d'annulation ou d'une méthode inconnue n'est pas un événement : ses entrées sont comptées non importées ; un fichier qui publie des événements ou qui y invite s'importe. Le cœur juge le fichier entier : plus de 8 Mio, plus de 10 000 événements, aucun événement ou un événement illisible (un événement sans début, par exemple) le refusent d'un bloc, et la page le dit. Un agenda sans événement ne s'exporte pas : la page dit qu'il n'y a rien à exporter. Les pages d'import disent maintenant, pour tous les serveurs, ce que le serveur avait déjà au compte quand il le sait.

**Sur un serveur Zimbra** : rien de visible. L'import et l'export d'un agenda gardent leurs écrans et leurs phrases ; l'adresse de retour de l'import porte deux compteurs de plus (déjà au compte, refusés) ; Zimbra ne renseigne que le second, et la phrase ne change que si le premier n'est pas nul, ce que seul le cœur dit.

## Agenda : un partage où l'on n'écrit que ses propres valeurs s'étiquette

Le cœur donne, par le droit `mayUpdatePrivate` d'un agenda, celui de poser ses propres étiquettes sur un événement qu'on ne peut pas écrire : la fiche offre les étiquettes avec ce droit.

## fluid-ng-gateway 0.6.1, console 0.16.0 et webmail 0.12.0 — GA 154

Le webmail 0.12.0 et la console 0.16.0 reprennent les changements ci-dessous, du plus récent au plus ancien, jusqu'à la GA 152 ; la passerelle 0.6.1 ne change que par ce qu'elle partage avec eux (le rendu de la lecture, rangé dans un paquet à part). convert, spell et eas gardent le binaire de la GA 152.

## Webmail : l'autoconfiguration de Thunderbird est servie

Le nginx du webmail répond aux trois adresses que Thunderbird interroge pour configurer un compte (`/.well-known/client-autoconfig.xml`, `/mail/config-v1.1.xml` et `/.well-known/autoconfig/mail/config-v1.1.xml`) par un fichier fixe : les noms et les ports IMAP et SMTP de `FRONT_CLIENTS` (993 et 587 par défaut), le chiffrement suivant le port. Le domaine est celui du nom demandé (`autoconfig.<domaine>` ou le domaine lui-même), jamais le paramètre `emailaddress`, que rien ne lit. Sans IMAP ou sans SMTP dans `FRONT_CLIENTS` (vide, ou `auto` qui n'a trouvé aucun nom public), le bloc est laissé de côté et rien ne répond à ces adresses. Le nom `autoconfig.<domaine>` doit figurer dans le certificat : la console le propose, voir la section sur le certificat de Let's Encrypt plus bas.

## Console : un compte hors des domaines d'un administrateur délégué répond comme un compte absent

Un administrateur délégué qui demande, par son adresse, un compte hors de ses domaines (sa fiche, celle d'un administrateur, ses appareils, ses sessions, ses accès MCP, ou un formulaire envoyé pour lui) reçoit désormais la même réponse que pour un compte qui n'existe pas : 404, « Introuvable : il a peut-être été supprimé ou renommé. », au lieu d'un 403 qui apprenait que le compte existe. L'administrateur global n'est pas concerné. Le journal d'audit garde le refus du serveur.

## Contacts : une fiche se glisse sur un carnet, les boutons des formulaires restent à l'écran

Une fiche de la liste (ou la sélection dont elle fait partie) se glisse sur un carnet de la colonne et s'y déplace, comme par le menu « Déplacer » ; sur la corbeille, elle y va. Les boutons « Annuler » et « Enregistrer » d'un formulaire de fiche, et ceux d'une tâche, restent au bas de ce qu'on voit : une fiche dépliée par « Plus de champs » est plus haute que la fenêtre.

## Webmail sur le cœur : les points d'accroche des plugins

Quand le cœur sert `GET /api/v1/hooks` et `POST /api/v1/hooks/{plugin}/{hook}` (le relais du contrat 1.0), le webmail sur `-core` les lit : le bouton « Plugins », le panneau et l'entrée du menu « Plus » d'un message ne paraissent que si le cœur liste, pour ce compte, un point `panel` ou un point `message.action` sur un message ; la liste est gardée une minute par session, compte et type. Tant que le cœur ne sert pas ces routes (il répond 404), rien ne paraît. L'appel passe par la prise du webmail avec la session de l'usager, qui ne va pas plus loin : le cœur signe son propre jeton pour le plugin. La réponse est lue en flux (`block`, `text.delta`, `end`, `problem`) ou en blocs d'un coup, avec des bornes posées avant tout décodage ; les liens vers des messages se résolvent dans le compte de l'objet de l'appel, par morceaux de `maxObjectsInGet`. Le minuteur du premier octet court dès l'appel, et une session finie dans le panneau mène à la connexion. Sans plugin inscrit au cœur, rien ne change.

## Console : le certificat de Let's Encrypt porte aussi `autoconfig.<domaine>`

Pour chaque domaine de l'installation, la console propose maintenant `autoconfig.<domaine>`, le nom que Thunderbird interroge d'abord pour configurer un compte de messagerie, à côté de `autodiscover.<domaine>`. La règle est la même : le nom entre dans le certificat quand il pointe sur le serveur, et il est écarté avec sa raison sinon. Il vient après les noms autodiscover et les noms saisis, et ne prend que la place qui reste des 100 noms d'un certificat : un nom que le certificat porte déjà ne sort jamais pour lui faire place. En automatique, un certificat que l'agent a posé en version 2 le reçoit au renouvellement suivant, si le nom pointe sur le serveur ; un certificat repris de l'état de la version 1 le garde décoché, comme tout nom qui pointe depuis la dernière commande, et l'administrateur le coche par une nouvelle commande.

## fluid-ng-gateway 0.6.0, console 0.15.0 et webmail 0.11.0 — GA 152

Le webmail 0.11.0, la console 0.15.0 et la passerelle 0.6.0 reprennent les changements ci-dessous, du plus récent au plus ancien, jusqu'à la GA 150 ; la GA 151 (webmail 0.10.1, console 0.14.1, passerelle 0.5.2) y est comprise, et la GA 153 garde les versions de la 152.

## Webmail : une partie HTML sans charset se lit dans l'ordre du HTML

Une partie `text/html` sans charset dans son en-tête (ou en US-ASCII) dont les octets sont de l'UTF-8 valide au-dessus de 127 est lue en UTF-8 : un navigateur la prendrait pour du windows-1252 et montrerait « gÃ©rer ». La détection suit l'ordre d'un navigateur : l'en-tête, puis la balise `meta` du premier Kio, puis la détection. Une partie dont le `meta` annonce un charset (windows-1252, par exemple) est lue comme il le dit ; un texte sur 7 bits, ou dont les octets ne sont pas de l'UTF-8, est lu comme avant. La borne de huit Mio porte sur les octets et sur le texte décodé.

## Console : l'administrateur de domaine gère la porte MCP de son domaine

Un administrateur délégué ouvre, règle et ferme la porte MCP des domaines où le serveur lui en donne le droit (`modifyDomain` pour ouvrir ou régler, `getDomain` pour voir), et fermer un domaine demande aussi le droit de lister ses comptes (`listAccount`). La passerelle juge chaque objet avec le jeton du délégué, d'après ce que le serveur dit de sa portée : ses domaines, les comptes qu'ils ont aujourd'hui (la recherche est lue jusqu'au bout), un droit par compte. Un objet hors de sa portée répond comme un objet absent. La liste dit au délégué ce qu'il peut faire de chaque domaine (`can`), et la console ne propose que cela. Un domaine de plus de 5 000 comptes dit « trop d'objets » (413) au lieu d'un 503 ; une porte illisible échoue. La fermeture dit ce qui reste dans le compte selon la sorte de l'accès (mot de passe d'application ou secret MCP), en français et en anglais ; un réglage de second facteur qui change dit sa nouvelle valeur. Le rôle d'un administrateur global ne change pas.

## Profils Apple : l'agenda et les contacts par CalDAV et CardDAV

Une clé `dav=` de `-clients` nomme le serveur du calendrier et des contacts. Avec elle, le profil du Mac et celui d'un iPhone en IMAP portent, après le compte de courrier, un compte CalDAV et un compte CardDAV, chacun avec le mot de passe d'application de l'appareil ; la page dit ce que le profil installe. Sans `dav=`, les trois profils (Mac, iPhone en IMAP, iPhone en ActiveSync) restent octet pour octet ce qu'ils étaient. Le profil d'un iPhone en ActiveSync ne promet plus les contacts : le serveur ActiveSync de cette version porte le courrier et l'agenda.

## Plugins : blocs 1.0, points d'accroche et réponse en flux

Le format des blocs passe à la version 1.0 de l'API des plugins, avec un type `url` (un lien vers une adresse HTTPS hors du webmail : refusée sans HTTPS, avec un nom ou un mot de passe, avec une adresse de chiffres comme hôte). Le contrat : un plugin inscrit au cœur ajoute une entrée au menu « Plus » d'un message (`message.action`) et un panneau latéral (`panel`) ; le navigateur n'appelle que le webmail, qui appelle le relais du cœur avec la session de l'usager, et le plugin ne reçoit jamais la session. À cette version, seule la démo l'implémente : le webmail sur le cœur n'a pas encore de relais. Une réponse se donne en blocs d'un coup ou en flux (`block`, `text.delta`, `end`, `problem`), que le webmail rejuge et relaie à mesure. Le titre et l'action d'un bloc passent par `json.Marshal` (un guillemet n'ajoute plus de clé au clic suivant). Sans plugin inscrit, rien ne change.

## Webmail sur le cœur : les contacts, les partages et la recherche

Sur le cœur (`-core`, jamais par défaut), le webmail lit les contacts (RFC 9610 : carnets, fiches JSContact, annuaire par les principaux de la RFC 9670), importe une vCard, donne des partages, et sait la recherche avec NON. Les touches d'envoi (Cmd+Entrée, Cmd+Maj+Entrée) ne sont nommées que dans un message écrit en texte, parce que Safari ne donne pas à la page une touche tapée dans le cadre du message en HTML. Sur Zimbra (sans `-core`), trois choses changent aussi : la recherche avec NON dans un groupe, les touches d'envoi cachées dans un message en HTML, et les membres d'un groupe sans adresse ; le reste n'est vu que sur le cœur.

## Webmail : les fichiers se renomment et se dupliquent, les raccourcis à une touche s'éteignent

Les outils d'un fichier disent « Renommer » et « Dupliquer » ; l'éditeur de documents offre « Enregistrer une copie sous… » et « Renommer… ». La copie d'un fichier d'un partage monté ici est classée dans le montage, non sous le numéro du dossier du propriétaire, et rien n'est offert là où une copie ne peut être classée. Réglages › Général a une carte « Raccourcis clavier » : allumés par défaut, éteignables (WCAG 2.1, critère 2.1.4), le témoin de l'extinction est posé quelle que soit la place que prend la copie des réglages.

## Webmail : lecture et « Envoyer à nouveau »

Une adresse de lien ou d'image avec une espace dans son chemin, sa requête ou son fragment, et un lien `mailto:` avec une espace dans sa requête (les liens de désabonnement), gardent leur `href` : les adresses sont écrites comme un navigateur les lit, avant le filtre. « Envoyer à nouveau » (qui remplace « Modifier comme nouveau », offert sur tout message qui n'est pas un brouillon : sous le message dans Envoyés, dans « Plus » ailleurs) ouvre le message comme un nouveau brouillon (destinataires avec les copies cachées, objet, corps, pièces, tout modifiable, rien qui le lie au message) ; W fait de même pour le dernier message de la conversation ouverte qui n'est pas un brouillon, dans le dossier d'où elle est lue. L'en-tête `X-Mailer` d'un message envoyé est, sur un serveur qui porte la correction, exactement « Fluid-NG » ; sur un serveur d'origine, Zimbra y recopie le nom que le webmail se donne.

## Noms de la version : la fin du jeton MCP sous un nom neuf, dossiers et noms du navigateur

- **Passerelle MCP.** Chaque réponse à une requête authentifiée porte la fin de l'accès dans `Fluid-Ng-Token-Expires`, et, avec la même valeur, dans `Zcs-Ng-Token-Expires`, le nom que les clients MCP lisent déjà. L'ancien en-tête sera retiré deux GA après le renommage : les clients qui le lisent passent au nouveau d'ici là. Un 401 ne porte ni l'un ni l'autre, comme avant.
- **Dossiers.** `cmd/zcs-ng-gateway` et `cmd/zcs-ng-spell` s'appellent `cmd/fluid-ng-gateway` et `cmd/fluid-ng-spell`, comme leurs paquets et leurs binaires. Rien ne change sur un serveur ; le chemin du paquet `main` est celui que `go version -m` montre.
- **Noms que seuls le navigateur ou le module comparent.** Le canal et l'étiquette des notifications (`fluid-ng-courrier`), le verrou (`fluid-ng-avis`), les repères de la source HTML (`cid:fluid-ng-source-N`), la police sentinelle (`fluid-ng-defaut`), l'hôte virtuel des requêtes vers fluid-ng-eas, le domaine de l'empreinte qui scelle les adresses d'images et l'émetteur du QR d'EAS pour un compte sans domaine portent le nom du module. Un onglet resté ouvert pendant la mise à jour ne partage plus le canal avec les nouveaux, et une image scellée avant la mise à jour se recharge, jusqu'au rechargement de la page.
- **Gardés, avec leur raison dans le code.** Les étiquettes de dérivation des clés de la passerelle, les sections de métadonnées `zwc:zcsng…` des boîtes, l'identifiant des profils des iPhone et des Mac, et les anciens champs `ZCSNG_AUDIT_…` des journaux passés gardent le nom d'avant le renommage : les changer rendrait illisible ce qui est déjà scellé ou écrit, ou poserait un second compte sur les appareils.


## Webmail : les refus d'une lecture ne parlent plus d'un contenu qu'elle n'a pas

Une requête GET n'a pas de contenu : le webmail la refusait pourtant par un 413 ou un 415 (l'aperçu d'une pièce bureautique que fluid-ng-convert trouve trop grosse ou d'un autre type, ou l'aperçu texte d'une pièce qui n'est pas du texte : maintenant 409, avec les mêmes mots) ou par un 422 (ajouter ou modifier une tâche dans une liste en lecture seule : 403 ; ouvrir dans l'éditeur un fichier de plus de 1 Mo, ou pas en UTF-8, ou qui n'est pas du texte : 409, ou 403 en lecture seule ; développer une liste de diffusion : 400 pour une adresse illisible, 404 pour une adresse qui n'est pas une liste, 409 pour une liste vide ou de plus de 100 membres). Les formulaires envoyés par POST gardent leur 422. Les scripts de la page lisent les nouveaux codes. Le commentaire du refus d'un partage dit pourquoi son type `xml/x-zimbra-share` reste tel que Classic l'écrit (RFC 2045, 5.1).

## Webmail et console : un 401 porte son défi

Les 401 du webmail et de la console (session expirée, mot de passe ou code refusé, preuve fraîche) partaient sans `WWW-Authenticate`, que la RFC 9110 (15.5.2) exige. Le code reste 401, pour que les scripts des pages le lisent comme avant ; chaque 401 porte maintenant un défi du produit : `Session realm="webmail"` ou `Session realm="console"` (aucun schéma n'est enregistré pour une session à cookie, le nom d'un schéma est un mot libre, RFC 9110, 11.1). Un module aide à tous les poser d'un coup (`internal/httpauth`).

## Console 2 : l'accueil dit les comptes qui ont une alerte

La section des alertes de l'accueil dit aussi les comptes dont un verrou tient ou qui ont eu un événement dans l'heure : le mot de passe verrouillé après des essais ratés, les connexions verrouillées depuis des adresses de clients, le second facteur bloqué après des codes faux. Chaque ligne donne l'adresse du compte (un lien vers sa page), depuis le premier événement et jusqu'à quand le verrou tient, et, à l'administrateur du serveur seulement, les préfixes des clients. Un délégué voit celles de ses domaines. Elle lit `GET /alerts` du cœur ; avec un cœur qui ne le connaît pas, la section est laissée de côté sans message. Au-delà de 200 alertes (une par compte et par sorte) la page le dit, et elle dit une liste incomplète quand le cœur n'a pas pu tout lire.

## Console 2 : l'accueil dit les alertes en cours

L'accueil de la console 2 a une section « Alertes en cours » : « Aucune alerte en cours. » quand le cœur sert et que ses serveurs surveillés sont tous en marche ; sinon, une ligne par alerte : le cœur qui ne sert pas, avec sa raison, et chaque serveur arrêté, avec la date où son état a commencé quand le cœur la donne. Elle lit l'état du serveur (`/status`) ; la liste des alertes de la supervision elle-même n'est pas dans le contrat 1.4.

## Console 2 : un démarrage de la sauvegarde refusé dit que la sauvegarde tourne déjà

Quand la mise en marche de la sauvegarde est refusée parce qu'elle n'est pas à l'arrêt (elle copie déjà, ou elle est en marche), la page dit « La sauvegarde tourne déjà sur une cible : pour la mettre ailleurs, déplacez-la. », et non plus la phrase générale « Cela n'est pas dans un état qui le permet. ». Les autres gestes gardent la phrase générale.

## fluid-ng-gateway 0.5.1, console 0.14.0, webmail 0.10.0 et convert 0.3.0 inchangé — GA 150

Le webmail 0.10.0 et la console 0.14.0 reprennent les changements ci-dessous, du plus récent au plus ancien, jusqu'à la GA 149 ; la passerelle 0.5.1 ne change que par ce qu'elle partage avec eux (les textes et les clients du serveur de courrier), son comportement reste celui de la 149 ; le convertisseur reste le paquet 0.3.0 de la 149. La console 2 est de la v2 et n'en fait pas partie.

## Webmail : un brouillon programmé se lit avec sa date et se retient

Le webmail lit la date d'envoi d'un brouillon programmé : en l'ouvrant, un bandeau dit « Ce message doit partir le … ». Un lien « Annuler la programmation » le retient ; le reprendre et l'enregistrer annule aussi l'envoi.

## Webmail : les pièces d'un message joint s'importent et s'ouvrent en aperçu

Une pièce portée par un message joint à un autre s'ajoute à l'agenda ou aux contacts (.ics, .vcf) et s'ouvre en aperçu (texte, document bureautique converti, Document Server), jusqu'à trois messages joints les uns dans les autres ; au-delà, elle n'est pas trouvée.

## Webmail : « day » et « Emailed contacts » en anglais

En anglais, la ligne de la journée entière de la grille de l'agenda dit « day » (elle disait « jour »), et le carnet des adresses écrites s'appelle « Emailed contacts » (il s'appelait « Emitted Contacts »). En français, rien ne change.

## Console : les textes sur le second facteur suivent l'option et le compte

La page de connexion disait toujours « La double authentification est exigée. », alors que l'option `-require-second-factor` est éteinte par défaut : un administrateur sans second facteur entre alors avec son mot de passe seul, sauf si le serveur le lui exige, et confirme ses gestes de même ; un compte qui a un second facteur donne toujours son code. La phrase ne s'affiche plus que si l'option est allumée ; sinon la page dit seulement « Console d'administration du service de courrier. ».

Les textes fixes qui disaient « votre mot de passe et un code » disent maintenant « votre mot de passe, et un code si votre compte a un second facteur » : page de lot, pages de confirmation, suppression d'une liste, configuration globale, certificats, remise à zéro du second facteur. Le formulaire qui nomme un administrateur délégué dit « Il entre dans la console avec son mot de passe, et son code s'il a un second facteur » quand l'option est éteinte, et garde « Il lui faudra un second facteur actif pour entrer dans la console » quand elle est allumée.

## Webmail : sur un téléphone, le chevron d'un dossier ne recouvre plus son icône

Dans la liste des dossiers, sous 720 px de large, le bouton qui plie un dossier a une zone de toucher de 44 × 44 points, comme tous les boutons à icône ; elle recouvrait l'icône du dossier, et un toucher sur l'icône pliait le dossier au lieu de l'ouvrir. Le bouton garde sa zone de 44 × 44 et la ligne du dossier lui laisse une gouttière : le nom et l'icône commencent 44 points plus loin que le bouton, à chaque profondeur. Sur un grand écran, rien ne change.

## Webmail : les anciens appareils, avant et après la double authentification, et l'adresse suspendue

La page de la double authentification dit, avant de l'activer, que chaque appareil déjà réglé cessera de marcher et peut faire verrouiller le compte tant qu'il n'a pas son mot de passe d'application, et qu'il vaut mieux les couper d'abord ; après l'activation, elle rappelle de régler ou de couper les anciens comptes et de coller le mot de passe d'application dans le compte existant. À la connexion, le 503 du filtre des connexions ratées de Zimbra se reconnaît et se dit : « Trop d'échecs de connexion depuis votre adresse. Réessayez dans un quart d'heure. », sans compter la tentative.

## Console : la page des modules ne liste plus les anciens noms vides

La page des modules montrait encore comme des modules installés les paquets vides zcs-ng-convert, zcs-ng-gateway, zcs-ng-office et zcs-ng-office-ds, qui ne font que renvoyer à leur paquet fluid-ng-* : une même règle les retire tous, dès que le paquet neuf est installé.

## Console : le paquet recommande le second facteur sans l'exiger

Le paquet de la console ne dépend plus de zcs-ng-2fa : il le recommande, et s'installe sans lui. Sans le paquet, la console démarre avec `-require-second-factor` à `false`, le défaut. Avec l'option à `true` et sans le paquet, ou si la liste des paquets du serveur est illisible, elle refuse de démarrer et dit pourquoi.

## fluid-ng-gateway 0.5.0, console 0.13.0, webmail 0.9.0 et convert 0.3.0 — GA 149

Le webmail 0.9.0 reprend les changements de la 0.8.1, qui n'a pas été publiée à part. Le premier pas vers le cœur de zcs-ng (`-core`) n'est actif qu'avec l'option `-core` ; le paquet ne la pose jamais, et le webmail livré se comporte comme avant. Il en va de même de ce que la passerelle 0.5.0 sait servir au cœur : sans configuration qui le demande, rien n'est actif.

Le convertisseur de pièces jointes (convert 0.3.0) est maintenant construit depuis la ligne principale de ce dépôt, comme les autres modules ; son comportement ne change pas.


La console n'exige plus le second facteur d'un administrateur, sauf si on le lui demande : l'option `-require-second-factor`, absente par défaut. Sans elle, un administrateur qui n'en a pas se connecte avec son mot de passe, et confirme avec lui un geste sensible ; le journal le dit (« without a second factor »). Un compte qui a un second facteur garde sa demande de code, avec ou sans l'option. L'exigence qu'un compte porte déjà chez Zimbra (la double authentification à activer d'abord) n'est pas retirée par l'option : elle reste, et la fiche de l'administrateur dit comment la lever, sur la page du compte. Sans l'option, les cases « exiger son second facteur, côté serveur » des formulaires de nomination d'un administrateur ne sont plus cochées d'avance, et un compte technique, ou un compte qui ne peut pas lire son propre attribut de compte technique, n'entre pas au mot de passe seul. Avec l'option, tout est comme avant.

Le webmail sait se connecter au cœur de zcs-ng par la prise Unix que le cœur garde pour lui (`-core`, à la place de `-zimbra`) : mot de passe, code de la double authentification, déconnexion. Les réglages de sécurité suivent : mot de passe (avec le code du second facteur s'il y en a un), activation du second facteur, mots de passe d'application, codes de secours. Les codes de secours qui restent ne sont plus lisibles : le cœur n'en garde que l'empreinte, la page n'en montre que le nombre, masqués. Trois gestes (créer un mot de passe d'application, retirer le second facteur, refaire les codes) demandent le mot de passe et le code de nouveau, sur une page à part, puis se refont. Le webmail lit aussi le courrier du cœur : les dossiers (avec leurs droits et leurs non lus), l'espace utilisé, l'identité, la liste d'un dossier par conversations ou par messages, une conversation (les messages non lus et le dernier ouverts, les autres repliés) et un message (texte en blocs ou HTML tel qu'il est écrit, pièces jointes, images appelées par leur Content-ID, destinataires, accusé de lecture demandé). Un corps de plus d'un demi-méga-octet est lu coupé, et dit coupé ; une conversation ou une page de plus de messages que le cœur n'en donne d'un coup se lit par morceaux. Les dossiers que d'autres comptes partagent avec le compte, et auxquels il est abonné, s'affichent après les siens, avec leur propriétaire et leurs droits, et se lisent comme les autres (liste, conversation, message, pièce jointe, original) ; la page des partages reçus liste aussi ceux auxquels le compte n'est pas abonné, et le geste d'ajouter un partage s'abonne au dossier (le cœur donne l'annuaire d'un coup jusqu'à `maxObjectsInGet` principaux : au-delà, cette liste reste vide et le journal le dit ; un propriétaire que l'annuaire cache n'y est pas ; l'abonnement vaut pour le dossier seul, pas pour ses sous-dossiers). Ces champs d'un message restent vides, le front ne les lit pas encore : l'importance, les étiquettes, les messages joints, l'invitation et le partage reçus (le message s'affiche comme un message ordinaire), et le dossier d'un message rangé dans plusieurs dossiers est le premier, hors corbeille et indésirables. La recherche lit la ligne du webmail (de:, à:, cc:, bcc:, objet:, dans:, avant:, après:, taille:, a:pj, est:… , NOT et le moins) ; dans: se lit par le chemin du dossier (Projets/2026) comme par son nom, et un nom que deux dossiers partagent est refusé. Le début d'un mot n'y est pas cherché (« agricol » ne trouve pas « agricole »). OR (en capitales) et les parenthèses hors des guillemets, une étiquette, un genre de pièce jointe, une invitation ou un opérateur de Zimbra répondent « pas offert ». Une ligne que le cœur ne prend pas (plus de 32 mots, un texte de plus de 1024 octets) se dit « la recherche est trop longue ou n'est pas comprise », comme une erreur de la ligne et non du serveur. La corbeille et les indésirables ne sont cherchés que si la ligne nomme un dossier. Le webmail télécharge aussi une pièce jointe et le message original (le nom et le type sont ceux que le cœur a lus dans le message, jamais ceux de l'adresse), et attend les changements sur la source d'événements du cœur (huit flux ouverts au plus par compte) : il prend l'état du compte à la première attente et le redit au cœur à chacune, pour ne rien perdre entre deux ; au-delà des flux que le cœur donne à un compte, un onglet se passe des nouvelles en direct, sans erreur ; les messages arrivés et le compte de non lus de la boîte de réception ne sont pas donnés par l'attente, la page les demande. Rien d'autre n'est encore lu : tout le reste répond « pas offert à ce compte ». Les appareils de confiance ne sont pas offerts, et un message ouvert ne sera pas marqué lu avant l'écriture du courrier.

À la rédaction, le choix de la priorité d'un message se dit dans la langue de la page : en anglais, normal, high et low, et non plus normale, haute et basse.

Dans les formulaires qui connectent ou renouvellent une application (MCP), la phrase « un code de double authentification sera demandé ensuite » ne s'affiche plus que si le code sera vraiment demandé ; elle s'affichait aussi quand il ne l'est pas.

Dans le journal du webmail, six lignes de la page des applications connectées passent du niveau WARN au niveau ERROR : celles qui disent qu'un accès reste ouvert dans le compte (une application ou son mot de passe qu'on n'a pas pu retirer). Qui filtre le journal par niveau doit les chercher en ERROR.

La recherche du webmail trouve aussi les mots qui commencent par ce qu'on tape : « crédit agricol » trouve le mail de « Crédit Agricole ». Le webmail ajoute une étoile à chaque mot simple (lettres et chiffres, trois caractères au moins dont une lettre) ; il laisse tels quels les opérateurs (`de:`, `a:pj`…), les mots entre guillemets (recherche exacte), les mots qui ont déjà une étoile, les mots exclus (par un moins, par NOT, ou dans un groupe entre parenthèses que NOT ou un moins exclut), les adresses et les dates. Le surlignage des mots trouvés dans les messages suit la même règle. Les mots vides de l'index (« the », « for », « with »…) restent tels quels : étoilés, ils feraient perdre le message (« invoice for the client »). Essayé contre un Zimbra réel : la recherche d'un préfixe n'a été ni refusée ni tronquée, à ce que l'essai a pu observer, sur une boîte de 10 000 messages, ni pour « tok* » sur 250 messages d'un terme chacun, ni pour « big* » sur deux messages de 5 000 et de 30 000 mots distincts.

La croix du champ de recherche efface la recherche au lieu de rouvrir la palette : quand une recherche est affichée, une croix à nous (un lien vers la boîte de réception, sans la recherche, qui marche sans JavaScript et s'atteint au clavier) remplace celle du navigateur, que la feuille de style masque. Un clic ailleurs dans le champ ouvre toujours la palette. Essayé dans WebKit ; Chrome n'est pas mesuré.

## fluid-ng-gateway 0.4.0, console 0.12.0 et webmail 0.8.0 — GA 148

Au survol d'un lien d'un message HTML, ou quand il a le focus, le webmail écrit l'adresse où mène le lien dans une barre de la page, sous le cadre du message : le nom d'hôte en gras, le reste atténué et coupé s'il est long. Le corps est dans un cadre sans script, et la barre d'état de Safari est masquée par défaut : on ne s'y fiait pas. La page lit l'état du survol et du focus dans le cadre une dizaine de fois par seconde, et seulement tant qu'un message HTML est affiché ; le cadre garde son bac à sable sans script. La barre est dans la page : la feuille du message ne peut ni la masquer ni la recouvrir. Seuls les liens http, https et mailto y sont montrés ; l'adresse est écrite en texte, et tout caractère hors de l'ASCII imprimable y paraît en octets (%XX), si bien qu'une marque qui inverse le sens d'écriture ne peut rien déguiser. Le title d'un lien, et celui de tout ce qui est dans un lien (une image, un span), tels que l'expéditeur les a écrits, ne passent plus à la lecture : ils pouvaient annoncer une autre adresse ; la rédaction ne les touche pas. La mise en garde des liens trompeurs reste. Le volet de lecture du webmail marque aussi un lien qui mène à un nom aux caractères trompeurs, même quand son texte ne nomme aucune adresse : l'hôte y est donné en punycode. Il marque aussi un lien courriel dont le texte montre une adresse et qui écrit à une autre : le site où il écrit au survol, ou l'adresse elle-même quand c'est le même site. La passerelle comptait déjà ce cas comme trompeur ; les deux côtés appellent maintenant la même règle, et les notes de la passerelle pour ces liens ne changent pas. L'aperçu Markdown de Fichiers marque les mêmes liens. Une adresse qui n'est pas simple (espace de largeur nulle, inversion du sens d'écriture) n'est pas reprise au volet : il dit « une autre adresse ».

`mail_read` de la passerelle signale un lien qui mène à un nom aux caractères trompeurs, même quand son texte ne nomme aucune adresse : écritures mêlées dans un même mot (hors des mélanges admis par UTS #39), mot d'une seule écriture, cyrillique ou grecque, dont toutes les lettres passent pour latines (37 lettres, tirées de `confusables.txt` d'Unicode 18.0.0), ou punycode qui ne se décode pas. Un hôte qui ne se convertit pas en punycode n'est pas repris : la note est alors fixe et ne le nomme pas. Le texte donne l'hôte en punycode (« (link: xn--…, a name that imitates another site) ») et une marque neuve, `link_deceptive`, s'ajoute à la liste des marques ; `link_mismatch` garde son sens. Les noms internationaux honnêtes (une seule écriture, ou latin avec han, hiragana, katakana, bopomofo ou hangul) ne sont pas signalés.

La console (fluid-ng-admin) gère les listes de distribution d'un domaine (#136) : leur liste, la page d'une liste, et les gestes sur elle : la créer, changer ses réglages, ses membres, ses alias et ses propriétaires, la renommer, la supprimer. Une liste membre d'un rôle demande la seconde confirmation pour un membre neuf ou un renommage ; un propriétaire, qui reçoit le droit `ownDistList`, la demande toujours ; la suppression demande le mot de passe et un code. Ces pages n'imbriquent pas de listes, et ne changent ni un rôle ni un groupe dynamique. La page d'une liste dit aussi qui peut lui écrire (#387) : les règles du droit `sendToDistList`, lues sur la liste, sur les listes qui la contiennent, sur son domaine et sur la configuration globale ; elle en ajoute et en retire, et la première règle d'une liste ouverte passe par une page qui dit son effet. Ces règles n'ont d'effet qu'avec le milter de Zimbra, coupé à l'installation : la page le dit. Le journal d'audit a douze noms neufs : `list.view`, `list.create`, `list.modify`, `list.member.add`, `list.member.remove`, `list.alias.add`, `list.alias.remove`, `list.owner.add`, `list.owner.remove`, `list.sender.add`, `list.sender.remove` et `list.rename` ; `list.delete`, déjà écrit par les lots, l'est aussi depuis la page d'une liste.

La console ne présente plus l'adresse d'une liste parmi ses alias : un serveur la range dans `zimbraMailAlias`, et la page d'une liste l'offrait avec un bouton « Retirer », tandis que le résumé de la suppression et le journal (`avant`) la comptaient parmi les alias qui partent avec elle. Seuls les autres alias sont montrés, nommés au résumé et au journal.

Dans la carte « Qui peut écrire » d'une liste, une règle pour une adresse extérieure nomme l'adresse : un serveur la donne comme identifiant du bénéficiaire, sans nom, et la carte écrivait « l'adresse » seule.

La console retient et libère un message d'une file (`postsuper -h` et `-H`, par `MailQueueAction`) : « Retenir » sur les files des messages arrivés, en cours d'envoi et en attente, « Libérer » sur la file des messages retenus, avec le message montré puis la seconde confirmation, comme pour relancer et supprimer. Un message retenu n'est plus remis et n'expire pas ; libéré, il passe dans la file des messages en attente. Les autres couples (retenir un message déjà retenu ou illisible, libérer un message qui n'est pas retenu) sont refusés sans rien envoyer. Le journal d'audit porte `queue.hold` et `queue.release`.

La console cherche un compte dans tout l'annuaire (`/recherche`, et un champ dans le menu) : par adresse, nom affiché, nom d'ouverture ou alias, au moins deux caractères, 100 lignes au plus. Un administrateur délégué ne voit que les comptes de ses domaines. Le texte tapé est échappé avant d'entrer dans le filtre de `SearchDirectory`.

La console renomme et supprime une classe de service. Renommer garde l'identifiant de la classe : ses comptes et ses domaines la suivent ; `default` et `defaultExternal` ne se renomment pas. Supprimer est réservé à l'administrateur global qui a le droit `deleteCos`, avec le mot de passe et un code, et refusé tant qu'un compte, une ressource ou un domaine (classe par défaut, classe des externes, quota par classe) porte la classe : le refus dit combien et lesquels. `default` et `defaultExternal` ne se suppriment jamais. Les droits donnés sur la classe à des administrateurs délégués partent avec elle.

Le paquet des langues gagne les textes des listes de la console et de qui peut leur écrire, ceux de « Retenir » et « Libérer » des files, de la recherche dans l'annuaire et du renommage et de la suppression d'une classe de service, et ceux des liens trompeurs du webmail : `fr.json` a leurs clés. La console 0.12.0, le webmail 0.8.0 et la passerelle 0.4.0 l'embarquent ; le correcteur d'orthographe (fluid-ng-spell) l'embarque aussi, sans les afficher : il reste en 0.2.3, la route des services ne le couvre pas, et il passera en 0.2.4 à la publication suivante.

Dans la rédaction en HTML sous Safari, le brouillon automatique s'écrit de nouveau quand on tape dans le corps du message, et la barre de mise en forme suit le curseur (le bouton Gras s'enfonce dans un mot en gras). Safari ne déclenche aucun écouteur de la page sur le cadre du message, dont le bac à sable reste sans `allow-scripts` : la page lit désormais le cadre toutes les demi-secondes (et une dernière fois à la fermeture) et fait ce que ces écouteurs faisaient. Ce qui reste sous Safari, faute d'écouteur : ⌘↵ et ⌘⇧↵ n'envoient pas depuis le corps (le bouton le fait), Échap et ⌘S n'y agissent pas (⌘S ouvre l'enregistrement de la page par Safari), « Coller en texte » et le collage d'une image ne sont pas pris en main, ⌘K n'ouvre pas la boîte de lien, et la palette et les boîtes ne se ferment pas au clic dans le texte. En texte brut rien de cela ne change. Sous Chrome la lecture ne double rien, mais elle voit une image insérée avant la fin de son envoi et le texte rendu après un envoi manqué : le brouillon peut partir un peu plus tôt qu'avant.

Les refus d'ouverture de la passerelle ne disent plus « soapcore » : « core: login refused », « core: session refused » et « core: token of another account » remplacent « soapcore: login refused », « soapcore: session refused » et « soapcore: token of another account », dans son journal, dans le journal d'audit (un retrait de mot de passe d'application qui échoue) et dans ce qu'écrit `mcp grant`. Un filtre de journald posé sur l'ancien texte est à reprendre. La porte et l'émetteur des accès ne connaissent plus que l'interface d'un cœur : rien d'autre ne change.

La passerelle sert aussi le cœur Go de zcs-ng, sur un hôte Zimbra : son unité et la prise MCP supposent encore `/opt/zimbra` et le groupe `zimbra`. Dans sa configuration, `"core": "zcsng"` et `"core_socket"` (le chemin absolu du socket que le cœur ouvre pour la passerelle) remplacent `soap`, `admin_soap`, `credential`, `ca_file` et `server_name`, qui doivent alors rester vides ; `core` absent, vide ou `"zimbra"` garde Zimbra, sans autre changement. Sur le cœur Go, `mcp grant` demande le mot de passe du compte, et son code de double authentification s'il en a un ; le cœur crée un secret nommé « MCP — <nom> », que la commande essaie avant d'écrire l'autorisation, et qu'elle retire si la suite échoue. `mcp grant` s'y lance sous l'utilisateur de la passerelle, le propriétaire du répertoire d'état : le socket du cœur ferme toute connexion d'un autre utilisateur, et la commande refuse root avant de demander le mot de passe. Les autres commandes `mcp` (`open`, `close`, `list`, `policy`, `revoke`) ne lisent et n'écrivent que le répertoire d'état, et passent aussi sous root. Un compte qui n'a pas activé le MCP est refusé, sauf avec `--activate`, qui l'active avec ce même mot de passe et l'écrit au journal d'audit ; `--activate` est refusé sur Zimbra. `mcp revoke --in-account` est refusé sur le cœur Go : le prochain changement du mot de passe du compte retire les secrets des autorisations retirées. `mcp open --account` et `mcp close --account` y lisent le compte dans le répertoire d'état, sans zmprov. `serve` ouvre les boîtes par le socket du cœur, et refuse de démarrer si systemd lui passe le socket du webmail (`front`) ou celui de la console (`admin`), qui servent les comptes de Zimbra. Une autorisation de Zimbra n'est jamais ouverte par une passerelle réglée sur le cœur Go, ni l'inverse : l'appel reçoit `unavailable`, le journal de la passerelle porte l'alarme `other_core`, et l'autorisation n'est ni tuée ni retirée. Sur le cœur Go, un message rangé dans plusieurs dossiers n'est trouvé et lu que si chacun est dans le périmètre de l'autorisation ; un corps que le cœur coupe à 8 Mio est marqué tronqué, et un HTML coupé est lu comme un HTML filtré en route : son texte est retenu s'il peut être caché par ce qui manque.

Le refus d'une étiquette dont le nom ne passe pas dans une recherche dit « a search of the core » au lieu de « a Zimbra search », sur Zimbra aussi : un filtre de journald posé sur l'ancien texte est à reprendre.

## fluid-ng-gateway 0.3.5, console 0.11.1 et webmail 0.7.1 — GA 147

Le journal de la passerelle dit « mcp: the store cannot be read » (et non plus « mcp: a grant cannot be read ») quand un fichier du magasin est corrompu : un filtre de journald posé sur l'ancien texte est à reprendre. Les autres erreurs de lecture gardent « mcp: the grants cannot be read ».

La console (fluid-ng-admin) écrit dix textes de plus dans la langue de la page : les titres des administrateurs, de la confirmation, des classes et du plafond, des appareils, et les champs du refus de la demande de certificat.

Le détail de la ligne d'audit `account.devices.view` de la console dit « N device(s) » (et non plus « N appareil(s) »), dans toutes les langues : une règle qui lit ce détail dans la ligne d'audit (le fichier d'audit, ou `FLUIDNG_AUDIT_LIGNE` dans journald) est à reprendre.

Les pages Let's Encrypt et celles des certificats de la console suivent la langue du navigateur ou du compte : textes, libellés, dates et durées (près de quatre cents lignes de moins dans la liste du français qui reste, #324). L'agent de certificats nomme maintenant ses vues du DNS `public` et `internal only` (et non plus `publique` et `interne seulement`) ; la console les dit dans la langue de la page, et affiche telle quelle une vue écrite par un agent plus ancien.

Les pages des administrateurs délégués, des rôles et des droits de la console suivent la langue du navigateur ou du compte, et les étapes d'un parcours (la page française garde « fait », « refusé », « pas fait »). Le détail des lignes d'audit `confirmation` refusées est en anglais : « too many attempts », « no second factor », « password refused », « password expired », « code refused », « other account: … » ; une règle qui lit ce détail dans la ligne d'audit est à reprendre.

Les pages des lots de suppression, des appareils ActiveSync, des sessions et du verrou d'un compte, des modules et du formulaire d'un domaine neuf suivent la langue du navigateur ou du compte, avec leurs messages (« plus de … octets », « adresse non locale refusée »). La page française dit la même chose qu'avant.

Les derniers textes français de la console passent à l'anglais, le français en traduction : la page du certificat commercial et ses refus, les droits d'authentification à deux facteurs, et les erreurs du journal d'audit. Ce que la console et la passerelle écrivent change de trois façons : le code des refus de l'audit `existe` et `introuvable` devient `exists` et `not_found` ; la valeur du champ `FLUIDNG_AUDIT_LIGNE_OMISE` de journald, `trop longue pour un datagramme`, devient `line too long for a datagram` (console et passerelle), et celle de l'agent Let's Encrypt, `FLUIDNG_ACME_LIGNE_OMISE`, passe de `too long for a datagram` à la même valeur ; les messages du journal du processus de la console commencent par `audit journal:` et non plus `journal d'audit :`, et le refus d'une seconde console dit `audit journal held by another console`. Une règle de supervision ou un filtre posé sur l'ancien texte est à reprendre, et une règle sur un refus sera reprise une seconde fois quand le résultat refuse/erreur changera ; aucun lecteur n'en existe dans le produit, et l'essai du paquet lit les deux textes du refus.

Le webmail (fluid-ng-front) passe en 0.7.1 : son binaire embarque le paquet des langues, dont `fr.json` a les textes neufs de la console ; son comportement ne change pas. Le correcteur d'orthographe (fluid-ng-spell) reste en 0.2.3 : la route des services de la GA 147 ne le couvre pas. Son binaire embarque le paquet des langues, qui a changé : il passera en 0.2.4 à la publication suivante, comme la section de la GA 145 le promet.

Les noms d'audit que la console 0.11.0 avait laissés en français passent à l'anglais, comme ceux de la 0.10.3 : `connexion` devient `sign_in`, `deconnexion` `sign_out`, `agent.demarrage` et `agent.arret` `agent.start` et `agent.stop`, et les `certificat.*` `certificate.*` (`certificat.etat` `certificate.state`, `certificat.acme.obtenir` `certificate.acme.obtain`…). Un filtre posé sur l'ancien nom est à reprendre : la table entière est dans [la console](docs/admin/console.md#journal-daudit). Les anciennes lignes gardent leur nom, et `audit verifier` les lit toujours ; l'agent de certificats (le passage d'un état de la version 1 relit ses lignes de déploiement) et la console (le message du dernier renouvellement, les libellés de la page) les lisent sous les deux noms. Le détail de la ligne de démarrage de l'agent de certificats (`zimbra …, port …; directories … and …`) est en anglais aussi.

## fluid-ng-gateway 0.3.4, console 0.11.0 et webmail 0.7.0 — GA 145

La passerelle (fluid-ng-gateway) change par les paquets partagés du webmail, de la console et des langues, et par un message d'erreur de `grant` rendu dans la langue choisie. Elle corrige aussi un refus à tort : un droit lu au moment même où une écriture le remplace pouvait être jugé « corrompu » (« 0 links »), et l'appel refusé ; le fichier est maintenant relu. Un fichier remplacé coup sur coup est relu jusqu'à 1 024 fois, en cédant le processeur entre deux lectures : sous des écritures sans pause, la lecture n'a plus échoué dans nos mesures. Une porte ou une activation illisible refuse désormais l'appel comme une erreur (« corrupt file », journalisée), au lieu de le refuser comme une porte fermée : le jeton Zimbra du droit n'est plus oublié, et l'appel suivant passe dès que le fichier se relit.

Le correcteur d'orthographe (fluid-ng-spell), le module ActiveSync (fluid-ng-eas) et le convertisseur de documents (fluid-ng-convert) restent en 0.2.3 : la route des services de la GA 145 ne les couvre pas. Le binaire du correcteur embarque le paquet des langues, qui a changé : il passera en 0.2.4 à la publication suivante.

### Changé : la console en anglais par défaut (#324, console)

- **La langue de la console est celle du compte, puis celle du navigateur, puis l'anglais.** Le compte : sa
  préférence `zimbraPrefLocale`, la valeur effective (la sienne ou celle de sa classe), lue à la connexion. Le
  navigateur : `Accept-Language`. La page de connexion, qu'aucun compte n'a encore atteinte, suit le navigateur.
  Jusqu'ici, tout était en français. Le français reste, mot pour mot, pour qui le choisit.
- **Sont traduits** : le cadre et le menu, la connexion et le code, les domaines, un domaine, un compte, les
  classes de service, la remise à zéro du second facteur, les serveurs, un serveur, les réglages globaux, la page
  des certificats, les files d'attente, les services et les pages MCP. **Restent en français**, dans un cadre qui
  suit la langue (`<html lang="en">` compris) : les administrateurs délégués, les droits, les lots, les sessions, les
  appareils ActiveSync, l'état des modules, Let's Encrypt et le certificat commercial.
- **Journal d'audit : les noms des actions passent à l'anglais**, avec les valeurs que la console écrit (`set`,
  `changed`, `reset`) : `compte.creer` devient `account.create`, `droit.accorder` `right.grant`,
  `file.relancer` `queue.requeue`, `console.demarrage` et `console.arret` `console.start` et `console.stop`…
  Un filtre de journald (`FLUIDNG_AUDIT_ACTION=…`) ou une règle de supervision posés sur un ancien nom sont à
  reprendre : la table entière est dans [la console](docs/admin/console.md#journal-daudit). Les anciennes lignes
  gardent leur nom et se vérifient toujours. Ne changent pas : les noms que l'agent de certificats écrit aussi
  (`certificat.*`, `acme.*`, `agent.*`) et les clés des champs (#328).
- Les messages de la console dans son journal de service (`journalctl -u zcs-ng-admin`) sont en anglais.

### Changé : le webmail en anglais par défaut (#324, webmail)

- **La langue du webmail est celle du compte, puis celle du navigateur, puis l'anglais**, comme celle de la console : la préférence
  `zimbraPrefLocale` (la valeur effective), puis `Accept-Language`. La page de connexion suit le navigateur. Jusqu'ici, tout était en
  français ; le français reste pour qui le choisit, mot pour mot sauf la liste « français retouché » plus bas. L'élément `<html>` porte
  la langue de la page (`lang`). Le réglage de la langue dans la page des réglages vient dans un lot suivant : en attendant, c'est la
  préférence du compte, ou le navigateur.
- **Sont traduits** : les pages et leurs gabarits, les scripts (messages, confirmations, aides), les textes d'erreur et de confirmation du
  serveur, les jours et les mois (en anglais, une date s'écrit 2026-10-04 ; en français, 04/10/2026), les listes et leurs accords au
  singulier et au pluriel, la citation d'une réponse ou d'un transfert (« On … wrote: », « ----- Forwarded message ----- » dans la langue
  de qui écrit), le nom de la carte de visite jointe, les messages que le front envoie lui-même (annulation d'un rendez-vous, réponse à une
  invitation, nouvelle heure proposée, avis à un délégué), le titre du rendez-vous d'absence, les ordres de tri, les statuts et priorités des
  tâches, les répétitions et les rappels.
- **Restent tels quels** : ce que contiennent les messages, les fiches et les fichiers ; le français de la démonstration (ses messages
  d'exemple) ; les noms des dossiers que les gens créent ; les motifs qui lisent ce que les gens écrivent (lignes de citation, dates,
  opérateurs de recherche, qui acceptent le français et l'anglais) ; les codes, les formulaires et les identifiants de page.
- **Dates écrites dans un message** : « 12 May 2026 at 14:30 » devient un lien vers l'agenda comme « 12 mai 2026 à 14 h 30 ».
- **Journal du service et en-têtes** : les messages du journal (`journalctl -u zcs-ng-front`) et leurs clés sont en anglais (`mesure`
  devient `measure`, avec `request`, `status`, `calls`, `detail`, `zimbra_ms`, `total_ms`, `bytes`) ; l'en-tête `Server-Timing` dit
  `before-render` au lieu de `avant-rendu`, et `2: GetConv 3.0` au lieu de `2 : GetConv 3.0`. Les erreurs de lancement du service (options
  `-clients`, `-proxy`, `-classique`, la version, le commit) sont en anglais. Les scripts d'essai réel lisent les deux noms.
- **Corps de `/healthz/zimbra`** : en cas d'échec, il dit la raison en anglais (il était en français) ; c'est une sortie de supervision, comme
  les journaux, et elle ne varie pas avec la langue. `-health` la relaie telle quelle.
- **Français retouché** (l'unification des clés partagées et la typographie ; rien d'autre) :
  - « Donnez au moins une adresse. » devient « Indiquez au moins une adresse. » (les listes de distribution) ;
  - les refus du serveur prennent la majuscule et le point : « Date d’envoi invalide. », « Aucun destinataire. », « Message vide. »,
    « Action inconnue. », « Cible manquante. », « Dossiers manquants. », « Conversation inconnue. », « Réglage inconnu. », « Liste inconnue. »,
    « Le persona principal ne se supprime pas. », « Rien à archiver : ce message ne répond à aucun autre. », « Fichier trop volumineux. » ;
  - « %d dossier(s) choisi(s) » devient « %d dossier choisi » ou « %d dossiers choisis » ;
  - les erreurs de la messagerie que `mcp grant` montre prennent l'espace avant les deux-points : « serveur de messagerie injoignable : … »,
    « … : AuthRequest (HTTP 502) » ;
  - en anglais seulement, « a.eml: … » n'a plus d'espace avant les deux-points.

### Ajouté : le réglage de la langue du webmail (#324)

- **Réglages › Général a une carte Langue.** Elle propose les langues que le webmail a et écrit `zimbraPrefLocale`, le même réglage que
  la version classique : le changer ici le change là-bas, et inversement. Une langue posée ailleurs, que le webmail n'a pas (« de »,
  par exemple), est montrée telle quelle et reste en place tant que le compte n'en choisit pas une autre ; « fr_CA » compte pour le
  français, et enregistrer sans rien changer le laisse comme il est.

### Corrigé : une longue liste ne garde plus que ce qui est près de l'écran (#371)

- **La liste d'un dossier de milliers de conversations ne faisait que grossir.** Chaque « Afficher la suite » ajoutait ses lignes et rien ne les
  retirait : un dossier de 2 200 conversations parcouru jusqu'au bout laissait plus de 53 000 nœuds dans l'onglet (mesuré dans WebKit, qui
  ne donne pas la mémoire du processus). Au-delà de trois cents lignes, une page de la liste qui s'éloigne de plus de deux écrans, au-dessus ou
  au-dessous, est remplacée par un blanc de la même hauteur, et relue quand on revient à moins d'un écran et demi : 7 700 nœuds au plus
  dans la même mesure, la hauteur de la liste inchangée. La conversation ouverte, une ligne cochée et la ligne qui a le focus ne partent
  jamais, et rien ne part tant qu'une ligne est cochée.
- Les touches Début, Fin, J, K, Maj+J et Maj+K, le Maj+clic, Maj+flèche et Maj+X lisent d'abord les pages en blanc qui se trouvent sur leur
  chemin, puis arrivent sur la même ligne qu'avant, la ligne choisie ou, sans ligne choisie, le message non lu trouvé. Une page qui n'a pas pu être lue est retentée quelques fois.

## fluid-ng-gateway 0.3.3, console 0.10.3 et webmail 0.6.3 — 2026-12-11

Les numéros 0.3.2, 0.10.2 et 0.6.2 n'ont pas été publiés : ce qu'ils portaient est dans ceux-ci.

Le correcteur d'orthographe (fluid-ng-spell), le module ActiveSync (fluid-ng-eas) et le convertisseur de documents (fluid-ng-convert) passent en 0.2.3, construits avec Go 1.27.5 : la source d'eas et de convert ne change pas (seule la chaîne Go monte), celle du correcteur change peu (un ajout à `sdsocket`, la liste des textes embarqués).

### Corrigé : golang.org/x/net 0.64.0 et golang.org/x/crypto 0.60.0, construit avec Go 1.27.5

- Six avis du 2026-12-08 (GO-2026-7037, 7038, 7039, 7049, 7051, 7052), corrigés par Go 1.27.5 et par x/net 0.64.0 (le paquet `idna` : un label
  punycode est plafonné à 256 caractères, un label « xn-- » purement ASCII est refusé). x/net 0.64.0 demande x/crypto 0.60.0, dont le
  paquet `acme` que nous vendons n'a pas changé. `govulncheck` ne trouve plus rien sur le webmail, la console et la passerelle.


### Ajouté : le MCP sans double authentification (#353, passerelle)

- **Les accès neufs ouvrent la boîte par un secret propre au MCP, pas par un mot de passe d'application.** La passerelle le demande à
  l'extension de double authentification de Zimbra (`CreateMcpSecretRequest`, avec la session de l'usager), le garde scellé par le
  jeton comme elle gardait le mot de passe d'application, et ouvre chaque session de cinq minutes par `McpAuthRequest` sur le port
  d'authentification du MTA. Le compte n'a plus besoin de la double authentification ni d'une classe de service qui offre les mots de
  passe d'application ; le secret est plus étroit : ni IMAP, ni SMTP, ni ActiveSync, ni le web ne le connaissent. Les accès déjà faits
  gardent leur mot de passe d'application jusqu'à leur fin (le terme `credential` des autorisations, sans valeur pour eux).
- **`"credential": "app"`** dans `gateway.json` garde le mot de passe d'application pour les accès neufs, pour un serveur dont l'extension
  n'a pas encore `McpAuthRequest` ; sans cette ligne, les accès neufs ont un secret.
- La ligne de commande `mcp revoke --in-account` retire le secret d'un accès, ou son mot de passe d'application, selon l'accès.
- **La création demande le mot de passe tapé pour elle.** Sur le socket, le webmail peut envoyer `password` (et `code` quand le compte a
  une double authentification) au lieu du jeton provisoire : la passerelle fait elle-même la connexion, ce qui sert un compte sans
  double authentification ; une session déjà ouverte ne suffit jamais. Avec `"credential": "app"`, un compte sans double
  authentification reste refusé (`no_second_factor`). La ligne de commande `mcp grant` ne refuse plus ce compte que sous `app`.
- **Le socket dit la sorte du justificatif** (`credential` : `mcp` ou `app_password`) dans la liste, la création et la révocation, et
  une désactivation rend les noms à part (`app_passwords`, `secrets`), pour que le webmail retire chacun par sa demande. À publier avec
  le webmail qui s'y conforme : la passerelle ne s'épingle pas seule.
- **Webmail : le compte n'a plus besoin de la double authentification pour connecter une application** quand la passerelle fait ses accès
  par secret. Un compte sans double authentification donne son mot de passe, sans code ; un compte qui en a une garde les deux
  pas. Le retrait d'un accès, sa désactivation, la visite de la carte et le renouvellement servent les deux sortes (secret MCP,
  mot de passe d'application). Un accès dont le secret a été retiré du compte (changement de mot de passe, ou activation de la
  double authentification) est dit à refaire.
- **Console : ses textes suivent la sorte de justificatif de la passerelle** (que la liste de l'administration dit) : sous secret,
  la page MCP d'un compte, l'aide de la classe et la note de la double authentification non proposée ne disent plus que le MCP en a
  besoin, ni des mots de passe d'application. Fermer les mots de passe d'application d'un compte ne révoque que ses accès à mot de
  passe d'application : les accès à secret continuent, ce que la confirmation dit dès que le compte en a un, ou que la passerelle ne
  peut pas être interrogée (même si elle fait maintenant ses accès par mot de passe d'application). Pour les couper, changer le mot de
  passe du compte ou révoquer ses accès MCP.
- **Un reste.** Un mot de passe d'application « MCP — x » laissé par un ancien accès n'est plus retiré quand le nom resert, et
  `mcp revoke --in-account` d'un accès à secret laisse un mot de passe d'application du même nom : la visite de la carte du webmail le
  retire, si aucun accès à mot de passe d'application ne le tient et qu'il a plus de dix minutes.
- **Limites.** Un accès à secret demande que la boîte soit sur le serveur de la passerelle ; une boîte restaurée par l'export REST (tgz)
  perd ses secrets, et les accès sont à refaire. Un mot de passe changé hors de Zimbra (authentification externe) ne retire pas
  les secrets : l'administrateur ferme alors la porte MCP du domaine ou du compte.

### Corrigé : une durée au-delà du plafond du domaine est dite, et le formulaire s'y borne (#347)

- **Le refus a son message.** L'administrateur fixe pour son domaine la durée la plus longue d'un accès MCP (30, 60, 90 jours ou un
  an). Au-delà, la passerelle refuse la création ou le renouvellement (`lifetime_over_ceiling`), et le webmail disait « La
  création a peut-être abouti en partie », à tort : rien n'est créé. Il dit maintenant que la durée dépasse la plus longue que
  l'administrateur permet pour le domaine, et laisse en choisir une plus courte.
- **Le formulaire s'y borne.** La liste de la passerelle donne le plafond du domaine (`max_days`) ; le formulaire de connexion
  d'une application et celui du renouvellement disent « N au plus » et refusent plus. 365 jours quand la passerelle n'en dit
  aucun.

### Corrigé : une réponse sous la citation, ou entre ses lignes, reste en place (#343)

- **Un message en texte brut se lit en blocs** : du texte, des lignes citées, du texte… Une réponse écrite sous la
  citation ou entre ses lignes (les listes de diffusion) n'est plus pliée avec elle dans « Texte cité ». La citation
  suivie d'une réponse reste en place, en filet atténué, et se plie sur place au-delà de cinq lignes, avec son nombre
  de lignes. Seule la dernière citation, quand plus rien ne la suit qu'une signature ou un pied de liste, se plie comme
  avant.
- **L'attribution se lit sur deux ou trois lignes** (« Le … a » / « écrit : », « On …, » / « X wrote » / « a message of
  N lines which said: »), et va avec la citation qui la suit.
- **Le pied d'une liste de diffusion** (une règle de tirets, puis le nom de la liste et son adresse) **et la signature
  « -- » s'affichent atténués**, hors de la citation.

## fluid-ng-gateway 0.3.1, console 0.10.1 et webmail 0.6.1 — 2026-12-10

Rien ne change dans ce que les clients MCP peuvent demander, ni dans la façon de s'authentifier. Deux choses changent dans ce que la passerelle fait :

- sa liste d'accès donne en plus le plafond du domaine (`max_days`), pour le formulaire du webmail (#347) ;
- le texte que lit le modèle change, parce que la passerelle lie le code du webmail (`internal/web`, par `internal/gateway/tools` et `modeltext`) : les messages en texte brut se lisent en blocs, avec une réponse écrite sous la citation laissée en place (#343, #344) ; en HTML, une réponse écrite entre les citations ou sous elles, y compris dans le conteneur de Gmail, est lue elle aussi : une longue citation suivie d'une réponse se plie sur place, et seule la dernière se plie avec ce qui la suit (#345) ; la ligne « a écrit : » est reconnue avec les espaces insécables de la typographie française (#344, #345).

## fluid-ng-gateway 0.3.0, console 0.10.0 et webmail 0.6.0 — 2026-12-09

La passerelle MCP, la console d'administration et le webmail. La passerelle part de la 0.2.2 (voir plus bas), la
console de la 0.9.1, le webmail de la 0.5.4.

### Ajouté : le webmail active le MCP du compte

- **La carte « Applications connectées » du webmail active et désactive le MCP du compte** : la passerelle n'ouvre
  la porte qu'à un compte dont l'utilisateur l'a activé (et dont le domaine est ouvert). Sans le webmail 0.6.0, la
  passerelle 0.3.0 reste fermée à tous : les deux vont ensemble. La carte reste affichée tant qu'un mot de passe
  d'application « MCP — » est resté sans autorisation après la grâce, et une désactivation arrêtée en route nomme ce
  qu'elle a révoqué.

### Changé : l'accès MCP se règle par domaine

- **La porte MCP s'ouvre par domaine, sous une politique.** Un domaine ouvert dit si les accès peuvent
  atteindre les dossiers partagés avec le compte, et **la durée la plus longue d'un accès : 30, 60, 90 jours
  ou un an, 365 jours au plus, jamais « sans échéance »**. Un accès ne dépasse jamais la fin du jour qui
  tombe au plafond du domaine, dans le fuseau du compte ; un plafond relevé rend aux accès les jours qu'un
  plafond plus bas leur avait pris, et un domaine qui retire les partages supprime les accès qui les
  atteignaient. Un compte se ferme aussi seul, quel que soit son domaine. Fermer un domaine ou un compte
  désactive les comptes et retire tous leurs accès tout de suite ; **rouvrir ne rend aucun ancien accès** : chaque
  utilisateur réactive le MCP dans son webmail et recrée les siens. Un compte n'est ouvert que s'il est dans un
  domaine ouvert et que son utilisateur a activé le MCP.
- **À la mise à jour, chaque utilisateur recrée ses accès** : les jetons du premier format ne servent plus, et
  les comptes ouverts un par un tombent. Un domaine déjà ouvert garde 365 jours et les dossiers partagés fermés.
- **La passerelle dit ce qu'elle a vu, rien de plus** : après le retrait d'un mot de passe d'application, une
  relecture de la liste que Zimbra refuse à la session se journalise « retiré, non vérifié » (« the list read
  again was refused to the session ») ; aucun état de jeton n'est écrit ni déduit.
- Les sorties de la passerelle, de ses commandes et de son journal d'audit sont en anglais d'abord, le français
  en traduction.

### Ajouté : la console gère la porte MCP

- **Un socket d'administration de la passerelle** (`admin.sock`, que systemd lui passe sous le nom `admin`). La
  console y passe le jeton Zimbra de l'administrateur ; **la passerelle prouve, avant de lire le
  corps de la demande, que c'est celui d'un administrateur global** (un administrateur de domaine, un
  utilisateur, un jeton échu et la session webmail d'un administrateur global sont refusés) ; un port
  d'administration qui ne répond pas est une panne distincte (503, alerte à part), non un jeton refusé. Le jeton
  n'est ni journalisé ni gardé. Chaque geste est au journal d'audit de la passerelle comme ceux de la ligne de
  commande, avec l'administrateur prouvé.
- **Page « MCP » de la console** (option `-gateway-admin`, administrateurs globaux) : les domaines ouverts et
  leurs plafonds, l'ouverture d'un domaine, le changement des plafonds, la fermeture, les comptes fermés un par
  un. Ouvrir un domaine et élargir un plafond passent la seconde confirmation de l'identité ; fermer un domaine
  ou retirer les partages dit d'avance combien d'accès partent. **Page MCP de chaque compte** : son état, ses
  accès (portée, échéance, dernier usage, jamais de secret), fermer, rouvrir (qui n'active pas), retirer un accès
  ou tous ; elle dit ce qui manque pour en créer un (double authentification, mots de passe d'application). La
  console ne crée jamais de jeton : l'utilisateur le crée dans son webmail, avec son code.
- **Carte « Double authentification » du compte** : proposée, exigée, mots de passe d'application, la valeur
  propre du compte au-dessus de celle de sa classe. « Exigée » demande la confirmation de l'identité dans les
  deux sens ; fermer les mots de passe d'application dit avant le geste ce que la fermeture fait. Elle
  **révoque d'abord les accès MCP du compte** par la porte (leur nombre est dit, et vérifié), puis refuse les
  nouvelles connexions par mot de passe d'application (messagerie, appareils) ; les sessions déjà ouvertes
  durent encore un moment, et **aucun mot de passe d'application n'est effacé** : les rouvrir les fait tous
  resservir, et en retirer un se fait dans le webmail de l'utilisateur. Une passerelle qui ne répond pas ne
  retient pas la fermeture : la console dit alors que les accès MCP n'ont pas été révoqués, à finir sur la page
  MCP du compte. Une fermeture faite hors de la console (zmprov, classe de service) ne révoque rien : un accès MCP
  qui sert pendant la fermeture est refusé pour de bon, les autres reprennent à la réouverture. La classe
  de service gagne le réglage des mots de passe d'application, gardé comme la double authentification.

### Corrigé : le socket de la console lit les comptes par le port d'administration

- **Le socket d'administration de la passerelle ne lance plus aucun programme.** Il lisait le compte nommé (fermer ou
  rouvrir un compte, révoquer les accès d'un compte, fermer un domaine où un compte a été déplacé) par `zmprov`, sous
  `su`, comme la ligne de commande : l'unité du service (`NoNewPrivileges`, `/opt/zimbra` inaccessible) ne le permet
  pas, et ces gestes échouaient en service, la révocation des accès par la carte de la console avec eux. Il lit
  maintenant le compte par la SOAP d'administration (`GetAccountRequest`), avec le jeton de l'administrateur déjà
  prouvé, pour le temps de la requête seulement : jamais gardé, jamais dans l'audit ni dans une erreur. Le sens est
  celui de `zmprov` : une clé sans « @ » est un identifiant, qui doit revenir le même ; une adresse est lue par son nom
  ou un alias et rend le nom principal ; un compte illisible est une erreur, jamais un repli sur l'adresse donnée. La
  ligne de commande, lancée par root, garde `zmprov`.
- **Ouvrir ou fermer un compte qu'on ne lit pas donne la même réponse** : 422 `account_not_read`, au même corps ; la
  cause est dans le journal d'audit, pas dans la réponse (l'ouverture donnait 500, la fermeture 422).
- **Console, plafond d'un domaine** : le formulaire « Ouvrir un domaine » propose un an par défaut, comme la ligne de
  commande ; un plafond posé par la ligne de commande hors du menu (180 jours par exemple) est montré tel quel et accepté
  tant qu'on n'y touche pas : changer seulement la case des partages ne le ramène plus à 30 jours.
- La console ne lie plus la passerelle : les types du socket passent dans `internal/gateway/wire`, et le binaire de
  `fluid-ng-admin` n'embarque plus l'assainisseur HTML ni le modèle de texte.

## 0.5.4 — 2026-12-09

### Corrigé

- **Une signature avec un logo part avec son logo.** Un message neuf, une réponse ou un transfert dont la
  signature a une image s'ouvre en HTML, même si le compte rédige en texte : une image ne part qu'en HTML,
  et un texte brut n'en garde rien, pas même son nom (« logo-small »), contrairement à ce que faisait la
  0.4.x. Au passage du texte au HTML, la signature choisie revient entière, image comprise, au lieu du texte
  aplati ; celle que la personne a retirée du texte ne revient pas. Au passage au texte, la ligne vide au-dessus
  de la signature reste, et le texte s'y écrit : il n'entre plus dans la signature (le « -- »). Une ligne
  prévient quand on repasse en texte avec une signature qui a une image, et aussi quand on choisit, en texte, une
  identité dont la signature en a une (le format ne change pas tout seul), et le formulaire de signature dit
  que l'image ne part qu'en HTML. Essais : `signature_image_format_test.go` et la sonde `signature-format.json`.

## 0.5.3 — 2026-12-09

### Corrigé

- **Rédaction : plusieurs mails se joignent en un geste, rétabli.** Ce geste, livré en 0.4.7 (#257), avait
  été perdu à la 0.5.0 : la branche du renommage ne le portait pas, et les versions 0.5.0 à 0.5.2 ouvraient
  de nouveau la palette « Joindre un mail » pour un seul mail. Il est revenu tel qu'en 0.4.7, avec son essai
  (la sonde WebKit `joindre-plusieurs.json`, rouge sans lui, verte avec). Rien ne change côté serveur.

## fluid-ng-gateway 0.2.2 — 2026-12-09

La passerelle seule : reconstruite avec le webmail 0.5.4, pour la signature à image de #333 ; aucun autre
changement.

## fluid-ng-gateway 0.2.1 — 2026-12-09

La passerelle seule : le webmail ne change pas.

### Corrigé

- **Passerelle : un bloc d'en-têtes dont la lecture finit après la phase est indisponible, rétabli.**
  Ce correctif, livré en 0.1.3 (#262), avait été perdu à la 0.2.0 : le message passait de nouveau pour
  lu, sans aucun en-tête de tri, au lieu de porter `headers_unavailable`. Il est revenu tel qu'en 0.1.3.

## 0.5.2 — 2026-12-09

### Corrigé

- **Liste : la ligne suivante garde sa sélection après une suppression.** Après Suppr, le serveur
  marquait la ligne qui suit, mais le navigateur ne retenait pas ce marquage : une liste demandée à ce
  moment, la conversation supprimée encore ouverte, revenait sans aucune ligne marquée, et la sélection
  disparaissait jusqu'à la flèche suivante, au hasard de l'ordre des réponses. Le marquage est maintenant
  retenu dès que la liste est remplacée, et le focus du clavier revient à la ligne marquée, que la ligne
  supprimée l'ait eu ou non.

## 0.5.1 — 2026-12-07

Entrée écrite après coup, d'après les commits et le journal de la GA 135 : la version n'a pas de commit
qui la porte dans ce dépôt.

### Ajouté

- **Réglages : la couleur du webmail se choisit.** Réglages › Général a une carte « Couleur » : huit
  pastilles rondes (bleu, violet, rose, rouge, orange, jaune, vert, graphite), le nom de la couleur
  choisie écrit dessous. Le bleu est la couleur par défaut, celle d'avant. Le choix suit le compte, avec
  les autres réglages du webmail ; le thème clair ou sombre reste celui du navigateur. L'éditeur de
  documents de Fichiers suit lui aussi la couleur du compte ; le profil de messagerie reste bleu, car son
  lien s'ouvre sur l'appareil, sans session. Le logo et la console ne changent pas.

## 0.5.0 — 2026-12-07

Entrée écrite après coup, d'après les commits et le journal de la GA 134. Le numéro 0.5.0 vient du
paquet : aucun commit de ce dépôt ne le porte. Les changements ci-dessous sont ceux du webmail ; la
console et la passerelle, qui vivent dans le même dépôt, ont leurs propres notes.

### Modifié

- **Le produit s'appelle Fluid-NG.** Le nom affiché s'écrit « Fluid-NG » : le titre des pages, la marque
  en haut, l'aide (« Webmail Fluid-NG, version … »), le texte du jeton des applications connectées. Les
  noms techniques (module, paquets, unités, chemins) passent en minuscules, `fluid-ng-front`. Le webmail
  se nomme « fluid-ng front » à Zimbra, qui recopie ce nom dans l'en-tête `X-Mailer` de chaque message
  envoyé : les destinataires le voient. Le chemin du module Go change en conséquence.
- **Une marque neuve.** Le logo à deux vagues (un seul fichier, `internal/marque/logo.svg`, provisoire),
  dessiné en ligne et coloré par la feuille de style : il suit le thème clair ou sombre, et le favicon en
  est tiré, avec ses couleurs sombres pour une barre d'onglets sombre. Le nom « Fluid-NG » est dessiné en
  SVG tracé, sans police chargée. L'accent passe du bleu au vert `0E7A70` (survol `0A5A52` ; sombre
  `5ED3C3`, survol `8FE3D8`), contrastes mesurés à 4,5 ou plus. Le survol de l'accent est employé.
- **Textes lus par d'autres.** L'émetteur de l'enrôlement du second facteur, pour un compte sans domaine,
  est « Fluid-NG » (un enrôlement fait avant garde son libellé et ses codes). Le domaine par défaut d'un
  Content-ID, quand le compte n'en a pas d'utilisable, est « fluid-ng ». Le profil Apple s'affiche
  « Fluid-NG — messagerie de … » ; ses identifiants ne changent pas : un profil installé est remplacé,
  pas doublé.

Note : la couleur d'accent vert de cette version est celle de la marque ; la 0.5.1 rend le bleu par
défaut et ajoute le choix de couleur.

## 0.4.7 — 2026-12-04

Entrée écrite après coup, d'après le commit et le journal de la GA 130.

### Modifié

- **Rédaction : plusieurs mails se joignent en un geste.** La palette « Joindre un mail » reste ouverte
  après un mail choisi, qui y est marqué « joint » (jusqu'à cent par message), y compris après une
  recherche et à la réouverture. Le même mail choisi deux fois n'est joint qu'une fois. Échap ferme ;
  un fichier ou un contact choisi ferme toujours. Le changement est dans le JavaScript et le CSS de la
  page : rien ne change côté serveur.
- **Essais : le nom d'un mail à joindre reste du texte.** Le sujet et l'expéditeur d'un mail s'affichent
  dans la palette, et son sujet nomme sa pièce dans un message transféré en pièces jointes ou dans un
  brouillon rouvert. Un essai, avec un sujet et un expéditeur qui tentent d'ouvrir leur propre balisage,
  vérifie que rien n'y passe tel quel. Le code ne change pas : l'échappement tenait déjà.

## zcs-ng-gateway 0.1.3 — 2026-12-04

La passerelle seule : le webmail ne change pas.

### Corrigé

- **Passerelle : un bloc d'en-têtes dont la lecture finit après la phase est indisponible.** À
  l'échéance de la phase, le client dit au revoir au serveur avant de fermer, et un serveur peut
  répondre en terminant le corps proprement. Le message passait alors pour lu, sans aucun en-tête
  de tri. Il porte maintenant `headers_unavailable`, comme un bloc que la phase coupe.
- **Passerelle : un fichier JSON doit finir avec son objet.** Les fichiers des droits, `door.json`
  et la configuration sont refusés quand leur objet est suivi d'un « ] », d'un « } », de texte
  ou d'une deuxième valeur, comme le corps d'une requête de la porte.

### Changé

- **Dépendances** : `golang.org/x/net` 0.63.0 et `golang.org/x/text` 0.44.0, avec leur date de
  publication dans `THIRD_PARTY.md`.

## 0.4.6 — 2026-12-01

### Ajouté

- **Lecture : un message joint s'affiche sous le corps.** Un mail transféré en pièce jointe ne se
  lisait qu'en téléchargeant son `.eml`. Il s'affiche maintenant sous le corps du message qui le
  porte, dans un bloc « Message joint » : ses en-têtes, son corps, ses pièces jointes, et les
  messages joints qu'il porte à son tour. Son corps HTML passe par le même filtre, la même CSP et
  le même cadre que celui du message lu. Ses images distantes ne s'affichent jamais d'office, quel
  que soit son expéditeur : seul « Afficher les images » les montre. La lecture va jusqu'à trois
  niveaux, huit messages joints en tout par message lu ; au-delà, comme pour un message joint
  illisible, une ligne dit pourquoi. Le `.eml` reste parmi les pièces jointes, à télécharger tel
  qu'il est venu.

### Changé

- **Dépendances** : `golang.org/x/net` 0.63.0 et `golang.org/x/text` 0.44.0, avec leur date de
  publication dans `THIRD_PARTY.md`.

## zcs-ng-gateway 0.1.2 — 2026-11-28

La passerelle seule : le webmail ne change pas.

### Corrigé

- **Passerelle : un bloc d'en-têtes de plus de 64 Kio ne concerne que son message.** Ce message
  porte `headers_unavailable`, et les lectures de l'appel continuent pour les autres messages.
  Seul un refus de mailboxd, sauf pour un message disparu, les arrête.

## zcs-ng-gateway 0.1.1 — 2026-11-28

La passerelle seule : le webmail ne change pas.

### Ajouté

- **Passerelle : les en-têtes qui trient le courrier.** Chaque message de mail_search, et celui
  de mail_read, donnent `message_id`, `in_reply_to`, `list_id`, `list_unsubscribe` (vrai quand
  la lettre offre un désabonnement par mailto: ou http(s):), `auto_submitted`, `precedence` et
  `delivered_to`, chacun omis quand il manque. Aucun n'est du texte libre : une valeur hors de sa
  forme stricte est omise, jamais réparée, comme une valeur que le nettoyage du texte changerait ;
  pour un en-tête à valeur unique, seule la première occurrence compte. Ils se lisent dans le seul
  bloc d'en-têtes du message, tel que reçu, demandé sans compression, 64 Kio au plus : au-delà, le
  bloc n'est pas lu, et la lecture se ferme. Un appel en fait 50 au plus, en 2 s, et un compte 2 à
  la fois, partagées par tous ses appels ; un refus, sauf pour un message disparu, arrête les
  lectures de l'appel. Un message dont le bloc n'est pas lu porte `headers_unavailable`, et
  l'appel réussit. Ces lectures comptent dans les limites que mailboxd tient par compte : le
  README du paquet dit où, et le vérificateur du paquet exige qu'il le dise.
- **Passerelle : tools/list donne l'outputSchema des trois outils**, dans les trois révisions
  servies : le succès ou le problème (RFC 9457), sous une racine objet. Les schémas n'ont ni
  `$ref`, ni `format`, ni `enum`, ni `additionalProperties` : un champ, un rôle ou une marque
  ajoutés plus tard ne font pas tomber la validation d'un client. Les rôles et les marques connus
  sont dits dans leur description.
- **Essais : les clients des SDK MCP.** TestSDKClients fait tourner contre la passerelle les
  clients de `@modelcontextprotocol/sdk` 1.32.2 et `@modelcontextprotocol/client` 2.4.0, et de
  `mcp` 2.3.0 et 1.30.0 : chacun valide ce qu'il reçoit, et doit refuser une réponse hors de son
  schéma. Les SDK ne sont pas des dépendances du module : `testdata/sdk/installer.sh` les installe
  sur une machine d'essai, sans rien de publié dans les 8 jours. Sans eux, l'essai est sauté.

### Corrigé

- **Passerelle : un envoi hors délai vers journald ne se reconnecte plus.** Quand journald est là
  et ne lit pas, une connexion neuve, son tampon vide, prenait aussitôt les lignes suivantes : la
  panne de la copie du journal d'audit finissait après une ligne, à chaque fois. Elle dure
  désormais tant que journald ne lit pas. Après toute autre erreur, hors taille, la copie se
  reconnecte comme avant : un journald redémarré refait son socket au même chemin.

## 0.4.5 — 2026-11-28

### Ajouté

- **Sécurité : vos clients de messagerie, un mot de passe par appareil.** Une fois la double
  authentification active, Mail, Thunderbird et les téléphones demandent un mot de passe
  d'application. Réglages › Sécurité › Vos clients de messagerie en donne un par appareil, en un
  geste. Un iPhone ou un iPad vise un QR code, un Mac télécharge un profil : le profil règle le
  compte, en ActiveSync si le serveur l'a et que le compte y a droit, en IMAP et SMTP sinon. Pour
  un autre logiciel, le mot de passe s'affiche une fois, à copier, avec les réglages du serveur.
  Le lien d'un profil vaut 10 minutes et une fois ; une déconnexion le ferme. L'activation
  l'annonce, et les codes de secours y mènent.
- **`-clients`**, et `FRONT_CLIENTS` dans le paquet : les noms publics du serveur que portent les
  profils, `web=nom[:port],imap=nom[:port],smtp=nom[:port][,eas=nom[:port]]`. Sans elle, pas de
  profil, le mot de passe seul. Une valeur mal formée est refusée au démarrage, et par
  `zcs-ng-front-config install`.
- **`FRONT_CLIENTS=auto`**, le défaut du paquet : `install` prend `zimbra_server_hostname`, avec
  ActiveSync si zcs-ng-eas est installé, seulement si le certificat que le proxy de la machine sert
  sous ce nom le couvre et se vérifie par les autorités du système (`-verifier-clients`) ; sinon pas
  de profil, et `install` dit pourquoi. `options.conf` garde `auto` ; `status` dit la valeur prise
  (`clients=`), et `clients_auto=a_rejouer` quand un `install` la changerait : un certificat public
  posé depuis, zcs-ng-eas arrivé ou parti. Si ce nom n'est pas le nom public, l'administrateur pose
  la valeur.

### Changé

- **`-mesure`** ne journalise plus le lien d'un profil : `/ng/profil/-`.

## 0.4.4 — 2026-11-27

### Ajouté

- **Fichiers : l'aperçu en direct d'un Markdown.** Un fichier `.md` s'ouvre dans l'éditeur de
  texte avec son rendu à côté, mis à jour un instant après la dernière touche. C'est le rendu de
  sa fiche : pas de HTML brut, des liens vers le web ou le courrier seulement, aucune image
  chargée, sur les 256 premiers Ko. Là où l'éditeur est étroit, sur un téléphone par exemple,
  deux boutons montrent le texte ou son aperçu. L'enregistrement fait toujours une nouvelle
  version du fichier. Un fichier `.txt` garde l'éditeur seul.

## 0.4.3 — 2026-11-27

### Modifié

- **Le texte d'aide de `-import-max`** dit la borne et ce qu'elle protège : le front refuse une
  archive plus lourde, ce qui borne la place et le temps qu'un import prend au serveur. La borne
  et son défaut, 2048 Mo, ne changent pas.

### Corrigé

- **Paquet : `zcs-ng-front-config remove` rend à Classic sa page de connexion.** L'installeur
  zcs-ng mène la page de connexion et de déconnexion de Classic au webmail : il pose
  `zimbraWebClientLoginURL` et `zimbraWebClientLogoutURL` à `/ng/`, sur une valeur vide. Après une
  coupure par `remove`, ces pages menaient encore à `/ng/`, qui n'était plus servi. `remove` vide
  maintenant chacun de ces réglages qui vaut `/ng/`, laisse une autre valeur, posée par
  l'administrateur, et fait relire la configuration à mailboxd (`zmprov flushCache config`). La
  page de connexion de Classic suit dans l'heure. `remove` ne redémarre pas mailboxd, qui
  couperait tout Zimbra, et dit la commande qui la rend tout de suite ; si `flushCache` échoue,
  `remove` le dit, et la page attend ce redémarrage. Si zmprov ne répond pas ou refuse de vider
  les réglages, la coupure est faite quand même, et `remove` le dit (code 1).
- **Essais.** L'essai du paquet a une doublure de zmprov. Il vérifie les deux réglages à `/ng/`,
  une valeur de l'administrateur, un `flushCache` qui échoue, zmprov en panne, et un `remove` sans
  rien à rendre.

## 0.4.2 — 2026-11-26

### Ajouté

- **Liste : un drapeau sur chaque ligne.** À côté d'« Archiver » et du bouton lu, chaque ligne a
  son drapeau, qui agit comme eux : un clic suit le mail, un second ne le suit plus, et la liste
  revient à jour. Son libellé et son titre disent l'action. S sur une sélection suit les mails
  cochés ou, s'ils le sont tous déjà, ne les suit plus, comme U pour le lu. Le bouton de la
  conversation ouverte dit son action en titre, avec sa touche.

### Modifié

- **Un mail suivi montre un drapeau plein et rouge**, sur sa ligne comme sur le bouton de la
  conversation ouverte, en clair et en sombre, avec un contraste d'au moins 3:1 sur chaque fond.
  La forme pleine dit l'état, pas la couleur seule ; non suivi, le drapeau reste un contour.

### Corrigé

- **Lecture : un corps HTML venu sans contenu est lu tel qu'envoyé.** Quand le corps HTML d'un
  message arrivait sans son contenu alors que sa part a une taille, la lecture restait vide sous
  l'en-tête, et ni la réponse ni l'impression ne citaient rien. Le front lit alors la part telle
  qu'elle a été envoyée, puis la filtre comme tout corps. Seuls la lecture, le message déplié,
  l'impression, la réponse, et la tâche ou le rendez-vous tirés d'un mail la lisent ; ni la liste,
  ni les aperçus de pièces, ni les actions. Au-delà de 8 Mio, le corps s'arrête avant la balise où
  il serait coupé, et la vue le dit. Si la part ne se lit pas, la conversation s'ouvre quand même
  et dit que le corps manque. Une feuille de style dont un commentaire porte « --> » passe entière
  par le filtre du front.
- **Liste : ↓ et ↑ reprennent au dernier mail choisi.** Quand la liste relue ne contenait plus la
  ligne en évidence, les flèches repartaient du haut : sous « Non lus », un mail ouvert devient lu
  et quitte la liste ; de même pour un mail archivé ou déplacé ailleurs. Elles partent maintenant
  du dernier mail choisi, à la souris, au clavier ou ouvert avec la page. Sa ligne partie, ↓ ouvre
  celle qui la suivait et ↑ celle qui la précédait.
- **Paquet : la console se pose sur un webmail en marche.** Quand le groupe zcs-ng-admin arrivait
  après le webmail, `zcs-ng-front-config install` ne pouvait pas prendre le socket de la console
  tant que le service tournait : l'installation échouait, et sa restauration aussi. Le service est
  maintenant arrêté d'abord, et la relance qui suit le reprend avec ses deux sockets ; le socket
  principal reste à l'écoute entre les deux. Si une requête le relance dans cet intervalle,
  install échoue sans dommage, et le rejouer passe.
- **Passerelle, journal d'audit : une copie hors délai ne se reconnecte pas.** Après un envoi vers
  journald hors délai, la copie se reconnectait : la connexion neuve, tampon vide, prenait les
  lignes suivantes, et la panne d'un journald qui ne lisait plus semblait finir après une ligne.
  La copie garde maintenant sa connexion après un envoi hors délai. Après toute autre erreur, hors
  taille, elle se reconnecte comme avant, ce qui retrouve un journald redémarré.
- **Essais.** Deux attendus du banc de la passerelle ne dépendent plus du temps réel, que suit la
  limite de 60 appels par minute : « revoke --id sans effet » tient tout code autre que le 401
  attendu, et l'appel que 20i refuse se lit entre le 53e et le 75e. Dans l'essai du paquet, la
  doublure de systemctl refuse, comme systemd, un socket dont le service tourne sans lui, et le
  refus du pare-feu de l'unité est attendu comme le journal l'écrit.

## 0.4.1 — 2026-11-21

### Modifié

- **Applications connectées : le texte d'un mail est lu sous une borne de travail.** Avant de
  donner à une application le texte d'un mail, zcs-ng-gateway pèse sa source, jeton par jeton,
  puis son arbre, dans l'unité du volet de lecture : éléments, texte, attributs et leurs noms,
  styles et feuilles, balises fermantes, commentaires, et la balise où la source s'achève. Au-delà
  de la borne, le mail n'est pas analysé : son texte est retenu, compté caché, et marqué
  `styles_unevaluated`. Les budgets des lectures baissent : sélecteurs de 4 000 000 à 1 000 000
  pas, déclarations appliquées de 4 000 000 à 500 000, valeurs lues de 16 Mio à 2 Mio. Les
  courriels ordinaires des essais pèsent moins de la moitié de la borne.
- **Applications connectées : le modèle de mise en page est durci.** Le texte qu'une mise en forme
  peut cacher dans un navigateur est retiré et marqué (`hidden_text`), ou tout le texte est marqué
  `styles_unevaluated` quand le modèle ne peut pas décider. Le modèle lit désormais :
  - les ombres, box-shadow et text-shadow, qui peignent hors de leur boîte ;
  - une boîte de dialogue ouverte, et backdrop-filter ;
  - vingt-deux autres noms de propriétés qu'il lit, en -webkit-, en -epub- et
    supported-color-schemes, et les longhands de transform-origin. Une déclaration sous un autre
    nom n'efface plus la propriété ; un raccourci n'efface plus que les propriétés qu'il règle ;
  - dans une boîte qui se rétrécit à ce qu'elle tient, sous une boîte qui rogne, ce qui l'élargit :
    une ligne, avant ou après le budget des lectures, qu'elle porte des lettres ou non ; un élément
    que le modèle laisse de côté mais qui prend sa place dans le mail tel qu'envoyé ; une image
    dont il ne lit pas la largeur, y compris celle que dessine content:url() ou un dégradé posé
    par content. À l'inverse, ce que le navigateur cache sans lui donner de place, et ce que tient
    une boîte qui n'en garde aucune, ne l'élargissent plus ;
  - un float à droite qu'une image de largeur non lue élargit.
  Il ne prend plus du CSS du mail -replaced, une marque qui lui est propre. Les sondes de ces
  durcissements sont faites dans WebKit, dans Chrome, ou dans les deux ; Gecko n'a pas été sondé.
  Huit paires de la table des raccourcis n'y entrent que sur la foi d'un moteur, l'autre ne prenant
  pas la longhand : font-language-override et font-width sous font, mask-border et
  mask-border-source sous mask, mask-border-source sous mask-border, et transform-origin-x, -y et
  -z sous transform-origin.
- **Passerelle : une session refusée tue l'autorisation.** Quand le serveur de boîtes refuse, à sa
  première requête, la session qu'un mot de passe d'application vient d'ouvrir, l'autorisation
  meurt sous le motif DeadSession, au lieu de DeadInactive ; frontapi la range toujours sous
  « other ». La doc du paquet et le conseil de `mcp revoke`, quand un mot de passe d'application
  reste dans le compte, nomment la page Applications connectées et `mcp revoke --in-account`.
- **Banc de la passerelle.** Avec `-observations <fichier>`, le banc écrit à part, dans un fichier
  privé, ce qu'il observe sans le juger : les réponses aux jetons qu'une procédure concerne, et ce
  que devient le mot de passe d'application après un changement de mot de passe. Le rapport n'en
  dit rien. Le script d'essai garde ce fichier hors de son dossier de travail, et son journal n'en
  donne que le chemin. Le faux serveur des essais n'a plus de réponse par défaut. Après chaque
  retrait d'un mot de passe d'application du compte, aux essais 20, 21 et 22 et au nettoyage de
  l'essai 22, le banc rouvre les sessions dont il a encore besoin.
- **Essais Go.** TestAbsenceWrite ne dépend plus du fuseau de la machine. Sous le détecteur de
  courses, comme TestCost, FuzzModelText n'applique plus sa borne de temps, ni TestAllCost ses
  bornes d'allocation ; le reste est vérifié comme sans lui.
- **Essais Go : les bornes de temps tiennent sur un poste chargé.** L'essai qui garde la lecture
  du HTML linéaire (GO-2026-6860) compare le temps de 2 Mo à celui de 256 Ko, au lieu de 8 Mo à
  l'horloge ; il échoue toujours avec l'ancien analyseur. Les autres bornes de coût du webmail
  sont étendues dix fois sous le détecteur de courses, sans être retirées. Le code livré ne
  change pas.
- **Paquet : son SBOM déclare l'htmx que le webmail embarque.** `<paquet>.sbom.json` ne nommait
  que les modules Go liés ; il porte aussi `pkg:npm/htmx.org`, à la version lue dans
  `internal/web/static/htmx.min.js`, comme le fait la console d'administration.

### Corrigé

- **Passerelle et banc : `--` avant zmprov dans l'appel à su.** Hors de l'utilisateur du serveur,
  la passerelle et le banc appellent zmprov par su. su lisait le `-l` des arguments de zmprov
  comme sa propre option, et zmprov ne le recevait pas. L'appel porte `--` juste avant le chemin
  de zmprov : tous ses arguments lui parviennent.
- **Essais réels : T131f ne masque plus raw().** Sa boucle remplaçait la fonction raw() du script
  par une chaîne, et T134, joué ensuite avec un Document Server, échouait.

## 0.4.0 — 2026-11-18

### Ajouté

- **Applications connectées (Réglages › Sécurité), avec zcs-ng-gateway** : une application (un
  client MCP) reçoit un jeton qui ne sert qu'à chercher et lire les mails de la boîte. Il se crée avec
  le mot de passe et le code de double authentification, pour 30 jours (90 au plus), sur un
  périmètre choisi. La carte montre chaque application, sa fin, son dernier usage et sa dernière
  adresse, et la retire ; une application qui ne peut plus servir est retirée à la visite de la page,
  qui le dit. La carte ne se montre que si l'administrateur a ouvert l'accès MCP pour le compte ou son
  domaine, ou si le compte a déjà des autorisations, pour qu'il voie et retire ce qui a accès à sa
  boîte même l'accès fermé ; sans zcs-ng-gateway installé, pas de carte ; la passerelle installée
  mais muette, la carte dit seulement qu'elle est indisponible. Les liens qu'une application donne
  vers un mail (/ng/l/…) s'ouvrent dans le webmail. Le paquet prend la passerelle d'elle-même
  (`FRONT_PASSERELLE=auto`) quand elle est installée, et `status` le dit (`passerelle=`). *Essai
  réel* : la passe VM de la passerelle, essai 21 (« webmail et applications connectées de bout en
  bout »).

## 0.3.26 — 2026-11-18

### Modifié

- **Styles d'un mail : une déclaration qu'un navigateur écarte est écartée avant le nettoyage** :
  une valeur qui porte un « : » hors parenthèses et hors chaînes, ou un nom qui n'est pas un
  identifiant, dans l'attribut style comme dans les feuilles du mail. Le texte qu'elle ne cache pas
  dans un navigateur reste visible dans le volet de lecture. Limite connue, au README : un texte
  qu'un autre client cache par une propriété ou un élément hors de la liste du nettoyage reste
  visible dans le volet.
- **Essais réels : l'annuaire synchronisé.** Sur un serveur dont le compte de synchronisation de
  l'annuaire (GAL sync) a synchronisé, un objet neuf n'apparaît dans l'annuaire qu'à la
  synchronisation suivante, dans le webmail comme dans Classic. Les essais qui cherchent dans
  l'annuaire un objet qu'ils viennent de créer (T39b, T54a, T54b, T54d, T94b pour moitié, T94c, T98,
  T99b) sont joués sur un annuaire jamais synchronisé, et SAUTÉ, avec la date de sa dernière
  synchronisation, ailleurs ; sur une VM jetable, `FRONT_GAL_FORCER=1` force la synchronisation
  avant chacun. Rien n'est changé sur le serveur pour faire passer un essai.

## 0.3.25 — 2026-11-16

### Ajouté

- **La version du webmail, dans Réglages › Aide** : la carte « À propos » la montre à l'utilisateur
  connecté, avec le lien « Code source » ; la page de connexion ne la montre pas. La version vient de
  la construction (`-X main.version`), où le paquet met la sienne. *Essai réel* : T135, la version du
  paquet installé dans l'aide, et absente de la page de connexion.

### Modifié

- **Le nom du webmail auprès de Zimbra, sans numéro de version** : le front se nomme « zcs-ng front »
  dans chaque requête, et Zimbra reprend ce nom dans l'en-tête X-Mailer des messages envoyés, sans la
  version du webmail. *Essai réel* : T134, l'en-tête d'un message reçu.

## 0.3.24 — 2026-11-15

### Modifié

- **Connexion, mot de passe à changer et activation de la double authentification** : le front ne
  reprend un jeton d'étape qu'à l'étape pour laquelle le serveur l'a donné. *Essai réel* : T133, les
  trois étapes jouées jusqu'au bout avec les jetons du serveur.

## 0.3.23 — 2026-11-13

### Modifié

- **Fichiers : sans Document Server, on ne crée plus de document Office**, mais un document existant
  s'ouvre toujours par l'extension de Zimbra là où le serveur l'annonce. La règle de la 0.3.22 tient
  désormais en une seule condition, un éditeur vraiment là : Document Server configuré pour le front.
  Le menu « Nouveau » et la route qui crée la suivent, sans lire les réglages du compte. Le front
  reconnaît un .md par son extension, quel que soit le type rangé : aperçu mis en forme, page
  d'écriture. *Essais réels* : T131 (création depuis le menu), T132 (le type rangé pour un
  Markdown, SAUTÉ tant que la table des types du serveur ne le donne pas).

## 0.3.22 — 2026-11-13

### Corrigé

- **Fichiers : un document Office créé là seulement où le menu l'offre** : le menu « Nouveau »
  n'offre Document, Tableur et Présentation que là où l'édition des documents est annoncée
  (Document Server configuré pour le front, ou l'édition annoncée par le serveur pour le compte),
  mais la route qui crée ne regardait pas ce réglage : une requête écrite à la main y créait un
  fichier Office vide qu'aucun éditeur n'ouvrait. Le menu et la route suivent maintenant la même
  règle. Sans édition annoncée, un type Office est refusé, avec un message, et rien n'est demandé au
  serveur ; quand les réglages du compte ne se lisent pas, rien n'est créé. Texte et Markdown se
  créent partout, comme avant. *Essai réel* : T131, qui crée depuis le menu sur un vrai serveur,
  et, avec Document Server, ouvre la page d'édition de chaque type Office.

## 0.3.21 — 2026-11-13

### Corrigé

- **Recherche de contacts avec un antislash** : le front met entre guillemets les mots qu'il passe
  à la recherche du serveur, et y doublait chaque antislash. Or entre guillemets, la grammaire de
  recherche ne connaît qu'un échappement, « \" » pour un guillemet ; tout autre antislash y est
  lui-même. Des mots qui en portaient un, au milieu ou à la fin, étaient donc cherchés avec deux.
  Seuls les guillemets s'échappent maintenant, et les mots d'une recherche de contacts restent en
  dernier dans la requête. Les étiquettes dont le nom porte des guillemets montrent toujours leurs
  messages. *Essai réel* : T130.

## 0.3.20 — 2026-11-13

### Corrigé

- **Fichiers : un seul bouton « Nouveau »** : les boutons « + Document », « + Tableur », « + Diapos »,
  « + Texte » et « + Markdown » passaient à la ligne n'importe comment dans la colonne, l'un coupé
  sur deux lignes. Un bouton « Nouveau » ouvre maintenant un menu, une ligne par type avec sa
  pastille et son extension : Document (.docx), Tableur (.xlsx), Présentation (.pptx), Texte (.txt),
  Markdown (.md). Les trois premiers ne sont offerts que là où le serveur annonce l'édition des
  documents, comme avant. Au clavier, ↓ et ↑ passent d'une ligne à l'autre, Début et Fin vont aux
  extrémités, Entrée choisit, Échap ferme le menu et rend le focus au bouton, Tab le ferme et
  repart du bouton. *Essais navigateur* :
  `creer-menu.json`, `creer-menu-mobile.json`.

## 0.3.19 — 2026-11-13

### Ajouté

- **Les dossiers de Courrier repliés un par un** : en plus des sections de la colonne, qui se
  replient d'un bloc, chaque dossier qui a des sous-dossiers a son chevron devant lui ; un clic
  cache ses sous-dossiers, ceux d'en dessous aussi, et un dossier replié sous lui le reste quand on
  le rouvre, comme l'arbre de Classic. Cela vaut pour les dossiers du compte, ceux d'un partage et
  ceux de la corbeille. Tout est ouvert par défaut. Le compte garde les dossiers repliés, dans la
  section du front de ses métadonnées : la colonne revient ainsi sur chaque appareil et dans chaque
  session, et la page arrive déjà repliée du serveur. Le dossier ouvert dans la liste n'est jamais
  caché : les dossiers au-dessus de lui s'affichent ouverts sur sa page, et restent repliés pour
  les autres. L'état de Classic (zimbraPrefFoldersExpanded) n'est pas partagé : il garde les
  dossiers ouverts, un dossier qu'il ne nomme pas étant replié, et le reprendre aurait replié d'un
  coup chaque compte qui ne les a jamais ouverts dans Classic. *Essai réel* : T128. *Essai
  navigateur* : `plis-dossiers.json`.

### Corrigé

- **Une pièce jointe enregistrée dans Fichiers, quel que soit son nom** : le serveur refuse pour
  un fichier un nom qui contient « : », « / », des guillemets, une tabulation ou un retour à la
  ligne, ou qui dépasse 255 caractères, et ne le corrige pas lui-même. Une pièce comme le message
  joint « Security report: six issues… .eml » d'un avis de non-remise ne s'enregistrait donc pas
  (« Ce nom n'est pas accepté par le serveur »). Le front donne maintenant un nom que le serveur
  accepte : « : » devient « - » (« Objet : texte » se lit « Objet - texte »), « / » et « \\ »
  deviennent « _ », les guillemets « ' », une tabulation ou un retour à la ligne une espace ; un
  nom trop long est coupé avant son extension, qu'il garde. L'annonce dit le nom gardé. Un fichier
  qui porte déjà ce nom dans Fichiers le garde, et la pièce prend « nom (2) », « nom (3) »… ; un
  dossier du même nom laisse le refus, dit en clair. Il en va de même d'un fichier déposé depuis
  l'ordinateur et d'une image de signature. *Essai réel* : T129.

## 0.3.18 — 2026-11-12

### Corrigé

- **La taille d'une image de signature, dite avant et au refus** : l'éditeur de signature ne disait
  ses 256 Ko qu'au survol du bouton image, et une image plus lourde était refusée d'une ligne grise
  qu'on ne voyait pas : la signature s'enregistrait sans elle. L'éditeur dit maintenant, sous le
  texte, les formats admis et la limite, avant tout choix. Une image au-delà est refusée dans le
  navigateur, avant d'être envoyée, d'un encadré : « Image trop lourde : 256 Ko au plus (la
  vôtre : 1,2 Mo). » Le serveur la refuse aussi, sans la lire quand sa taille est annoncée, avec la
  même phrase, et son journal garde le refus et la taille reçue. La limite porte sur l'image
  seule : le navigateur envoie le fichier tel quel. Une image qui n'a plus d'adresse, celle d'un
  fichier local collé depuis un document, n'est plus gardée dans la signature enregistrée.
  *Essai réel* : T127. *Essai navigateur* : `signature-image.json`.

## 0.3.17 — 2026-11-12

### Corrigé

- **L'image déposée dans l'éditeur de signature s'enregistre** : sur un vrai serveur, le dépôt
  échouait en erreur 500, et la signature gardait une image sans adresse. Pour donner à l'image un
  nom libre dans Fichiers, le front demande le fichier de ce nom ; quand il n'y en a pas, le serveur
  répond « no such document » (`mail.NO_SUCH_DOC`), que le front ne lisait pas comme un fichier
  absent. Il le lit maintenant ainsi pour tout document : l'adresse d'une image de signature
  retirée de Fichiers répond 404, et non plus 500. *Essai réel* : T125.

## 0.3.16 — 2026-11-12

### Ajouté

- **Les pixels de suivi retirés, même quand les images sont affichées** : une lettre d'information
  porte une image que personne ne voit, dont l'adresse désigne le destinataire, et qui signale à
  l'expéditeur que le mail a été ouvert, quand et d'où. Les images distantes restaient bloquées
  jusqu'à ce qu'on les demande, mais une fois affichées, d'un clic, pour un expéditeur de confiance
  ou par « Toujours afficher les images », le pixel se chargeait avec elles. Le front retire
  maintenant, dans tous les cas :
  - les images distantes de 2 px ou moins de côté, ou de 0 sur un côté, par leur style ou leurs
    attributs ;
  - celles que leur propre style cache (`display: none`, largeur ou hauteur maximale à 0), quand
    rien ne peut les montrer à nouveau. Une image qui a une classe ou un identifiant n'est retirée
    que dessinée à 1 ou 2 px de côté : un mail adaptatif cache ainsi, à 0 ou par `display: none`,
    les images de la version téléphone, qu'une règle `@media` fait reparaître ;
  - celles dont l'adresse est le compteur d'ouverture d'un service d'envoi, et ces adresses dans les
    `url()` des styles. La liste est écrite par nous, sans dépendance (`internal/web/pixels.go`) :
    chaque motif vient de la documentation du service et de vraies balises de pixel relevées dans
    des mails publics, et aucun ne vise un hôte entier qui sert aussi les images du mail.

  Une image rendue invisible sur place (`visibility: hidden`, `opacity: 0`) perd son adresse et
  garde sa place. Un mail dont les seules images distantes sont des pixels n'affiche plus la barre
  « Afficher les images », et le volet de lecture dit, d'une ligne discrète, combien de pixels il a
  retirés, ceux d'une feuille de style compris. Le proxy d'images ne les charge pas non plus. Ce qui
  reste hors d'atteinte : un pixel sans taille déclarée, servi par une adresse que la liste ne
  connaît pas. Vérifié sur 200 vrais mails d'un corpus public (235 images distantes) : 107 pixels
  retirés, et aucune autre image. *Essai réel* : T124. *Essai navigateur* : `pixels-suivi.json`.

- **Une image dans la signature, envoyée dans le message même** : l'éditeur de signature (Réglages ›
  Signatures) a un bouton « Image », et une image collée ou déposée prend le même chemin. Elle doit
  être un PNG, un JPEG ou un GIF reconnu à ses octets, de 256 Ko au plus, jamais un SVG. Elle est rangée
  à la racine de Fichiers, comme le fait Classic, et la signature la nomme comme lui :
  `<img dfsrc="doc:Briefcase/logo.png">`, sans adresse, avec sa largeur, sa hauteur et un `alt`. Une
  signature faite dans l'un des deux clients marche ainsi dans l'autre.

  À l'envoi, l'image part dans le message même, jamais par une adresse, un `data:` ou un chemin de
  Fichiers. Le message prend la forme `multipart/alternative` { `text/plain`, `multipart/related` {
  `text/html`, l'image } } (RFC 2387) :
  - l'image est appelée par `cid:` (RFC 2392), sous un Content-ID neuf de 24 chiffres hexadécimaux au
    domaine du compte, sans le nom du fichier ;
  - sa partie est `inline`, avec son nom de fichier, le type lu sur ses octets, en base64.

  Le front ne l'envoie pas comme Classic (`<attach><doc>`), que Zimbra écrit en pièce jointe : il lit
  le fichier et l'envoie en dépôt, que Zimbra écrit `inline`. Une image en `data:` part de la même
  façon, celle d'une signature déjà écrite comme celle d'un HTML collé. Le texte garde l'`alt` de
  l'image après « -- ». Une image dont le fichier a disparu sort du message, qui part quand même. Dans
  une réponse, la citation laisse la signature et l'image du message cité, comme avant : la réponse
  porte la sienne. Les images collées dans la rédaction prennent aussi un Content-ID au domaine du
  compte. *Essai réel* : T125. *Essai navigateur* : `signature-image.json`.

- **Le mini-calendrier dans Courrier, et un mail déposé sur un jour** : un réglage du compte, désactivé
  par défaut (Réglages › Agenda), met un mini-calendrier en bas de la colonne des dossiers, comme
  Classic. Il montre le mois, les jours où un agenda affiché a un rendez-vous en gras (GetMiniCal) et
  aujourd'hui marqué ; ‹ et › changent de mois sur place, et un jour ouvre l'agenda à cette date. Un
  mail glissé de la liste sur un jour ouvre le formulaire d'un nouveau rendez-vous à cette date, à
  l'heure courante arrondie à la demi-heure suivante, rempli comme « Créer un rendez-vous » : son
  objet, son texte, ses destinataires proposés comme participants. Avec Maj, c'est une tâche pour ce
  jour. Un seul mail à la fois, comme dans Classic : une sélection de plusieurs n'est pas acceptée.
  Rien n'est écrit avant l'envoi du formulaire. Le réglage de Classic
  (`zimbraPrefCalendarAlwaysShowMiniCal`) n'est pas lu : actif par défaut, il le montrerait à tout le
  monde. Le choix est gardé par le compte, sur tous ses appareils, comme ceux de la réponse rapide. Le
  mini-calendrier arrive à part, pour que la page du courrier n'attende pas ses appels. *Essai réel* :
  T126. *Essai navigateur* : `mini-calendrier.json`.

### Corrigé

- **« Fichiers partagés avec moi »** : sous Fichiers, le dossier système que Zimbra nomme « Files
  shared with me » s'affichait en anglais. Il porte maintenant le nom que lui donne Classic, et ni la
  colonne ni la palette ne proposent plus de le renommer, de le partager ou de le supprimer : c'est
  un dossier du serveur, qui le refuserait. Fichiers et ses sous-dossiers viennent aussi toujours en
  tête, quel que soit le nom d'un autre dossier à la racine. *Essai réel* : T123.

## 0.3.14 — 2026-11-12

### Corrigé

- **Le thème choisi, dès le premier dessin** : en passant de Courrier à Agenda ou à Contacts, la
  nouvelle page paraissait un instant dans le thème du système, le temps que ses scripts arrivent :
  une page sombre entre deux pages claires, le système en sombre et le webmail en clair, ou
  l'inverse ; le système en sombre, sans thème choisi, un éclair blanc. Le serveur sert maintenant
  chaque page dans le thème choisi dans ce navigateur, sur la racine et dans la meta
  `color-scheme`, d'après laquelle le navigateur peint le fond avant que la feuille de style
  arrive. `front.js` le lui dit par le cookie `front_theme`, qui suit le choix partout, « Comme le
  système » de Réglages compris : il restait en place, et le corps d'un mail gardait l'ancien
  thème. En tête de page, avant la feuille de style, `tete.js` pose le thème, la densité et les
  sections repliées gardés dans ce navigateur, qui l'emportent sur le cookie. *Essai réel* : T121.
  *Essais navigateur* : `theme-flash.swift`, `theme-cookie.json`.
- **Les fichiers de l'interface, gardés et compressés** : ses feuilles de style et ses scripts
  partaient sans ETag ni compression, et le navigateur les reprenait en entier à chaque page,
  environ 360 Ko d'un module à l'autre. Chacun a maintenant un ETag, son empreinte, et le navigateur
  le redemande à chaque page : inchangé, il revient en 304, sans corps, et une mise à jour du paquet
  se voit aussitôt. Ceux qui y gagnent partent compressés (gzip, fait une fois au démarrage) au
  navigateur qui l'accepte, sous leur propre ETag : environ 95 Ko au lieu de 360 à la première page.
  Les pages ne sont jamais compressées : elles portent le jeton CSRF. *Essai réel* : T122.
- Le paquet est construit avec Go 1.27.4, pour une faille qui nous concerne : un serveur HTTP/1 qui
  plafonne la taille des requêtes, comme le front le fait pour les formulaires, pouvait s'arrêter
  sur une course entre deux écritures d'en-tête (GO-2026-6859).

## 0.3.13 — 2026-11-10

### Corrigé

- **Un mail d'un partage mis à la corbeille** : il part dans la corbeille de son propriétaire, et
  le serveur ne sort un élément d'un dossier qu'avec le droit d'y supprimer, que le partage d'un
  dossier ne donne pas sur cette corbeille. Annuler ne pouvait donc pas l'en sortir. Il n'est
  plus proposé, d'où que vienne la suppression (le dossier partagé, une recherche, une
  sélection) ; l'annonce dit pourquoi : « Pas d'annulation : ce qui vient d'un partage part dans la
  corbeille de son propriétaire. » De même pour les indésirables. Trouvé par une recherche, dans
  une liste par message, un mail d'un partage donne maintenant le dossier de son propriétaire,
  comme dans une liste par conversation, et non plus un numéro qui désignait un dossier du compte
  (sa boîte de réception, pour celle du propriétaire). Une remise en place d'un mail d'un partage
  ne vise plus qu'un dossier partagé : jamais un dossier du compte, où il quitterait la boîte de
  son propriétaire. *Essai réel* : T120. *Essais navigateur* : `partage-corbeille.json`.

## 0.3.12 — 2026-11-10

### Ajouté

- **Sélection dans une recherche** : les résultats d'une recherche se sélectionnent comme un
  dossier, comme dans Classic : une case par ligne, ⌘-clic, Maj-clic, Maj+↓ et Maj+↑, X, et la
  barre d'actions. Chaque ligne dit son dossier ; une action sur la sélection est faite dossier
  par dossier, chacun avec les règles de sa propre liste, et la liste revient une fois. Si l'un
  des dossiers refuse l'action (archiver l'élément d'un partage, par exemple), rien n'est fait et
  la raison est dite : pas d'action à moitié. # ou Suppr sur une sélection qui a une part dans la
  corbeille fait comme Classic : cette part est supprimée définitivement et le reste va à la
  corbeille, une fois confirmé (« 1 conversation sera supprimée définitivement, l'autre ira à la
  corbeille. ») ; la corbeille d'abord, la suppression ensuite, pour que rien ne soit perdu sans
  retour si la seconde échoue. Annuler remet chaque élément dans son dossier. Un élément d'une
  autre boîte n'est jamais archivé dans le compte, d'où qu'on le demande, ni supprimé
  définitivement depuis une recherche. *Essai réel* : T116. *Essais navigateur* :
  `selection-recherche.json`, `selection-touches.json`.
- **Réponse rapide** : Réglages › Général › Réponse rapide la propose ou non sous une conversation
  ouverte, et choisit sa place : selon l'ordre des messages (au-dessus quand le plus récent est en
  haut, comme avant), au-dessus ou en dessous des messages. Proposée par défaut, à sa place
  d'avant. Désactivée, la page n'en contient plus rien. Ouvrir un mail ne met pas le focus dans
  son champ, et Tab la rencontre à sa place. Le choix suit le compte, sur tous ses appareils : il est
  gardé dans les métadonnées de la boîte (section `zwc:zcsng-front`, clés `reponseRapide` et
  `placeReponseRapide`, écrites seules), lues une fois par session. *Essai réel* : T117. *Essais
  navigateur* : `reponse-rapide.json`.
- **Envoyer et archiver** : une réponse ou un transfert d'un mail du compte offre « Envoyer et
  archiver » en tête du menu ▾ d'Envoyer, à part, et par ⌘⇧↵ ; la réponse rapide aussi, à côté
  d'Envoyer. La conversation de l'original est archivée comme par « Archiver » (le mail seul dans
  une liste par message), avec l'envoi, au bout des 10 secondes : Annuler défait les deux. Un
  original d'un partage ne l'offre pas, et le serveur le refuse avant tout envoi. Le mail parti,
  un archivage en échec est dit. Rien avec un envoi programmé. Réglages › Général › Archivage : le
  dossier d'archivage, parmi les dossiers de courrier du compte (« Archives » par défaut, créé au
  premier usage ; un dossier choisi qui a disparu laisse « Archives » servir, et la carte le dit),
  et le bouton principal d'une réponse, Envoyer par défaut ou Envoyer et archiver. Le dossier est
  gardé où le module d'archivage de Classic le garde (`zwc:archiveZimlet`, `archivedFolder`) : les
  deux archivent au même endroit ; le bouton, dans `zwc:zcsng-front` (`boutonEnvoi`). Choisi, le
  dossier prend l'icône d'Archives à sa place dans la colonne, G A y mène. *Essai réel* : T118.
  *Essais navigateur* : `envoyer-archiver.json`.
- **Invités dans l'agenda** : un rendez-vous qui a des invités le dit, d'une petite marque après
  son heure, dans toutes les vues (jour, semaine de travail, semaine, mois, liste ; devant le
  titre pour un événement d'une journée) : une personne et une coche pour une invitation que le
  compte a reçue (il n'organise pas, sa réponse est demandée, dans un agenda à lui), deux
  personnes sinon. Son infobulle et le lecteur d'écran disent « Invitation reçue » ou « Avec des
  invités » ; dans un agenda partagé qu'on consulte, la réponse est celle de son propriétaire, et
  la marque dit seulement qu'il y a des invités. Le serveur dit dans sa liste s'il y a des invités (une salle
  ou un équipement compris), pas combien : la grille n'en coûte aucun appel. Un bloc trop court
  pour une deuxième ligne laisse son titre entier, sans la marque ; ses mots restent au lecteur
  d'écran. *Essai réel* : T119. *Essais navigateur* : `agenda-invites.json`.

### Corrigé

- **Suppression définitive, un message par ligne** : le front demande au serveur de ne supprimer
  définitivement que ce qui est dans la corbeille (contrainte `tcon`, comme pour une conversation),
  quel que soit le dossier que dit la page. Une sélection périmée (un message sorti de la corbeille
  depuis un autre appareil) ou une demande qui nomme la corbeille à tort ne suppriment rien.

## 0.3.11 — 2026-11-10

### Corrigé

- **Élément privé d'un partage** : l'original d'un événement ou d'une tâche privés d'un partage
  monté ici, dont le propriétaire garde ses éléments privés (sans le droit « p »), était servi.
  Le front cherchait le dossier de l'élément parmi les siens par l'identifiant que donne sa
  fiche, qui est celui du dossier chez le propriétaire (`zid:rid`), ne le trouvait pas, et le
  laissait passer. Il le retrouve désormais par l'élément : un dossier du compte par son
  identifiant, un partage monté ici par son dossier chez le propriétaire. Un élément privé d'une
  autre boîte dont le dossier n'est pas reconnu est refusé, de même quand les dossiers ne se
  lisent pas. Cela vaut pour l'original, les pièces jointes et le transfert d'un rendez-vous,
  dont le jugement ne dépend plus de l'agenda que nomme l'adresse, et pour l'original et les
  pièces jointes d'une tâche ; une date d'une série est jugée sur l'invitation lue. L'original
  d'un message ne sert qu'un message, et la redirection d'un message ne redirige qu'un message :
  jamais une invitation ni un rendez-vous nommés à leur place. Ce qu'un formulaire porte par son
  identifiant (une partie reprise dans un événement, une tâche ou un mail, une image en ligne, un
  mail, un fichier ou un contact joints) est jugé de même quand il nomme une invitation, chacune
  lue une fois, dix au plus. Un mail joint au plus cent fichiers, comme cent mails et cent
  contacts. *Essai réel* : T112e à T112k. *Essais navigateur* : `original-agenda.json`,
  `transferer-date.json`.
- **Annuaire** : une entrée de l'annuaire est nommée par son nom complet (`fullName`, le nom
  d'affichage du compte), comme Classic le fait pour elle ; son nom de famille peut n'être que la
  partie locale de l'adresse. La carte au survol, la liste et la fiche de l'annuaire le montrent.
  Une fiche du compte garde son prénom et son nom. *Essai réel* : T99b.

## 0.3.10 — 2026-11-10

Les paquets 0.3.0 à 0.3.9 étaient des constructions d'essai, sans section ici : cette section
dit tout ce qui a changé depuis la 0.2.2.

### À essayer : ce qui est fait depuis 4b9922f

Chaque point dit ce qui change, l'essai sur un vrai Zimbra qui le prouve (`essais/reel/`), et ce
qui reste à voir à la main dans un navigateur. Au 8 novembre 2026, sur Zimbra 10.1 GA.5 : T1 à
T37 passent ; T38 à T49 attendent un passage. Les échecs venaient des essais eux-mêmes, corrigés depuis,
sauf deux. Le mot d'un transfert d'invitation se perdait (T26b,
corrigé par d23e81b). Le serveur n'écrit pas le mot d'un retrait de partage (T34d) : le front ne le
propose plus. Au 9 novembre, sur Zimbra 10.1 GA.7 avec le paquet 0.3.3 : T1 à T68, 213 OK et 20
échecs. Dix-neuf venaient des essais, corrigés depuis (codes de réponse, locale de la JVM pour les
noms accentués, attendus d'avant 43a7cdc et 6b9b735) ; un venait du front, l'arrêt d'un transfert
que la classe de service n'offre plus (T65d), corrigé par 8bb86a9.

Lecture

- **Une pièce .ics à l'agenda, une pièce .vcf aux contacts** : comme les liens d'une pièce jointe
  dans Classic (« Ajouter dans le calendrier », « Contacts »), une pièce iCalendar ou vCard d'un
  message lu offre de l'ajouter. Un dialogue montre d'abord ce qu'elle contient (les événements
  avec leur début, les fiches avec leur adresse, cinquante au plus et le compte du reste) et où
  l'ajouter : un agenda du compte, un carnet du compte, jamais un partage, l'annuaire ni la
  corbeille. Rien n'est importé avant « Importer ». Le front lit la pièce chez Zimbra par son
  numéro de partie, dans son jeu de caractères : le navigateur n'envoie que le message et la
  partie, jamais le contenu. 2 Mo et 200 entrées au plus ; au-delà, la pièce passe par
  l'import d'Agenda ou de Contacts. *Essai réel* : T104. *Essai navigateur* :
  `essais/navigateur/import-pj.json`. *À la main* : une invitation reçue en pièce jointe d'un
  autre logiciel, une carte d'Outlook en latin-1.
- **Numéros et dates cliquables** : comme les zimlets téléphone et date de Classic, dans un message
  lu, un numéro (français, ou international en +) devient un lien `tel:`, et rien d'autre ; une
  date (12/11/2026, 2026-11-12, jeudi 12 novembre, 1er décembre, avec l'heure qui la suit : « à
  14 h », « 14h30 », « à 9 heures ») ouvre l'agenda dans un nouvel onglet, sur un nouveau
  rendez-vous à ce moment, rempli depuis le mail ; rien n'est enregistré avant « Enregistrer ».
  Une date sans année est celle qui tombe le plus près de la date du mail. Seul le texte est lu,
  une fois nettoyé : les liens du message et ses attributs restent tels quels. Un lien d'appel
  écrit par le mail (`tel:`, `callto:`, `sip:`) est toujours retiré par le nettoyage, qui en garde
  le texte ; un numéro y redevient un lien `tel:` comme les autres. Sur un très long
  mail, la détection s'arrête après 256 Ko de texte ou 200 liens (8 Mo de numéros et de dates :
  44 ms de lecture sans elle, 59 ms avec, 1,2 s sans ces bornes).
  *Essai réel* : T100. *À la main* : un numéro puis une date dans un mail en texte, puis dans un
  mail HTML ; la date ouvre le formulaire à son jour et à son heure.
- **Carte d'une personne au survol de son adresse** : comme l'infobulle de Classic, survoler une
  adresse d'un message lu (ou y venir au clavier) montre, après une courte pause, qui c'est : nom,
  fonction, numéros mobile, bureau et domicile, adresse, photo, et un lien vers sa fiche. Le front
  la cherche dans les contacts du compte, puis dans l'annuaire (alors ses adresses et ses notes),
  et nulle part ailleurs : ni avatar distant, ni Gravatar. Une adresse inconnue des deux le dit.
  L'adresse part dans le corps de la demande, pas dans l'URL, et la carte est gardée pour la page.
  *Essai réel* : T99. *À la main* : la carte d'un expéditeur de l'annuaire, puis celle d'un contact,
  au survol puis à la tabulation ; Échap la ferme.
- **Lire d'un message à l'autre sans attendre** : au clavier, un message s'affiche dès que les
  touches marquent une pause (60 ms, au lieu de 180), la demande précédente abandonnée. Il n'est
  marqué lu qu'après 300 ms de repos, comme Classic : descendre une liste ne marque pas ce qu'on
  survole. Dans un dossier, la lecture n'attend plus la marque : le navigateur la demande une
  fois la lecture affichée (à la souris aussitôt). Cette marque ne fait qu'un appel au serveur,
  l'action elle-même, et sa réponse ne porte que les deux boutons « lu » (celui de la lecture,
  celui de la ligne). Le navigateur retire le gras et le point de la ligne, et baisse le compteur
  du dossier des messages non lus que la lecture y avait. La liste et les compteurs se
  recalent au relevé suivant. Avant, chaque marque relisait la liste, l'arbre, les étiquettes et
  les recherches : sept appels et 190 Ko mesurés sur la GA.9 pour une conversation. Avant
  encore, un non lu attendait que tout soit relu pour s'afficher. Une recherche et une page
  entière marquent comme avant, et le bouton U garde sa réponse entière. La ligne surlignée
  reste celle que les touches ont atteinte. La marque nomme une seule conversation, la lecture
  ouverte : tout autre identifiant est refusé avant d'appeler le serveur.
  *Essai local* : `TestAutoReadCalls` (un seul appel, et aucun pour un identifiant refusé).
  *Essai réel* : `essais/reel/front-mesure.py`, avant et après, sur la VM. *Essai navigateur* :
  `essais/navigateur/marque-auto.json`. *À la main* : J tenu sur une suite de messages non lus,
  puis J posé sur l'un d'eux, et le compteur de la boîte.
- **Préférences de lecture gardées une minute** : les images distantes, les expéditeurs de
  confiance et le délai avant « lu » se lisent en une seule demande, gardée une minute par
  session, au lieu d'une ou deux à chaque conversation. Ce que le front change lui-même compte
  aussitôt ; ce qu'on change dans Classic, dans la minute : un expéditeur retiré de la confiance
  dans une autre session garde ses images au plus une minute ici. *Essai réel* :
  `essais/reel/front-mesure.py`. *À la main* : un expéditeur retiré des expéditeurs de confiance
  dans Classic : ses images restent bloquées ici au plus tard une minute après.
- **Menu d'une adresse** : un clic sur l'expéditeur ou un destinataire propose d'écrire, ses
  mails, les mails envoyés à, les mails échangés, de copier l'adresse, sa fiche ou son ajout aux
  contacts, un filtre pour ses mails. *Essai réel* : aucun. *À la main* : chaque entrée, à la
  souris et au clavier ; « Copier l'adresse » remplit le presse-papiers.
- **Accusés de lecture** : la lecture propose d'envoyer l'accusé demandé, la rédaction peut en
  demander un. *Essai réel* : T8. *À la main* : le bandeau, et les trois choix de Réglages ›
  Général.
- **Marquer comme lu** : dès l'ouverture, après quelques secondes, ou jamais (Réglages ›
  Général). *Essai réel* : T13. *À la main* : une conversation quittée avant la fin
  du délai reste non lue.
- **Modifier comme nouveau, transférer en pièce jointe, rediriger** : sous « Plus », dans chaque
  message. *Essai réel* : T14, pour le transfert et la redirection. *À la main* : « Modifier
  comme nouveau », et la confirmation de la redirection.
- **Mots de la recherche surlignés** : un message ouvert depuis une recherche marque ses mots,
  sans tenir compte des accents ni de la casse ; dix termes distincts au plus, huit mots par
  expression entre guillemets, 64 lettres par mot. *Essai réel* : T16. *À la main* : une
  citation qui contient un mot s'ouvre, et le volet descend jusqu'au premier.
- **Tout télécharger en zip** : un message d'au moins deux pièces jointes les offre en une
  archive. *Essai réel* : T18. *À la main* : le lien, et l'archive téléchargée.
- **Créer un rendez-vous depuis un mail** : dans les actions de la conversation (« Plus
  d'actions »). *Essai réel* : T22. *À la main* : « Ajouter aux participants »,
  et le même geste sur téléphone, où l'agenda s'ouvre en liste.
- **Retirer les pièces jointes** : chaque pièce d'un message reçu se retire, et toutes d'un
  coup, définitivement, comme dans Classic (`RemoveAttachments`) ; le bouton demande une
  seconde fois, et le message se rouvre sans elles. Pas pour un brouillon. *Essai réel* : T51, à
  venir. *À la main* : la corbeille d'une pièce, cliquée deux fois, puis « Retirer toutes les
  pièces jointes ».
- **Transférer la conversation** : dans les actions de la conversation (« Plus d'actions »),
  chacun de ses messages part entier, en pièce jointe, comme dans Classic ; les brouillons
  restent. Cent messages au plus : au-delà, c'est dit à l'écran. Pas dans la liste par message.
  *Essai réel* : T52, à venir. *À la main* : une
  conversation de plusieurs messages, ses pièces dans la rédaction, puis le message reçu.
- **Joindre un mail ou un contact** : dans la rédaction, le bouton à l'enveloppe cherche un mail,
  joint entier, ou un contact du carnet « Contacts », joint en carte de visite (.vcf), comme le
  menu « Joindre » de Classic ; sans recherche, les derniers mails de la boîte de réception et les
  premiers contacts. Pas les groupes. Un message part avec cent mails et cent contacts joints au
  plus. *Essai réel* : T53, à venir. *À la main* : un mail et un
  contact choisis, leurs puces, puis le message reçu et la carte ouverte.
- **Développer une liste parmi les destinataires** : une liste de distribution choisie dans la
  complétion porte un « + », qui la remplace par ses membres dans le même champ, ceux qui y sont
  déjà une seule fois, comme la bulle de liste de Classic. Une liste cachée de l'annuaire ne donne
  ses membres qu'à ses propriétaires, comme sa fiche ; pour les autres, elle répond, comme une liste
  que le serveur refuse, exactement ce que répond une adresse qui n'est pas une liste. Une liste de
  plus de cent membres, ou vide, reste une liste ; chaque fois, c'est dit. *Essai réel* : T54, à venir. *À la main* : une liste
  tapée dans À, son « + », puis l'envoi.
- **Dossiers sans vue** : un dossier fait sans vue (par `zmmailbox cf` sans `-V`, ou un outil
  d'administration) paraît dans les dossiers du courrier, comme dans Classic, et se déplace comme
  les autres. Le front lit l'arbre en une requête, de toutes les vues, sans suivre les partages
  montés ; une seconde ne suit que les partages de courrier montés, quand le compte en a.
  *Essai réel* : T55, à venir. *À la main* : la liste des dossiers d'un compte qui a des agendas
  et des carnets partagés, qui ne doit rien perdre ni rien gagner d'autre.
- **Images distantes** : Réglages › Général, les bloquer sauf pour les expéditeurs de confiance,
  le défaut du serveur, ou toujours les afficher, comme dans Classic
  (`zimbraPrefDisplayExternalImages`). La carte dit d'où elles viennent alors : par le serveur
  du webmail quand son proxy d'images est allumé, sinon directement de leur serveur. Dans
  Indésirables, elles attendent toujours un clic, même d'un expéditeur de confiance, comme dans
  Classic ; jusqu'ici, un expéditeur de confiance les y montrait d'emblée.
  *Essai réel* : T63, à venir. *À la main* : un mail avec une image distante, dans chaque choix,
  puis dans Indésirables.
- **Aperçu des documents de bureau par `zcs-ng-convert`** : une pièce Word, Excel, PowerPoint ou
  OpenDocument s'ouvre dans la visionneuse, en PDF fait par `zcs-ng-convert` (`-convert <socket>`,
  `FRONT_CONVERT` du paquet), même quand Document Server est configuré (point suivant).
  Le front passe la pièce telle qu'elle vient de Zimbra, sans la garder, sous un nom neutre qui
  garde l'extension, et s'arrête à 50 Mo ; il garde le PDF deux minutes, pour le cadre de la
  visionneuse, qui ne le fait pas convertir une seconde fois. Six conversions au plus à la fois pour
  tout le front (`-convert-max`, `FRONT_CONVERT_MAX`), deux par compte, comptées avant de lire la
  pièce ; au-delà, « réessayez dans un moment ». Passer à une autre pièce, ou fermer la visionneuse,
  abandonne la conversion en cours. Un document trop gros, qui n'est pas ce que dit son extension,
  un service occupé ou trop lent : la visionneuse le dit en clair, avec « Télécharger ». *Essai
  réel* : T76, à venir, quand le paquet de `zcs-ng-convert` sera sur la VM. *Essai local* : un faux
  `zcs-ng-convert` sur un socket Unix, ses refus, et quatre aperçus à la fois pour trois places.
  *À la main* : une pièce `.docx`, une `.xlsx` et une `.odp`, puis une pièce de plus de 50 Mo, et
  des pièces passées vite l'une après l'autre.
- **`zcs-ng-convert` passe avant Document Server pour l'aperçu** : avec les deux, l'aperçu d'une
  pièce est le PDF de `zcs-ng-convert`, et Document Server n'est pas demandé. Il ne fait plus
  l'aperçu qu'à défaut de `zcs-ng-convert`, comme avant sans lui ; l'édition ne change pas. Une
  pièce que `zcs-ng-convert` ne prend pas (`.rtf`, `.txt`, `.csv`…) n'a alors pas d'aperçu, même
  avec Document Server : elle se télécharge. `zcs-ng-front-config` le dit : `install` nomme
  `zcs-ng-convert`, `status` dit `apercu=oui`, et `a_rejouer` quand `zcs-ng-convert` arrive après un
  `install` avec Document Server. *Essai réel* : T76, avec Document Server allumé (T76d), à venir.
  *Essai local* : `TestPreviewConvertBeforeDocumentServer`, et l'essai en conteneur du paquet avec
  les deux. *À la main* : avec les deux, une pièce `.docx`, puis une `.rtf`.
- **Les pièces texte dans la visionneuse** : une pièce `.txt`, `.csv`, `.tsv`, `.log` ou `.md` (ou,
  sans extension, de type texte) s'ouvre dans la visionneuse telle qu'elle est, en police fixe,
  comme un fichier texte de Fichiers, sans convertisseur ni Document Server. Le texte est posé comme
  texte, jamais comme HTML. Il est lu comme un CSV importé : une marque d'ordre des octets, UTF-8,
  sinon Windows-1252. Au-delà de 256 Ko, il est coupé sur un caractère entier, et la visionneuse le
  dit. Une pièce qui n'est pas du texte malgré son nom le dit aussi, avec « Télécharger ».
  *Essai réel* : T86, à venir. *Essai local* : `TestTextAttachment`, `TestTextAttachmentEncodings`
  et `TestTextAttachmentBeforeDocumentServer`. *À la main* : un `.csv` venu d'Excel sous Windows, et
  un long journal `.log`.

Rédaction

- **Citation** : une réponse et un transfert incluent le mail auquel ils répondent comme le compte
  le dit, comme dans Classic (`zimbraPrefReplyIncludeOriginalText`,
  `zimbraPrefForwardIncludeOriginalText`). Une réponse peut ne rien inclure, inclure le mail,
  seulement le dernier (sans ce qu'il cite lui-même), ou le joindre ; un transfert inclut le mail
  ou le joint. Le mail inclus vient sous ses en-têtes (De, À, Cc, Envoyé, Objet) ou sous la ligne
  « … a écrit : », en retrait ou non ; en texte brut, chaque ligne citée prend « > » ou « | »
  (`zimbraPrefForwardReplyPrefixChar`). Réglages › Général › Citation offre les choix de Classic.
  La réponse rapide suit le même réglage. La ligne « a écrit » et l'en-tête « De » nomment
  l'expéditeur, plus l'adresse de réponse. *Essai réel* : T64, à venir. *À la main* : chaque
  choix sur une réponse et un transfert, en HTML et en texte, et un mail cité qui en cite un
  autre.
- **Éditeur HTML complet** : la barre de Classic (police, taille, titres, couleurs, listes,
  alignements, tableau, lien, source HTML…), dans un cadre isolé. *Essai réel* : aucun. *À la
  main* : chaque bouton, ⌘K pour un lien, un tableau, la source HTML, les outils rangés derrière
  « Plus » sur téléphone, et le message tel qu'il arrive dans un autre client.
- **Image collée ou insérée** : une capture se colle dans le texte et part comme une image du
  message, pas comme une pièce jointe. *Essai réel* : T10. *À la main* : coller depuis le
  presse-papiers, puis rouvrir le brouillon.
- **Police du compte** : le message part dans la police, la taille et la couleur réglées dans
  Classic. *Essai réel* : aucun. *À la main* : le message reçu dans un autre client.
- **Rappel de pièce jointe oubliée** : « ci-joint » sans fichier, une boîte le dit avant
  l'envoi. *Essai réel* : T11. *À la main* : la boîte, « Joindre un fichier » et « Envoyer quand
  même ».
- **Carnet d'adresses** : un bouton de la ligne À cherche dans un carnet ou dans l'annuaire.
  *Essai réel* : aucun. *À la main* : ajouter en À, Cc et Cci, depuis un carnet partagé aussi.
- **Priorité** : haute ou basse, si la classe de service la permet ; la liste et la lecture la
  montrent. *Essai réel* : T21. *À la main* :
  le sélecteur de la rédaction, le « ! » de la liste.
- **Pied de la rédaction sur téléphone** : il tient en deux lignes. *Essai réel* : aucun. *À la
  main* : sur un téléphone, de 360 à 430 px de large.

Courrier et liste

- **Recherche enregistrée : sa requête, sa place** : sur la page d'une recherche enregistrée,
  « Modifier » ouvre son nom, sa requête et sa place, comme les propriétés d'une recherche dans
  Classic. La requête change sous le même nom ; le serveur la garde dans sa syntaxe, avec les
  types et le tri de la recherche, qu'il oublierait sinon. « Ranger » la met sous une autre
  recherche, ou en haut des recherches, comme le déplacement d'une recherche dans Classic :
  jamais sous elle-même ni sous ce qu'elle contient. La colonne montre les recherches en arbre,
  chacune sous celle qui la contient. *Essai réel* : T115. *Essai navigateur* :
  `essais/navigateur/recherche-modifier.json`. *À la main* : une recherche rangée dans Classic,
  vue ici à sa place, puis l'inverse.
- **Afficher la conversation depuis la liste par message** : dans les actions d'un mail (⋯, clic
  droit, ⌘K), comme « Afficher la conversation » de Classic dans sa vue par message. Le front lit
  la conversation du mail chez Zimbra et ouvre la recherche `conv:` : tous ses mails, reçus et
  envoyés, chacun avec son dossier, et ses actions de mail. Elle porte pour titre « Conversation :
  » suivi de son objet, borné à cent signes comme dans les avis de nouveau mail, et « Conversation »
  seul si elle ne rend rien. La requête `conv:`, que personne n'a tapée, ne se voit pas : la case
  de recherche reste vide, et ni « Enregistrer » ni les filtres d'affinage ne s'offrent. Un mail
  ouvert depuis elle garde ce titre. *Essai réel* : T110. *Essai navigateur* :
  `essais/navigateur/afficher-conversation.json`.

- **Marquer tous les mails lus d'une étiquette** : dans les actions d'une étiquette qui a des mails
  non lus, comme le menu des étiquettes de Classic ; « Tout marquer comme lu » de la palette vaut
  aussi dans la vue d'une étiquette. Tous les mails qui la portent passent lus, quel que soit leur
  dossier (TagAction, comme Classic), et rien d'autre. *Essai réel* : T109. *Essai navigateur* :
  `essais/navigateur/etiquette-lue.json`.

- **Vider un dossier** : « Vider ce dossier » dans les actions d'un dossier personnel qui contient
  des mails, Archives comprises, comme le menu de l'arbre du courrier de Classic. La confirmation
  nomme le dossier et son nombre de mails, et dit qu'ils sont supprimés définitivement, sans
  passer par la corbeille ; ses sous-dossiers restent, comme Classic vide un dossier (sans
  récursion, la corbeille seule vidée avec ses dossiers). Jamais Boîte de réception, Envoyés ni
  Brouillons, ni un partage : vider le partage d'un autre effacerait son courrier sans retour ;
  qui en a le droit peut tout sélectionner puis supprimer, ce qui passe par la corbeille du
  propriétaire. Le serveur du front refuse ce qu'il n'offre pas. Dans les carnets, agendas,
  listes de tâches et dossiers de fichiers, Classic ne vide que la corbeille, déjà offerte.
  *Essai réel* : T108. *Essai navigateur* : `essais/navigateur/vider-dossier.json`. *À la
  main* : vider un dossier qui a un sous-dossier ; le sous-dossier garde ses mails.

- **Sélection à la souris** : comme dans Classic, ⌘-clic (Ctrl-clic hors Mac) ajoute une ligne à
  la sélection ou l'en retire, celle qu'on lit avec elle la première fois ; Maj-clic sélectionne
  la plage depuis la dernière ligne cliquée ou cochée ; Maj+↓ et Maj+↑ l'étendent au clavier. Un
  clic simple ouvre une seule ligne et vide la sélection. Les coches suivent, avec la barre
  d'actions et le glisser vers un dossier ; plusieurs lignes choisies, la lecture garde ce qu'elle
  montre, comme Classic. J, K et les flèches seules gardent les coches. Une liste étroite écrit
  « 5 sél. ». *Essai réel* : aucun ; *essai navigateur* : `essais/navigateur/selection.json`
  (sonde WebKit), sept étapes OK, et les mêmes gestes vus dans Chrome. *À la main* : le glisser
  d'une sélection vers un dossier, Firefox, et Ctrl-clic sous Windows ou Linux.
- **Les neuf couleurs de Classic** : une étiquette, un agenda et, plus tard, un dossier prennent
  les couleurs de Classic, sous ses noms et dans son ordre : Bleu, Cyan, Vert, Violet, Rouge,
  Jaune, Rose, Gris, Orange, chacune avec une teinte lisible en clair comme en sombre. Une
  étiquette sans couleur est orange et un agenda sans couleur bleu, comme dans Classic. Une
  couleur libre, donnée par Classic (« Plus de couleurs ») ou par un autre client, s'affiche telle
  quelle dans les pastilles : la colonne, les lignes, les puces, la palette, la légende de
  l'agenda. Elle n'est jamais une couleur de texte, et les blocs de la grille de l'agenda prennent
  la plus proche des neuf. Renommer une étiquette ne touche pas à sa couleur. *Essai réel* : T73, à
  venir. *À la main* : une étiquette et un agenda en couleur libre posés dans Classic, lus ici en
  clair et en sombre ; chacune des neuf couleurs dans les deux thèmes.
- **Couleur des dossiers dans les colonnes** : un dossier de courrier, un carnet, une liste de
  tâches ou un dossier de fichiers en couleur montre une pastille après son icône, comme l'arbre
  de Classic montre la sienne ; une couleur libre telle quelle, un dossier sans couleur rien. Les
  partages montés gardent celle de leur point de montage. *Essai réel* : T74, à venir. *À la
  main* : un dossier coloré dans Classic, retrouvé ici dans chaque module.
- **Choisir une couleur** : « Couleur… » dans les actions d'un dossier, d'une étiquette, d'un
  agenda, d'un carnet, d'une liste de tâches ou d'un dossier de fichiers, et d'un point de
  montage. La palette offre les neuf couleurs de Classic dans son ordre, la couleur actuelle
  marquée, et « Aucune » pour un dossier ; une étiquette et un agenda en ont toujours une, comme
  dans Classic. Choisir remplace une couleur libre. La corbeille, les indésirables, Suivis et les
  dossiers d'un propriétaire sous un partage ne changent pas de couleur. *Essai réel* : T75, à
  venir. *À la main* : la palette au clavier, et la couleur choisie ici, relue dans Classic.
- **Filtres et opérateurs de recherche** : sous le titre des résultats, « Non lus », « Suivis » et
  « Pièce jointe » s'allument et s'éteignent ; des menus affinent par type de pièce jointe, taille,
  état, date, dossier et étiquette, comme le panneau de Classic. Un choix remplace le précédent du
  même menu, et s'écrit dans la requête, qu'on peut enregistrer ou retaper. Nouveaux opérateurs :
  `pj:pdf` (et word, excel, powerpoint, image, texte, zip, mail, invitation, audio, vidéo),
  `taille:>2Mo` et `taille:<500Ko`, `est:repondu`, `est:transfere`, `est:envoye`, `est:recu`,
  `est:brouillon`, `est:invitation`, `est:nonsuivi`, `est:nonrepondu`, `est:nontransfere`, et `-`
  devant un mot pour l'exclure. Ils sont dans l'aide. *Essai réel* : T47. *À la main* : les menus
  au clavier (Tab, Entrée, Échap) et sur téléphone ; une étiquette dont le nom a une espace.
- **Raccourcis** : G puis 1 à 5 ouvre un module, dans l'ordre de la barre (courrier, agenda,
  contacts, fichiers, tâches), G puis R les réglages, ? l'aide. Maj+J et Maj+K vont au message
  non lu suivant ou précédent. Maj+X coche tout, ou décoche tout. ! met en indésirable, ou retire
  des indésirables. ⌘P imprime la conversation ouverte avec ses en-têtes, au lieu de la page. La
  palette offre « Créer une étiquette ». Pas d'« Actualiser » : la liste se met à jour d'elle-même.
  J, K et X ne changent pas avec la touche de verrouillage des majuscules. *Essai réel* : aucun,
  tout est dans le navigateur ; les essais Go vérifient le câblage, et Chrome les gestes. *À la
  main* : ⌘P, qui ouvre l'impression (pas essayé dans un Chrome piloté) ; les touches sur un
  clavier AZERTY.
- **Déplacer un dossier** : « Déplacer ce dossier… » dans le menu d'un dossier personnel ouvre la
  palette sur les endroits possibles, ou on le glisse sur un autre dossier, sur Boîte de réception,
  sur Envoyés, ou sur le titre « Dossiers » pour la racine. Les règles sont celles de Classic : ni
  dans lui-même, ni dans Brouillons ou Indésirables, ni à côté d'un dossier du même nom. La
  corbeille passe par « Supprimer », et Archives n'est pas offert : le front ne montre pas ses
  sous-dossiers. *Essai réel* : T41. *À la main*, à la souris : le glisser-déposer, dont le
  premier après un rechargement, qui n'a pas toujours pris dans un Chrome piloté ; le refus d'un
  nom déjà pris.
- **Avis de nouveau mail** : le nombre de non lus dans le titre de l'onglet, et selon les
  réglages une notification, le titre qui clignote, un son. *Essai réel* : aucun. *À la main* :
  la permission du navigateur, en https, et un mail qui arrive quand l'onglet est caché.
- **Ordre des messages d'une conversation** : celui du compte (`zimbraPrefConversationOrder`),
  comme Classic : le plus récent en haut, la réponse rapide au-dessus, ou le plus ancien en haut,
  la réponse rapide en dessous ; Réglages › Général › Conversations le change. Lu à la connexion
  et gardé pour le navigateur. *Essai réel* : T59, à venir. *À la main* : une longue conversation
  dans chaque ordre, et la réponse rapide.
- **Carte de visite d'une signature** : dans l'éditeur d'une signature, « Carte de visite
  jointe » choisit un contact du carnet « Contacts » ; sa fiche part en vCard avec chaque message
  qui prend cette signature, et la suit quand le « De » change, comme dans Classic. Un brouillon
  garde ce qu'il porte. Seul un contact du carnet « Contacts » est accepté : un autre carnet, partagé
  ou non, est refusé à l'enregistrement, comme un contact disparu. *Essai réel* : T62, à venir. *À la main* : une signature avec carte, le
  « De » changé dans la rédaction, puis la carte reçue.
- **Place de la signature** : Réglages › Signatures, « Dans une réponse » : la signature va
  au-dessus du message cité, ou dessous, dans une réponse comme dans un transfert, en HTML comme en
  texte, comme dans Classic (`zimbraPrefMailSignatureStyle`). *Essai réel* : T61, à venir. *À la
  main* : une réponse et un transfert dans chaque place.
- **Copie de ce qu'on envoie pour un autre** : Réglages › Délégués, « Quand j'écris pour un
  autre » : une copie de ce qu'on envoie en son nom ou de sa part va dans ses Envoyés, dans les
  siens, dans les deux, ou nulle part, comme dans Classic (`zimbraPrefDelegatedSendSaveTarget`).
  *Essai réel* : T60, à venir. *À la main* : un message de la part d'un autre, et les deux
  dossiers Envoyés.
- **Envoi** : Réglages › Général, garder ou non une copie de chaque envoi dans Envoyés
  (`zimbraPrefSaveToSent`), et ce que devient le message qui revient quand on s'écrit aussi
  (`zimbraPrefDedupeMessagesSentToSelf`) : il arrive aussi, il n'arrive pas quand on est en À ou en
  Cc, ou jamais, comme dans Classic. Sans copie dans Envoyés, le message qui revient arrive quel
  que soit le choix, puisqu'il est reconnu grâce à cette copie : la carte le dit alors. *Essai
  réel* : T58, à venir. *À la main* : un message à soi avec chaque choix.
- **Après une suppression** : Réglages › Général, ce qui s'ouvre quand ce qui est lu est supprimé,
  archivé ou déplacé, comme dans Classic (`zimbraPrefMailSelectAfterDelete`) : le suivant, le
  précédent, ou celui vers lequel la lecture allait avec J ou K ; sans rien de ce côté, l'autre.
  Classic n'offre pas « rien », le front non plus. Lu à la connexion et gardé pour le navigateur,
  comme le regroupement de la liste. *Essai réel* : T57, à venir. *À la main* : chaque choix, avec
  J et K, puis Suppr.
- **Avis par message** : Réglages › Général, « À chaque nouveau mail, envoyer un court message à
  cette adresse », comme « Envoyer une notification à » de Classic. Le front ne l'offre, et ne
  l'enregistre, que si la classe de service l'offre (`zimbraFeatureNewMailNotificationEnabled`),
  lue à chaque enregistrement : fausse ou illisible, rien n'est écrit. Une seule adresse, pas
  celle du compte ni un de ses alias ; arrêté, l'avis garde l'adresse pour plus tard, comme
  Classic. Encore actif quand la classe de service ne l'offre plus, la carte dit qu'il part encore
  et ne propose que de l'arrêter : l'arrêt reste possible sans administrateur, jamais une autre
  adresse. *Essai réel* :
  T56, à venir. *À la main* : la carte, puis un mail reçu et son avis.
- **Tri par dossier** : gardé pour Classic, et repris de lui. *Essai réel* : T12. *À la main* :
  le menu en tête de liste, et sa couleur quand l'ordre n'est pas l'habituel.

Agenda

- **Tout cocher, tout décocher** : l'en-tête « Agendas » de la colonne offre « Tout cocher »
  quand un agenda est masqué, et « Tout décocher » quand tous sont affichés, comme le menu de
  l'en-tête dans Classic. ⌘K offre les deux. Les agendas de la colonne, du compte et partagés,
  changent seulement s'il le faut, et le serveur garde leur état (le drapeau « coché », comme
  une case). L'agenda à la corbeille ne bouge pas. *Essai réel* : T113. *Essai navigateur* :
  `essais/navigateur/agendas-cocher.json`.
- **Imprimer un rendez-vous, voir l'original d'un rendez-vous et d'une tâche** : la fiche d'un
  événement offre « Imprimer », comme dans Classic. La page imprime cet événement seul, à la date
  ouverte quand il fait partie d'une série : horaire, lieu, salles, agenda, organisateur,
  participants et leur réponse, rappel, description, pièces jointes. La fiche offre aussi « Voir
  l'original » : l'invitation telle que le serveur la garde, celle de la date quand elle a la
  sienne, en texte que le navigateur n'interprète jamais, comme l'original d'un mail. La fiche
  d'une tâche l'offre aussi. Un événement ou une tâche privés d'un partage dont le propriétaire
  garde ses éléments privés (sans le droit « p ») n'offrent pas leur original, et le front le
  refuse, comme Classic. *Essai réel* : T112. *Essai navigateur* :
  `essais/navigateur/original-agenda.json`. *À la main* : l'original d'une invitation reçue
  d'Outlook.
- **Proposer un autre horaire** : la fiche d'une invitation, et la carte d'invitation d'un mail,
  offrent « Proposer un autre horaire » à l'invité, comme le « Proposer un nouvel horaire » de
  Classic. Le formulaire part de l'horaire actuel ; une date d'une série est proposée seule.
  L'organisateur reçoit, comme de Classic, « Nouvelle heure proposée: … » avec l'horaire et le mot
  joint ; l'événement ne change pas tant qu'il n'accepte pas. Pas pour l'organisateur, ni pour un
  événement annulé, ni depuis un agenda partagé ou la corbeille. *Essai réel* : T77, à venir (9927168). *À
  la main* : depuis la fiche et depuis le mail, puis la proposition lue dans Classic par
  l'organisateur, qui l'accepte.
- **Proposition reçue** : le mail d'une proposition d'horaire dit qui propose, l'horaire proposé et
  le mot joint, avec « Accepter » et « Refuser », comme Classic, et plus les boutons d'une
  invitation. « Accepter » ouvre l'agenda sur le formulaire de l'événement, à l'horaire proposé ;
  rien ne part avant l'enregistrement, qui prévient tous les participants, puis la proposition va
  à la corbeille. « Refuser » ouvre une réponse à qui a proposé, « Refusé - » devant l'objet ; une
  fois envoyée, la proposition va à la corbeille. Une réponse ou une annulation reçues ne
  montrent plus de boutons de réponse. *Essai réel* : T78, à venir (710bf03). *À la main* : une proposition
  faite depuis Classic, acceptée ici, puis une autre refusée, sur téléphone aussi.
- **Renvoyer l'invitation** : la fiche d'un événement qu'on organise, avec des participants, offre
  « Renvoyer l'invitation », comme le « Ré-inviter les participants » de Classic : l'invitation
  repart telle quelle à tous, les réponses déjà reçues gardées. Une date déjà modifiée part seule ;
  une autre date d'une série renvoie la série, comme Classic. *Essai réel* : T79, à venir (1da974a). *À la
  main* : le renvoi, puis l'invitation reçue de nouveau dans Classic.
- **Qui voit mes disponibilités, qui peut m'inviter** : Réglages › Agenda, carte « Autorisations »,
  comme celle de Classic. Pour chacun des deux : tout le monde, y compris sans compte ; les
  utilisateurs de ce serveur ; ceux de mon domaine (disponibilités seulement) ; personne ; ou
  seulement des personnes et des listes de ce serveur, nommées, cent au plus. Tout autre choix que
  « tout le monde » refuse aussi, explicitement, l'accès sans compte ; « Personne » refuse tous les
  comptes et l'accès sans compte. Le front accorde d'abord, puis retire : le compte n'est à aucun
  moment plus ouvert qu'avant ou après. Si l'enregistrement s'arrête en route, la carte relit ce
  que le serveur garde, le montre et ne dit pas « enregistré ». Une adresse qui n'est ni un compte
  ni une liste du serveur est refusée. Si le serveur garde pour un même type un accord et un refus
  (accord à A, refus à B), la carte retient l'accord : « Seulement ces personnes », A seul dans la
  liste. Les autorisations posées par l'administrateur pour d'autres bénéficiaires (invités
  externes, clés…) restent telles quelles, et la carte dit qu'elles s'appliquent aussi. Elle dit enfin qu'un agenda partagé avec l'accès au libre/occupé montre aussi
  les heures occupées. *Essai réel* : T81, à venir (dc4cb01, 584c86f). *À la main* : chaque choix, relu dans Classic
  (Préférences › Agenda), et les disponibilités vues depuis un autre compte dans le planificateur.
- **Agendas hors du libre/occupé** : Réglages › Agenda, carte « Heures occupées », une case par
  agenda du compte, comme « Exclure du libre/occupé » dans les propriétés d'un agenda de Classic.
  Les événements d'un agenda décoché ne comptent plus dans les heures occupées, pour personne ; la
  carte le dit, à côté de « Qui peut voir mes heures occupées et libres ». Seul ce qui change
  s'écrit. *Essai réel* : T84, à venir (9bbd734). *À la main* : un agenda décoché ici, vu coché « Exclure du
  libre/occupé » dans Classic, puis le planificateur d'un autre compte.
- **Invitations** : Réglages › Agenda, carte « Invitations », les trois réglages de Classic. Les
  invitations reçues s'ajoutent d'elles-mêmes à l'agenda, comme provisoires, ou non ; un refus
  part, ou non, aux personnes qui ne peuvent pas inviter, et la carte dit à qui il peut partir,
  selon ce que l'administrateur a choisi (ce serveur, votre domaine, ou tout expéditeur) : le front
  ne l'écrit pas. Chaque invitation peut aussi partir à d'autres adresses, avec ce qu'elle
  contient, comme la carte le dit ; les adresses hors de votre domaine suivent le transfert du
  courrier : refusées quand il est coupé, celles posées avant restent, dites, jusqu'à ce qu'on
  les retire. Est de votre domaine ce qui est dans celui du compte ou d'un de ses alias : sur un
  serveur à plusieurs domaines, un domaine frère compte comme extérieur quand le transfert est
  coupé. *Essai réel* : T83, à venir (0fe82fd). *À la main* : chaque case relue dans Classic, et une
  invitation reçue avec l'ajout coupé.
- **Planificateur** : « Vérifier les disponibilités » montre la journée de l'événement par
  demi-heures, une ligne pour vous et pour chaque participant, salle et équipement, avec l'état
  de chacun sur le créneau. La ligne « Tous » compte les participants obligatoires, les ressources
  et vous ; un clic sur une de ses demi-heures y place l'événement, sa durée gardée. Les flèches
  changent de jour. Dessous, « Libres pour tous » propose les cinq prochains créneaux libres, aux
  heures de travail du compte et à partir de maintenant ; un clic y place l'événement. Un
  participant facultatif est montré sans être compté, de même que celui dont l'agenda ne se lit
  pas, et le planificateur le dit. Modifié, un événement ne se compte pas lui-même. Comme le
  planificateur et les suggestions de Classic. *Essai réel* : T49. *À la main* : la grille sur
  téléphone (défilement de côté) et au clavier.
- **Partage public** : « Rendre public… » dans le dialogue de partage d'un agenda ou d'un dossier de
  fichiers, comme le « Public » de Classic : en lecture seule, sans mot de passe, à l'adresse du
  dossier. Une confirmation dit d'abord ce que cela ouvre, et nomme les sous-dossiers qui le
  deviennent aussi, sauf ceux qui ont leurs propres partages. Ensuite, le dialogue donne ses
  adresses : pour un agenda, le fichier iCalendar, la page et, en https, l'abonnement (`webcals:`).
  L'accès « Public » se retire comme les autres, par l'identifiant du public que Classic envoie
  (celui de « tous les utilisateurs authentifiés » de même). Tout retrait, du dialogue comme de
  Réglages › Partages, relit ensuite les accès du dossier : un accès encore là est dit, jamais
  annoncé retiré. Une fin posée par la classe de service est
  affichée, dans le dialogue et dans Réglages › Partages. Le front refuse le partage public d'un
  dossier de courrier, de contacts ou de tâches, et refuse tout partage public quand
  `zimbraPublicSharingEnabled` est faux ou ne se lit pas. De même, il n'invite pas d'adresse
  extérieure quand `zimbraExternalSharingEnabled` est faux ou ne se lit pas. Sous Fichiers, chaque
  niveau de dossier a sa profondeur, et la confirmation nomme tous les dessous. *Essai réel* : T48
  (T48g pour Fichiers).
  *À la main* : l'adresse `webcals:` ouverte dans une application d'agenda, et la page publique
  d'un agenda qui a un rendez-vous privé.
- **Dupliquer un rendez-vous** : « Dupliquer » sur la fiche ouvre un nouvel événement rempli
  comme celui-ci : titre, lieu, heures, répétition, participants, salles, description et pièces
  jointes. Rien n'est écrit avant « Enregistrer ». Pour une invitation reçue, l'organisateur prend
  la place du compte parmi les participants, comme le « Dupliquer » de Classic. *Essai réel* : T45.
  *À la main* : la copie d'une série, et celle d'un rendez-vous d'un agenda partagé en lecture
  seule, qui va dans le premier agenda où l'on peut écrire.
- **Répondre avec un mot, ou sans prévenir** : sous les boutons d'une invitation, dans le mail
  comme dans l'agenda, « Ajouter un mot, ou ne pas prévenir ». Le mot part à l'organisateur avec la
  réponse, sous l'objet « Accepté : … », « À confirmer : … » ou « Refusé : … » ; « Ne pas prévenir
  l'organisateur » enregistre la réponse sans rien lui envoyer. Comme les menus de Classic
  (« Modifier la réponse », « Ne pas notifier l'organisateur »). *Essai réel* : T44. *À la main* :
  la réponse reçue par l'organisateur, lue dans Classic.
- **Participants facultatifs** : « Participants facultatifs », sous les participants, comme le
  « Facultatif » de Classic ; ils partent en rôle OPT, et la fiche les dit « facultatif ».
  Une adresse dans les deux listes reste obligatoire. Modifier un rendez-vous garde les rôles, là
  où le front récrivait tous les participants en obligatoires. *Essai réel* : T43. *À la main* :
  l'invitation reçue par un facultatif, vue dans Classic.
- **Rappels à l'écran** : un encadré, « Plus tard », « Ignorer », partagés avec Classic. *Essai
  réel* : T9. *À la main* : l'encadré sur téléphone, et pendant la rédaction.
- **Semaine de travail, premier jour, heures de travail** : Réglages › Agenda. *Essai réel* :
  T17. *À la main* : le grisé hors des heures de travail, et la vue sur téléphone.
- **Nouveaux événements et affichage** : Réglages › Agenda, comme dans Classic : le rappel par
  défaut, « Au moment de l'événement » compris, la durée, l'agenda où ils vont, les invitations
  refusées montrées ou cachées, les numéros de semaine dans le petit calendrier et le mois. *Essai
  réel* : T31. *À la main* : un nouvel événement, par le bouton et par un clic dans la grille ; le
  rappel « Au moment de l'événement » vu dans Classic ; une invitation refusée qui quitte la grille
  ; les numéros de semaine sur téléphone.
- **Écrire depuis un rendez-vous** : sa fiche offre « Écrire à l'organisateur » et « Écrire aux
  participants ». *Essai réel* : T25. *À la main* : depuis une date d'une série, et
  la fiche qui se ferme quand la rédaction s'ouvre.
- **Transférer une invitation** : « Transférer » sur la fiche, la série ou une seule date, avec un
  mot. Une seule date part comme dans Classic (`exceptId`) : le destinataire reçoit l'invitation
  de cette date, sans la série. *Essai réel* : T26, T114 pour une seule date. *Essai navigateur* :
  `essais/navigateur/transferer-date.json`. *À la main* : l'autocomplétion des adresses, et
  l'invitation telle que le nouveau destinataire la reçoit, son mot au-dessus de la description.
- **Pièces jointes d'un rendez-vous** : « Joindre un fichier » dans son formulaire, ses pièces sur
  sa fiche, et celles du mail quand il est fait depuis un mail. *Essai réel* : T27. *À la main* :
  « Joindre un fichier », qui ouvre le choix d'un fichier, un gros fichier (le bouton Enregistrer
  attend la fin de l'envoi), et la pièce vue par l'invité dans Classic.
- **Imprimer l'agenda** : le bouton de la barre ouvre l'aperçu de la vue, avec les options du
  dialogue de Classic : vue (jour, semaine, mois, liste), période, heures, jours travaillés
  seulement, une semaine ou un jour par page, petit calendrier, agendas. *Essai réel* : T33. *À la
  main* : l'aperçu avant impression du navigateur, en portrait et en paysage, les sauts de page, et
  un mois chargé.
- **S'abonner à un agenda externe** : l'icône de lien de la colonne des agendas ouvre un formulaire
  pour une adresse iCalendar (https:// ou webcal://) ; le serveur en lit les événements, puis les
  relit de lui-même, et « Relire depuis son adresse » le fait tout de suite. *Essai réel* : T37.
  *À la main* : un vrai agenda publié (jours fériés, équipe), son
  rafraîchissement le lendemain, et l'agenda vu dans Classic.
- **Salles et équipement** : le formulaire d'un événement cherche une salle (nom, capacité
  minimale, site, bâtiment, étage) ou un équipement dans l'annuaire, dit s'il est libre au créneau,
  et l'ajoute ; à l'enregistrement, une ressource occupée à l'une des dates (quatre périodes d'une
  série, comme Classic) est dite, et gardée seulement sur confirmation si la classe de service le
  permet. La ressource répond d'elle-même, et sa fiche dit sa réponse. *Essai réel* : T39. *À la
  main* : la recherche sur téléphone, Entrée dans un champ de recherche, la salle vue dans Classic
  (comme salle, pas comme équipement), une salle qui demande l'accord d'un responsable, et
  « Enregistrer quand même » quand la vérification n'aboutit pas (une ressource neuve sur un
  serveur lent).
- **Export et import iCalendar** : dans les actions d'un agenda. *Essai réel* : T23. *À la main* :
  « Importer un fichier .ics… », qui ouvre le choix d'un fichier, et « Exporter (.ics) », qui en
  télécharge un.
- **Étiquettes sur les rendez-vous** : comme sur une fiche de contact ou une tâche. La fiche d'un
  rendez-vous montre ses étiquettes sous l'horaire, avec leur × et « Étiquette », et revient
  dans sa fenêtre telle qu'elle était ouverte, à la même date. Une étiquette se pose sur toute la
  série, même depuis une date modifiée. L'invité d'un rendez-vous peut l'étiqueter dans son
  agenda, comme dans Classic ; dans un agenda partagé en lecture seule, elles se lisent sans se
  changer. La vue Liste montre leurs pastilles ; la semaine, le jour et le mois gardent la couleur
  de l'agenda. *Essai réel* : T71, à venir. *À la main* : la palette ouverte par-dessus la fiche,
  une étiquette posée dans Classic sur un rendez-vous et lue ici, puis l'inverse, et une date
  d'une série.

Contacts

- **Plusieurs fiches à la fois** : comme la liste de contacts de Classic, et comme celle du
  courrier, chaque fiche a sa coche ; ⌘-clic (Ctrl-clic hors Mac) en ajoute une ou la retire,
  Maj-clic prend une plage, Maj+↓ et Maj+↑ l'étendent, X coche la fiche surlignée, Échap vide la
  sélection, et la fiche ouverte reste à l'écran. La barre de la sélection écrit à toutes (un
  groupe compte pour ses membres, chaque adresse une fois), imprime la sélection seule, et, dans
  un carnet modifiable, l'étiquette, la déplace ou la met à la corbeille (R et # au clavier).
  Les destinataires partent dans le corps de la demande, jamais dans l'adresse ; une sélection
  agit sur 1 000 fiches au plus. Ni l'annuaire ni la corbeille n'offrent de sélection. *Essai
  réel* : T101. *Essai navigateur* : `essais/navigateur/selection-contacts.json` (sonde WebKit).
  *À la main* : la même chose dans Chrome et Firefox, puis dans un carnet partagé en lecture seule
  (écrire et imprimer seulement).
- **Ajouter des fiches à un groupe** : comme le menu « Groupe » de Classic, la barre de la sélection
  et la fiche ouverte offrent « Ajouter à un groupe » : les groupes des carnets du compte, par nom,
  ou « Nouveau groupe avec la sélection… », dont le nom est demandé. Une fiche entre comme
  référence à elle-même, comme Classic l'ajoute : le groupe suit ses changements ; une fiche d'un
  partage entre par son adresse. Un groupe, une fiche sans adresse ou une adresse déjà là ne
  s'ajoutent pas, et le front le dit s'il ne reste rien. Ni l'annuaire, ni la corbeille, ni un
  carnet partagé, même modifiable, n'offrent leurs groupes : une référence à une fiche de ce compte
  n'y voudrait rien dire. 200 fiches au plus à la fois. *Essai réel* : T102. *Essai navigateur* :
  `essais/navigateur/groupes.json`. *À la main* : le groupe modifié dans Classic, qui montre les
  fiches ajoutées comme les siennes.
- **Les mails d'un contact depuis sa fiche** : comme « Rechercher mails… » de Classic, le bouton
  « Mails » d'une fiche (ou d'une entrée de l'annuaire) offre ses mails reçus, envoyés (À ou Cc,
  comme Classic) ou échangés, sur toutes ses adresses à la fois. *Essai réel* : T103. *Essai
  navigateur* : `essais/navigateur/mails-fiche.json`. *À la main* : une fiche à deux adresses.
- **Imprimer une fiche ou un carnet** : comme `/h/printcontacts` de Classic, la fiche ouverte
  (bouton d'impression, ou ⌘ P) ou tout un carnet (« Imprimer » en tête de liste) s'impriment
  sur une page à part : chaque fiche avec tous ses champs, sa photo, et les membres d'un groupe,
  deux fiches par rangée. La page s'imprime d'elle-même une fois les photos chargées. Un carnet
  s'imprime jusqu'à 1 000 fiches, et la page le dit au-delà ; l'annuaire ne s'imprime pas en entier,
  une de ses fiches oui. *Essai réel* : T97. *À la main* : l'aperçu avant impression d'un carnet de
  quelques dizaines de fiches.
- **Photo du contact** : la fiche montre la photo d'un contact (l'attribut `image` de Classic),
  réduite par le serveur, à la place des initiales. « Ajouter une photo » ou « Changer la
  photo » l'envoie d'un coup, et « Retirer la photo » l'ôte, comme « Ajouter une image » et
  « Supprimer » dans la fiche de Classic. Une photo est une image PNG, JPEG ou GIF, comme dans
  Classic, de 10 Mo au plus, reconnue à ses premiers octets, et non au type que le navigateur
  annonce. Elle ne sort du front que si ses octets le confirment, sous ce type, isolée
  (`sandbox`) : une photo SVG posée ailleurs, que le serveur accepte comme image, n'est pas
  montrée. *Essai réel* : T96. *À la main* : une photo posée dans Classic, vue ici, puis l'inverse.
- **Photos de l'annuaire** : la fiche d'un collègue de l'annuaire montre sa photo (`thumbnailPhoto`,
  donnée par l'annuaire dans l'entrée elle-même, comme Classic la montre), sous la même règle que
  celle d'un contact : PNG, JPEG ou GIF reconnu à ses octets, isolée ; rien pour la changer.
  *Essai réel* : T98.
- **Réglages › Contacts, et l'ajout automatique des destinataires** : une section Contacts, avant
  Agenda comme dans Classic, offre « Ajouter les nouveaux contacts dans « Contacts émis » »
  (`zimbraPrefAutoAddAddressEnabled`, décochée par défaut). Le serveur ajoute lui-même, à l'envoi,
  chaque nouvelle adresse à ce carnet ; la case est lue chez lui à chaque ouverture, et vaut aussi
  pour Classic. *Essai réel* : T93. *À la main* : la case cochée dans Classic, puis vue ici, et
  l'inverse.
- **Saisie automatique sur l'annuaire et les carnets partagés** : sous l'ajout automatique,
  Réglages › Contacts offre, dans l'ordre de Classic, « Inclure des adresses de l'annuaire »
  (`zimbraPrefGalAutoCompleteEnabled`) et « Inclure l'adresse des contacts partagés »
  (`zimbraPrefSharedAddrBookAutoCompleteEnabled`). Comme dans Classic, la première n'apparaît que
  si la classe de service donne l'annuaire et sa saisie automatique
  (`zimbraFeatureGalEnabled`, `zimbraFeatureGalAutoCompleteEnabled`), la seconde que si elle permet
  le partage (`zimbraFeatureSharingEnabled`) ; une case absente n'est jamais écrite, et le serveur
  garde sa valeur. Les cases sont lues chez le serveur à chaque ouverture, avec ce que la classe de
  service offre, et valent aussi pour Classic. C'est le serveur qui complète selon elles : le front
  ne lui impose ni l'annuaire ni les dossiers. *Essai réel* : T94. *À la main* : l'annuaire
  décoché, un collègue absent du carnet n'est plus proposé à la saisie d'un destinataire, puis
  l'inverse ; un carnet partagé avec le compte, proposé seulement la seconde case cochée.
- **Fiche complète** : comme celle de Classic, une fiche porte plusieurs adresses e-mail,
  numéros (mobile, bureau, fax, domicile, standard, assistant…), adresses postales (domicile,
  travail, autre), sites, dates (anniversaire, fête, avec ou sans l'année) et champs
  personnalisés, chacun de son type, ainsi que la civilité, le deuxième prénom, le suffixe, le nom
  de jeune fille et l'alias. « Ajouter » ajoute une ligne, × la retire. Le serveur les garde sous
  les noms de Classic (`workPhone`, `workPhone2`…). Une liste modifiée est réécrite en entier ; ce
  que le front ne gère pas (photo, messagerie instantanée…) n'est jamais écrit. *Essai réel* : T42.
  *À la main* : une fiche faite dans Classic, ouverte et modifiée ici, puis relue dans Classic ; la
  fiche sur téléphone.
- **Contacts en CSV** : « Exporter » propose vCard et les formats CSV du serveur, comme Classic
  (Contacts du compte, Outlook, Thunderbird, Yahoo!, Windows Live) ; « Importer » prend un .vcf ou
  un .csv, dont le serveur devine le format. *Essai réel* : T32. *À la main* : un
  export Outlook ouvert dans Excel ou LibreOffice, un fichier exporté de Gmail ou d'Outlook importé
  tel quel, et « Importer », qui ouvre le choix d'un fichier.

- **Listes de distribution** : dans la colonne des contacts, les listes dont le compte est
  propriétaire ou membre, leurs membres, l'abonnement et le désabonnement selon leurs règles, et
  pour un propriétaire l'ajout et le retrait de membres. *Essai réel* : T36. *À la
  main* : une liste qui demande l'accord d'un propriétaire, et la demande vue par lui dans Classic.
- **Étiquettes sur les contacts** : comme dans Classic, une fiche porte les étiquettes du compte,
  les mêmes que celles du courrier. La fiche les montre sous le nom, chacune avec son ×, et
  « Étiquette » ou la touche L ouvre la palette : une étiquette posée s'y retire, un nom inconnu
  crée l'étiquette puis la pose. La liste du carnet montre leurs pastilles. Modifier la fiche ne
  touche pas à ses étiquettes. Dans la corbeille et dans un carnet en lecture seule, elles se
  lisent sans se changer ; l'annuaire n'en a pas. *Essai réel* : T69, à venir. *À la main* : la
  palette au clavier, une étiquette posée dans Classic et lue ici, puis l'inverse, et la pastille
  de la liste qui suit sans recharger la page.

Fichiers

- **Extraire un fichier, l'enregistrer, annuler l'extraction** : les trois gestes du verrou de
  Classic dans le porte-documents, que l'édition libre offre (ItemAction `lock` et `unlock`).
  « Extraire » réserve le fichier au compte, puis le télécharge. Extrait, sa fiche offre
  « Enregistrer le fichier » : le dialogue de la nouvelle version, avec sa note, puis le fichier
  est libéré. Elle offre aussi « Annuler l'extraction », qui le libère sans nouvelle version. La
  fiche et la liste disent « Extrait par » et l'adresse de celui qui le tient. Extrait par un
  autre, le fichier ne s'extrait pas, ne s'enregistre pas et ne se libère pas ici. Si le serveur
  garde le verrou après l'enregistrement, la version reste et le front le dit. Ces gestes
  remplacent « Réserver » et « Libérer », qui faisaient la même chose sans télécharger ni
  enregistrer. La barre de la sélection offre aussi « Extraire » et « Annuler l'extraction »,
  comme Classic sur plusieurs fichiers : sans téléchargement, et seulement pour les fichiers qui
  doivent changer. Si l'un d'eux est extrait par un autre compte, le front refuse toute la
  sélection, en nommant ce fichier, avant le moindre changement. Une nouvelle version ou
  « Enregistrer le fichier » demandés malgré tout sur un fichier extrait par un autre sont refusés
  de même, avant tout envoi. *Essai local* : `TestFileHeldElsewhere`. *Essai réel* : T111, T107e
  et T107g pour la sélection, T107h pour la version. *Essai navigateur* :
  `essais/navigateur/extraire-fichier.json`, `essais/navigateur/extraire-plusieurs.json`.
  *À la main* : un fichier extrait dans Classic, vu ici par un autre compte qui le partage.
- **Envoyer le lien d'un fichier** : l'icône de lien de sa fiche ouvre un message avec son nom en
  objet et son adresse sur le serveur, sans le joindre, comme « Envoyer le lien » de Classic.
  *Essai réel* : T35. *À la main* : le lien ouvert par un destinataire qui a le
  droit de lire le dossier, puis par un autre, et un fichier d'un dossier partagé avec vous.
- **Étiquettes sur les fichiers** : comme sur une fiche de contact. Un fichier porte les étiquettes
  du compte, montrées sous son nom, avec « Étiquette » ou la touche L, et leurs pastilles dans la
  liste. Une nouvelle version ne les change pas. Dans la corbeille
  et dans un dossier partagé en lecture, elles se lisent sans se changer ; le front refuse alors
  le geste avant le serveur, comme pour un rendez-vous. *Essai réel* : T72, à venir. *À la main* :
  une étiquette posée dans Classic sur un fichier, lue ici, puis l'inverse.
- **Plusieurs fichiers à la fois, au-delà du zip** : la case de chaque fichier devient celle du
  courrier, des contacts et des tâches : ⌘-clic, Maj-clic, Maj+flèches, X et Échap, la fiche
  ouverte reste à l'écran, la case prend la place du badge du type. La barre de la sélection
  garde le zip, et ajoute étiqueter, déplacer et mettre à la corbeille (#), selon ce que le
  dossier permet ; dans la corbeille, le zip seulement. Glisser une ligne cochée vers un dossier
  emporte toute la sélection. Les fichiers partent par l'adresse d'action d'un fichier, séparés
  par des virgules, 200 au plus ; restaurer, supprimer définitivement, réserver et les versions
  restent un à un. Déplacer, un fichier ou plusieurs, ne va que là où la palette le propose : un
  dossier de fichiers du compte ou d'un partage où l'on peut ajouter, hors de la corbeille ; le
  front refuse le reste avant le serveur, comme pour les tâches. *Essai réel* : T107. *Essai
  navigateur* : `essais/navigateur/selection-fichiers.json`. *À la main* : glisser trois fichiers cochés vers
  un sous-dossier.
- **Plusieurs fichiers en un zip** : comme la sélection du porte-documents de Classic, chaque
  fichier de la liste a sa case ; cochés, une barre dit combien et propose « Télécharger en zip ».
  L'archive porte le nom du dossier, chaque fichier sous son nom (« rapport (2).pdf » pour un nom
  déjà pris), à sa dernière version et à sa date. Le front l'écrit lui-même, comme celle des
  pièces jointes d'un message : chaque fichier est lu avec les droits du compte, tous avant le
  premier octet, et 200 au plus. Un clic sur une ligne ouvre toujours sa fiche. *Essai réel* :
  T88, à venir. *Essai local* : `TestFilesArchive`. *À la main* : trois fichiers cochés, dont un
  d'un dossier partagé, puis l'archive ouverte.
- **Supprimer une version** : dans les versions d'un fichier, chaque version d'avant a son
  bouton de corbeille, comme « Supprimer » dans Classic (PurgeRevision) : un second clic confirme,
  et la version part seule, sans les plus anciennes. La dernière n'en a pas : c'est le fichier
  lui-même, qui se met à la corbeille ; le front la refuse en mots. *Essai réel* : T89, à venir.
  *Essai local* : `TestGesturesOnFile`. *À la main* : une version supprimée dans Classic, puis ici,
  et dans un dossier partagé en lecture seule, où le bouton n'est pas offert.
- **Note de version** : « Nouvelle version », le fichier choisi, ouvre un dialogue pour une note
  facultative, comme les « Notes » du dialogue d'envoi de Classic (la description de la version).
  Elle part dans un en-tête, jamais dans l'adresse (voir Sécurité).
  Elle s'affiche sous sa version, et sur la fiche pour la dernière. Ses lignes sont gardées, les
  autres caractères de contrôle retirés ; 500 caractères au plus, au-delà le front la refuse avant
  d'envoyer quoi que ce soit. « Annuler » n'envoie rien. *Essai réel* : T90, à venir. *Essai
  local* : `TestUploadFile`, `TestVersionNote` ; vu dans WebKit. *À la main* : une note écrite ici, lue
  dans Classic, et l'inverse.
- **Édition à plusieurs dans Document Server : la session garde sa clé** : quand Document Server
  enregistre un document encore ouvert (sauvegarde forcée, statut 6 : le bouton « Enregistrer » ou
  sa minuterie), la version enregistrée ne change plus la clé du document tant que la session dure.
  Qui l'ouvre alors rejoint les autres éditeurs, au lieu d'ouvrir une seconde session que le
  dernier enregistrement aurait écrasée. Le front note la session sur le fichier (métadonnées de
  l'élément, section `zwc:zcsng-office` : la version de départ, la version forcée et son sceau), et
  efface la note quand la session se ferme (statut 2, ou 4 sans changement). Le sceau est un MAC
  sous la clé du front (`-office-cle`) : une note écrite par un autre que lui, qui que ce soit qui
  peut écrire sur le fichier, ne change aucune clé et ne fait rien retirer. Une version déposée autrement
  garde sa propre clé. Chaque enregistrement contient tout le document : une fois le suivant gardé
  (un autre statut 6, ou le statut 2 de la fermeture), la version forcée d'avant est retirée
  (PurgeRevision), si elle est encore la dernière avant lui. Une session ne laisse que sa version
  finale, à côté de celle d'où elle est partie ; un enregistrement qui échoue ne retire rien. Ce qui suit l'enregistrement (la note, le retrait) ne fait jamais
  échouer le rappel : rien ne se perd, et Document Server ne renvoie pas la version. *Essai réel* :
  T87, à venir (la note et PurgeRevision sur le serveur, la clé avec Document Server). *Essai
  local* : `TestOfficeSessionKeepsItsKey` (deux onglets, deux statuts 6 puis un statut 2 : la
  version d'origine et la finale à la fin, rien de perdu), `TestOfficeSessionAndAnotherVersion`,
  `TestOfficeSessionForgedNote`, `TestOfficeSessionClosed`, `TestOfficeSessionFailures`. *À la main* : avec la sauvegarde forcée
  allumée, un document ouvert dans deux navigateurs, « Enregistrer » dans l'un, puis ouvert dans un
  troisième : les trois éditent ensemble.

Tâches

- **Plusieurs tâches à la fois** : comme la liste des tâches de Classic, et sur le mécanisme des
  contacts : une coche sur chaque tâche, avant le rond qui la termine ; ⌘-clic, Maj-clic,
  Maj+flèches, X et Échap comme dans le courrier, la tâche ouverte reste à l'écran. La barre de
  la sélection termine, imprime la sélection seule (`imprimer?t=…`), étiquette, déplace vers une
  autre liste et met à la corbeille (#), selon ce que la liste permet : un partage en lecture
  imprime seulement, un partage sans droit de suppression ne déplace ni ne supprime. Les tâches
  partent par l'adresse d'action d'une tâche, séparées par des virgules, 200 au plus (chacune
  terminée est relue puis réécrite) ; ni la corbeille ni une liste qui s'y trouve n'offrent de
  sélection. *Essai réel* : T106. *Essai navigateur* : `essais/navigateur/selection-taches.json`.
  *À la main* : terminer trois tâches dont une répétée, qui passe à l'échéance suivante.
- **Tri des tâches** : un menu en tête de liste, comme celui du courrier : échéance (la plus
  proche ou la plus lointaine d'abord), priorité, état, avancement, objet. Ce sont les colonnes de
  Classic, sauf pièce jointe et suivi, que la liste du front ne montre pas. Triée par priorité
  ou par état, la liste vient en groupes. Le choix est gardé pour chaque liste dans la préférence
  de Classic (`zimbraPrefSortOrder`) : un tri choisi dans l'un se retrouve dans l'autre. *Essai
  réel* : T46. *À la main* : un tri choisi dans Classic par un clic sur une colonne, retrouvé dans
  le front, et l'inverse.
- **Rappel d'une tâche** : un jour et une heure dans son formulaire ; à son heure, le rappel vient
  dans l'encadré des rappels, avec « Plus tard » et « Ignorer ». *Essai réel* : T28. *À la main* :
  le rappel posé dans le front, vu dans Classic, et l'inverse ; une tâche terminée, qui n'en a
  plus.
- **Étiquettes sur les tâches** : comme sur une fiche de contact. Une tâche porte les étiquettes
  du compte, montrées sous son titre, avec « Étiquette » ou la touche L pour en poser, et leurs
  pastilles dans la liste. Une tâche répétée les porte sur toute la série. Les modifier, la
  terminer ou la rouvrir ne les change pas. Dans la corbeille, elles se lisent sans se changer.
  *Essai réel* : T70, à venir. *À la main* : une étiquette posée dans Classic sur une tâche,
  lue ici, puis l'inverse ; une tâche répétée terminée une fois.
- **Imprimer une tâche ou une liste** : comme `/h/printtasks` de Classic, la tâche ouverte (bouton
  d'impression, ou ⌘ P) ou ce que montre la liste (« Imprimer » à côté des filtres : à faire,
  terminées ou toutes) s'impriment sur une page à part. Chaque tâche y figure avec sa liste et son
  avancement, son lieu, sa priorité, son statut, ses dates en toutes lettres (« demain » ne veut
  rien dire sur papier), puis ses notes et le nom de ses pièces jointes. Une liste s'imprime
  jusqu'à 200 tâches, chacune lue en entier. *Essai réel* : T97.
- **Pièces jointes d'une tâche** : comme pour un rendez-vous, « Joindre un fichier » dans son
  formulaire, chaque pièce cochée, à décocher pour la retirer ; sa fiche liste les pièces, qui
  s'ouvrent dans un nouvel onglet. Faite depuis un mail (« Créer une tâche »), la tâche emporte
  les pièces du mail, cochées, comme dans Classic. La terminer ou la rouvrir depuis la liste
  garde ses pièces. *Essai réel* : T80, à venir (18fea36). *À la main* : « Joindre un fichier » dans le
  formulaire d'une tâche, un gros fichier (le bouton Enregistrer attend la fin de l'envoi), et les
  pièces vues dans Classic, puis une pièce jointe dans Classic, lue ici.

Réglages

- **Appliquer un filtre aux mails déjà reçus, confirmé et par lots** : Réglages › Filtres,
  « Appliquer » sur un filtre, comme « Appliquer le filtre » de Classic. Le choix ne propose que les
  dossiers du compte qui contiennent des mails, chacun avec son nombre ; jamais un partage, comme
  Classic, ni ce qui est rangé dans la corbeille. Une confirmation nomme ensuite le dossier et son
  nombre de mails. Elle prévient quand le filtre supprime : sur un mail déjà reçu, la suppression
  est définitive, sans passer par la corbeille. Elle dit aussi que le transfert, la réponse
  automatique, la notification et le rejet ne valent que pour un mail qui arrive. Le filtre passe
  ensuite par lots de 100 mails, du plus récent au plus ancien, avec une barre ; « Arrêter »
  s'arrête à la fin du lot en cours. Le front n'envoie à Zimbra que les numéros d'un lot, jamais
  la requête du dossier entier ; le lot suivant repart après le dernier mail vu, même quand le
  filtre a rangé ailleurs ceux du lot. Aucune requête ne dépasse `zimbraFilterBatchSize` du compte
  (10 000 par défaut ; un lot plus petit que 100 si la limite l'est), mais la course va jusqu'au
  bout du dossier, comme dans Classic. Au-delà de cette limite, la confirmation dit en combien de
  lots, et la page estime la durée restante après les trois premiers. Sans script, chaque lot
  est une page avec « Continuer ».
  *Essai réel* : T105. *Essai navigateur* : `essais/navigateur/appliquer-filtre.json`. *À la
  main* : un filtre qui range, appliqué à un dossier de quelques centaines de mails, et
  « Arrêter » au milieu.
- **Fuseau horaire** : Réglages › Général, la liste de Classic, plus Paris et l'outre-mer. *Essai
  réel* : T29. *À la main* : « Prendre celui de cet appareil », depuis un
  navigateur dans un autre fuseau que le compte, et le fuseau vu dans Classic après le changement.
- **Dossiers à explorer** : après le fuseau, comme dans Classic, Réglages › Général offre
  « Rechercher » › « Dossiers à explorer » :
  - « Inclure le dossier Indésirables dans les recherches » (`zimbraPrefIncludeSpamInSearch`), si
    la classe de service a l'antispam ;
  - « Inclure le dossier Corbeille dans les recherches » (`zimbraPrefIncludeTrashInSearch`) ;
  - « Inclure les éléments partagés dans les recherches » (`zimbraPrefIncludeSharedItemsInSearch`),
    si elle permet le partage.

  Décochées par défaut, lues chez le serveur à chaque ouverture, et valables aussi pour Classic ;
  une case absente n'est jamais écrite. Elles valent pour une recherche dans tout le compte (liste
  de recherche, palette), pas pour la liste d'un dossier. Le serveur applique lui-même les deux
  premières. Pour la troisième, le front ajoute à la recherche, comme Classic, chaque dossier de
  courrier des partages ajoutés à la liste, et ceux du compte (`inid:… OR is:local`). Il garde
  cette liste une minute par session et l'oublie quand il ajoute un partage ou change le réglage ;
  un partage retiré entre-temps relance la recherche une fois. *Essai réel* : T95. *À la main* :
  un message de la corbeille trouvé par la palette une fois la case cochée, puis l'inverse ; un
  message d'un dossier partagé trouvé seulement la troisième case cochée.
- **Dates des mails dans le fuseau du compte** : la liste, la lecture, l'impression, la citation
  d'une réponse, les fichiers, l'envoi programmé et les dates de la réponse automatique. *Essai
  réel* : T30. *À la main* : un compte dans un
  autre fuseau que le serveur du front, « Hier » autour de minuit, et l'envoi programmé « Demain
  matin ».
- **Réponse automatique** : un message pour l'extérieur, l'agenda bloqué pendant l'absence, et la
  fin à 23:59:59 du dernier jour ; sans « Toute la journée », comme dans Classic, elle commence et
  s'arrête aux heures données, dans le fuseau du compte, et le rendez-vous qui bloque l'agenda les
  suit (essai réel T67, à venir). À la connexion, une réponse en cours se rappelle une fois, en
  bandeau au-dessus de la liste, comme l'« Alerte d'absence » de Classic : la désactiver, ne plus
  le rappeler, ou fermer ; la carte a une case pour remettre le rappel. Quand la classe de service
  ne l'offre plus, le bandeau vient quand même et ne propose que de l'arrêter (essai réel T68, à
  venir). Le front ne l'offre, et ne l'enregistre, que si la classe de
  service l'offre (`zimbraFeatureOutOfOfficeReplyEnabled`), lue à chaque enregistrement : fausse
  ou illisible, rien n'est écrit. Encore réglée quand la classe de service ne l'offre plus, au
  domaine ou à l'extérieur, la carte dit qu'elle part encore et ne propose que de l'arrêter.
  *Essai réel* : T15, et T65 pour l'arrêt seul, à venir. *À la main* : le formulaire, et le
  rendez-vous d'absence vu dans Classic.
- **Bloqués et autorisés** : les Options Spam de Classic. *Essai réel* : T19. *À la main* : un mail
  d'un expéditeur bloqué, qui doit arriver en indésirables.
- **Partagés par moi** : Réglages › Partages liste ce que le compte partage, avec qui, avec quels
  droits, et offre Modifier (les droits), Renvoyer et Retirer, avec un message qui prévient la
  personne, comme Classic. *Essai réel* : T34. *À la main* : les messages de
  modification et de retrait reçus par l'autre compte, et la page sur téléphone.
- **Refuser un partage reçu** : l'avis d'un nouveau partage offre « Refuser… » à côté de
  « Ajouter à ma liste », comme Classic. Le propriétaire reçoit le message de refus de Classic,
  avec une note facultative, ou rien si l'on coche « Ne pas envoyer de mail à propos de ce
  partage ». L'avis part à la corbeille. Le partage reste accordé : c'est au propriétaire de le
  retirer, et la carte le dit. Un partage déjà dans la liste ne se refuse plus. *Essai réel* :
  T91. *Essai navigateur* : `essais/navigateur/refus-partage.json`, vu dans WebKit. *À la main* :
  le volet « Refuser… » au clavier et sur téléphone, et le message reçu par le propriétaire, lu
  dans Classic.
- **Un mot dans l'avis d'un nouveau partage, ou pas d'avis** : le dialogue de partage offre « Un
  mot dans l'avis », facultatif, que le serveur ajoute à son message, comme « Ajouter une note au
  mail standard » de Classic. Le mot part aussi avec l'invitation d'une adresse extérieure. Il
  compte 2000 caractères au plus : au-delà, rien n'est ouvert. « Ne pas envoyer de mail à propos de
  ce partage » donne l'accès sans prévenir, et grise le mot ; une adresse extérieure reçoit son
  invitation quand même, sans laquelle elle n'entrerait pas. Un refus garde le mot et la case dans
  le dialogue. Si l'avis ne part pas, l'accès reste donné, et le dialogue le dit.
  *Essai réel* : T92. *Essai navigateur* : `essais/navigateur/partage-mot.json`, vu dans WebKit.
  *À la main* : le mot dans le message reçu, lu dans Classic, et le dialogue sur téléphone.
- **Importer/Exporter** : Réglages › Importer/Exporter, l'archive .tgz du compte de Classic.
  L'export prend tout le compte ou un dossier, et sous « Paramètres avancés » les types de
  données, une période, une recherche, sans les métadonnées. L'import prend une archive, une
  destination et le sort des doublons (Ignorer, Modifier, Remplacer, Réinitialiser, cette
  dernière confirmée), et dit les avertissements du serveur. *Essai réel* : T38. *À la main* :
  « Exporter », qui télécharge l'archive ; un gros compte, exporté puis réimporté ; une archive
  de Classic importée ici ; la classe de service qui limite l'export à quelques jours ; la page
  sur téléphone.
- **Comptes externes** : Réglages › Comptes externes fait relever une boîte POP ou IMAP dans un
  dossier neuf, comme Préférences › Comptes de Classic, en SSL/TLS ou STARTTLS, vers une adresse
  publique et un port standard. « Tester les paramètres » répond dans le formulaire ;
  l'enregistrement teste d'abord, et n'enregistre malgré un échec que sur une case cochée.
  « Relever maintenant » dit où en est la relève. La suppression peut mettre le dossier à la
  corbeille. *Essai réel* : T40, avec le front lancé avec `-comptes-externes-plages` sur l'adresse
  du serveur relevé. *À la main* : un vrai fournisseur et son mot de passe d'application ; un
  compte en clair fait dans Classic, puis passé en STARTTLS ici ; la relève automatique d'une
  classe de service qui en fixe une ; la page sur téléphone.
- **Autres clients de messagerie** : Réglages › Général, l'accès POP et l'accès IMAP du compte,
  comme dans Classic : pour POP, tous les mails ou seulement ceux reçus à partir de maintenant, ce
  que devient un mail qu'un client POP supprime, et les indésirables inclus ou non. POP n'est
  offert, et ses réglages écrits, que si la classe de service l'offre (`zimbraPop3Enabled`), lue à
  chaque enregistrement ; IMAP l'est quand sa préférence existe (`zimbraPrefImapEnabled`), comme
  dans Classic. *Essai réel* : T66, à venir. *À la main* : un client POP et un client IMAP, avant et
  après chaque choix.
- **Transfert automatique** : avec confirmation, avec ou sans copie gardée. Encore réglé quand la
  classe de service ne l'offre plus (`zimbraFeatureMailForwardingEnabled`), la carte montre les
  adresses, dit qu'il part encore et ne propose que de l'arrêter, la copie gardée de nouveau ici.
  Si le serveur garde l'adresse, l'arrêt remet la copie ici et dit que l'adresse sera retirée par
  l'administrateur ; jusqu'ici, il échouait sur un message sans rapport. *Essai réel* : T20, et
  T65 pour l'arrêt seul (T65d en échec sur la 0.3.3, corrigé depuis). *À la main* : la
  confirmation, et l'arrêt du transfert.
- **Délégués** : donner le droit d'envoyer en votre nom ou de votre part. *Essai réel* : T24. *À la
  main* : le délégué envoie depuis son compte, dans les deux modes, et le destinataire voit « de la
  part de » dans le second.

Sécurité

- **Une console sans rapport CSP connu** : WebKit pose de lui-même un style `text-overflow:inherit`
  à l'intérieur de chaque liste déroulante (`<select>`) qu'il construit, le confronte à la
  politique de la page, qui interdit les styles en ligne, et le rapporte comme une violation
  `style-src-attr`. Cela arrive sur toute page qui a une liste, sans script ni feuille de style du
  front. La politique de la page laisse passer ce seul style, par son empreinte
  (`style-src-attr 'unsafe-hashes' 'sha256-…'`), au caractère près. Tout autre style en ligne
  reste refusé, et `'unsafe-inline'` absent. Un navigateur qui ignore `style-src-attr` retombe sur
  `style-src 'self'`. Le front ne touche plus à la copie d'historique d'htmx, qu'on avait d'abord
  soupçonnée. Un vrai rapport CSP saute de nouveau aux yeux. *Essai local* :
  `TestHeadersOfSecurity` (une seule empreinte, deux directives de style). *Essai navigateur* :
  `essais/navigateur/styles-en-ligne.json`, qui dit aussi le jour où WebKit cesse de poser ce
  style, et le retrait de l'empreinte ; vu dans Chrome. *À la main* : la console de Safari
  sur le courrier, puis sur Réglages.
- **Rien de ce que l'utilisateur écrit dans une adresse** : le proxy de Zimbra garde l'adresse de
  chaque requête dans son journal d'accès, avec ses paramètres. Le nom d'un fichier déposé dans
  Fichiers ou joint à un message, et la note d'une nouvelle version, passent désormais dans un
  en-tête (`X-File-Name`, `X-Version-Note`, encodés comme `encodeURIComponent`), jamais dans
  l'adresse ; un en-tête mal encodé est refusé. La fiche d'un nouveau contact ne prend plus
  ni nom ni adresse dans la sienne (« Ajouter aux contacts » les envoie déjà dans le corps). Une
  action sur un message envoie le filtre et la recherche de la liste dans le corps, plus dans son
  adresse. Le nom d'un fichier compte 255 caractères au plus, la limite du serveur, et une note
  démesurée est refusée avant d'être lue.
  *Essai réel* : T90d, à venir (des témoins absents du journal d'accès de nginx). *Essai local* :
  `TestUploadNameInHeader`, `TestUploadFile`, `TestNewContactReadsNothingFromTheAddress`,
  `TestActionListContextInTheBody` ; vu dans WebKit. *À la main* : un dépôt et une pièce jointe aux noms accentués.
- **Rien de ce que l'utilisateur écrit dans le journal du service** : un appel du front qui échoue
  (Zimbra, Document Server, `zcs-ng-convert`, une image distante) nomme son adresse sans sa
  requête, « ?- » à sa place, comme nginx la note : la recherche d'un export et le lien signé de
  Document Server n'y passent plus ; la cause reste (abandon, délai). Les traces de `-mesure`
  font de même. Un test lit les sources : il refuse un appel sortant qui ne passe pas par
  `httpsec.Do`, et un journal qui reçoit une adresse avec sa requête (`r.URL`, `RequestURI`,
  `RawQuery`, `Referer`, l'adresse d'un rappel). *Essai réel* : aucun (il faudrait couper Zimbra
  au milieu d'un export) ; T90d compte, en INFO, le Referer d'une page de recherche dans le
  journal d'accès de nginx. *Essai local* : `TestExportFailureKeepsTheSearchOutOfTheLog`,
  `TestOfficeFailureKeepsTheSignedLinkOutOfTheLog`, `TestDoWithoutQuery`,
  `TestMeasureWithoutQuery`, `TestRuleOverSources`. *À la main* : rien.
- *Piste, pas faite* : `Referrer-Policy: no-referrer` pour tout le webmail, au lieu de
  `same-origin`. Les requêtes du webmail ne porteraient plus l'adresse de la page, requête
  comprise, et le journal du proxy n'aurait plus à la couper. Il faudrait d'abord que le retour
  après un formulaire (`back`, `backFull`) lise `HX-Current-URL` au lieu du Referer, sans perdre
  la vue et la date de l'agenda, ni les formulaires envoyés sans htmx.
- **Une seule page de connexion, Classic au choix** : la page du webmail propose « Comme la
  dernière fois », « Le nouveau webmail » ou « La version classique » (avec `-classique`). Le
  nouveau webmail est celui qu'on ouvre tant qu'on n'a pas choisi ; un choix fait reste au compte,
  d'un appareil à l'autre (métadonnées de la boîte, section `zwc:zcsng` ; `zimbraPrefClientType`
  n'est pas touché). Classic s'ouvre avec la même session, après la connexion entière, second
  facteur compris : le front pose le cookie `ZM_AUTH_TOKEN` que Classic lit (tout le site,
  HttpOnly, SameSite=Lax, Secure en HTTPS, le temps de la session du navigateur), jamais un jeton
  dans une adresse. Le webmail a un lien « Version classique », qui garde ce choix ; sa
  déconnexion reprend le cookie de Classic, et la session se ferme des deux côtés. Pour que la
  page de connexion de Classic ne se montre plus, et que sa déconnexion mène ici,
  `zimbraWebClientLoginURL` et `zimbraWebClientLogoutURL` valent `/ng/` : l'installeur les pose
  quand le webmail est installé. *Essai réel* : T85, à venir. *À la main* : la connexion
  « Version classique », puis un lien profond de Classic, sa déconnexion, et le retour par « Le
  nouveau webmail ».
- **Session scellée** : le cookie de session est scellé par le front (AES-256-GCM, un octet de
  version, un nonce tiré, le nom du cookie en données associées), avec son échéance : celle que
  le jeton de Zimbra porte, ou 2 jours. `require` ouvre le sceau avant toute route ; un cookie que
  le front n'a pas fait, fait pour un autre cookie, sous une autre clé ou échu, renvoie à la
  connexion, et rien de la requête n'est lu. `-cle-session` donne deux clés au plus, la courante
  et la précédente ; `-creer-cle-session` en tire une. Un sceau dont le jeton est mort côté
  Zimbra s'arrête au premier refus de Zimbra : le fuseau horaire (`Zone`) le dit au lieu de
  rendre celui du serveur. Au déploiement, chacun se reconnecte une fois. *Essai réel* : à faire,
  une connexion, un redémarrage du front avec le même fichier de clés, puis la boîte sans
  reconnexion. *À la main* : la connexion, la déconnexion, puis le retour arrière du navigateur,
  qui mène à la connexion.
- **Bornes** : le corps de chaque requête est borné à sa route (64 Ko par défaut, 1 Mo pour un
  événement, une tâche, un contact ou un réglage, 32 Mo pour la rédaction et les imports de
  carnets et d'agendas) ; au-delà, 413 et un message. Une recherche ou un filtre tient en
  2 000 caractères, un événement en 500 participants, facultatifs compris : au-delà, 400 et un
  message. Les « - » en tête d'un mot de recherche se comptent au lieu de s'empiler. Les
  participants, les membres d'un groupe et les images de la rédaction se dédoublonnent par table,
  et le corps de la rédaction se relit une fois quel que soit le nombre de ses images. La
  recherche de la citation et des signatures se fait en un parcours, dans un budget de 200 000
  nœuds, et s'arrête quand le lecteur part : au-delà, le message s'affiche sans repli. *Essai
  réel* : aucun ; les essais de `internal/web`, `internal/zimbra` et `internal/httpsec`, chacun
  en échec sans le correctif, et leurs mutations. *À la main* : une conversation longue s'ouvre
  et replie sa citation comme avant ; un événement à quelques dizaines de participants
  s'enregistre.
- **Changer son mot de passe** : en session, et à la connexion quand il a expiré. *Essai réel* :
  T4 à T6. *À la main* : le générateur de mots de passe de Safari, et l'autre navigateur, qui doit
  se reconnecter.
- **Limiteur de connexion** : sa table pleine ne se vide plus ; il retire d'abord les comptes
  échus, puis le moins récent de ceux qui ne bloquent personne. En IPv6, la règle par adresse
  compte par /48, le couple adresse et compte par /64. *Essai réel* : aucun, les essais du paquet
  `internal/httpsec` et leurs mutations le couvrent. *À la main* : rien de visible ; cinq mots de
  passe faux de suite font toujours attendre.
- **Essai rendu au limiteur** : un mot de passe ou un code (connexion, second facteur,
  changement du mot de passe, activation et désactivation de la double authentification) ne
  compte pas quand l'appel n'a pas atteint Zimbra : nom introuvable, connexion ou TLS refusés,
  502 ou 503 de la passerelle à la place de Zimbra. Toute autre panne compte, de même qu'un
  navigateur parti pendant que Zimbra répond. *Essai réel* : aucun ; les essais de `internal/web`
  et `internal/zimbra`, et leurs mutations. *À la main* : mailboxd arrêté, la connexion dit
  « Le serveur de messagerie ne répond pas » autant de fois qu'on essaie, sans « Trop d'essais ».
- **Ce qui vient d'ailleurs** : une conversation ouverte par un lien d'un autre site s'affiche,
  mais reste non lue. Les exports (archive du compte, carnet en vCard ou CSV, agenda en ICS),
  le zip des pièces jointes et l'aperçu d'un document bureautique ne se servent qu'au front
  lui-même, comme page, requête de son script ou cadre de sa visionneuse : une image ou une
  feuille de style qui nomme leur adresse, ou un lien d'un autre site, reçoit un 403 sans que
  rien ne soit lu. *Essai réel* : aucun ; les essais de `internal/web` et leurs mutations. *À la
  main* : chaque export et le zip se téléchargent, l'aperçu s'ouvre dans la visionneuse.
- **Images du proxy** : elles ne restent plus dans le cache du navigateur
  (`Cache-Control: private, no-store`) ; un mail rouvert les redemande. *Essai réel* : aucun.
  *À la main* : proxy allumé, un mail à images s'affiche, puis se rouvre.
- **Citation dans la rédaction** : le texte cité et le brouillon rouvert perdent `position`,
  `top`, `right`, `bottom`, `left` et `z-index`, comme dans Classic ; la lecture, dans son cadre,
  les garde. *Essai réel* : aucun ; les essais de `internal/web` et leurs mutations. *À la
  main* : répondre à un mail mis en page (lettre d'information) : la citation reste sous le
  texte tapé.
- **Plafonds par compte** : ce qu'un compte tient à la fois se compte sur toutes ses sessions
  (le compte que Zimbra a écrit dans son jeton), avec un plafond pour tout le front : 12 flux
  d'événements (4 096 en tout), 16 envois de pièces jointes, fichiers ou versions (512), et un
  import d'archive (4). Les rapports de Document Server se lisent 8 à la fois pour tout le
  front, et seulement sous une adresse que le front a scellée. Au-delà, 429 aussitôt : un onglet de plus perd ses mises à jour en
  direct, un envoi de plus le dit. *Essai réel* : aucun ; les essais de `internal/web` et
  `internal/zimbra`, et leurs mutations. *À la main* : deux imports du même compte, depuis deux
  navigateurs : le second dit « Trop d'envois en cours ».
- **Lien d'un fichier reçu en partage** : « Envoyer le lien » écrit l'adresse du partage chez
  son propriétaire, et l'avis nomme le partage tel qu'il est monté ici ; jamais un dossier du
  compte qui porte le même numéro, ni ce que ce compte en partage. Sans partage monté qui
  contienne le fichier, rien n'est écrit. *Essai réel* : T50, à venir. *À la main* : le lien
  d'un fichier d'un dossier partagé par un collègue s'ouvre chez un tiers qui a le droit de le
  lire.
- **Formes d'un nom** : une forme du nom (alias, ancienne adresse, nom sans domaine) qui a
  ouvert une session ici compte ensuite ses essais avec le compte que Zimbra a ouvert, comme les
  autres formes déjà vues et le mot de passe vérifié dans Sécurité ; une forme jamais vue compte
  à part (README, « Essais de connexion »). *Essai réel* : aucun ; les essais de `internal/web`
  et leurs mutations. *À la main* : rien de visible.
- **Corps très imbriqués** : un mail imbriqué au-delà de ce que le lecteur HTML accepte se lit
  aplati, ses balises coupées à 128 niveaux, leur texte gardé, et s'affiche ainsi. Les liens
  trompeurs y sont marqués, la citation repliée, les mots cherchés surlignés, les images
  passées par le proxy ; un lien sous la coupe perd sa balise. *Essai réel* : aucun ; les
  essais de `internal/web` et leurs mutations. *À la main* : rien de visible sur un mail
  ordinaire.
- **Comptes externes revérifiés** : la liste vérifie de nouveau le serveur de chaque compte,
  comme le test et l'enregistrement ; un compte dont le nom mène désormais hors des adresses
  permises le dit, sans montrer ce que sa dernière relève a rapporté ni offrir « Relever
  maintenant ». *Essai réel* : aucun ; les essais de `internal/web` et leurs mutations. *À la
  main* : la liste des comptes externes s'affiche comme avant.
- **Document Server** : les noms des documents et des aperçus sont une HMAC sous la clé du front
  (`-office-cle`), que lui seul peut calculer ; la demande de conversion porte une échéance, celle
  de son accès (10 minutes) ; un résultat ne se télécharge que sous le chemin où Document Server
  est publié, sans segment « .. ». Au déploiement, un document ouvert dans l'éditeur se rouvre.
  *Essai réel* : aucun ; les essais de `internal/office` et leurs mutations. *À la main* :
  ouvrir un document dans l'éditeur, l'enregistrer, puis l'aperçu d'une pièce jointe Word.
- **Petites bornes** : `/static/` sert ses fichiers, jamais la liste du dossier ; « Appliquer
  maintenant » d'un filtre ne prend qu'un identifiant de dossier ; l'aperçu d'un fichier
  Markdown marque ses liens trompeurs comme un mail. *Essai réel* : aucun ; les essais et leurs
  mutations. *À la main* : l'aperçu d'un `.md` dont un lien affiche un autre site.
- **Recherche entre guillemets** : une valeur entre guillemets reste un seul mot, ses espaces
  gardés, et ce qu'elle contient reste du texte, jamais un opérateur ; une barre oblique inverse
  y échappe le caractère suivant, et les filtres de la recherche l'écrivent ainsi. *Essai réel* :
  aucun. *À la main* : chercher `objet:"a  b"` et `"avant:hier"`.
- **Éléments privés** : un partage fait dans Classic qui laisse voir les éléments privés le dit,
  donné comme reçu ; « Modifier » garde ce droit-là, que le front ne propose pas. *Essai réel* :
  aucun. *À la main* : un partage « Lecture » avec les éléments privés, fait dans Classic, puis
  modifié ici.
- **Libre/occupé d'un partage** : un partage qui donne accès au libre/occupé d'un agenda (posé
  par un autre client ou par l'administrateur, ni Classic ni le front ne le proposent) le dit,
  donné comme reçu ; seul, il se lit « Libre/occupé seulement ». « Modifier » garde ce droit-là,
  quel que soit le rôle choisi. *Essai réel* : T82, à venir (ac157f2). *À la main* : un partage avec le
  libre/occupé, posé par `zmmailbox mfg`, lu ici, puis modifié.
- **PDF vérifiés** : une pièce ou un fichier ne s'affiche en PDF que si son contenu commence
  vraiment par `%PDF-`, quel que soit le type annoncé ; sinon il part en téléchargement, sous un
  type qui ne s'exécute pas. *Essai réel* : aucun ; les essais de `internal/web` et leurs
  mutations. *À la main* : un PDF reçu s'ouvre dans la visionneuse.
- **Jeton CSRF** : son cookie passe en Lax ; un lien venu d'un autre site ne le remplace plus
  sous les onglets ouverts, qui ne reçoivent plus de 403 jusqu'au rechargement. *Essai réel* :
  aucun. *À la main* : un onglet ouvert, suivre un lien du webmail depuis un autre site, puis
  agir dans le premier onglet.
- **Adresse inconnue au partage** : l'accès que le serveur ouvre pour elle est repris, en deux
  essais au besoin ; s'il reste, la page le dit et indique où le retirer. *Essai réel* : aucun.
  *À la main* : rien de visible quand tout va bien.

Serveur

- **`-mesure`** : chaque réponse dit ce qu'elle a demandé à Zimbra, appel par appel avec sa durée,
  dans l'en-tête `Server-Timing` (outils du navigateur, onglet Réseau) et dans le journal. Option de
  mesure, pas de service : désactivée par défaut, le paquet ne la pose pas. *Essai réel* :
  `essais/reel/front-mesure.py`, sur la VM, contre un front lancé avec `-mesure` : une boîte de
  quelques milliers de messages, puis ce que coûte chaque conversation ouverte, lue ou non, et ce
  que Classic demande pour la même. *À la main* : l'en-tête dans l'onglet Réseau.
- **Correcteur `zcs-ng-spell`** : le paquet remplace httpd et PHP de `zimbra-spell`. mailboxd joint
  `http://127.0.0.1:7780/aspell.php` ; le socket est tenu par systemd, et le service tourne sous son propre
  compte, sans capacité, sans écriture et dans son propre espace réseau. `zcs-ng-spell-config install`
  bascule de l'un à l'autre, `remove` coupe et dit chacun de ses échecs (0.1.0-zcsng3). Classic dit alors la
  vérification indisponible. *Essai réel* :
  `essais/reel/correcteur-reel.py --deb <paquet>`, en sudoer sur la VM, avec `FRONT_HOTE` ; il remet le
  correcteur de Zimbra à la fin, sauf avec `--garder`. *Essai en conteneur* :
  `paquets/zcs-ng-spell/essai-conteneur.sh`, conforme sur Ubuntu 22.04 et 24.04. *À la main* : dans
  Classic, « Vérifier l'orthographe » sur un message avec une faute, en français puis en anglais.
- **`-https`** : le front se sait joint en HTTPS seulement ; ses cookies sont alors toujours
  `Secure` et HSTS toujours envoyé, quoi qu'écrive ou vide le proxy dans `X-Forwarded-Proto`. Le
  paquet le pose. Les connexions inactives se ferment après 2 minutes, et un dépôt brut a une heure
  pour arriver. *Essai réel* : celui du paquet, par `curl -skI` derrière le nginx de Zimbra. *À la
  main* : rien de visible.
- **Paquet `zcs-ng-front`** : le webmail sous `/ng/`, derrière le nginx de Zimbra, par un socket Unix
  tenu par systemd et ouvert au seul groupe zimbra. Le service tourne sous son propre compte, sans
  capacité ni écriture, et ne joint que la boucle locale et les adresses qu'`install` écrit pour lui :
  Zimbra, les serveurs DNS hors de la machine, Document Server s'il est allumé.
  `zcs-ng-front-config install` vérifie les options (`/etc/zcs-ng-front/options.conf`, sans secret,
  Document Server et proxy d'images éteints), tire la clé de session, pose la route, démarre le
  service et vérifie que Zimbra lui répond, ou remet l'état d'avant ; il ne dit « actif » qu'une
  fois `/ng/connexion` servi par nginx, et `remove` attend que nginx ne le serve plus, 10 s au plus
  chacun (le rechargement de nginx rend la main avant ses workers) ; `remove` dit chacun de ses
  échecs, la sortie d'erreur n'est plus perdue après la prise du verrou. `status` dit quand le nom de
  Zimbra mène ailleurs que ce que le pare-feu de l'unité permet, et l'adresse « Code source » servie.
  La console d'administration lit la santé du webmail par un second socket,
  `/run/zcs-ng-front/sante.sock` (`zcs-ng-front-sante.socket`), ouvert au seul groupe zcs-ng-admin,
  où le service ne sert que `/healthz` et `/healthz/zimbra`, la réponse de Zimbra gardée 5 s ;
  `install` l'active si ce groupe existe et l'arrête sinon, `remove` le ferme avec le reste,
  `status` le dit (`sante_console`).
  Conception et installeur : `docs/zcs-ng-front.md` du dépôt zcs-ng. *Essai réel* :
  `essais/reel/front-paquet-reel.py --deb <paquet>`, en sudoer sur la VM, avec `FRONT_HOTE` (P1 à
  P11), puis `front-reel3.py` contre ce webmail (`--puis-reel3`). *Essai en conteneur* :
  `paquets/zcs-ng-front/essai-conteneur.sh`, conforme sur Ubuntu 22.04 et 24.04 ; sous Rosetta, le
  refus du pare-feu au journal est sauté, P7 le joue sur la VM. *À la main* : `/ng` mène à `/ng/`.
- **Front sous systemd** : `-ecoute systemd` sert le socket que systemd passe, TCP ou Unix, et,
  s'il en passe un second nommé « sante », n'y sert que `/healthz` et `/healthz/zimbra` ;
  `-proxy unix` croit l'adresse que nginx donne par ce socket ; `-zimbra-ca` ajoute l'autorité de
  Zimbra à celles du système, pour ce seul client ; `-sante` interroge `/healthz/zimbra` d'un front
  qui tourne ; `-montrer-source` écrit l'adresse « Code source » servie. Une connexion vers Zimbra
  refusée par le pare-feu de l'unité (`IPAddressAllow`) le dit, au journal une fois par minute,
  avec le remède, qu'elle soit refusée d'emblée ou qu'elle n'aboutisse pas : après un délai
  dépassé, un datagramme vide vers la même adresse reçoit aussitôt le refus du même filtre. Chaque
  échec de `/healthz/zimbra` va au journal. *Essai réel* : celui du paquet `zcs-ng-front`, qui vient. *Essai local* : les
  essais de `cmd/front`, `internal/web` et `internal/zimbra`, et le binaire lancé sur un socket Unix
  passé comme systemd le passe. *À la main* : rien de visible.
- **Code source** : le lien au pied de la page de connexion et dans Réglages › Aide, au commit du
  binaire. *Essai réel* : aucun, `TestSourceLink` le couvre. *À la main* : les deux liens, sur
  téléphone aussi, et le commit montré par un front construit dans un arbre propre. Le dépôt doit
  être lisible sans compte : au 9 novembre, son adresse renvoie à la connexion de la forge.

### Note d'exploitation

- **Document Server sous l'autorité de Zimbra** : les rappels de Document Server donnent l'adresse
  publique du document enregistré, derrière le proxy et le certificat de Zimbra, et le front le
  télécharge par elle. Il y fait désormais confiance aux mêmes autorités que pour Zimbra : celles du
  système et `-zimbra-ca`. Avant, il ne prenait que celles du système, et un certificat auto-signé
  faisait échouer chaque enregistrement. Ces autorités n'ouvrent aucune autre adresse : le front ne
  télécharge que sous celle de `-office`. `-zimbra-ca` se lit aussi avec `-demo`, pour Document
  Server seul. *Essai local* : `TestOfficeTrustsZimbraAuthorities`.
  *Essai réel* : à venir, avec Document Server sur la VM, derrière un certificat auto-signé.
- **Adresse des documents de Document Server refaite sur `-office`** : de l'adresse que donne un
  rappel ou une conversion, le front ne garde que le chemin, sous le cache de Document Server
  (`<préfixe>/cache/files/`), et la requête que Document Server signe. Il les recolle sur
  `-office`. Le schéma, l'hôte et le port écrits par Document Server, ceux que son navigateur a
  vus, ne sont jamais joints : un alias du nom public ou un `http://` mal transmis ne cassent plus
  l'enregistrement. Un chemin hors du cache, avec `..` ou avec un séparateur encodé est refusé.
  *Essai local* : `TestDownloadAddress`, `TestOfficeTrustsZimbraAuthorities`. *Essai réel* : à
  venir, avec Document Server sur la VM.
- **Document Server par la boucle** (`-office-dial`, `FRONT_OFFICE_DIAL`) : facultatif, l'adresse
  IP et le port où le service joint `-office`, le proxy de la machine (`127.0.0.1:443`, ou
  `[::1]:443`), sans résoudre son nom : ni NAT en épingle, ni DNS interne. Le nom de `-office` reste
  celui de TLS (SNI, et le certificat vérifié sous les autorités de Zimbra) et de Host. Vide, le
  nom est résolu comme avant. Un nom à la place de l'adresse est refusé, au démarrage comme par
  `zcs-ng-front-config`, et l'option sans Document Server aussi. Avec elle, le pare-feu de l'unité
  n'ouvre plus les adresses du nom de Document Server. *Essai local* : `TestTransportVia`,
  `TestOfficeDial`, `TestDialAddress`, `TestMainOfficeDial`, `essai-conteneur.sh`. *Essai réel* :
  à venir, avec Document Server sur la VM.
- **L'éditeur revient après un onglet caché** : Document Server ferme la session d'un éditeur resté
  seul dans un onglet en arrière-plan, puis le laisse en lecture seule (« Version a été modifiée »)
  sans rien recharger. La page lui répond désormais (`onRequestRefreshFile`) : elle redemande sa
  configuration, signée comme la sienne, sur la dernière version et sous la clé de la session encore
  ouverte, ou une nouvelle, et la passe à `refreshFile`. Si elle ne vient pas, la page se recharge.
  Les frappes faites pendant la coupure restent perdues, comme Document Server le fait. *Essai
  local* : `TestEditorConfigRefresh`. *Essai navigateur* : `essais/navigateur/rafraichir-editeur.json`,
  contre un faux Document Server. *Essai réel* : à venir, à deux onglets avec un vrai Document
  Server, l'onglet caché qui revient.
- **Les rappels de Document Server au journal** : une version gardée laisse une ligne Info
  `office: version saved file=<id> version=<n> status=<2|6>`, et un rappel refusé une ligne Warn
  `office: callback refused reason=<access|busy|read|token|key> suppressed=<n>`, avec le fichier
  une fois l'adresse scellée ouverte et le statut une fois le rappel lu. Ni nom de fichier, ni
  adresse, ni compte, ni clé. Un refus s'écrit au plus une fois par minute et par raison : les
  suivants sont comptés, et la fin de la minute écrit leur nombre (`suppressed=<n>`), pour qu'une
  rafale ne remplisse pas le journal ni ne fasse tomber, par la limite de journald, les autres
  lignes du service. Avant, seul un échec laissait une trace : le chemin d'une version gardée ne se
  voyait qu'au journal d'accès du proxy. *Essai local* : `TestOfficeJournalLines`,
  `TestOfficeRefusalsQuiet` (1 000 refus en rafale : une ligne, puis `suppressed=999`),
  `TestQuietLogCarriesTheCount`.
- **Sauvegarde forcée de Document Server** (`forcesave`, `autoAssembly`) : depuis ce lot, elle ne
  sépare plus les sessions d'édition, et une session ne laisse que sa version finale. Avant, elle
  restait à couper : une version forcée donnait une clé neuve à qui ouvrait le document. Elle reste
  coupée dans le paquet de Document Server jusqu'au passage de ce lot sur la VM.
- **Aperçu par `zcs-ng-convert`, avant Document Server** : `-convert` nomme le socket de
  `zcs-ng-convert` réservé au webmail, `/run/zcs-ng-convert/front.sock`, que le compte zcs-ng-front
  ouvre par son groupe, sans entrer dans le groupe zimbra. Le paquet le pose de lui-même
  (`FRONT_CONVERT=auto`, le défaut) quand `zcs-ng-front-config install` le trouve ouvert au service,
  et rien sinon : installer `zcs-ng-convert` avant le webmail, ou rejouer `install` après. `status`
  le dit : `apercu=oui`, `non` (éteint par l'option), `sans_convert` (pas de socket, sans échec),
  `a_rejouer` (arrivé depuis `install`, échec) ou `document_server` (Document Server, à défaut de
  `zcs-ng-convert`). Mémoire : 64 Mo au plus par conversion en cours (`-convert-max`, 6 par défaut),
  plus 96 Mo de PDF gardés deux minutes.
- **Citation d'une réponse** : elle suit désormais la préférence du compte, comme Classic. Le
  défaut du serveur (`includeBody`) cite le mail sous ses en-têtes et sans retrait, là où le
  front le citait jusqu'ici sous « … a écrit : », en retrait. Ce n'est pas une régression ;
  Réglages › Général › Citation le change, pour Classic aussi. Un transfert en texte brut ne
  préfixe plus ses lignes par défaut, pour la même raison.
- **Ordre des conversations** : il suit désormais la préférence du compte
  (`zimbraPrefConversationOrder`), comme Classic : le plus récent en haut par défaut, la réponse
  rapide au-dessus des messages. Ce n'est pas une régression ; Réglages › Général › Conversations
  le change, pour Classic aussi.
- **Salles et équipement, serveur lent** : chaque appel du front à Zimbra a 30 s pour aboutir.
  Au-delà, la disponibilité d'une ressource est dite « Disponibilité inconnue ». Si c'est la
  vérification des conflits (`CheckRecurConflicts`) qui n'aboutit pas, le formulaire le dit, et
  n'enregistre que sur « Enregistrer quand même », qui la retente d'abord. Une ressource réglée
  pour refuser quand elle est prise (`zimbraCalResAutoDeclineIfBusy`) refuse alors l'invitation,
  et sa fiche le dit. Le premier
  accès à une ressource crée sa boîte, ce qui peut dépasser ce délai sur un serveur chargé ; créer
  la boîte dès la création de la ressource l'évite (`zmmailbox -z -m <ressource> gaf`).
- **Comptes externes** : le front ne fait joindre au serveur que des adresses publiques, sur les
  ports 995, 110, 993 et 143, en SSL/TLS ou STARTTLS. `-comptes-externes-plages` et
  `-comptes-externes-ports` ouvrent des exceptions, par exemple pour une migration depuis un
  serveur interne. Filtrer aussi, au pare-feu, les connexions sortantes du serveur de messagerie
  vers les réseaux internes. Détails, et ce que couvre `ssl_allow_mismatched_certs` :
  [docs/comptes-externes.md](docs/comptes-externes.md).
- **Taille d'un import** : le front refuse une archive importée par `/service/home/~/?fmt=tgz`
  au-delà de `-import-max` (2048 Mo par défaut), avant d'en lire un octet. Un
  proxy devant le front doit laisser passer cette taille et le temps de l'import
  (`client_max_body_size`, `proxy_read_timeout` de nginx), sinon il coupe l'envoi.
- **Agenda externe sur une adresse privée** : le serveur Zimbra refuse de lire un agenda dont
  l'adresse, ou celle d'une redirection, tombe dans la liste noire de son FeedManager
  (`zimbra_feed_manager_blacklist`, les réseaux privés par défaut), et toujours sur le bouclage ou
  le lien local. C'est voulu : un utilisateur ne doit pas faire joindre au serveur les machines de
  son réseau, et le front montre alors « Le serveur n'a pas pu lire cet agenda ». Un serveur
  installé sur un réseau privé qui doit lire ses propres agendas publiés pose les plages permises,
  séparées par des virgules, dans `zimbra_feed_manager_whitelist` (zmlocalconfig), puis les fait
  relire à mailboxd (`zmlocalconfig --reload`, ou un redémarrage). La liste blanche passe avant la
  noire : n'y mettre que ses propres serveurs.

### Ajouté

- Dans la corbeille, une conversation ou une sélection peut être supprimée définitivement, sans
  vider toute la corbeille : bouton, touche Suppr ou `#`, sélection, ⌘K. Une confirmation est
  toujours demandée, et seuls les messages de la corbeille partent : ceux que la conversation a
  encore ailleurs restent.
- Un bouton vide la corbeille des contacts, des tâches et des fichiers. Comme pour l'agenda, seul
  ce qui appartient au module part : Zimbra n'a qu'une corbeille par compte.
- Connexion avec double authentification : après le mot de passe, le front demande le code de
  l'application ou un code de secours. Les essais sont limités comme ceux du mot de passe.
- Un navigateur peut être retenu comme appareil de confiance, pour le compte qui l'a demandé.
- Réglages, section Sécurité : activer et désactiver la double authentification, avec QR code,
  afficher et renouveler les codes de secours, retirer des appareils de confiance, créer et
  révoquer les mots de passe d'application. Le mot de passe est redemandé pour activer et
  désactiver.
- Un compte qui doit activer la double authentification le fait dès la connexion. Le code par
  courriel n'est pas encore géré.
- Un mot de passe expiré, ou que l'administrateur demande de changer, se change à la connexion :
  l'actuel, le nouveau deux fois, puis la session s'ouvre, après le code de la double
  authentification si le compte l'a. Zimbra 10 répond à ce cas par un jeton qui ne sert qu'au
  changement : il était pris pour une session, qui ne s'ouvrait pas.
- Réglages, Sécurité : changer son mot de passe, l'actuel redemandé. Les règles du compte
  s'affichent, et les générateurs de Safari les suivent (`passwordrules`). Un refus dit la règle
  en cause. Les autres navigateurs ouverts sur le compte doivent se reconnecter, comme le veut
  Zimbra ; celui-ci reste connecté. Rien d'un mot de passe n'est journalisé, ni les mots de
  Zimbra sur un refus, dont l'un cite un caractère du nouveau mot de passe.
- Réglages, Général : le rythme des nouveaux messages, pour ce navigateur. Par défaut, ils
  s'affichent dès leur arrivée.
- Un persona peut se choisir selon le dossier, sous-dossiers compris : réponses, transferts et
  nouveaux messages écrits depuis ce dossier. Les adresses comptent d'abord, comme dans Classic. La
  règle s'applique aux dossiers du compte ; un dossier partagé nommé dans Classic reste enregistré.
- En-têtes `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy` et `Permissions-Policy`,
  et HSTS en HTTPS.
- Liste par message, comme le « Regrouper par message » de Classic, dont elle partage la
  préférence : un message par ligne au lieu des conversations, dans Réglages, Général, ou par la
  palette. Chaque message s'ouvre seul, et les gestes (corbeille, archives, déplacer, suivre,
  étiquettes, lu) ne visent que lui.
- Chaque message déplié d'une conversation a ses propres gestes, comme dans Classic : répondre,
  répondre à tous, transférer, marquer non lu, supprimer. Seul ce message est touché, le reste du
  fil reste en place. Jusqu'ici, les boutons visaient toujours le dernier message, et les gestes
  toute la conversation.
- Recherches enregistrées, celles de Classic comprises : une section Recherches dans la colonne, et
  « Enregistrer » sur la page de résultats. Une recherche enregistrée s'ouvre sous son nom, se
  renomme et se supprime depuis son en-tête. Elle est gardée dans la syntaxe de Zimbra, pour que
  Classic la lise aussi.
- Impression d'une conversation ou d'un message, avec ses en-têtes : de, à, cc, date, objet, puis
  le corps et la liste des pièces jointes, sur une page à part qui s'imprime d'elle-même. Le corps
  HTML garde son cadre isolé, ajusté à sa hauteur et son texte cité déplié. Jusqu'ici, seul le corps
  s'imprimait.
- En lecture, le nom de l'expéditeur et ceux des destinataires ouvrent le menu de leur adresse,
  comme dans Classic : écrire à cette adresse, ses mails, les mails échangés avec elle, puis sa
  fiche, ou son ajout aux contacts en un geste si elle n'y est pas. Le message replié ne se déplie
  pas pour autant.
- Accusés de lecture, selon les préférences du compte, partagées avec Classic et réglables dans
  Réglages, Général. Quand un expéditeur en demande un, la lecture propose de l'envoyer ou non ;
  « Ne pas l'envoyer » est retenu, comme dans Classic. Avec « Toujours », il part à l'ouverture du
  message, et la lecture le dit. Rien ne part sans un geste ou ce réglage, rien depuis les
  indésirables, et un accusé demandé vers une autre adresse que celle de l'auteur est toujours
  demandé d'abord. À l'envoi, une case demande un accusé, cochée selon la préférence.
- Rappels d'agenda à l'écran, sur toutes les pages : quand le rappel d'un événement arrive, un
  encadré le montre, avec l'heure et le lieu ; « Plus tard » le repousse de 5 minutes à 1 heure,
  « Ignorer » le ferme. Les rappels sont ceux du serveur : repoussé ou fermé ici, il l'est aussi
  dans Classic et sur un autre appareil. Ceux des agendas du compte seulement, comme Classic par
  défaut. Pendant la rédaction, l'encadré passe à gauche, sous le panneau.
- Images dans le texte d'un message : coller une capture d'écran ou une image copiée, ou la choisir
  avec le bouton « Insérer une image ». Elle s'affiche aussitôt, et part avec le message comme une
  partie à elle, appelée par son Content-ID, à la façon de Classic : pas de `data:` que la plupart
  des messageries bloquent. PNG, JPEG, GIF et WebP. Comme une pièce jointe déposée, elle rejoint
  le brouillon à sa fermeture ; un brouillon rouvert la montre.
- La rédaction écrit dans un cadre à elle (première étape de l'éditeur HTML complet, voir
  `docs/editeur-html.md`) : le texte cité d'une réponse garde ses couleurs et sa mise en page à
  l'écran, et non plus seulement à l'envoi. Rien ne s'exécute dans le cadre, et il ne charge
  que les images du message en cours : un style collé ou cité qui appelle une autre adresse,
  du front ou d'ailleurs, est refusé. Un lien cité ne s'ouvre pas d'un clic dans la rédaction.
- La barre de mise en forme de Classic, dans son ordre : police (les douze familles de Classic),
  taille (de 8 à 48 pt), style de paragraphe (normal, titres, préformaté), gras, italique,
  souligné, barré, effacer la mise en forme, couleur du texte et du fond (seize teintes, et « Par
  défaut » pour les ôter), retraits, listes à puces et numérotées, citation, alignements, image,
  lien, filet, tableau, annuler et rétablir, coller en texte, source HTML, et le sens d'écriture si
  le compte le demande. Elle montre ce que porte le texte sous le curseur. Au clavier, elle est un
  seul arrêt de tabulation, que les flèches parcourent. Sur téléphone, les outils courants
  s'affichent, et les autres derrière « Plus ».
- Le lien se pose par une boîte, avec son adresse et son texte, depuis la barre ou par ⌘K dans le
  texte. Sur un lien, elle le montre et permet de le changer ou de le retirer. Il fallait
  sélectionner une adresse déjà écrite.
- Avis de nouveau mail. Le nombre de messages non lus de la boîte de réception est dans le titre
  de chaque onglet. Selon les réglages, repris de Classic et valables pour lui : une notification
  (expéditeur et objet, jamais le texte), le titre de l'onglet qui clignote, un son. La permission
  du navigateur se demande d'un clic dans les réglages. Un seul des onglets ouverts prévient, et il
  le fait même caché ; plusieurs messages arrivés ensemble font une seule notification, qui les
  compte. Les notifications demandent une page en https.
- Une invitation se transfère, comme le « Transférer » de Classic (`ForwardAppointment`) : la
  fiche du rendez-vous ouvre un formulaire, avec les adresses à compléter comme celles des
  participants, un mot, et « Seulement cette date » pour une série. Le serveur envoie
  l'invitation, le mot au-dessus de sa description, en texte et en HTML comme Classic l'écrit, et
  prévient l'organisateur s'il a un compte sur ce serveur.
  Offert, comme dans Classic, quand l'agenda invite (`zimbraFeatureGroupCalendarEnabled`), depuis
  un agenda modifiable et pour un rendez-vous qui n'est pas annulé.
- Réglages › Général : le fuseau horaire du compte (`zimbraPrefTimeZoneId`), comme dans Classic.
  La liste est celle des fuseaux principaux du serveur, ceux que Classic propose, avec Paris et la
  France d'outre-mer, que le serveur connaît aussi ; chacun avec son décalage hors heure d'été et
  ses villes, en français. Un fuseau posé ailleurs et absent de la liste reste affiché tel quel. Un
  bouton propose celui de l'appareil quand il diffère. Les dates des mails, l'agenda, les tâches
  et les rappels le suivent. Le binaire embarque la base des fuseaux : un serveur qui n'en a pas
  ne retombe plus sur son heure locale. La démo vit à Paris.
- Une tâche a son rappel, comme dans Classic : un jour et une heure dans son formulaire, et sur sa
  fiche. À son heure, il vient dans l'encadré des rappels, avec ceux de l'agenda, l'échéance de la
  tâche en dessous ; « Plus tard » et « Ignorer » passent par le serveur, et Classic voit la même
  chose. Une tâche terminée n'a plus de rappel, comme dans Classic. Un rappel posé ailleurs en
  durée avant l'échéance reste tel quel tant qu'on ne touche pas au champ.
- Un rendez-vous a ses pièces jointes, comme dans Classic : « Joindre un fichier » dans son
  formulaire, chaque pièce cochée, à décocher pour la retirer ; sur sa fiche, chaque pièce s'ouvre
  dans un nouvel onglet. Fait depuis un mail, il emporte les pièces du mail, cochées. Une date
  modifiée d'une série a les siennes. Déplacé dans la grille, un rendez-vous garde ses pièces ;
  l'invitation les porte aux participants.
- La fiche d'un rendez-vous offre « Écrire à l'organisateur » et « Écrire aux participants »,
  comme le « Répondre » et le « Répondre à tous » de Classic. La rédaction s'ouvre adressée à
  l'organisateur, ou à lui et aux participants, les facultatifs en copie, jamais au compte ; l'objet
  est celui du rendez-vous précédé de « Re: », et sa description est citée sous la signature,
  avec sa date et son lieu. Chaque bouton n'apparaît que s'il a quelqu'un à qui écrire.
- Réglages, Délégués : donner à une personne du même serveur le droit d'envoyer des messages
  en votre nom (`sendAs`) ou de votre part (`sendOnBehalfOf`), et le lui retirer, comme dans
  Classic (`GrantRights`, `RevokeRights`). Un droit donné demande une confirmation qui le nomme ;
  un message prévient la personne, à l'ajout comme au retrait, comme Classic le fait. Une
  adresse que le serveur ne connaît pas est refusée.
- Un agenda s'exporte et s'importe au format iCalendar (.ics), comme dans Classic (actions de
  l'agenda). L'export porte le nom de l'agenda et les pièces jointes des événements. L'import
  ajoute les événements du fichier sans inviter personne ; un événement déjà présent, au même
  UID, est mis à jour, pas doublé. L'agenda dit ensuite combien il en a pris.
- Un rendez-vous se crée depuis un mail, comme le « Créer un rendez-vous » de Classic (actions
  de la conversation) : l'agenda s'ouvre sur un événement qui reprend l'objet, sans « RE: », et le
  texte du mail. Quand l'agenda invite (`zimbraFeatureGroupCalendarEnabled`), l'expéditeur et
  les destinataires, sans le compte, sont proposés comme participants : un clic les ajoute, car
  enregistrer les inviterait. Les pièces jointes du mail ne suivent pas encore.
- Priorité d'un message, comme dans Classic, seulement si la classe de service la permet
  (`zimbraFeatureMailPriorityEnabled`) :
  - la rédaction la choisit, haute, normale ou basse ;
  - un brouillon la garde ;
  - la liste la montre, par conversation comme par message.

  Le message part avec le drapeau de Classic (« ! » ou « ? »), dont le serveur tire les en-têtes
  `X-Priority` et `Importance`. Sans la permission, rien n'est offert ni envoyé, mais la lecture
  dit toujours la priorité d'un message reçu, comme Classic.
- Réglages, Transfert : le « Faire suivre une copie à » de Classic
  (`zimbraPrefMailForwardingAddress`), avec ou sans copie gardée dans la boîte
  (`zimbraPrefMailLocalDeliveryDisabled`). La section n'est offerte que si la classe de service le
  permet (`zimbraFeatureMailForwardingEnabled`).
  - Une nouvelle adresse, ou l'abandon de la copie locale, demande une confirmation qui nomme les
    adresses.
  - Une adresse du compte lui-même est refusée, comme le nombre d'adresses et la longueur au-delà
    des limites du serveur (`zimbraMailForwardingAddressMaxNumAddrs`, `…MaxLength`).
  - Sans adresse, le transfert s'arrête, et la copie locale est de nouveau gardée, comme dans
    Classic.
- Réglages, Bloqués et autorisés : les expéditeurs dont le filtre du serveur traite toujours, ou
  jamais, le courrier comme indésirable, les « Options Spam » de Classic
  (`GetWhiteBlackList`, `ModifyWhiteBlackList`). On ajoute plusieurs adresses ou domaines à la
  fois, sous les formes que Classic accepte. Une entrée qui est déjà dans l'autre liste est
  refusée. Chaque liste suit la limite du serveur (`zimbraMailBlacklistMaxNumEntries`,
  `zimbraMailWhitelistMaxNumEntries`, 100 par défaut) ; une liste limitée à 0 n'est pas offerte.
- Un message qui a au moins deux pièces jointes les offre toutes en un zip, comme le « Tout
  télécharger » de Classic. L'archive porte l'objet du message ; chaque fichier y garde le nom qu'il
  a téléchargé seul, numéroté s'il revient deux fois, sans dossier ni caractère de contrôle. Le
  front compose l'archive à partir des pièces qu'il sert déjà une par une. Une pièce qui fait
  défaut en cours de route interrompt le téléchargement plutôt que de livrer une archive tronquée.
- Agenda : une vue « Semaine de travail », qui ne montre que les jours travaillés, comme celle de
  Classic. Une section Agenda des réglages, valable pour Classic, choisit :
  - la vue sur laquelle l'agenda s'ouvre (`zimbraPrefCalendarInitialView`) ;
  - le premier jour de la semaine (`zimbraPrefCalendarFirstDayOfWeek`), suivi par la semaine, le
    mois et le petit calendrier ;
  - les heures de travail de chaque jour (`zimbraPrefCalendarWorkingHours`), en dehors desquelles
    la grille est grisée.
  La grille s'ouvre une demi-heure avant le début des heures de travail. Sur téléphone, un compte
  qui ouvre l'agenda sur un jour garde ce jour ; une semaine ou un mois s'ouvre toujours en liste.
  Le front suit désormais le premier jour du compte : un compte resté au réglage par défaut de
  Zimbra, le dimanche, voit ses semaines partir du dimanche, comme dans Classic.
- Réglages › Agenda : ce que Classic règle pour les nouveaux événements et l'affichage, avec les
  mêmes préférences :
  - le rappel par défaut (`zimbraPrefCalendarApptReminderWarningTime`), parmi les délais de
    Classic, de « Au moment de l'événement » à deux semaines, ou « Aucun ». Le serveur note -1 pour
    le premier et 0 pour le second ; un événement au premier a son rappel 0 minute avant, comme
    Classic l'écrit ;
  - la durée par défaut (`zimbraPrefCalendarDefaultApptDuration`) : 30 min, 1 h, 1 h 30 ou 2 h ;
  - l'agenda par défaut (`zimbraPrefDefaultCalendarId`), parmi ceux où l'on peut écrire ;
  - les invitations refusées, montrées ou cachées (`zimbraPrefCalendarShowDeclinedMeetings`) ;
  - les numéros de semaine ISO, dans le petit calendrier et le mois (`zimbraPrefShowCalendarWeek`).
  Un nouvel événement en part : sa fin, son rappel et son agenda. Une valeur posée ailleurs et
  absente des listes reste proposée ; une autre est refusée.
- Agenda : l'impression de Classic (son dialogue et sa page /h/printcalendar), en une page. En tête,
  les options du dialogue, cachées sur le papier : la vue (jour, semaine, mois, liste ; la semaine
  de travail est la semaine aux jours travaillés seulement), la période, que le mois étend aux mois
  entiers et la semaine aux semaines entières, les heures de la grille (celles de travail du jour
  par défaut), une semaine ou un jour par page, le petit calendrier, les agendas (ceux affichés par
  défaut). Dessous, la grille horaire, le mois sans rien couper, ou la liste. Un événement dit son
  agenda quand plusieurs sont imprimés. La période est limitée à un an.
- Réglages › Partages : « Partagés par moi », les « Dossiers partagés par moi » de Classic. Chaque
  dossier du compte, de tous les modules, avec qui le voit (un compte, une liste, l'extérieur, le
  public, tous les utilisateurs authentifiés, ou un compte supprimé depuis) et ses droits, rangés
  par bénéficiaire puis par dossier. Modifier change les droits d'un compte ou d'une liste ;
  Renvoyer fait envoyer de nouveau le message du partage ; Retirer demande confirmation. Modifier
  et Retirer proposent, comme Classic, de prévenir la personne par un message, écrit par le serveur
  (`SendShareNotification`, actions `edit` et `revoke`). Modifier peut y ajouter un mot ; Retirer
  non, car le serveur n'en met pas dans un avis de retrait (`genRevokePart`), là où Classic écrit
  le sien lui-même ; s'il ne part
  pas, le changement est fait quand même, et la page le dit. Le message va toujours au
  bénéficiaire du partage, jamais à une adresse du formulaire. L'entrée « Partages reçus » des
  réglages devient « Partages ».
- Agenda : « Ajouter un agenda externe » de Classic, pour une adresse iCalendar. Le formulaire
  (nom, adresse, « Ne pas compter ses événements dans mes disponibilités ») crée l'agenda avec son
  adresse, comme ZmNewCalendarDialog (`CreateFolder` url, drapeaux `#` ou `b#`) : le serveur le lit
  aussitôt et le refuse s'il ne peut pas, puis le relit de lui-même. Seules les adresses http,
  https et webcal sont acceptées. Un agenda abonné offre dans ses actions « Relire depuis son
  adresse » (`FolderAction` sync, le « Synchroniser » de Classic), avec son adresse. Classic
  propose aussi CalDAV, avec un mot de passe : le front ne le fait pas.
- Contacts : les « Listes de distribution » de Classic, une entrée de la colonne. Les listes dont
  le compte est propriétaire ou membre direct (`GetAccountDistributionLists`), rangées par nom ;
  pour chacune, ses membres (`GetDistributionListMembers`, les 200 premiers), sauf si elle se cache
  de l'annuaire à qui n'en est pas propriétaire ; « S'abonner » et « Se désabonner », ou « Demander
  à… » quand un propriétaire doit accepter, absents quand sa règle refuse, comme le cadenas de
  Classic (`SubscribeDistributionList`) ; « Écrire à la liste » ; et pour un propriétaire, ajouter
  des adresses et retirer un membre (`DistributionListAction`).
- Agenda : les salles et l'équipement de Classic (ZmApptEditView, ZmAttendeePicker,
  ZmResourceConflictDialog). « Chercher une salle » et « Chercher un équipement », sous le lieu,
  interrogent l'annuaire comme le sélecteur de Classic (`SearchCalendarResources` : le type, puis
  nom, capacité minimale, site, bâtiment, étage) et disent pour chacun s'il est libre au créneau du
  formulaire (`GetFreeBusy`). Une ressource choisie est invitée comme Classic l'écrit : `cutype` RES,
  `role` NON, réponse demandée, et une salle en tête du lieu, en adresse, ce qui la distingue d'un
  équipement à la relecture, dans le front comme dans Classic. Avant d'enregistrer, le front demande
  au serveur les dates où une ressource n'est pas libre (`CheckRecurConflicts`, sur quatre périodes
  d'une série) et les dit ; « Enregistrer malgré tout » n'est offert que si la classe de service
  laisse garder une ressource occupée (`zimbraCalendarResourceDoubleBookingAllowed`), et la
  ressource refusera alors l'invitation. Le serveur accepte ou refuse de lui-même
  (`zimbraCalResAutoAcceptDecline`, `zimbraCalResAutoDeclineIfBusy`) ; la fiche montre salles et
  équipement à part des personnes, avec leur réponse, et « Écrire aux participants » ne leur
  écrit pas ; la grille et les listes montrent chaque salle par son nom. Sans l'annuaire (`zimbraFeatureGalEnabled`), le lieu reste un texte ; l'équipement
  demande aussi l'agenda de groupe, comme dans Classic. Si la vérification des conflits
  n'aboutit pas, le formulaire le dit et n'enregistre que sur « Enregistrer quand même », alors
  que Classic enregistre sans rien dire : c'est un choix de prudence, la personne doit savoir
  qu'elle réserve sans vérification. Ce bouton retente la vérification, et n'enregistre sans elle
  que si elle échoue encore : il ne passe jamais par-dessus un conflit connu.
- Réglages : « Importer/Exporter » de Classic, l'archive .tgz du compte (ZmExportView, ZmImportView,
  l'ArchiveFormatter du serveur derrière `/service/home/~/?fmt=tgz`). L'export a les options de
  Classic : tout le compte ou un dossier, et sous « Paramètres avancés » les types de données (tous
  cochés, le serveur écrit aussi dossiers, étiquettes et recherches), une période en jours du
  compte, une recherche, « Exporter uniquement les fichiers de contenu ». Si la classe de service
  limite l'export (`zimbraExportMaxDays`), le formulaire demande la période et le front la vérifie
  comme le serveur. L'archive passe du serveur au navigateur à mesure qu'il l'écrit ; un export
  vide est dit « Rien à exporter avec ces choix ». L'import envoie l'archive comme le corps même de
  la requête, sa taille connue d'avance : le front vérifie la taille, l'en-tête gzip, la
  destination et les options avant que le serveur ne lise un octet, puis la passe en flux.
  « Réinitialiser », qui vide la destination ou tout le compte, demande une case cochée. Les
  avertissements du serveur (`formatter.*`) sont dits en français, cinquante au plus ; un quota
  atteint arrête l'import, ce que le front dit, ce qui précède restant importé. Les deux formulaires
  suivent les droits de la classe de service (`zimbraFeatureExportFolderEnabled`,
  `zimbraFeatureImportFolderEnabled`).
- Agenda : le planificateur (`ZmFreeBusySchedulerView`) et les créneaux libres proposés
  (`ZmScheduleAssistantView`), d'un seul `GetFreeBusy` sur le jour et les deux semaines qui
  suivent, l'événement modifié exclu (`excludeUid`). Une absence sur des jours entiers se dit
  « toute la journée », ou du premier au dernier jour.
- Partage public (`FolderAction` `gt=pub`, `perm=r`) des agendas et des dossiers de fichiers,
  sous `zimbraPublicSharingEnabled` ; ses adresses (REST, `.ics`, `.html`, `webcals:`) et la fin
  d'un accès (`expiry`). L'invitation d'une adresse extérieure suit `zimbraExternalSharingEnabled`,
  comme Classic.
- Recherche : les filtres des résultats (`ZmSearchResultsFilterPanel`), en liens qui réécrivent la
  requête, et les opérateurs `pj:` (`attachment:`, avec les alias du serveur, `AttachmentQuery`),
  `taille:` (`larger:` et `smaller:`, en octets), les états de `ZmParsedQuery.IS_VALUES` sauf ceux
  des adresses du compte, et l'exclusion par `-` devant tout opérateur. Les types de pièce jointe
  offerts sont une liste fixe ; Classic ne montre que ceux de la boîte (`BrowseRequest`).
- Tâches : le tri de la liste (`ZmTaskListView._sortColumn` : `taskDue*`, `priority*`,
  `taskStatus*`, `taskPercCompleted*`, `subj*`), gardé par liste dans `zimbraPrefSortOrder`. Le
  front trie lui-même, l'état dans l'ordre du serveur (`TaskHit.Status`). Une liste sans choix
  suit l'échéance ; Classic reprendrait le dernier tri d'une recherche de tâches (`TKL-main`).
- Agenda : dupliquer un rendez-vous (`ZmCalViewController.duplicateAppt`), pièces jointes
  comprises, reprises de l'invitation (`mp` avec `mid` de l'invitation).
- Agenda : répondre à une invitation avec un mot à l'organisateur, ou sans le prévenir
  (`SendInviteReply` avec `m`, ou `updateOrganizer=0`). L'objet suit celui du serveur, sans sa
  coquille (`ZsMsg_fr` écrit « À confirmé »).
- Agenda : les participants facultatifs (`OPTIONAL_PERSON` de `ZmApptEditView`, rôle OPT), avec
  les suggestions de contacts comme pour les obligatoires. Modifier un rendez-vous ne change plus
  un facultatif en obligatoire.
- Raccourcis de Classic qui manquaient (`ZmKeyMap` : `GOTO_*`, `NEXT_UNREAD`, `SELECT_ALL`,
  `MOVE_TO_JUNK`, `PRINT`) : G puis 1 à 5 pour les modules, G puis R pour les réglages, ? pour
  l'aide, Maj+J et Maj+K, Maj+X, !, ⌘P. Ils sont dans l'aide et dans la palette. La palette offre
  aussi « Créer une étiquette ».
- Contacts : la fiche complète de Classic (`ZmEditContactView`). Plusieurs adresses e-mail, numéros,
  adresses postales, sites, dates et champs personnalisés, chacun de son type, et le reste du nom
  (civilité, deuxième prénom, suffixe, nom de jeune fille, alias). Les attributs sont numérotés
  comme Classic les numérote. Une liste modifiée est réécrite en entier sur les noms que le serveur
  a, un attribut à plusieurs valeurs compris ; un attribut que le front ne gère pas n'est jamais
  écrit. Une date sans l'année (`--MM-JJ`) reste telle quelle.
- Courrier : un dossier personnel se déplace, par son menu (« Déplacer ce dossier… », la palette
  sur les endroits possibles) ou en le glissant dans la colonne, sur le titre « Dossiers » pour la
  racine (`FolderAction` `op=move`). Les endroits suivent `ZmFolder.mayContain` de Classic ; le
  serveur juge en dernier, et ses refus sont dits en français.
- Code source : un lien au pied de la page de connexion et dans Réglages › Aide, comme l'article
  13 de l'AGPL le demande. Il mène au dépôt public de zcs-ng-front, au commit du binaire quand il
  est connu. `-code-source` le règle (`{commit}` y devient le commit), en http ou https
  seulement ; une adresse vide est refusée.
- Correcteur : `cmd/zcs-ng-spell` répond à mailboxd comme `aspell.php` (même formulaire, même réponse
  `mot:sugg1,sugg2`, même découpage des mots), à la place d'Apache et de PHP. Le moteur est aspell, lancé
  sans shell et gardé ouvert par dictionnaire ; les noms de dictionnaire sont contrôlés contre sa liste.
  Le service prend le socket que systemd tient sur 127.0.0.1:7780, répond sur `/healthz`, relance
  une fois un moteur mort pendant son attente, refuse de tourner en root, et ne journalise que des
  nombres, jamais le texte. `-sante` vérifie un service en marche, mot fautif compris. Conception et
  écarts voulus avec `aspell.php` : [docs/correcteur.md](docs/correcteur.md).
- Réglages : « Comptes externes », les comptes POP et IMAP de Classic (ZmAccountsPage,
  ZmDataSource ; `CreateDataSource`, `ModifyDataSource`, `TestDataSource`, `DeleteDataSource`,
  `ImportData`, `GetImportStatus`). La liste dit pour chacun le serveur, la sécurité, le dossier,
  la relève en vigueur et le dernier échec. Le formulaire n'offre que SSL/TLS et STARTTLS, vers
  une adresse publique et les ports standards, sauf exceptions de l'exploitant. Un compte fait
  ailleurs sans chiffrement est signalé, et ne s'enregistre de nouveau qu'avec l'un des deux. Un
  nouveau compte va dans un dossier neuf, à la racine (`l=-1`). Le mot de passe est redemandé
  quand le serveur, le port, la sécurité ou l'utilisateur changent ; le test part toujours avec
  celui qui est tapé. Le front vérifie les droits de la classe de service
  (`zimbraFeaturePop3DataSourceEnabled`, `zimbraFeatureImapDataSourceEnabled`) avant d'offrir et
  avant chaque écriture. Tests, relèves à la demande et enregistrements avec mot de passe sont
  bornés ensemble, dix par quart d'heure et par compte (`internal/httpsec`). Comme dans Classic,
  l'intervalle de relève n'est pas écrit : la page dit celui en vigueur, ou « Aucune relève
  automatique ». L'IMAP est en import seul par défaut, alors que Classic synchronise dans les deux
  sens : c'est un choix de prudence, une suppression ici ne doit pas supprimer là-bas sans qu'on
  l'ait voulu. Les deux sens se choisissent à la création, sur une case qui l'explique. Le proxy
  d'images partage désormais la liste des adresses refusées, qui compte en plus les plages de
  documentation et quelques plages IPv6 réservées.
- Fichiers : « Envoyer le lien », celui de Classic. L'icône de lien d'une fiche ouvre un message
  avec le nom du fichier en objet et son adresse en tête du corps, avant la signature, sans pièce
  jointe. L'adresse est celle que le serveur sert : l'adresse REST du compte (`GetInfo`) suivie du
  chemin du dossier, ou celle d'un dossier partagé avec le compte. Sauf si le dossier est partagé
  au public, le panneau dit que seules les personnes qui ont le droit de le lire pourront ouvrir le
  lien, ce que Classic demande de confirmer. Dans une colonne de lecture étroite, Télécharger et
  Nouvelle version gardent leur flèche et leur titre, pour que la barre tienne sur une ligne.
- Contacts : l'export et l'import en CSV de Classic. « Exporter », en tête d'un carnet, propose
  vCard puis les formats CSV du serveur (`GetAvailableCsvFormats`), dans l'ordre et sous les noms
  de Classic ; le fichier porte le nom du carnet. « Importer » prend aussi un .csv : le serveur en
  devine le format d'après sa première ligne (`ImportContacts`), comme pour Classic. Le front lit le
  fichier en UTF-8, en UTF-16 s'il le dit, en Windows-1252 sinon, celui d'Outlook : le serveur, qui
  devine l'encodage d'un fichier reçu directement, lit en UTF-8 celui d'une demande d'import. Un
  fichier vide ou une colonne sans nom sont refusés avec un mot.
- Un message ouvert depuis une recherche en surligne les mots, comme la zimlet de surlignage de
  Classic : dans le texte du corps, HTML ou brut, jamais dans une adresse ni un attribut. Les mots
  entiers sont marqués, et un `*` final prend le début d'un mot. Les opérateurs (`de:`, `dans:`…)
  et les mots niés (`-mot`, `not mot`) ne le sont pas. Les accents et la casse ne comptent pas,
  comme dans l'index de Zimbra : « ete » marque « Été », ce que Classic manque. Une citation qui
  contient un mot s'ouvre, et le volet descend jusqu'au premier quand il est plus bas que l'écran.
- La réponse automatique se complète comme dans Classic. Pour les expéditeurs extérieurs au
  domaine : le même message, un autre message à tous, un autre à ceux qui ne sont pas dans les
  contacts, ou aucune réponse. « Bloquer l'agenda » pose un rendez-vous « Absent du bureau » sur
  les jours de l'absence, affiché absent ou occupé. Le rendez-vous est remplacé à chaque
  enregistrement tant que l'absence n'est pas finie. Son identifiant est gardé là où Classic garde
  le sien (`zimbraPrefOutOfOfficeCalApptID`, dans les métadonnées de la boîte) : chacun des deux
  remplace celui de l'autre.
- Le menu d'une adresse gagne « Mails envoyés à » (le « Rechercher les mails envoyés à » de
  Classic), « Copier l'adresse » et « Créer un filtre pour les mails de », qui ouvre le formulaire
  rempli. La démo cherche aussi `à:` et `tofrom:`.
- Sous « Plus », dans les outils de chaque message : modifier comme nouveau (le message rouvert en
  nouveau brouillon, destinataires, objet, corps et pièces jointes, sans lien avec l'original),
  transférer en pièce jointe (le message part entier, en `message/rfc822`) et rediriger (il
  repart tel quel, son expéditeur d'origine gardé, après une confirmation qui nomme les
  destinataires), comme les actions de Classic.
- Marquer comme lu dès l'ouverture, après quelques secondes, ou jamais, comme Classic
  (`zimbraPrefMarkMsgRead`, carte Lecture des réglages, valable pour Classic). Avec un délai, une
  conversation quittée avant la fin, par la liste ou au clavier, reste non lue ; avec « jamais »,
  seule la touche U la marque.
- Carnet d'adresses dans la rédaction, comme « Sélectionner des adresses » de Classic : un bouton
  de la ligne À ouvre une recherche dans un carnet, partagé ou non, ou dans l'annuaire ; chaque
  adresse s'ajoute en À, Cc ou Cci, ou s'en retire, et la boîte reste ouverte pour en choisir
  plusieurs. Un contact à plusieurs adresses donne une ligne par adresse. Les groupes de contacts
  n'y sont pas : une recherche ne donne pas l'adresse de leurs membres.
- Tri de la liste, par dossier, comme Classic : un menu en tête de liste range par date, objet,
  pièce jointe, suivi, priorité ou non lus, et, dans la liste par message, par expéditeur (par
  destinataire dans les envoyés et les brouillons) et par taille. Le choix est gardé pour le
  dossier dans la préférence de Classic (`zimbraPrefSortOrder`), qui le reprend, et l'inverse.
  Le bouton se colore quand la liste n'est pas dans l'ordre habituel. Les recherches, les
  étiquettes, les suivis et les dossiers partagés restent par date : Classic ne garde rien pour
  eux. Un ordre que le serveur refuse laisse l'ordre habituel. La colonne de la liste s'élargit de
  32 px pour que le bouton ne coupe pas le nom du dossier.
- Rappel de pièce jointe oubliée, comme la zimlet « Alerte de pièce jointe » de Classic : à
  l'envoi, immédiat ou programmé, si ce que l'utilisateur a écrit parle d'un fichier joint
  (« ci-joint », « pièce jointe », « en PJ », « je vous joins », « en annexe », « attached »…) et
  que le message n'en porte aucun, une boîte le dit et propose « Joindre un fichier » ou
  « Envoyer quand même ». La citation, le message transféré et la signature ne comptent pas ; une
  image dans le texte vaut pièce jointe. Le réglage est celui de la zimlet, dans la carte
  Rédaction, et vaut pour Classic. Classic cherche le seul mot « joindre », qui prend aussi
  « me joindre au téléphone » : le front cherche des tournures.
- Un message HTML part dans la police, la taille et la couleur du compte, comme de Classic : le
  corps est enveloppé dans le même `<div style>`, une seule fois, même pour un brouillon rouvert
  ou une réponse. La rédaction s'ouvre dans cette police ; une couleur autre que le noir s'y
  affiche sur une feuille claire, comme en lecture.
- Tableaux : une grille choisit lignes et colonnes, jusqu'à 8 × 8 ; dans un tableau, le même
  bouton ajoute ou supprime une ligne, une colonne, ou le tableau.
- Source HTML : le message s'écrit aussi en HTML, que le serveur nettoie avant de le rendre à
  l'éditeur. Les images y sont marquées, et reprennent leur place au retour.
- Rappels d'agenda sur téléphone : l'encadré se place en bas, au-dessus des onglets et du
  bouton d'écriture, et tout en bas pendant la lecture. En haut, il cachait les boutons de la
  lecture.
- En lecture, un lien qui affiche une adresse mais mène à un autre site le dit : au survol, au
  focus clavier, et toujours sur un écran tactile, un repère discret donne le site réel. Les liens
  de suivi des newsletters (Mailchimp, Brevo, Mailjet, SendGrid…) ne le déclenchent pas, et les
  redirections qui nomment leur cible (Safe Links, Google, Proofpoint) sont lues jusqu'au bout.
  C'est un confort, pas une protection : un mail fait pour cela peut encore cacher son propre
  texte.
- Le front se lance sous systemd : `-ecoute systemd` (socket TCP ou Unix passé par systemd),
  `-proxy unix`, `-zimbra-ca`, `-sante` et `-montrer-source`, et la sonde `/healthz/zimbra`, qui dit
  si Zimbra répond au front, certificat vérifié.
- Option `-images-proxy` : les images distantes qu'on demande à voir passent par le front, qui
  cache à l'expéditeur l'adresse IP du lecteur et son navigateur. Seules les images publiques, en
  PNG, JPEG, GIF, WebP ou AVIF, de 5 Mo au plus, sont servies, et la CSP du corps n'autorise plus
  aucune autre adresse. Désactivée par défaut : le serveur doit pouvoir sortir en HTTP et HTTPS.

### Modifié

- **Essais Go : les bornes de temps tiennent sur un poste chargé.** L'essai qui garde la lecture
  du HTML linéaire (GO-2026-6860) compare le temps de 2 Mo à celui de 256 Ko, au lieu de 8 Mo à
  l'horloge ; il échoue toujours avec l'ancien analyseur. Les autres bornes de coût du webmail
  sont étendues dix fois sous le détecteur de courses, sans être retirées. Le code livré ne
  change pas.

### Corrigé

- Partage : le dialogue nomme « Public » un accès public, au lieu de son identifiant.
- Liste : le choix du tri d'un dossier demande le jeton du formulaire, comme les autres
  écritures.
- Agenda : une salle, un équipement ou un participant dont le serveur ne connaît pas l'agenda
  sur le créneau (GetFreeBusy répond `n`, un agenda que le compte ne peut pas lire) est dit
  « Disponibilité inconnue », et non plus « Libre » ou « Disponible ». De même quand les
  disponibilités ne se lisent pas.
- Le limiteur des connexions vit dans `internal/httpsec`, prévu pour être commun avec la console,
  les règles en paramètre. Sa table bornée garde, quand elle est pleine, les comptes en cours :
  elle retire d'abord ceux qui ont échu, puis le moins récemment touché de ceux qui ne bloquent
  personne, et un compte arrivé à sa limite seulement s'il ne reste que ceux-là. Un nouvel essai
  n'est jamais refusé faute de place. En IPv6, la règle par adresse compte par /48 et le couple
  par /64 ; une adresse IPv4 écrite en IPv6 compte comme elle-même.

- Les dates des mails suivent le fuseau du compte, et non plus celui du serveur du front : la
  liste, la lecture, l'impression, l'en-tête d'une citation, le bandeau d'une invitation, les
  fichiers et les mots de passe d'application ; « Hier » est la veille du compte. Classic écrit ces
  dates dans le fuseau du navigateur et son agenda dans celui du compte : le front, qui compose ses
  pages sur le serveur, ne connaît que le second.
  L'heure d'un envoi programmé et les jours de la réponse automatique se lisent aussi dans ce
  fuseau. Le front garde le fuseau de chaque session une minute, au lieu de le redemander au
  serveur à chaque date de l'agenda.
- L'encadré des rappels ne cache plus le bouton Enregistrer d'un formulaire de tâche ou de
  contact : sur grand écran, il passe à gauche, comme pendant la rédaction ; sur téléphone, le
  formulaire garde en bas la place de l'encadré.
- Le jour d'un rappel ne se trompe plus d'un la nuit du changement d'heure de printemps (« Demain »
  devenait « Aujourd'hui »).
- Sur téléphone, le pied de la rédaction tient en deux lignes : l'envoi et les pièces jointes,
  puis les options avec les deux boutons du brouillon. La corbeille passait seule sur une troisième
  ligne. Sous 360 px, les deux boutons du brouillon passent ensemble à la ligne.
- Le titre d'une semaine de l'agenda écrit « 1er » pour le premier du mois, comme la liste.
- La réponse automatique s'arrête à la fin de son dernier jour, comme Classic l'écrit (23:59:59).
  Le front la faisait s'arrêter au début de ce jour, qui restait sans réponse.
- L'agenda, les contacts et les tâches suivent ce qui change ailleurs, sur un téléphone par
  exemple. Il fallait quitter la page et y revenir.
- Une réponse rapide part de l'adresse du persona dont elle porte la signature. Elle partait de
  l'adresse principale.
- Dans la corbeille, Supprimer n'est plus proposé : le geste ne faisait rien et annonçait pourtant
  une suppression.
- Quand aucune conversation ne suit celle qui part, l'adresse revient à la liste ou à la recherche.
- Sur téléphone, une annonce ne couvre plus les onglets du bas, et la section ouverte des réglages
  reste visible.
- Le lien vers les partages reçus, dans Fichiers, ouvre la bonne section.
- Un fichier d'un sous-dossier de partage redevient modifiable, selon les droits réels donnés par
  Zimbra. La 0.2.2 l'ouvrait en lecture seule.
- L'émetteur réel d'un message, son adresse d'expédition et l'organisateur d'un événement
  viennent du serveur, plus d'un cookie. Une adresse d'expédition que Zimbra ne liste pas pour le
  compte (compte, alias, adresses autorisées, personas, délégations) est refusée avant l'envoi, et
  un événement ne s'écrit pas sans que le serveur ait confirmé le compte.
- La clé qui protège les jetons de session de l'éditeur ne dérive plus du secret partagé avec
  Document Server : `-office-cle` devient obligatoire avec `-office`.
- Le jeton que Document Server envoie pour lire un fichier doit nommer l'adresse demandée : un
  jeton vu dans un journal n'ouvre plus un autre document.
- Un transfert garde les images du corps du message transféré : l'éditeur les montre, et Zimbra
  les recopie dans le message envoyé. Elles étaient perdues, seules les pièces jointes suivaient.
- Une réponse en texte brut ne cite plus la signature du message : ni les blocs que les clients
  marquent, comme en HTML, ni ce qui suit sa dernière ligne « -- », quand c'est court.
- Un brouillon rouvert garde les images de son corps, enregistré autant de fois qu'il le faut :
  elles étaient perdues au premier enregistrement.
- Retirer une pièce jointe d'un brouillon rouvert ne bloque plus ni l'enregistrement suivant, ni
  l'envoi. Zimbra renumérote les pièces restantes, et le front les demandait sous leur ancien
  numéro : il les retrouve désormais par leur nom et leur taille.
- Une image du corps dont le Content-ID contient « @ » s'affiche en lecture et suit le transfert.
  Zimbra écrit ce « @ » `&#64;` dans le HTML, et le front ne reconnaissait pas l'image : elle
  passait dans les pièces jointes. Le cas est courant : la plupart des clients mettent un « @ » dans
  leurs Content-ID.
- Un mail dont on affiche les images ne peut plus marquer lu un autre message. Son CSS pouvait
  appeler une adresse du front (`url(/ng/d/2/m/5)`), que le navigateur chargeait avec les cookies
  du lecteur. Images affichées, le CSS d'un mail n'accepte plus que des images distantes ou
  `data:`. Et une conversation ne passe à lu que si l'utilisateur l'ouvre, pas si une image ou une
  feuille de style la demande.
- Sur téléphone, la visionneuse des pièces jointes montre le nom du fichier en entier : le bouton
  Imprimer, qui le coupait, n'y figure plus. Le fichier téléchargé s'imprime depuis le téléphone.

## 0.2.2 — 2026-11-06

### Ajouté

- La Corbeille des contacts, des tâches et des fichiers se replie aussi.
- La Corbeille replie les dossiers qu'elle contient, comme les sections de la colonne, et s'en
  souvient.
- La corbeille de l'agenda se replie, ses actions restent visibles, et elle se vide d'un bouton.
  Seuls les agendas partent : Zimbra n'a qu'une corbeille par compte, et le reste n'y change pas.

### Corrigé

- Un message joint (`message/rfc822`) disparaissait de la liste des pièces, sauf s'il était déclaré
  `attachment` : le mail perdait sa pièce, ou s'affichait vide s'il ne contenait rien d'autre. Il
  reste désormais une seule pièce, au format `.eml` ; ce qu'il contient n'est plus listé à part,
  comme dans Classic.
- La lecture des styles d'un mail a désormais un budget par message, estimé avant de la lancer.
  Au-delà, le mail s'affiche sans ses styles.
- `golang.org/x/net` passe en v0.62.0, pour deux failles qui nous concernent : le repli du texte
  cité pouvait prendre une minute sur un mail de 8 Mo construit pour cela (GO-2026-6860), et un
  défaut d'écriture du HTML touchait le corps replié (GO-2026-6866).
- Sans compte, le contrôle CSRF lisait un formulaire entier avant de le refuser : 100 Mo finissaient
  sur le disque. Les corps multipart sont plafonnés à 33 Mo, et les formulaires ont un délai de
  lecture.
- L'éditeur de documents tirait ses droits du dossier de l'adresse et son identité d'un cookie. Les
  deux viennent désormais du serveur. Un fichier d'un sous-dossier de partage s'ouvre en lecture.
- Un lien forgé pouvait envoyer un bouton de la page vers une autre action.
- Une adresse contenant `/static/` retirait la protection contre la mise en cache d'une page.
- Le retour après connexion refuse les caractères de contrôle, et une session garde huit flux
  d'événements au plus.

## 0.2.1 — 2026-11-06

### Ajouté

- Aide dans les réglages : fonctionnement de la recherche, critères et tous les raccourcis, à
  retrouver aussi en tapant « aide » dans la palette.

### Corrigé

- Certaines feuilles de style mal formées empêchaient l'affichage du corps d'un mail : il s'affiche
  désormais.
- Un mail dimensionné sur sa fenêtre (`height:100%`, `100vh`) faisait grandir son cadre sans fin,
  et son contenu disparaissait de l'écran.

## 0.2.0 — 2026-11-05

Première version repérée : tout ce qui existe jusqu'ici.

### Ajouté

**Courrier**
- Fil complet d'une conversation, texte cité replié, HTML nettoyé dans une iframe sandbox, images
  distantes à la demande, expéditeurs de confiance.
- Liste : filtres, pagination au défilement, sélection multiple, annulation, glisser-déposer vers
  les dossiers et les étiquettes, bouton et clic droit sur chaque ligne.
- Dossiers : créer, renommer, supprimer, sous-dossiers, vider ; étiquettes multiples, créées à la
  frappe.
- Rédaction : panneau flottant, réponses, transfert, brouillons, envoi annulable, destinataires en
  pastilles, pièces jointes par dépôt, envoi sous une autre adresse.
- Personas : adresses d'envoi, signatures nommées, et choix automatique selon l'adresse qui a reçu
  le message.
- Créer une tâche ou un filtre depuis un mail, par « Plus d'actions », la palette ou le clic droit.
- Palette ⌘K : recherche, actions selon le contexte, opérateurs, contacts.
- Mise en page mobile, avec tiroir et glisser pour archiver.
- Mises à jour en direct : le serveur prévient, le navigateur recharge ce qui a changé.

**Filtres**
- Toutes les conditions de Classic, sauf les réseaux sociaux et les communautés.
- Filtres sur les messages envoyés, et application d'un filtre à un dossier existant.
- Un filtre que le front ne sait pas décrire reste intact, et la liste dit pourquoi.

**Autres modules**
- Agenda : vues, événements, séries complètes, invitations, partages.
- Contacts : carnets, fiches, groupes, annuaire, import et export vCard.
- Tâches : listes, fiches, filtres, échéances.
- Fichiers : le porte-documents de Zimbra, versions, dépôt, partage ; joindre un fichier à un mail.
- Documents : édition par l'extension de Zimbra, ou directement par Document Server avec `-office`.
- Partages reçus et donnés, acceptation depuis le mail qui les annonce.
- Réglages en deux colonnes : général, personas, signatures, filtres, absence, partages, confiance.

### Sécurité

- Corps HTML lu depuis la partie d'origine, puis nettoyé par le front avec une liste blanche, au
  lieu de la version filtrée par Zimbra : feuilles de style conservées, et limites sur leur taille,
  leur imbrication et leurs sélecteurs.
- Jeu de 72 messages hostiles rejoué par les tests (`internal/web/testdata/hostile-mail.txt`).
- Adresse du client transmise à Zimbra (`X-Forwarded-For`), derrière les proxys déclarés par
  `-proxy`.
- Limiteur de tentatives de connexion : par couple, par adresse et par compte.
- Aucune page gardée dans le navigateur par htmx, pour qu'un compte ne voie jamais celles d'un autre.

### Modifié

- Dans la palette, Entrée sur un texte lance la recherche, qui passe en tête des résultats. Un
  résultat ouvert depuis la palette garde la liste filtrée.
- Dans « Plus d'actions », un texte qui ne désigne aucune action propose la recherche.
- Un geste sur un mail coché vaut pour toute la sélection, et une touche prend la sélection d'abord.

### Corrigé

- Une action n'allume plus tous les boutons qui n'apparaissent qu'au survol.
- Sur plusieurs mails cochés, le bouton d'une ligne, ceux de la fiche et les touches E, S, U et #
  n'agissaient que sur un mail et perdaient la sélection.
- Newsletters : classes utilitaires, colonnes et couleurs des modèles courants.
- Contour de focus coupé dans les formulaires qui défilent.

### Limites connues

- Personas, signatures et nouvelles formes de filtres n'ont tourné que sur la démo et un faux
  serveur.
- La règle de persona par dossier est conservée, mais pas appliquée.
- La connexion ne connaît que le mot de passe : ni double authentification, ni SSO.
- Les tâches créées depuis un mail ne reprennent pas ses pièces jointes.
