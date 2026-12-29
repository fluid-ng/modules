# Composants tiers

Le code de fluid-ng-front est sous `AGPL-3.0-or-later` ([LICENSE](LICENSE)). Les composants
ci-dessous gardent leur licence ; toutes permettent leur usage dans un programme sous AGPL-3.0.

| Composant | Version | Licence | Fichier | Provenance et vérification |
|---|---|---|---|---|
| htmx | 2.0.11 (2026-09-22) | 0BSD | `internal/web/static/htmx.min.js`, et sa copie identique `internal/console/static/htmx.min.js` (vérifiée par un test) | Archive npm `htmx.org-2.0.11.tgz`, empreinte conforme au registre (`sha512-Thx/WtpeOQqSrqBCw/A1cwGJGg4UrVa3+sW0GmrM3p4gJgO89ecH4qtbnyzDDWFvBTqjnIMCgELTNt636dtamA==`), fichier `package/dist/htmx.min.js` |
| Space Grotesk Bold (contours des lettres) | 2.0.0 (2020-10-29) | SIL OFL 1.1 (Copyright 2020 The Space Grotesk Project Authors) | `internal/marque/nom.svg` : le nom « Fluid-NG », ses lettres tracées en chemins SVG | Archive `SpaceGrotesk-2.0.0.zip` de la publication du dépôt floriankarsten/space-grotesk (sha256 `53b415577d4139248555300710bea0d268c7a5be67b93de53b716a9736cabffd`), fichier `ttf/static/SpaceGrotesk-Bold.ttf`. Seuls les contours sont repris, sans crénage ; aucune police n'est embarquée ni chargée. La licence OFL permet cet usage et demande de garder sa mention. |

Icônes : tracés dessinés pour le projet (`internal/web/icones.go`).

## Modules Go

Versions publiées depuis plus de 8 jours au moment de l'ajout ou de la montée (du 2026-11-04 au 2026-12-09), sauf
x/net v0.64.0, et x/crypto v0.60.0 avant sa montée en v0.61.0, pris avant 8 jours pour corriger des failles publiées
(GO-2026-7037 à 7052), par exception décidée et consignée ; empreintes dans `go.sum`. Leur code est dans `vendor/`, pour construire sans réseau : qui ajoute ou
monte une dépendance relance `go mod vendor`.

| Module | Version | Licence | Usage |
|---|---|---|---|
| github.com/microcosm-cc/bluemonday | v1.0.27 (2024-07-04) | BSD-3-Clause | nettoyage du HTML des messages (liste blanche) |
| golang.org/x/text | v0.45.0 (2026-12-09) | BSD-3-Clause | jeux de caractères du HTML d'origine des messages (par `x/net/html/charset`) ; lecture des CSV de contacts importés (`encoding/charmap`, `encoding/unicode`) et surlignage de la recherche, accents pliés (`unicode/norm`), aussi liés dans la console |
| golang.org/x/net | v0.64.0 (2026-12-08), avec un écart (`vendor/golang.org/x/net/html/PATCH-FLUID-NG`) | BSD-3-Clause | analyseur HTML : repérage des `<style>` et du texte cité ; jeu de caractères d'un corps HTML lu tel qu'envoyé (`html/charset`, avec `html` et `html/atom` qu'il importe), par `internal/zimbra`, aussi liés dans la console ; domaines enregistrables, pour les liens qui mènent ailleurs que ce qu'ils affichent ; `x/net/idna` (RFC 5891), pour lire les domaines accentués des liens et des expéditeurs de confiance, aussi lié dans la console ; messages DNS (`x/net/dns/dnsmessage`), pour le client DNS de l'agent Let's Encrypt |
| golang.org/x/crypto | v0.61.0 (2026-12-09) | BSD-3-Clause | client ACME de l'agent Let's Encrypt (`acme` seul, qui ne lie que la bibliothèque standard) ; aucun autre binaire ne le lie |
| github.com/aymerick/douceur | v0.2.0 | MIT | analyseur CSS : relecture des `<style>` des messages |
| github.com/gorilla/css | v1.0.1 | BSD-3-Clause | analyseur CSS, pour douceur |
| github.com/yuin/goldmark | v1.8.7 (2026-10-30) | MIT | aperçu des fichiers .md, passé ensuite par bluemonday |
| rsc.io/qr | v0.2.0 (2018) | BSD-3-Clause | QR code de la double authentification, en SVG dans la page |

La bibliothèque standard de Go, compilée dans chaque binaire, est sous BSD-3-Clause. Celui du
webmail y embarque, par `time/tzdata`, la base des fuseaux horaires de l'IANA, qui est dans le
domaine public.
