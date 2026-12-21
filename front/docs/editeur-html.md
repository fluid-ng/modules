# Éditeur HTML complet

Conception, avant le code. Elle répond au point 4 des « dix indispensables » : l'éditeur de la
rédaction doit offrir ce que celui de Classic offre au quotidien. Le code ne suit que si la
conception tient **sans dépendance lourde**, et toute bibliothèque obéit à la règle des 8 jours.

## Ce qui existe

La rédaction est un `div contenteditable` (`#r-texte`) dans la page de l'application. Sa barre
offre gras, italique, liste à puces et lien. S'y ajoutent les images collées ou insérées
(point 3), le choix HTML ou texte (la conversion passe par le serveur), les signatures qui suivent
l'expéditeur, l'enregistrement du brouillon au fil de l'eau et l'envoi annulable. Le corps part
par un champ caché, et le serveur le nettoie avant l'envoi (`policySend`, liste blanche
bluemonday).

## Ce que Classic offre

La barre de TinyMCE dans Classic (`ZmHtmlEditor.js`), dans l'ordre :

| Groupe | Commandes |
|---|---|
| Texte | police, taille, style de paragraphe (titres, paragraphe, préformaté) |
| Forme | gras, italique, souligné, barré, effacer la mise en forme |
| Couleurs | couleur du texte, couleur de fond |
| Blocs | retrait −, retrait +, liste à puces, liste numérotée, citation |
| Alignement | gauche, centre, droite, justifié |
| Insertion | image, lien, émoticônes, caractères spéciaux, filet, tableau |
| Divers | sens d'écriture (si réglé), annuler, rétablir, coller en texte, source HTML |

Les émoticônes et les caractères spéciaux ont aujourd'hui leur palette dans chaque système
(⌃⌘Espace, Win+.) : ils ne sont pas repris.

## La contrainte qui décide : la CSP de la page

La page de l'application interdit les styles en ligne (`style-src 'self'`). C'est voulu, et cela
la protège. Mesuré dans Chrome, dans `#r-texte` :

| Moyen | Couleur appliquée ? |
|---|---|
| `execCommand('foreColor')`, qui pose un `<span style="color:…">` | non |
| `setAttribute('style', 'color:…')` | non |
| `element.style.color = …` (CSSOM) | oui |

Le HTML produit serait juste et partirait bien, mais **l'auteur ne verrait ni ses couleurs, ni ses
tailles, ni ses alignements**. C'est déjà le cas aujourd'hui pour le texte cité d'une réponse : il
garde ses styles à l'envoi, et les perd à l'écran. Il y a trois façons de s'en sortir :

1. **Relâcher la CSP de la page** (`'unsafe-inline'`) : refusé, c'est la page de l'application,
   avec la session.
2. **N'écrire que des attributs HTML 4** (`<font color face size>`, `align`) : ils s'affichent sans
   style. Mais la couleur de fond, les retraits et une partie des alignements n'ont pas d'attribut,
   et chaque moteur choisit lui-même entre attribut et style.
3. **Mettre l'éditeur dans un cadre** servi par le front avec sa propre CSP, qui permet les styles
   en ligne et interdit tout script. C'est ce que fait déjà la lecture (`/corps`).

## Les possibilités

| | A. Page, attributs HTML 4 | **B. Cadre, `execCommand`** | C. Cadre, Squire | D. TinyMCE, Tiptap, Lexical |
|---|---|---|---|---|
| Dépendance | aucune | **aucune** | Squire 2.4.10, MIT, 21/10/2026 | lourde : TinyMCE 8 fait 12,5 Mo décompressé, sous GPL ou licence commerciale ; Tiptap et Lexical sont des cadres à paquets multiples |
| Ce qu'on voit = ce qui part | non (fond, retraits) | **oui** | oui | oui |
| Tableaux | à écrire | **à écrire** | à écrire | fournis |
| Même balisage d'un moteur à l'autre | non | non : normalisé par le nettoyage serveur | oui | oui |
| Annuler / rétablir | natif | **natif** | le sien | le sien |
| Travail | petit | **moyen** | moyen + relecture et suivi de Squire | gros, et chaîne de construction |

**Choix : B.** `execCommand` n'a plus de spécification active, mais les trois moteurs l'implantent,
et aucun n'en annonce le retrait. Ses différences de balisage (`<b>` contre
`<span style="font-weight">`) ne gênent pas : le serveur nettoie et normalise tout corps avant
l'envoi, et toutes les propriétés en jeu sont dans sa liste blanche (`color`, `background-color`,
`font-family`, `font-size`, `text-align`, `text-decoration`, `margin-left`, `direction`). C reste la
solution de repli si un moteur donne un balisage inutilisable. Le critère : un essai de la grille
plus bas qui échoue dans un moteur, et que le code ne peut pas rattraper. Squire est alors la seule
bibliothèque légère pensée pour le courrier, et elle passe déjà la règle des 8 jours.

