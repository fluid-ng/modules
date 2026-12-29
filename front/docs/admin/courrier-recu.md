# Console d'administration : le courrier d'un domaine est-il bien reçu ?

La page d'un domaine porte un bloc qui vérifie quatre points dans le DNS, et peut créer la clé DKIM. Ce sont des
conseils : rien n'est bloqué, aucun réglage n'en dépend, et un bloc en panne laisse la page entière.

## Ce que dit le bloc

Il se charge après la page. Chaque point a un état en toutes lettres (« bon », « à faire », « pas vérifié »), une
phrase, le geste à faire et, s'il y a lieu, l'enregistrement à publier.

| Point | Bon | À faire | Pas vérifié |
|---|---|---|---|
| DKIM | la clé publiée est celle du domaine | pas de clé ; clé absente du DNS, autre, révoquée, en double, illisible ; opendkim désactivé | clé que l'administrateur ne peut pas lire, DNS muet |
| SPF | une seule ligne, qui couvre l'adresse du serveur | aucune ; plusieurs ; illisible ; adresse non couverte ; ouverte à tous ; plus de dix recherches | macro, `ptr`, plus de deux réponses vides, DNS muet |
| DMARC | une règle, au domaine ou à un parent | aucune ; plusieurs ; illisible ou sans `p=` | DNS muet |
| Nom inverse | l'adresse donne le nom du serveur | aucun nom ; un autre nom | pas d'adresse publique, DNS muet |

Si Zimbra envoie par un relais (`zimbraMtaRelayHost`), c'est l'adresse du relais qui compte : SPF et le nom inverse
ne sont pas jugés. Le bloc juge le serveur de la console ; avec plusieurs serveurs d'envoi, il ne dit rien des autres.

## Les règles suivies

- **DKIM** (RFC 6376, § 3.6.1) : les clés se comparent par leurs octets, pas par leur texte.
- **SPF** (RFC 7208) : une faute n'importe où rend tout l'enregistrement illisible (§ 4.6) ; dix recherches, dix noms
  par `mx` et deux réponses vides au plus (§ 4.6.4). Au-delà de deux réponses vides, chaque serveur fait à sa façon : le
  bloc dit « pas vérifié ».
- **DMARC** (RFC 9989, § 4.10, qui remplace la RFC 7489) : la règle se cherche au domaine, puis de parent en parent.
  Une règle de registre (`psd=y`) ne compte pas. Une faute dans la règle du domaine se dit même si un parent en a une.
  **Écart** : la RFC accepte une règle sans `p=` ; le bloc demande `p=`, car les serveurs qui suivent encore la RFC 7489
  l'ignorent.
- **Nom inverse** : il doit être exactement le nom du serveur.

## Qui fait quoi

La console n'a pas accès au réseau : l'agent des certificats ([certificats.md](certificats.md)) interroge le DNS, avec
sa vue publique (§ 5.2). Si elle ne répond pas, les serveurs du système répondent à sa place, et la ligne le dit.

| Route de l'agent | Droits, sur le serveur | Ce qu'elle fait |
|---|---|---|
| `POST /mail-checks` | `getCertificateInfo` | `{"domain", "selector", "record"}` : les quatre points, en 30 s au plus, deux demandes à la fois. Ne prend pas le verrou des actions et n'écrit rien au journal |
| `POST /dkim` | `generateCSR` et `installCertificate` | `{"domain"}` : le geste `dkim`, une ligne au journal avant et une après |

## La clé

« Créer la clé DKIM… » demande en plus le droit de modifier le domaine, relu au moment de l'envoi ; des droits
illisibles valent un refus. Le serveur signe dès que la clé est créée, sans redémarrage ; tant que l'enregistrement
n'est pas publié, personne ne peut vérifier la signature.

Le geste `dkim` tourne sous zimbra, dans l'unité des gestes, 60 s au plus. Il lance, sans shell,
`/opt/zimbra/libexec/zmdkimkeyutil -a -d <domaine> -s <sélecteur>` :

- il n'accepte qu'un nom DNS en minuscules ;
- il tire lui-même le sélecteur (`fluid-` et seize chiffres hexadécimaux) et ne laisse aucun fichier de clé dans
  `/opt/zimbra/data/tmp` : il efface à chaque fin, et balaie avant de commencer ceux d'un geste interrompu ;
- il répond ce que l'annuaire contient, relu par `zmprov -l gd`. Si rien ne se relit, la réponse est « on ne sait pas » ;
- il vide le cache des domaines (`zmprov fc -a domain`), pour que la page montre la clé aussitôt. La console garde en
  plus l'enregistrement qu'elle vient de recevoir, pour la séance, 20 minutes : une clé retirée en ligne de commande
  juste après sa création reste annoncée jusque-là.

Un domaine qui a déjà une clé la garde. Remplacer ou retirer une clé coupe la signature le temps du DNS : cela reste en
ligne de commande (`zmdkimkeyutil -u`, `-r`).

La clé privée n'est ni gardée, ni montrée, ni écrite par la console.
