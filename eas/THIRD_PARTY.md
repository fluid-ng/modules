# Composants tiers

| Composant | Version | Licence | Fichier | Provenance et vérification |
|---|---|---|---|---|
| htmx | 2.0.11 (2026-09-22) | 0BSD | `internal/web/static/htmx.min.js` | Archive npm `htmx.org-2.0.11.tgz`, empreinte conforme au registre (`sha512-Thx/WtpeOQqSrqBCw/A1cwGJGg4UrVa3+sW0GmrM3p4gJgO89ecH4qtbnyzDDWFvBTqjnIMCgELTNt636dtamA==`), fichier `package/dist/htmx.min.js` |
| WBXML d'EAS | go-activesync v1.1.0 (2026-05-10) | MIT | `internal/eas/wbxml/` | Dépôt `hstern/go-activesync`, étiquette v1.1.0 (commit `123fe93`). Le paquet `wbxml` a été copié au commit `5a19691`, huit commits plus loin ; aucun d'eux ne touche `wbxml/`, si bien que le paquet copié est celui de v1.1.0. Changements : le chemin d'import des tests, une borne de profondeur et une borne du nombre de nœuds dans `decode.go`, parce qu'ici le décodeur lit ce qu'envoient les clients, et un essai de la borne de nœuds dans `decode_test.go` ; licence dans `internal/eas/wbxml/LICENSE`, celle de la racine du dépôt |
| Logique d'EAS | SOGo 5.12.13 | BSD-3-Clause | `internal/eas/` | Réécriture en Go à partir de `ActiveSync/`, sans code copié ; licence dans `internal/eas/LICENSE.SOGo` |

Icônes : tracés dessinés pour le projet (`internal/web/icones.go`).

## Modules Go

Versions publiées depuis plus de 8 jours au moment de l'ajout ou de la montée (du 2026-11-04 au 2026-12-08), sauf x/net v0.64.0, pris avant 8 jours pour corriger des failles publiées (GO-2026-7037 à 7052), par exception décidée et consignée ; empreintes dans `go.sum`.

| Module | Version | Licence | Usage |
|---|---|---|---|
| github.com/microcosm-cc/bluemonday | v1.0.27 (2024-07-04) | BSD-3-Clause | nettoyage du HTML des messages (liste blanche) |
| golang.org/x/text | v0.44.0 (2026-11-09) | BSD-3-Clause | jeux de caractères du HTML d'origine des messages (par `x/net/html/charset`) |
| golang.org/x/net | v0.64.0 (2026-12-08) | BSD-3-Clause | analyseur HTML : repérage des `<style>` et du texte cité |
| github.com/aymerick/douceur | v0.2.0 | MIT | analyseur CSS : relecture des `<style>` des messages |
| github.com/gorilla/css | v1.0.1 | BSD-3-Clause | analyseur CSS, pour douceur |
| rsc.io/qr | v0.2.0 (2018) | BSD-3-Clause | QR code de la double authentification, en SVG dans la page |
