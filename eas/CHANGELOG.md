# Changelog

Les modules et leurs limites sont décrits dans le [README](README.md).

## Non publié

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
- Un mot de passe à changer s'annonce à la connexion.
- Réglages, Général : le rythme des nouveaux messages, pour ce navigateur. Par défaut, ils
  s'affichent dès leur arrivée.
- Un persona peut se choisir selon le dossier, sous-dossiers compris : réponses, transferts et
  nouveaux messages écrits depuis ce dossier. Les adresses comptent d'abord, comme dans Classic. La
  règle s'applique aux dossiers du compte ; un dossier partagé nommé dans Classic reste enregistré.
- En-têtes `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy` et `Permissions-Policy`,
  et HSTS en HTTPS.

### Corrigé

- ActiveSync : un rendez-vous avec un fichier joint dont la note n'a pas de version HTML, ou reçu
  par courriel avec sa version HTML, n'est plus refusé à chaque changement depuis le téléphone. La
  description en HTML repart telle qu'elle a été écrite, avec ses images, et non telle que Zimbra
  la nettoie pour l'affichage ; les images incluses gardent leur `Content-ID`, et un second texte
  (le pied d'une liste) devient un fichier joint. Une série sur des journées entières avec une date
  modifiée ou retirée arrive sur le téléphone. Une série avec une date retirée ne change plus de
  jour depuis le téléphone : la date reviendrait.
- ActiveSync : changer un rendez-vous depuis un téléphone garde ce que le téléphone ne montre pas —
  fichiers joints, description en HTML, catégories, lien, propriétés `X-`, autres rappels, réponses
  et rôles des participants —, pour la série comme pour une date seule. Une note changée sur le
  téléphone remplace aussi la description en HTML. Un rendez-vous qui ne peut pas être relu en
  entier n'est pas écrit : le téléphone reprend la version du serveur.
- ActiveSync : l'heure ou le rythme d'une série qui a des dates modifiées ne se change plus depuis
  un téléphone, parce que ces dates et leurs fichiers seraient perdus ; le téléphone reprend la
  version du serveur. Changer le rythme garde les dates exclues.
- ActiveSync : une série dont une date modifiée est donnée dans un fuseau horaire arrive sur le
  téléphone ; elle n'y apparaissait pas. Une telle date, importée avec sa série, se change aussi.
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
- L'émetteur réel d'un message écrit pour un autre et l'organisateur d'un événement viennent du
  serveur, plus d'un cookie.
- La clé qui protège les jetons de session de l'éditeur ne dérive plus du secret partagé avec
  Document Server : `-office-cle` devient obligatoire avec `-office`.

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