## Le cadre

- **Route** : `GET /ng/redaction/zone` sert une page minimale, `<body contenteditable>` et sa
  typographie par défaut, en ligne. Sa CSP : `default-src 'none'; style-src 'unsafe-inline';
  img-src data: <origine>/ng/enligne/; font-src 'none'; connect-src 'none'; form-action 'none';
  base-uri 'none'; frame-ancestors 'self'`. Les images du brouillon passent par un chemin à elles,
  `/ng/enligne/{msg}/pj/{part}`, le seul que le cadre charge : un `url(/ng/d/…)` collé ou cité
  n'atteint ni le front ni ailleurs. Un cadre `srcdoc` ne convient pas : il hérite de la CSP de la
  page, et les styles y resteraient bloqués.
- **Pilotage** : le cadre porte `sandbox="allow-same-origin"`, sans `allow-scripts`. Rien ne
  s'exécute dedans, même un HTML collé qui porterait un `onerror`. La page, de même origine, le
  remplit, lit sa sélection et appelle `execCommand` sur son document. Ses écouteurs (saisie,
  clavier, collage) se déclenchent dans Chrome ; **dans WebKit (Safari), aucun** ne se déclenche
  sur le document d'un cadre au bac à sable sans `allow-scripts`, pas même un événement
  personnalisé. La page lit donc le cadre toutes les demi-secondes (`setupFrame`, `WATCH_DELAY`) :
  le contenu a changé, le brouillon part et la taille se règle, comme sur `input` ; la sélection a
  bougé, la barre la suit, comme sur `selectionchange`. La fermeture lit le cadre une dernière
  fois. Sous Chrome, l'écouteur a déjà agi quand la lecture passe (`seen`), elle n'a en général rien à
  faire, mais elle voit une image insérée avant la fin de son envoi et le texte rendu après un envoi
  manqué : le brouillon part un peu plus tôt.
  Sous WebKit restent hors d'atteinte, faute d'écouteur : ⌘↵ et ⌘⇧↵ (le bouton envoie),
  Échap et ⌘S depuis le corps (`relayKey`), « Coller en texte » et le collage d'une image, ⌘K
  (boîte de lien), la fermeture de la palette et des boîtes au clic dans le texte. Essayé dans
  WebKit seulement (`essais/navigateur/brouillon-cadre.json`) ; sous Chrome, les écouteurs se
  déclenchent et la lecture n'y a pas été mesurée.
- **Sélection** : un bouton de la barre ne prend pas le focus (`mousedown` → `preventDefault`) ;
  la sélection du cadre reste donc celle sur laquelle la commande agit. Quand le focus a quitté le
  cadre (une liste de la barre, la palette au clavier, une boîte de fichier), la plage gardée est
  rétablie. Elle est relevée à chaque commande, sur `selectionchange`, `mouseup`, `keyup` et
  `input`, et par la lecture périodique du cadre (voir **Pilotage**) : WebKit ne déclenche aucun
  de ces écouteurs depuis ce cadre sans scripts.
- **Listes au clavier** : un choix fait au clavier dans une liste de la barre laisse le focus à la
  liste, la commande s'appliquant quand même au texte. Sinon, la frappe suivante (« 18 » pour
  18 pt) tomberait dans le texte, sur la sélection. À la souris, le texte reprend le focus.
- **Thème** : la page passe au cadre le thème clair ou sombre (`data-theme` sur son `<html>`), pour
  le texte par défaut. Les couleurs choisies par l'auteur restent les siennes.
- **Hauteur** : le cadre remplit la zone de texte et défile lui-même ; le panneau ne change pas.
- **Raccourcis** : ⌘B, ⌘I, ⌘U, ⌘Z et ⇧⌘Z restent natifs dans le cadre. ⌘Entrée (envoyer) et Échap
  (fermer) sont relayés à la page.

Tout ce que fait aujourd'hui `redaction.js` sur `#r-texte` passe sur le document du cadre :
contenu (`hasContent`, `bodyOut`), signatures, curseur et collage d'images, conversion vers le
texte, brouillon rouvert. C'est la phase 1, sans fonction nouvelle, pour qu'une régression se voie
seule.

## Les commandes

