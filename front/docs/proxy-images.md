# Proxy d'images

Conception, avant le code. Ce document répond au point « Confort, pas sécurité » de la note de
sécurité du HTML : les images distantes d'un mail passent par le front, pour que l'expéditeur ne
voie pas l'adresse IP du lecteur.

## Ce qui existe

Un mail HTML s'affiche dans une iframe sandbox, sous une CSP qui refuse par défaut toute image
distante (`img-src 'self' data:`). Le lecteur les demande d'un clic, ou les reçoit d'office d'un
expéditeur de confiance. Le corps est alors servi avec `images=1` :

- le nettoyage garde le `src` http(s) des `<img>` ;
- il garde les `url()` du CSS, dans les styles en ligne et dans les feuilles du mail ;
- la CSP ajoute `https: http:` à `img-src`.

`srcset`, `poster` et l'attribut `background` ne passent pas le nettoyage, et la CSP refuse les
polices distantes (`font-src data:`). Les seules voies vers l'extérieur sont donc `<img src>` et
`url()` en CSS, et c'est le navigateur du lecteur qui va chercher.

## Ce que le proxy cache, et ce qu'il ne cache pas

Il cache à l'expéditeur l'adresse IP du lecteur, son navigateur (`User-Agent`, langue), ses cookies
pour le domaine de l'image, et l'heure exacte à chaque ouverture si le navigateur garde l'image en
cache.

Il ne cache pas qu'un mail a été ouvert : le front va chercher l'image quand le lecteur l'affiche,
et un pixel de suivi propre à chaque destinataire le signale toujours. Pour le cacher, il faudrait
charger les images à la réception, pour tout le monde, comme le fait Gmail. Ce n'est pas l'objet ici.
Le chargement reste donc à la demande, comme aujourd'hui.

Les pixels de suivi que le front reconnaît, eux, ne sont jamais chargés, ni par le navigateur ni
par le proxy : le nettoyage les retire avant la réécriture des adresses (`internal/web/pixels.go`).

## Parcours

1. Quand le corps est servi avec `images=1` et le proxy actif, le front réécrit chaque adresse
   distante :
   - `src` des `<img>`, dans l'analyse du HTML déjà nettoyé ;
   - `url()` des styles en ligne et des feuilles, sur les jetons `url` du CSS, après `ruleSafe`.
2. L'adresse réécrite est `/ng/image/{scellé}`. Le scellé est un AES-GCM de l'adresse d'origine,
   avec en donnée associée l'empreinte (SHA-256) du cookie de session du lecteur. Il ne se fabrique
   ni ne se lit hors du front, il ne sert qu'à la session qui l'a reçu, et l'adresse d'origine
   n'apparaît pas dans les journaux d'un proxy placé devant le front. Ces adresses portent souvent
   un jeton qui désigne le destinataire.

   Pourquoi la session et pas le compte : le compte affiché vient d'un cookie d'affichage
   (`front_compte`), que le navigateur peut écrire à sa guise. Et `require` ne vérifie pas le
   jeton auprès de Zimbra : la route d'image ne l'appelle pas. C'est donc le scellé, lié à la
   session, qui fait la barrière. Pour rejouer une adresse scellée, il faut le jeton de la session,
   qui donne déjà accès à tout le compte.
3. La CSP du corps redevient `img-src 'self' data:`, même avec `images=1`. Une adresse que la
   réécriture aurait manquée (`image-set()` avec une chaîne, par exemple) ne charge rien : en cas
   d'oubli, l'image manque, mais rien ne fuit.
4. La route `GET /ng/image/{scellé}` exige un cookie de session. Elle ouvre le scellé avec
   l'empreinte de ce cookie, va chercher l'image et la sert.

La clé de scellement est tirée au hasard au démarrage. Un redémarrage invalide les adresses déjà
servies, mais le corps est redemandé à chaque ouverture et reçoit des adresses neuves. Si plusieurs
instances se partagent les lecteurs, elles devront partager la clé, par un fichier comme
`-office-cle`. Ce n'est pas prévu en v1.

## Où le front va chercher

C'est le risque principal : le front tourne à côté de Zimbra, dans le réseau interne. Une image
`http://10.0.0.5:7071/…` ne doit atteindre ni la console d'administration, ni rien d'autre à
l'intérieur.

- Schémas `http` et `https` seulement, ports 80 et 443 seulement.
- Le contrôle porte sur l'adresse IP réellement contactée, dans le `Control` du `net.Dialer`, après
  la résolution DNS. Un nom qui se résout en adresse interne est refusé, y compris si sa réponse
  DNS change entre deux requêtes (DNS rebinding).
- Adresses refusées :
  - IPv4 : non routables ou privées (0/8, 10/8, 100.64/10, 127/8, 169.254/16, 172.16/12,
    192.0.0/24, 192.168/16, 198.18/15, 224/4, 240/4, 255.255.255.255) ;
  - IPv6 : `::`, `::1`, `fc00::/7`, `fe80::/10`, `ff00::/8` ;
  - préfixes qui embarquent une IPv4 : IPv4 mappée, NAT64 `64:ff9b::/96`, 6to4 `2002::/16`,
    Teredo `2001::/32`.
