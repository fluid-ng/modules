# front

**front** est le projet de l'interface web de **zcs-ng** (le nom du produit, celui que voient
les utilisateurs) : une suite libre (courrier, puis agenda, contacts, fichiers et documents)
au-dessus de Zimbra 10.1 FOSS. Note produit : `zcs-ng/docs/webmail/note-produit.md`.

- **Rendu côté serveur** en Go (`net/http`, `html/template`), **htmx** pour l'interactivité, un peu
  de JavaScript natif (thème, clavier). Pas de framework, pas de npm, pas de chaîne de build front.
- **Un seul binaire** : gabarits, CSS, JavaScript et htmx sont embarqués.
- **Dépendances minimales** : la bibliothèque standard de Go, bluemonday pour nettoyer le HTML,
  douceur et gorilla/css pour lire les feuilles de style, `golang.org/x/net` pour analyser le HTML,
  et rsc.io/qr pour le QR code de la double authentification.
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
go run ./cmd/front -zimbra https://mail.exemple.fr -proxy 10.0.0.1   # derrière un proxy de confiance
go test ./...
```

Avec `-zimbra`, le front ouvre une session par AuthRequest (adresse et mot de passe) et parle à
mailboxd par l'API SOAP en JSON. HTTPS est obligatoire, sauf vers la machine elle-même
(`http://127.0.0.1:8080`, mailboxd local).

- **Session** : le jeton de Zimbra est gardé dans un cookie HttpOnly, SameSite=Lax, limité au
  chemin du front et marqué Secure en HTTPS. Le front ne garde aucun état : on peut le
  redémarrer sans déconnecter personne. À la déconnexion, EndSession invalide le jeton côté
  Zimbra. Un jeton expiré renvoie à la page de connexion, qui ramène ensuite à la page demandée
  (chemins du front seulement).
- **Jeton dans l'en-tête SOAP** (`context.authToken`), pas dans le cookie `ZM_AUTH_TOKEN` : le
  navigateur ne l'envoie jamais de lui-même, et le front a sa propre vérification CSRF,
  qui couvre aussi le formulaire de connexion.
- **Appels** : GetFolder, GetTag, Search (`types=conversation`), GetConv puis GetMsg
  (`html=1`, `neuter=0` : le nettoyage du front bloque lui-même les images distantes, ce qui
  permet de les afficher à la demande), ConvAction, CreateFolder (dossier « Archives » à la
  racine, créé au premier archivage).
- **Corps HTML** : lu depuis la partie d'origine (`/service/home/~/?auth=co&disp=a`), puis nettoyé
  par le front. La version filtrée de Zimbra retire trop de styles, et ne sert plus qu'en secours.
- **Adresse du client** : transmise à Zimbra par `X-Forwarded-For`. Derrière un proxy, `-proxy`
  liste ceux à croire, sinon tous les clients comptent pour une seule adresse.
- **Mises à jour en direct** : `/evenements` relaie la NoOp longue en SSE, depuis l'onglet visible.
- **Fil** : GetConv donne la structure de la conversation, GetMsg charge seulement les messages
  ouverts d'emblée (les non lus et le dernier hors brouillons). Les autres se chargent quand on
  les déplie. La corbeille et les indésirables sont retirés du fil, sauf si on le regarde depuis
  l'un de ces dossiers.
- **Recherche** : `de:`, `à:`, `objet:`, `a:pj`, `est:nonlu`, `est:lu`, `est:suivi`, `dans:` et
  `étiquette:` sont traduits vers la syntaxe de Zimbra. Celle-ci reste utilisable telle quelle.

## Raccourcis

| Touche | Action |
|---|---|
| `J` / `K` | conversation suivante ou précédente |
| `N` / `P` | message suivant ou précédent du fil, `↵` pour le déplier, `;` pour tout déplier ou replier |
| `C` | nouveau message |
| `R` / `A` / `F` | répondre, répondre à tous, transférer |
| `⌘↵` | envoyer (annulable pendant 10 s) |
| `E` / `#` / `S` / `U` | archiver, supprimer, suivre, marquer lu ou non lu |
| `T` | créer une tâche depuis le mail ouvert |
| `L` / `V` | étiqueter, déplacer |
| `X` | sélectionner la conversation courante (Maj+clic pour une plage) ; une touche d'action prend alors la sélection |
| `G` puis une lettre | aller à : `I` réception, `S` suivis, `B` brouillons, `E` envoyés, `A` archives, `J` indésirables, `C` corbeille, `L` une étiquette |
| `⌘K` ou `/` | palette : chercher, agir, aller ; `↵` lance la recherche, `⇥` l'affine |

La même aide est dans l'application, sous Réglages, Aide.

La recherche accepte `de:`, `à:`, `objet:`, `a:pj`, `est:nonlu`, `dans:`, `étiquette:`, `avant:` et `après:` (`12/11/2026`, `12/11`, `hier`).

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

AGPL-3.0-or-later, comme tout le code de Fluid-NG ; le texte de la licence est dans le fichier LICENSE. Composants tiers : [THIRD_PARTY.md](THIRD_PARTY.md).