| Commande | Moyen | Balisage attendu |
|---|---|---|
| Gras, italique, souligné, barré | `bold`, `italic`, `underline`, `strikeThrough` | `<b>`, `<i>`, `<u>`, `<strike>`, ou leur `span` |
| Police | `fontName`, les douze familles de Classic sous leurs noms (`AjxMsg` fontFamilyBase1 à 12 : Sans Serif, Serif, Wide Block, Monospaced…) ; la première ligne, « Police », l'ôte | `<font face>` ou `font-family` |
| Taille | les douze tailles de Classic, de 8 à 48 pt : `fontSize` 7 marque la sélection, puis la marque reçoit sa taille en points, et en repli la plus proche des sept tailles HTML. Sur un simple curseur, la marque vient avec le texte tapé ensuite | `<font size="5" style="font-size: 18pt">` |
| Style de paragraphe | `formatBlock` : paragraphe, titre 1 à 3, préformaté | `<p>`, `<h1>`…, `<pre>` |
| Couleur du texte, du fond | `foreColor`, `hiliteColor` (`styleWithCSS` le temps de la commande), palette fermée de 16 couleurs plus « Par défaut ». « Par défaut » applique une valeur sentinelle, qui remplace celles de la sélection, puis la retire | `<font color>`, `background-color` |
| Listes | `insertUnorderedList`, `insertOrderedList` | `<ul>`, `<ol>` |
| Retraits | `indent`, `outdent` ; dans une liste, ils changent le niveau | `<blockquote>` ou `margin-left` |
| Citation | `formatBlock` `blockquote` ; dans une citation, le bouton la retire (`outdent`). Un retrait du navigateur est aussi un `<blockquote>`, mais à style fixe (`border: none`) : c'est ce qui les distingue | `<blockquote>` |
| Alignement | `justifyLeft`, `justifyCenter`, `justifyRight`, `justifyFull` | `text-align` ou `align` |
| Lien | boîte « adresse et texte » (bouton ou ⌘K dans le texte), puis `createLink`, ou `insertHTML` si le texte change ; sur un lien, la boîte le montre et propose de le retirer (`unlink`). « exemple.fr » devient https://exemple.fr, « nom@exemple.fr » un mailto | `<a href>`, http(s) et mailto seulement |
| Filet | `insertHorizontalRule` | `<hr>` |
| Tableau | grille de choix (jusqu'à 8 × 8), puis `insertHTML` ; dans une cellule, le même bouton propose d'insérer une ligne au-dessus ou au-dessous, une colonne à gauche ou à droite, ou de supprimer la ligne, la colonne ou le tableau | `<table border="1" cellpadding="3" style="width: 90%; table-layout: fixed; border-collapse: collapse">`, les réglages de Classic (`table_default_attributes`, `table_default_styles`) |
| Image | celle du point 3, passée dans le cadre | `<img src="cid:…">` à l'envoi |
| Effacer la mise en forme | `removeFormat` | — |
| Annuler, rétablir | `undo`, `redo`, la pile native du cadre | — |
| Coller en texte | bouton à bascule, comme dans Classic : tant qu'il est enfoncé, ce qui est collé entre comme du texte (`insertText`) | — |
| Source HTML | une zone de texte montre le HTML, les autres outils se grisent ; au retour, le serveur le nettoie comme un brouillon rouvert (`/redaction/format`, `vers=source`) avant de le remettre dans le cadre. Les images y paraissent sous une marque (`cid:fluid-ng-source-N`), pas sous leur `data:` ni leur adresse sur le front, que le nettoyage ôterait ; elles reprennent leur place au retour. Envoyé ou enregistré depuis la source, le message part tel qu'écrit, nettoyé à l'envoi | — |
| Sens d'écriture | gauche à droite, droite à gauche, sur les blocs que couvre la sélection (`dir`). Comme dans Classic, seulement si le compte le demande (`zimbraPrefShowComposeDirection`) | `dir` |

Les insertions faites par le code (image, tableau) passent par `insertHTML` et non par la manipulation
directe du DOM : la pile d'annulation native les connaît alors. Les lignes et colonnes d'un tableau,
le sens d'écriture et le retour de la source changent le DOM à la main : Annuler ne les défait pas.

Sur téléphone, la barre montre gras, italique, les deux listes, image et lien. Le bouton « Plus »
déplie le reste, sur quelques rangées.

La barre est un `role="toolbar"` : un seul arrêt de tabulation, que les flèches, Début et Fin
parcourent. La palette s'ouvre sur sa première teinte quand on l'ouvre au clavier ; les flèches s'y
déplacent, Échap la ferme et rend le focus à son bouton, sans fermer la rédaction. La barre montre
ce que porte le texte sous le curseur : boutons enfoncés (`aria-pressed`), police, taille et style.

À l'envoi, le corps perd ce que les commandes laissent derrière elles : les `style=""` que Chrome
vide en retirant un style, et les éléments que « Par défaut » laisse sans attribut.

## La police du compte

Classic écrit avec la police, la taille et la couleur du compte (`zimbraPrefHtmlEditorDefaultFontFamily`,
`…FontSize`, `…FontColor`), et envoie le corps HTML dans un `<div style>` qui les porte, avec
`dir="rtl"` si le compte écrit de droite à gauche (`ZmHtmlEditor._getDivContainerPrefix`, appelé par
`ZmComposeView._getEditorContent`). Le front fait de même (`internal/web/police.go`) :

- **à l'envoi** (tout de suite, après les 10 s, ou à l'heure programmée), le serveur enveloppe le
  corps HTML non vide, puis le nettoie avec `policySend`, qui garde l'enveloppe telle quelle. Le
  texte pur n'en a pas, comme dans Classic ;
