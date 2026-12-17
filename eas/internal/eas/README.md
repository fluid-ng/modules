# Exchange ActiveSync — preuve de concept

Ce module implémente le protocole Exchange ActiveSync de Microsoft. Microsoft indique détenir des brevets susceptibles de couvrir ses implémentations, et ce logiciel n'accorde aucun droit sur eux. Un usage en production peut demander une licence auprès de Microsoft ; cette démarche revient à l'exploitant.

## Ce que c'est

Un serveur EAS 14.1 en Go, pour le courrier seul : un binaire à part (`cmd/eas`) qui partage `internal/zimbra` avec le front. Il garde un état par appareil dans un fichier JSON, ce que le front n'a pas.

Le découpage et les choix de protocole suivent `ActiveSync/` de SOGo 5.12.13 (BSD-3, voir `LICENSE.SOGo`). Le WBXML vient de `hstern/go-activesync` (MIT, voir `wbxml/LICENSE`). Ni Z-Push ni son backend Zimbra n'ont servi à écrire ce code.

```sh
go run ./cmd/eas -demo                              # compte fictif en mémoire
go run ./cmd/eas -zimbra https://mail.exemple.fr    # comptes du serveur
go run ./cmd/eas -zimbra https://mail.exemple.fr -accounts essai@exemple.fr    # ce compte seul
```

Derrière nginx, `-proxy` lui fait lire l'adresse du téléphone : sans elle, le filtre de connexion de Zimbra verrait tous les appareils au même endroit. `-proxy 127.0.0.1` croit tout processus local ; `-proxy unix` croit qui atteint le socket Unix, dont les droits du fichier choisissent qui peut s'y connecter. `-zimbra-ca` ajoute l'autorité qui a signé le certificat de Zimbra. `GET /healthz` répond sur l'adresse d'écoute, et SIGTERM laisse les commandes finir.

En production, `-listen systemd` prend le socket que systemd tient pour le service (`sd_listen_fds`) : le point d'écoute reste à systemd pendant un arrêt, une relance ou après un plantage, et aucun autre compte local ne peut le prendre pour recevoir les mots de passe que nginx transmet. `-health unix:/chemin` (ou `hôte:port`) interroge `/healthz` d'un service lancé, sans proxy HTTP, puis sort : 0 s'il répond 200.

## Accès

Un compte n'entre que si `zimbraFeatureMobileSyncEnabled` vaut `TRUE`, sur le compte ou sa classe de service : c'est l'attribut sur lequel l'Autodiscover de Zimbra refuse déjà un appareil. Il est lu à l'ouverture de session. Sinon, l'appareil reçoit un 401, la même réponse qu'à un mauvais mot de passe : elle ne dit pas si le mot de passe était bon. L'attribut est relu au bout de 5 minutes. Un compte déjà connecté garde sa session 15 minutes au plus après le retrait de l'attribut, la fermeture du compte ou un changement de mot de passe (choix du 2026-11-07).

`-accounts` restreint encore l'accès, pour un essai : un compte absent de la liste est refusé sans appel à Zimbra.

## Repris de SOGo, et ce qui change

| Sujet | SOGo | Ici |
|---|---|---|
| Politique de sécurité | aucune : `Provision` répond statut 2, jamais de 449 | pareil |
| Suivi des messages connus | `SyncCache` par dossier | `Known`, avec l'état lu et suivi |
| Changements | IMAP : QRESYNC et MODSEQ | `SyncRequest`, avec le jeton de boîte et `l` |
| Fenêtre | découpe la liste à chaque Sync | file `Pending`, vidée par `WindowSize` |
| Réponse perdue | reconstruit le cache d'après la clé | garde l'état d'avant (`Prev`) et rejoue |
| Ping | relit les dossiers toutes les 10 s | dort sur la NoOp longue du front |
| Ping hors bornes | relève en silence un battement trop court | statut 5 avec la borne, comme la spécification |
| Recherche | objet et expéditeur, par IMAP | tout le texte, par l'index de Zimbra |
| `SmartReply`, `SmartForward` | réécrit le corps du client | garde son message intact, et ajoute l'original en partie suivante |
| Déplacement | contourne le changement d'UID | Zimbra garde l'identifiant |

