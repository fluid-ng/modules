# front

**front** est le projet de l'interface web de **Fluid-NG** (le nom du produit, celui que voient
les utilisateurs) : une suite libre (courrier, puis agenda, contacts, fichiers et documents)
au-dessus de Zimbra 10.1 FOSS. Note produit : `zcs-ng/docs/webmail/note-produit.md`.

- **Rendu côté serveur** en Go (`net/http`, `html/template`), **htmx** pour l'interactivité, un peu
  de JavaScript natif (thème, clavier). Pas de framework, pas de npm, pas de chaîne de build front.
- **Un seul binaire** : gabarits, CSS, JavaScript et htmx sont embarqués.
- **Dépendances minimales** : la bibliothèque standard de Go, bluemonday pour nettoyer le HTML,
  douceur et gorilla/css pour lire les feuilles de style, `golang.org/x/net` pour analyser le HTML
  et reconnaître les domaines des liens, `golang.org/x/text` pour les jeux de caractères, les CSV de
  contacts et les accents de la recherche, goldmark pour l'aperçu des fichiers .md, et rsc.io/qr
  pour le QR code de la double authentification. Versions et usages : [THIRD_PARTY.md](THIRD_PARTY.md).
- **Sûr par défaut** : CSP stricte (aucun script ni style en ligne, aucun domaine tiers), et des
  tests qui le vérifient.
- **Fonctionne sans JavaScript** : chaque ligne est un vrai lien, et htmx ne fait qu'éviter le
  rechargement.

## Lancer

```sh
go run ./cmd/front -demo                              # compte fictif, http://127.0.0.1:7090/ng/
go run ./cmd/front -zimbra https://mail.exemple.fr    # comptes d'un serveur Zimbra
go run ./cmd/front -zimbra https://mail.exemple.fr \
  -office https://docs.exemple.fr -office-front https://mail.exemple.fr/ng \
  -office-secret /chemin/du/secret -office-cle /chemin/de/la/cle # édition par Document Server, sans l'extension de Zimbra
go run ./cmd/front -zimbra https://mail.exemple.fr -convert /run/fluid-ng-convert/front.sock # aperçu des documents de bureau, avant Document Server
go run ./cmd/front -zimbra https://mail.exemple.fr -passerelle /run/fluid-ng-gateway/front.sock # Réglages › Sécurité : applications connectées à la boîte
go run ./cmd/front -zimbra https://mail.exemple.fr \
  -clients web=mail.exemple.fr,imap=mail.exemple.fr,smtp=mail.exemple.fr,eas=mail.exemple.fr,dav=mail.exemple.fr # profils des iPhone, iPad et Mac (Réglages › Sécurité)
go run ./cmd/front -zimbra https://mail.exemple.fr -proxy 10.0.0.1   # derrière un proxy de confiance
go run ./cmd/front -zimbra https://mail.exemple.fr -images-proxy     # images distantes servies par le front
go run ./cmd/front -zimbra https://mail.exemple.fr -zimbra-ca ca.pem # autorité de Zimbra, en plus de celles du système
go run ./cmd/front -core /run/fluid-ng/web.sock                    # le cœur de Fluid-NG à la place de Zimbra : connexion, sécurité du compte, lecture du courrier (docs/webmail-coeur.md)
# Avec -core : l'adresse de boucle locale du navigateur est donnée au cœur (il en veut une à chaque appel) ; /healthz/zimbra et -sante interrogent le cœur.
go run ./cmd/front -sante unix:/run/fluid-ng-front/front.sock         # 0 si le front répond et que Zimbra lui répond
go run ./cmd/front -zimbra https://mail.exemple.fr -https -cle-session /chemin/session.key  # derrière nginx, en HTTPS
go test ./...
```

`-demo` est un compte fictif, sans session ni connexion, pour essayer l'interface sur son poste :
il ne s'expose jamais à d'autres que soi.

Avec `-zimbra`, le front ouvre une session par AuthRequest (adresse et mot de passe) et parle à
mailboxd par l'API SOAP en JSON. HTTPS est obligatoire, sauf vers la machine elle-même
(`http://127.0.0.1:8080`, mailboxd local).

