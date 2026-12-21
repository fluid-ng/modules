# Les points d'accroche des plugins dans le webmail

Le webmail affiche deux points de l'API des plugins 1.0 (§ 5) : `message.action`, une entrée du menu « Plus » d'un message, et `panel`, un panneau latéral
ouvert sur un message ou seul. Le webmail ne rend que ce que le cœur lui donne : il n'appelle jamais un plugin, et ne lui donne jamais sa session.

## Ce que fait la page

- **La liste des points** est lue quand le menu « Plus » d'un message s'ouvre, une fois, et jamais à l'ouverture d'un message : rien ne part vers le cœur sans un
  geste. Le bouton « Plugins » du bandeau des modules ouvre le panneau sur les points qui n'ont pas besoin d'un message.
- **Un clic** appelle le serveur du webmail (`POST /plugins/{plugin}/{hook}`, jeton CSRF), qui appelle le relais du cœur avec la session de l'usager et dessine les
  blocs de la réponse dans le panneau, à mesure qu'ils viennent (voir plus bas). Un panneau qui n'a pas été fermé se ferme quand un autre
  message s'affiche : l'usager le rouvre.
- **Ce que le plugin reçoit** : l'objet (`type` `Email` et son identifiant JMAP), l'action du bloc cliqué et les champs du formulaire, bornés comme l'API le dit (20 champs, 4 000
  caractères). Rien d'autre.
- **Sans cœur qui les offre** (la source ne sait pas les plugins), le webmail ne montre ni bouton, ni panneau, ni entrée.

## La réponse en flux

Un plugin répond en blocs d'un coup, ou en flux : le cœur passe au webmail des événements `block`, `text.delta` (la suite d'un bloc `text` ou `chat` déjà envoyé,
nommé par son `id`), `end` ou `problem`. Le webmail les relaie au navigateur **à mesure**, en `text/event-stream` lu par `fetch` (un POST ne passe pas par
`EventSource`), avec ses propres événements : `debut` (le haut du panneau), `bloc` (un bloc dessiné), `texte` (le texte d'un bloc qui s'est allongé, dessiné
en entier depuis le texte reçu jusque-là), `fin` ou `probleme` (une phrase du webmail, selon le code du problème). Chaque donnée tient sur **une ligne** de JSON.
Le rendu n'est écrit qu'une fois, au serveur : le navigateur ne reçoit que du HTML dessiné et des phrases du webmail.

- **Le webmail ne se fie pas à son amont** : il rejuge chaque événement (`blocks.Stream`) : 200 blocs et 256 Kio pour toute la réponse, des identifiants uniques, et le
  texte d'un bloc jugé **entier à chaque delta** (une construction interdite coupée en deux deltas est prise au delta qui la complète, et celui-ci ne sort pas).
- **Les délais** : douze secondes au premier octet, un commentaire de maintien compris (un plugin qui garde le flux ouvert puis répond tard est entendu) ; cent
  vingt-cinq secondes en tout ; un commentaire de maintien toutes les quinze secondes vers le navigateur. Les textes qui s'allongent plus vite que dix fois par
  seconde sont réunis : le dernier mot n'est jamais retenu.
- **Les ressources** : deux réponses ouvertes à la fois par compte, soixante-quatre en tout (un flux garde une connexion au cœur jusqu'à 125 s) ; trente appels par
  minute. Un nouvel appel, la fermeture du panneau ou un autre message **abandonne** l'appel qui court : le flux du cœur est fermé, et un événement de l'appel
  abandonné qui arrivait encore est ignoré. Pas de reprise : un flux coupé se refait par un nouveau geste.
- **L'identifiant d'un bloc** n'est jamais un `id` de la page (le motif en admet qui visent htmx, « lecture » ou « redaction-zone ») : c'est un attribut
  `data-bloc-id`, cherché dans le panneau seulement ; un texte dans une liste s'allonge de même.
- **Le contexte** d'un appel est `{type, id}` (`Email` en 1.0) : les deux ensemble, ou aucun pour un panneau ouvert seul.

## Le rendu des blocs (`blocks/1.0`)

Le rendu n'a rien de propre au webmail : il lit le format et rien d'autre. Chaque texte est dessiné comme du texte. Le Markdown restreint d'un bloc `text` ou `chat`
est dessiné depuis son arbre ; un lien vers un message est un lien seulement si le compte a ce message (une requête pour tous les liens d'une réponse), sinon son
libellé est du texte. Un lien sortant (`url`) est HTTPS, sans nom ni mot de passe, avec un nom d'hôte : il s'affiche avec son hôte en ASCII (un nom international
en A-label) et s'ouvre hors de la page. Un bouton et un formulaire renvoient leur `action` au même point. Une proposition de réponse ouvre la rédaction avec son
texte, que l'usager envoie lui-même. La classe d'un badge et le rôle d'un message de conversation sont ceux du format, jamais ce que le plugin a écrit.

Les erreurs du relais sont dites par leur code (RFC 9457), avec les mots du webmail, jamais le détail du cœur ni du plugin.

## Ce qu'il reste du lot 1

`internal/blocks` reste (passé à 1.0 : `url`, `link` sur un identifiant JMAP, `proposal` qui porte son texte, `action` au lieu de `path`). `modules.sock`, le ticket et
la passerelle restent sur la branche principale sans plugin nouveau, jusqu'à leur remplacement par OAuth et le relais du cœur.

## Le faux du mode démo

La démo suit le contrat : un point non déclaré (404), un autre compte (403), un message d'action sans message ou absent (400), des événements repassés par le
validateur de flux (502 s'il les refuse). Elle porte le kanban de § 6.1 : sans consentement, un texte et un lien vers sa page ; ensuite le formulaire (le sujet du message en
titre) ; puis la carte et un lien vers elle ; un panneau des cartes, avec un lien vers chaque message ; et des notes, en panneau seul.

Un troisième plugin de démo, « Assistant », répond en flux : un chat qui s'allonge par petits deltas puis un lien. Une question qui dit « cut » coupe le flux au
milieu, « forbid » envoie un delta qui complète du HTML, « hang » ne dit plus rien, « slow » garde le flux ouvert avant de répondre, « propose » propose une réponse.