- **les valeurs** viennent de GetInfo. Absente ou douteuse (une valeur qui sortirait de l'attribut
  ou ajouterait une déclaration), une préférence prend la valeur de Classic : `arial, helvetica,
  sans-serif`, `12pt`, `#000000` ;
- **un brouillon** s'enregistre sans elle : pas de GetInfo à chaque enregistrement. Rouvert, un
  brouillon qui l'a (un brouillon de Classic, un envoi programmé) la perd si c'est celle du compte ;
  une autre police reste, et l'emporte dans la nouvelle enveloppe. Une réponse ou un transfert garde
  dans la citation l'enveloppe de l'original, comme Classic ;
- **à l'écran**, la rédaction s'ouvre dans la police et la taille du compte. La couleur suit la
  règle de la lecture (`colorNeutral`) : un noir ou un gris foncé laisse le texte au thème ; une
  autre couleur met le texte sur une feuille claire, atténuée en thème sombre, comme un message
  coloré se lit.

## Sécurité

- Rien ne s'exécute dans le cadre (`default-src 'none'`, pas d'`allow-scripts`). Un HTML collé n'y
  peut ni lancer de script ni charger d'image, sauf celles du brouillon (`img-src data:
  <origine>/ng/enligne/`).
- Le corps est nettoyé par le serveur à chaque brouillon et à chaque envoi, comme aujourd'hui : le
  cadre n'est pas une frontière de confiance, c'est un affichage.
- La source HTML ne revient dans le cadre qu'une fois nettoyée par le serveur.

## Essais

- **Go** : une grille de balisages tels que les produisent Chrome, Safari et Firefox, pour chaque
  commande, passés par `policySend` : ce qui doit rester reste (couleur, fond, taille, police,
  alignement, retrait, tableau), ce qui ne doit pas passer tombe.
- **Navigateurs** : Chrome et WebKit, démo 7096, vrais clics sur chaque bouton de la barre. Le
  HTML du cadre est lu après chaque commande, puis le message envoyé est relu dans les Envoyés.
- **Phase 1** : les essais existants de la rédaction rejoués tels quels (brouillon, signature,
  images, conversion, envoi annulable), plus collage et raccourcis dans le cadre.

## Phases

1. **Cadre**, sans fonction nouvelle. C'est la plus délicate : tout `redaction.js` passe d'un
   élément de la page au document d'un cadre.
2. **Barre de Classic**, sauf tableaux et source : style de paragraphe, police, taille, couleurs,
   souligné, barré, liste numérotée, retraits, citation, alignements, filet, effacer, annuler,
   rétablir.
3. **Tableaux, source HTML, coller en texte, sens d'écriture.**

Chaque phase est un commit, essayé dans les deux moteurs avant le suivant. Les trois phases sont
faites, la troisième en deux commits : d'abord le lien (une boîte « adresse et texte », au lieu de
sélectionner une adresse déjà écrite), coller en texte et le sens d'écriture, puis les tableaux et
la source HTML.

## Questions ouvertes

- Le texte cité d'une réponse retrouvera ses couleurs à l'écran dès la phase 1 : c'est voulu, mais
  ses feuilles `<style>` restent écartées. Seuls les styles en ligne s'afficheront.
- `execCommand('fontSize')` ne connaît que 1 à 7, comme `<font size>`, quand Classic propose douze
  tailles en points (`AjxMsg.fontSizes`, de 8 à 48 pt). La marque intermédiaire décrite plus haut
  donne les douze : vérifié dans Chrome et WebKit, pas encore dans Firefox.
- Retirer la citation d'un paragraphe centré lui ôte son centrage : le navigateur l'avait porté
  sur la citation, et la retire avec elle.