- **Session** : le jeton de Zimbra est gardé dans un cookie HttpOnly, SameSite=Lax, limité au
  chemin du front et marqué Secure en HTTPS. Le front le scelle (AES-256-GCM) avec son échéance,
  et ouvre le sceau avant toute route : un cookie qu'il n'a pas fait, ou échu, renvoie à la
  connexion sans que rien de la requête soit lu. La clé vient de `-cle-session` (créée par
  `-creer-cle-session`) ; avec le même fichier, on peut redémarrer le front, ou en lancer
  plusieurs, sans déconnecter personne. Sans lui, une clé est tirée au démarrage. À la
  déconnexion, EndSession invalide le jeton côté Zimbra. Un jeton expiré renvoie à la page de
  connexion, qui ramène ensuite à la page demandée (chemins du front seulement).
- **Essais de connexion** : le front compte les échecs de trois façons, mot de passe, code de
  double authentification et mot de passe à changer compris : 5 par quart d'heure pour une
  adresse et un compte ensemble, 20 par quart d'heure pour une adresse (par /48 en IPv6), 50 par
  heure pour un compte. Le compte y est le nom tapé, en minuscules et sans espaces, jusqu'à ce
  qu'il ouvre une session ici : ses essais comptent alors avec le compte que Zimbra a ouvert, comme
  ceux des autres formes déjà vues et le mot de passe vérifié dans Sécurité. Un alias, une ancienne
  adresse ou le nom sans domaine jamais vus ici, ou depuis le dernier démarrage du front, comptent
  à part. Ce qui borne l'ensemble, c'est la
  règle par adresse, qui ne dépend pas du nom, et le verrouillage de Zimbra, qui compte par
  compte réel quelle que soit la forme tapée, quand la classe de service l'active
  (`zimbraPasswordLockoutEnabled`, `zimbraPasswordLockoutMaxFailures`).
- **Bornes** : chaque route borne son corps à ce qu'il lui faut (64 Ko, 1 Mo pour ce qu'on écrit,
  32 Mo pour la rédaction et les fichiers importés) et répond 413 au-delà ; une recherche tient
  en 2 000 caractères, un événement en 500 participants. Le repli des citations et des
  signatures se fait en un parcours, dans un budget de nœuds, et s'arrête quand le lecteur part.
- **Jeton dans l'en-tête SOAP** (`context.authToken`), pas dans le cookie `ZM_AUTH_TOKEN` : le
  navigateur ne l'envoie jamais de lui-même, et le front a sa propre vérification CSRF,
  qui couvre aussi le formulaire de connexion.
- **Appels** : GetFolder, GetTag, Search (`types=conversation`), GetConv puis GetMsg
  (`html=1`, `neuter=0` : le nettoyage du front bloque lui-même les images distantes, ce qui
  permet de les afficher à la demande), ConvAction, CreateFolder (dossier « Archives » à la
  racine, créé au premier archivage).
- **Liste par message** : selon `zimbraPrefGroupMailBy`, la préférence de Classic, Search passe
  en `types=message`, un message s'ouvre seul par GetMsg, et les gestes passent par MsgAction.
  Le mode est relu à la connexion et gardé dans un cookie d'affichage.
- **Corps HTML** : lu depuis la partie d'origine (`/service/home/~/?auth=co&disp=a`), puis nettoyé
  par le front. La version filtrée de Zimbra retire trop de styles, et ne sert plus qu'en secours.
  Une déclaration de style qu'un navigateur écarte (une valeur qui porte un « : » hors parenthèses
  et hors chaînes, un nom qui n'est pas un identifiant) est écartée avant le nettoyage. Limite
  connue : le nettoyage ne garde que les propriétés et les éléments de sa liste, et un texte qu'un
  autre client cache par ce qu'elle ne contient pas (clip-path, transform, l'attribut hidden, un
  details fermé…) reste visible dans le volet de lecture.
- **Images distantes** : avec `-images-proxy`, celles qu'on demande à voir passent par le front.
  L'expéditeur ne voit plus l'adresse IP du lecteur ni son navigateur, mais il voit toujours
  l'ouverture. Le serveur doit pouvoir sortir en HTTP et HTTPS. Conception et limites :
  [docs/proxy-images.md](docs/proxy-images.md).
