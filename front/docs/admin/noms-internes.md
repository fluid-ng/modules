# Les noms internes de l'agent des certificats, en anglais

Les gestes, les clés JSON, les mots, les routes, les unités et les sockets de l'agent des certificats avaient des
noms français. Ils passent à l'anglais en un seul passage, avec la lecture des deux noms le temps de la mise à jour.
Rien de tout cela ne sort du serveur : ce sont des noms entre processus, des fichiers et des unités.

## Ce qui change

| Genre | Avant | Maintenant |
|---|---|---|
| Gestes | `demande`, `deployer`, `revenir`, `etat`, `auto-signe`, `domaines`, `recharger`, `redemarrer` | `request`, `deploy`, `revert`, `state`, `self-signed`, `domains`, `reload`, `restart` |
| Jeux de gestes | `gestes`, `relance` | `actions`, `renewal` |
| Unités et sockets | `…-acme-defi`, `…-acme-gestes`, `…-acme-relance`, `fluid-ng-front-sante` | `…-acme-challenge`, `…-acme-actions`, `…-acme-renewal`, `fluid-ng-front-health` |
| Binaire des gestes | `fluid-ng-admin-acme-gestes` | `fluid-ng-admin-acme-actions` |
| Routes de `console.sock` | `/etat`, `/evenements`, `/compte`, `/controles`, `/essai`, `/obtenir`, `/renouveler`, `/retirer`, `/autosigne`, `/fenetre`, `/recharger`, `/redemarrer`, `/sante` | `/state`, `/events`, `/account`, `/checks`, `/try`, `/obtain`, `/renew`, `/withdraw`, `/self-signed`, `/window`, `/reload`, `/restart`, `/health` |
| Clés de `acme.conf` | `annuaire_production`, `annuaire_essai`, `racines` | `directory_production`, `directory_staging`, `roots` |
| Environnements, modes | `essai`, `automatique`, `manuel` | `staging`, `automatic`, `manual` |
| Raisons, étapes, résultats | `droit`, `compte`, `noms`, `demande`, `fin`, `refuse`, `erreur`… | `right`, `account`, `names`, `request`, `end`, `refused`, `error`… |

Le relevé complet, une ligne par nom, est celui du paquet ; `paquets/noms-internes.tsv` donne les unités, les sockets
et les chemins, pour la migration des unités.

## Ce qui ne bouge pas

- **Le journal signé** : ses lignes d'avant ne sont jamais réécrites. L'agent les lit avec les mots d'aujourd'hui. Les
  noms de ses champs (`etape`, `resultat`…), ceux de ses copies dans journald (`FLUIDNG_ACME_*`) et la table qui lit
  les anciens noms d'actions ne se retirent pas.
- **Le magasin des gestes** (`StateDirectory=fluid-ng-admin-acme-gestes`) et ses noms (`precedents`, `attente`,
  `retour`, `verrou`, `certificat.pem`, `chaine.pem`, `cle.pem`) : seuls les gestes les lisent, et un renommage
  perdrait les jeux précédents, les clés en attente et l'auto-signé remplacé.
- **Le fichier de l'état** garde son nom, `etat.json`, et le fichier de la clé d'un compte le sien
  (`compte-essai.key` pour l'environnement `staging`).
- `acme.conf` est le fichier de l'administrateur : l'agent lit les deux noms des clés et ne le réécrit jamais.
- **Le réglage `ADMIN_ZIMBRA_NOM` et le verbe `preparer-acme` du journal** de la console gardent leur nom (22 décembre 2026) :
  ils appartiennent aux fichiers de l'installation, et une unité d'avant encore chargée pendant la mise à jour les
  appelle. Les renommer la casserait.

## La lecture des deux noms, le temps de la mise à jour

| Lien | Tenu ? | Comment |
|---|---|---|
| instance d'un geste ← agent d'avant | oui | l'instance lit les deux noms, et répond dans la langue de la demande |
| console d'aujourd'hui ← agent d'avant | **non** | ses routes sont les nouvelles : l'agent d'avant les refuse (404, ou 400 sur `/mode`). Le refus est franc ; la console lit pourtant les anciens mots d'une ligne de journal |
| agent d'aujourd'hui ← état d'avant | oui | il lit la version 1 ou la 2 |
| agent d'aujourd'hui ← console d'avant | oui | il sert aussi les anciennes routes, lit les anciennes clés, et **répond sur une ancienne route avec les anciens noms et les anciens mots** |
| console d'avant ← agent d'aujourd'hui | oui, sur les anciennes routes | la réponse a les noms d'avant, en entier ; la console est tout de même relancée avant l'agent |

L'agent sert les deux sockets du défi, `challenge` et `defi`, et la santé du webmail est servie sous `health` et
`sante` : pendant la mise à jour, l'unité d'avant et celle d'aujourd'hui peuvent être là ensemble, et un défi tombe
sur l'un ou l'autre.

## L'état enregistré

L'état passe de la version 2 à la version 3 : ses clés sont en anglais. Les clés suivent la version (un état de la
version 2 n'a que les anciennes, celui de la 3 que les nouvelles ; un mélange est refusé). La version 3 s'écrit au
premier enregistrement, et le fichier de la version 2 est gardé à côté (`etat.json.v2`, lu par personne), pour un
retour à la main. L'agent d'avant refuse la version 3 et s'arrête : **il n'y a pas de retour à la version d'avant sans
rendre l'état d'avant**. L'état de la version 1 (l'agent de la 0.8.3) reste tel quel jusqu'à sa prise en charge, qui le passe à la version 3 ; son fichier est alors gardé à côté (`etat.json.v1`), comme celui de la version 2. La copie est prise une fois : c'est le fichier de la première prise en charge, et elle n'est pas récrite si l'état d'avant revient puis change.

## Les noms d'avant sont retirés dans la GA suivante

Les tables de lecture des noms du fil (gestes, clés, routes, descripteurs) et celle de la version 2 de l'état
sont retirées dans la GA qui suit celle-ci. Un serveur qui saute cette GA verrait son agent s'arrêter sur un état de la
version 2 : la GA de retrait refuse la mise à jour depuis une version plus vieille que celle-ci.

**Les tables des mots ne se retirent pas** (étapes, résultats, raisons, environnements, modes) : le journal signé garde
pour toujours les lignes écrites avec les mots d'avant, et l'agent les lit avec elles, à l'affichage comme à la reprise
d'un certificat. Seul leur usage sur le fil (une réponse d'un agent d'avant) s'en va avec les autres tables.