- Redirections suivies jusqu'à 3, chacune refaite par le même `Dialer`, en http(s) seulement.
- Aucun proxy sortant lu dans l'environnement (`Transport.Proxy` nul) : `HTTP_PROXY` ne doit pas
  détourner les requêtes. Un proxy sortant explicite viendra par une option, si un déploiement en a
  besoin.

## Limites

- **Taille** : 5 Mo par image. La réponse est refusée sur son `Content-Length`, puis coupée à
  5 Mo + 1 octet à la lecture.
- **Type** : il est reconnu sur les octets, sans croire l'en-tête : PNG, JPEG, GIF, WebP, AVIF.
  Jamais de SVG : servi depuis l'origine du front et ouvert seul, il exécuterait ses scripts chez
  nous. Rien d'autre non plus, ni HTML ni texte.
- **Délais** : 5 s pour la connexion, 10 s pour la réponse entière.
- **Charge** : 6 requêtes à la fois par session, 64 pour tout le front, et 300 images par minute
  et par session. Les requêtes en surnombre attendent leur tour, dans la limite de leur délai : une
  newsletter de trente images s'affiche en entier. Au-delà de 300 par minute, la réponse est 429 et
  l'image manque.
- **Compression** : désactivée en sortie (`DisableCompression`). Les images sont déjà compressées,
  et une bombe gzip n'a rien à gagner.

## En-têtes

**Envoyés à l'expéditeur** : `User-Agent: fluid-ng-front` (sans version ni nom d'hôte) et
`Accept: image/avif,image/webp,image/png,image/jpeg,image/gif`. Pas de `Referer`, de cookie ni de
langue.

**Servis au navigateur** :
- `Content-Type` : le type reconnu ;
- `X-Content-Type-Options: nosniff` ;
- `Content-Security-Policy: default-src 'none'; sandbox`, si l'image est ouverte seule ;
- `Cross-Origin-Resource-Policy: same-origin` ;
- `Cache-Control: private, no-store`.

Aucun en-tête de la réponse d'origine n'est recopié, et le statut d'origine non plus : une erreur
donne 404, sans corps.

## Cache

Le navigateur ne garde pas l'image : comme le reste du front, rien d'un mail ne reste sur le poste
après la déconnexion. Un mail rouvert redemande ses images.

Le front ne garde rien en v1. Un cache partagé entre les comptes épargnerait des requêtes à
l'expéditeur, mais il stockerait du contenu tiers sur le serveur, et il ferait de l'image d'un
compte la réponse donnée à un autre. Ce choix se fera plus tard, s'il le faut.

## Le risque du relais ouvert

| Qui | Ce qu'il pourrait tenter | Ce qui l'arrête |
|---|---|---|
| Un inconnu sur Internet, avec un faux cookie | Faire chercher n'importe quelle adresse au front | Le scellé : sans la clé, il ne fabrique pas d'adresse que le front accepte |
| Un autre site, dans le navigateur d'un lecteur connecté | Appeler la route avec ses cookies | Le scellé, pour la même raison |
| Quelqu'un qui a lu un scellé (journal, copie) | Le rejouer avec sa propre session | La session en donnée associée du scellé |
| Un compte, avec un mail qu'il s'envoie à lui-même | Faire chercher une adresse de son choix depuis le serveur | Le contrôle des adresses et des ports, la taille, le type, les délais, et 300 images par minute |
| Le même, vers l'intérieur | Sonder le réseau interne | Le contrôle de l'IP contactée, à la connexion |
| Un expéditeur | Servir du HTML ou du SVG depuis l'origine du front | Le type reconnu sur les octets, `nosniff`, la CSP `sandbox` |

Le dernier cas qui reste : un compte peut faire passer par le serveur des requêtes vers des sites
publics, au rythme de 300 par minute. C'est ce qu'il ferait déjà avec son navigateur, mais depuis
l'adresse du serveur. La limite le rend coûteux, et les journaux d'erreur nomment l'hôte, jamais
l'adresse complète.

## Activation

Option `-images-proxy`, désactivée par défaut en v1. Le serveur doit pouvoir sortir en
HTTP et HTTPS vers Internet, ce que beaucoup de pare-feu de déploiement interdisent. Sans l'option,
le comportement reste celui d'aujourd'hui. Une fois le proxy essayé sur un vrai serveur, il pourra
devenir le défaut.

## Hors v1

- Le cache côté serveur, et le chargement à la réception.
- Une clé partagée entre plusieurs instances.
- Un proxy sortant explicite.
- Les images distantes de la rédaction : le nettoyage de la rédaction les retire déjà, la question
  ne se pose pas.

## Essais prévus

- Tests unitaires du contrôle des adresses : chaque plage ci-dessus, IPv4 mappée, NAT64, 6to4.
- Une redirection vers une adresse interne est refusée.
- Un scellé d'une autre session, modifié ou fabriqué est refusé. Une requête sans cookie de
  session est refusée.
- Taille dépassée, avec ou sans `Content-Length` ; SVG, HTML ou texte servis comme image : refusés.
- Le corps servi avec `images=1` ne contient plus d'adresse distante, ni en `src` ni en `url()`, et
  sa CSP n'autorise plus `https:`.
- En démo, dans Chrome, avec de vrais clics : afficher les images d'un mail, vérifier qu'elles
  arrivent par `/ng/image/` et qu'aucune requête du navigateur ne part vers l'extérieur.