- **Pixels de suivi** : retirés même quand les images sont affichées, et ni le navigateur ni le
  proxy ne les chargent. Ce sont les images distantes de 2 px ou moins, celles que leur propre style
  cache, et celles dont l'adresse est le compteur d'ouverture d'un service d'envoi (liste et
  sources dans `internal/web/pixels.go`). Un mail qui n'a que des pixels n'offre plus d'afficher
  ses images, et le volet de lecture dit combien il en a retiré.
- **Archive du compte** : Réglages › Importer/Exporter passe par `/service/home/~/?fmt=tgz`,
  comme Classic, et le front ne garde ni l'export ni l'import : chacun passe en flux. Le front
  borne la taille d'un import, à 2 Go par défaut
  (`-import-max`, en Mo). Un proxy devant le front doit laisser passer cette taille, et le temps
  qu'il faut à Zimbra pour la lire (`client_max_body_size`, `proxy_read_timeout` de nginx).
- **Correcteur** : `cmd/fluid-ng-spell` remplace Apache, PHP et `aspell.php` de `zimbra-spell`. mailboxd
  le joint par `zimbraSpellCheckURL` sur 127.0.0.1:7780, et Classic ne change pas. Le moteur reste
  aspell, lancé sans shell. Paquet `fluid-ng-spell` (dépôt Fluid-NG) ; conception :
  [docs/correcteur.md](docs/correcteur.md).
- **Comptes externes** : Réglages › Comptes externes fait relever par Zimbra une boîte POP ou
  IMAP (`CreateDataSource`, `TestDataSource`, `ImportData`). Le front ne propose que SSL/TLS et
  STARTTLS, vers des adresses publiques et les ports 995, 110, 993 et 143 ;
  `-comptes-externes-plages` et `-comptes-externes-ports` ouvrent des exceptions. Note
  d'exploitation : [docs/comptes-externes.md](docs/comptes-externes.md).
- **Adresse du client** : transmise à Zimbra par `X-Forwarded-For`. Derrière un proxy, `-proxy`
  liste ceux à croire, sinon tous les clients comptent pour une seule adresse. `-proxy unix` croit
  qui arrive par un socket local, que ses droits réservent au proxy.
- **Socket de systemd** : avec `-ecoute systemd`, le front sert le socket que systemd lui passe,
  TCP ou Unix (`fluid-ng-front.socket`). `/healthz` dit que le front répond, `/healthz/zimbra` que
  Zimbra lui répond, certificat vérifié ; hors du préfixe, nginx ne les publie pas. Une
  connexion vers Zimbra que le pare-feu de l'unité refuse est dite comme telle, dans la sonde et
  au journal.
- **Mises à jour en direct** : `/evenements` relaie la NoOp longue en SSE, depuis l'onglet visible.
- **Fil** : GetConv donne la structure de la conversation, GetMsg charge seulement les messages
  ouverts d'emblée (les non lus et le dernier hors brouillons). Les autres se chargent quand on
  les déplie. La corbeille et les indésirables sont retirés du fil, sauf si on le regarde depuis
  l'un de ces dossiers.
- **Recherche** : `de:`, `à:`, `objet:`, `a:pj`, `pj:` (pdf, word, excel, image…), `taille:`,
  `est:` (nonlu, suivi, repondu, transfere, envoye, brouillon…), `dans:`, `étiquette:`, `avant:`
  et `après:` sont traduits vers la syntaxe de Zimbra, et `-` exclut. Celle-ci reste utilisable
  telle quelle. Sous les résultats, des filtres à cliquer, comme le panneau de Classic, écrivent
  ces opérateurs dans la requête. Un message ouvert depuis une recherche en surligne les mots,
  sans tenir compte des accents ni de la casse, comme l'index de Zimbra.

## Raccourcis

| Touche | Action |
|---|---|
| `J` / `K` | conversation suivante ou précédente |
| `N` / `P` | message suivant ou précédent du fil, `↵` pour le déplier, `;` pour tout déplier ou replier |
| `C` | nouveau message |
| `R` / `A` / `F` | répondre, répondre à tous, transférer |
| `⌘↵` | envoyer, dans un message en texte brut (annulable pendant 10 s) |
| `E` / `#` / `S` / `U` | archiver, supprimer, suivre, marquer lu ou non lu |
| `T` | créer une tâche depuis le mail ouvert |
| `L` / `V` | étiqueter, déplacer |
| `X` | sélectionner la conversation courante (Maj+clic pour une plage) ; une touche d'action prend alors la sélection |
| `G` puis une lettre | aller à : `I` réception, `S` suivis, `B` brouillons, `E` envoyés, `A` archives, `J` indésirables, `C` corbeille, `L` une étiquette |
| `⌘K` ou `/` | palette : chercher, agir, aller ; `↵` lance la recherche, `⇥` l'affine |