**Langue de la ligne de citation.** `SmartReply` ajoute le texte cité de l'original, précédé d'une ligne
« On …, … wrote: » dans la langue du compte (`SmartForward` joint l'original, sans cette ligne) : son `zimbraPrefLocale`, ou celui de sa classe de service, lu par
`GetInfo` à l'ouverture de la session. Sans langue posée, la ligne est en anglais : eas n'a pas de marche
`Accept-Language`, faute d'état avant la connexion. Jusqu'en décembre 2026, elle était en français pour tous ;
pour garder le français d'un domaine, poser `zimbraPrefLocale` à `fr` sur sa classe de service. La langue est gardée pour
la session (15 min) : un changement prend effet à la suivante.

## Registre des appareils et effacement à distance

- **Registre :** un fichier par compte (nommé par un hachage du compte, qui n'est donc pas en clair sur le disque) garde les appareils vus — id, type, première et dernière activité. C'est ce qui permet à la console de lister les appareils d'un compte, ce que les fichiers d'état, nommés par un hachage de compte+appareil, ne permettent pas.
- **Nom du compte :** la ligne d'un appareil au registre, un effacement en attente et son état de synchronisation sont rangés sous le nom du compte que rend Zimbra, en minuscules. Le nom que l'appareil a tapé n'y joue pas : un alias, une autre casse ou un domaine Windows devant mènent au même endroit, celui où la console cherche. Une version antérieure les rangeait sous le nom tapé. Au premier contact, ils passent sous le nom du compte, si rien n'y est encore pour cet appareil, et l'appareil garde sa synchronisation. Sinon, ce qui reste sous l'ancien nom n'est plus lu.
- **Réglage par domaine :** l'effacement à distance est une option qu'un domaine active (dans le stockage d'EAS, faute d'attribut LDAP qui convienne) ; absent, il est refusé.
- **Effacement complet :** actif en 14.1. Tant qu'un effacement est en attente pour un appareil, toute commande autre que `Provision` reçoit un `449`, qui pousse l'appareil à se provisionner ; la réponse `Provision` porte alors un `RemoteWipe` vide ; l'appareil le renvoie avec un `Status` pour l'acquitter, ce qui l'efface du registre.
- **Effacement « compte seul » :** **prérequis — EAS 16.1.** `AccountOnlyRemoteWipe` (MS-ASPROV §2.2.2.1) n'existe qu'à partir du protocole 16.1 (côté serveur et côté appareil). Ce module annonce `14.0,14.1` : il refuse donc explicitement le type « compte seul », il ne le grise pas. La montée en 16.1 est un chantier à part, qui conditionne cette fonction.
- **Interface console :** une interface locale sur le chemin réservé `/fluid-ng-eas/devices` (même socket que la route ActiveSync, jamais publié par nginx, dont la `location` est un `=` exact). La console y passe le jeton de l'administrateur qui appelle (en-tête `X-Admin-Token`), qu'EAS vérifie par un `CheckRight` sur le compte cible : le droit d'y poser `zimbraFeatureMobileSyncEnabled` (`set.account.zimbraFeatureMobileSyncEnabled`, que tient un admin de domaine) — par le SOAP admin de Zimbra (`-zimbra-admin`, défaut l'hôte de `-zimbra` sur 7071), qu'EAS ne joint que pour ça et sans jeton à lui. `GET ?account=<adresse>` liste les appareils ; `POST` en demande l'effacement, `{"device":…,"type":"full"}` (le domaine doit l'avoir activé ; « compte seul », `"account"`, refusé tant qu'on n'est pas en 16.1). Le réglage du domaine (`/fluid-ng-eas/domain?domain=…`) se lit avec `getDomain` et se change avec `modifyDomain`. Un refus nomme le droit vérifié : `{"reason":"right","right":"…"}`. Les anciens noms (`/fluid-ng-eas/appareils`, `/fluid-ng-eas/domaine`, `compte`, `domaine`, `appareil`, `complet`) restent lus tant que la console ne les a pas quittés ; les réponses les écrivent à côté des noms anglais jusque-là (`raison`/`reason`, `droit`/`right`, `appareils`/`devices`, `appareil`/`device`, `vu`/`first_seen`, `dernier`/`last_seen`, `effacement`/`wipe`, `effacement_permis`/`allow_wipe` ; raisons `droit`, `domaine`, `protocole`, `appareil`, `corps`, `incoherent` à côté de `right`, `domain`, `protocol`, `device`, `body`, `mismatch` ; `type` ne change pas).

## Ce qui manque

- **Un seul téléphone essayé :** un iPhone, sur un serveur de test. Tout le reste a tourné contre un vrai serveur Zimbra, avec le client de `hstern/go-activesync`.
- **Commandes absentes :** `GetAttachment`, `ValidateCert` (réponse HTTP 501). Pas de contacts ni de tâches.
- **Calendrier :** pas d'agendas partagés. Une règle par heure devient un seul rendez-vous, et une répétition par `EXDATE` ou `RDATE` importée n'est pas lue. Le `TimeZone` envoyé par un appareil est ignoré, comme dans SOGo : l'heure est absolue, et la série suit le fuseau du compte. Une suppression va à la corbeille. `MeetingResponse` enregistre la réponse sans prévenir l'organisateur, car l'appareil le fait par `SendMail` ; ce point reste à observer sur un iPhone. Les invitations n'ont pas de `MeetingRequest` dans le courrier : on y répond depuis le calendrier.
- **`ResolveRecipients` :** résout les noms, sans disponibilités ni certificats.
- **`SmartForward` :** l'original part en pièce jointe (`message/rfc822`), jamais dans le corps.
- **Courriel :** pas de `Categories`, ni de `LastVerbExecuted`. Pas de `SoftDelete` : un changement de période relance toute la synchronisation.
- **Suppression :** tout va à la corbeille, même avec `DeletesAsMoves` à 0. Le POC ne détruit rien.
- **Dossiers partagés :** ignorés.
- **Déploiement :** pas de TLS (à porter par nginx), pas de requête encodée en base64 dans l'URL. L'Autodiscover reste celui de Zimbra, qui annonce cette route d'après son code ; il n'a pas été essayé avec un téléphone.
- **Passage à l'échelle :** une NoOp longue par appareil en attente, un `GetMsg` par message (environ 20 ms). Le WaitSet, sondé sur un vrai serveur, permettrait d'en partager une par compte (limite : 5 par compte, éviction du plus ancien), et `BatchRequest` de grouper les lectures.
- **État :** un fichier JSON par appareil, réécrit à chaque Sync. Il suffit pour un POC, pas pour une grosse boîte. Un fichier par `DeviceId` reste à purger.
- **Mémoire :** chaque réponse est bornée à 64 Mo, sans limite sur le nombre de requêtes simultanées.

## Essais

- `go test ./internal/eas/...` couvre le protocole contre un compte en mémoire. `FuzzRequest` passe toutes les commandes au fuzzing, et `review_test.go` garde les bugs trouvés par une relecture indépendante.
- Le client de `hstern/go-activesync` a passé la séquence complète, hors du dépôt, contre le compte en mémoire et contre un vrai serveur Zimbra : delta, envoi, réponse et transfert, recherche, dossiers, 250 messages, réveil du Ping en moins d'une seconde, session expirée.
- Deux écarts assumés avec ce client, qui suivent SOGo : il refuse le statut 2 de `Provision`, et il rend tel quel le base64 d'une pièce jointe.