La même aide est dans l'application, sous Réglages, Aide.

La recherche accepte `de:`, `à:`, `objet:`, `a:pj`, `pj:pdf`, `taille:>2Mo`, `est:nonlu`, `est:repondu`, `dans:`, `étiquette:`, `avant:` et `après:` (`12/11/2026`, `12/11`, `hier`) ; `-` devant un mot l'exclut.

Un mot simple (lettres et chiffres, trois caractères au moins, dont une lettre) cherche aussi les mots qui commencent ainsi : « agricol » trouve « agricole ». Entre guillemets, la recherche reste exacte, et un mot exclu par `-` garde son sens.

## Essayer sans rien installer sur le serveur

Le binaire tourne sur un poste de travail et parle à Zimbra comme n'importe quel client, par HTTPS.
Rien n'est à ajouter côté serveur : ni zimlet, ni extension, ni configuration.

```sh
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o front ./cmd/front
./front -zimbra https://mail.exemple.fr     # puis http://127.0.0.1:7090/ng/
./front -demo                               # sans serveur ni compte
```

`GOOS` et `GOARCH` donnent aussi `darwin/amd64`, `windows/amd64` et `linux/amd64`. Le binaire n'est
pas signé : macOS et Windows l'annoncent à la première ouverture.

Le certificat du serveur doit être reconnu par le poste, et aucune option ne permet de passer outre.
L'édition de documents dépend de l'extension du serveur ; sans elle, le front dit qu'elle n'est pas
disponible. Commencez par un compte de test : personas, signatures et filtres écrivent dans le compte.

## État

Courrier, agenda, contacts, tâches, fichiers et réglages sont là, jusqu'à l'équivalent de Zimbra
Classic. L'ensemble est testé contre un faux serveur (`internal/zimbra/*_test.go`) et sur le mode
démo, dans Chrome et, pour les derniers lots, dans WebKit. Il est utilisé sur un compte Zimbra 10.1,
mais personas, signatures et nouvelles formes de filtres n'y ont pas encore tourné.

Le détail est dans le [CHANGELOG](CHANGELOG.md).

**À suivre** :
- l'aperçu des documents de Classic sur la FOSS ;
- SSO (Keycloak), et le code de double authentification par courriel.

## Licence

fluid-ng-front est un logiciel libre, distribué sous la licence publique générale GNU Affero,
version 3 ou (à votre choix) toute version ultérieure : `AGPL-3.0-or-later`. Le texte est dans
[LICENSE](LICENSE), et chaque fichier de code le rappelle par son en-tête
`SPDX-License-Identifier`. Qui fait tourner une version modifiée pour des utilisateurs à
distance doit leur offrir le code source de cette version (article 13 de l'AGPL).

Une exception : l'extension Java du convertisseur (`extension/`), qui se charge dans le serveur de
Zimbra, est sous `GPL-2.0-only OR AGPL-3.0-or-later`, au choix de qui la reçoit
([extension/LICENSE.md](extension/LICENSE.md)).

Le front l'offre par un lien « Code source », au pied de la page de connexion et dans Réglages ›
Aide. Par défaut, le lien mène au dépôt public de fluid-ng-front, au commit du binaire quand celui-ci
le connaît ; sinon, à sa branche par défaut. Le commit vient du relevé de `go build` dans un arbre
propre, ou de `-ldflags=-X=main.commit=<sha>` pour une construction en `-buildvcs=false`. Un
binaire construit d'un arbre modifié n'a pas de commit : celui qui le fait tourner publie ses
changements et règle l'adresse avec `-code-source`, où `{commit}` devient le commit.

Réglages › Aide montre aussi, sous « À propos », la version du webmail, à l'utilisateur connecté
seulement : la page de connexion ne la montre pas. Elle vient de la construction,
`-ldflags=-X=main.version=<version>`, où le paquet met la sienne ; sans elle, aucune version
n'est montrée.

Les composants tiers gardent leur licence : [THIRD_PARTY.md](THIRD_PARTY.md).
