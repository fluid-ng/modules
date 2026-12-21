# Correcteur orthographique : remplacer Apache et PHP par un service Go

État au 2026-11-09. L'étude est faite, et la décision prise (voir « Décisions ») : le service `fluid-ng-spell` remplace
Apache et PHP. Le paquet est fait (`paquets/fluid-ng-spell/` de Fluid-NG). Il passe ses essais en conteneur,
mais pas encore son essai réel. Les mentions veulent dire :
- **Établi** : lu dans les sources, ou mesuré au banc décrit plus bas ;
- **Supposé** : à vérifier.

## Résumé

- Zimbra ne garde httpd 2.4.62, apr 1.5.2, apr-util 1.6.1 et PHP 8.3.0 que pour un seul script, `aspell.php`.
  mailboxd le joint sur le port 7780 quand Classic demande `CheckSpellingRequest`. Personne d'autre ne l'appelle.
- Le service `cmd/fluid-ng-spell` rend la même réponse qu'`aspell.php`. Au banc, avec le même aspell et les mêmes
  dictionnaires, la sortie est identique sur les 14 cas, à deux écarts voulus près :
  - au plus 10 suggestions par mot, alors que Classic n'en montre que 5 ;
  - l'apostrophe typographique ’ ne coupe plus les mots. `aspell.php` signalait « aujourd » dans « aujourd’hui ».
- Le moteur reste un programme à part, aspell ou hunspell, lancé sans shell et gardé ouvert. aspell donne
  aujourd'hui exactement le comportement des utilisateurs, et ses dictionnaires sont déjà épinglés chez nous.
  hunspell-fr est bien meilleur sur le français récent, mais environ 100 fois plus lent dès qu'il cherche des
  suggestions. Le choix est fait : aspell, hunspell plus tard (voir « Décisions »).
- Le front n'a pas besoin de ce service : le correcteur du navigateur suffit.
- Pour livrer : un paquet `fluid-ng-spell` sur le contrat de `fluid-ng-eas`, `zimbraSpellCheckURL` pointé sur
  `http://127.0.0.1:7780/aspell.php`, et sept paquets de moins à construire et à suivre.

## Ce qui existe (établi)

### Le paquet `zimbra-spell`

- Il dépend de `zimbra-spell-components`, qui tire :
  - `zimbra-httpd` et `zimbra-php` ;
  - les 23 dictionnaires `zimbra-aspell-*` et `zimbra-aspell-zimbra` ;
  - `zimbra-spell-base`.

  Sources : recettes de `Zimbra/packages`, `zimbra/spell-components`.
- `zimbra-apache` (zm-build) installe `httpd.conf` et `php.ini`, tous deux pris dans `zm-aspell`. Il dépend de
  `zimbra-apache-components`, qui tire `zimbra-httpd` et `zimbra-php`.
- Seul `zimbra-httpd` utilise apr et apr-util, et seuls spell et apache utilisent PHP. PHP est construit
  `--with-pspell`.
- httpd écoute sur `Listen 7780`, sur toutes les interfaces, sans authentification, sous l'utilisateur
  `zimbra`. Il sert `/opt/zimbra/data/httpd/htdocs/aspell.php`.
- `zmspellctl` appelle `zmapachectl`, et `zmcontrol` connaît le service `spell`.
- `zmsetup.pl` pose `zimbraSpellCheckURL` à `http://<hôte>:7780/aspell.php` quand `zimbra-spell` est installé.
- `zm-aspell` contient aussi `robots.txt`, que `zimbra-store.sh` copie, ainsi que `saslauthd.conf.in` et
  `unbound.conf.in`, que `zm-build` ne copie pas depuis ce dépôt.
- La recette aspell 0.60.8 n'appliquait aucun correctif. CVE-2019-25051 (débordement de tas dans `ObjStack::dup_top`,
  depuis `StringMap::add` et `Config::lookup_list`) touche la 0.60.8. Debian l'a corrigée en 0.60.8-4, et la
  0.60.8.1 corrige deux débordements trouvés par OSS-Fuzz. Le chemin passe par la configuration, pas par la
  vérification d'un mot : le prototype ne transmet que des noms de dictionnaire de sa liste. Fait depuis : la
  recette 0057 de Fluid-NG monte aspell en 0.60.8.3, qui a ce correctif depuis la 0.60.8.1.

### Le protocole d'`aspell.php` (zm-aspell, `src/php/aspell.php`)

**La requête.** mailboxd poste un formulaire `application/x-www-form-urlencoded; charset=UTF-8`
(`CheckSpelling.java`). Le script lit `$_REQUEST`, donc aussi la chaîne de requête :

| Champ | Contenu |
|---|---|
| `text` | le texte à vérifier |
| `dictionary` | `zimbraPrefSpellDictionary`, sinon la langue du compte (`fr`, `fr_FR`…) ; `en_EN` par défaut dans le script |
| `ignore` | les mots à ignorer, joints par des virgules |
| `ignoreAllCaps` | `on` si `zimbraPrefSpellIgnoreAllCaps` |

**Les mots ignorés** viennent de trois endroits : `zimbraPrefSpellIgnoreWord` du compte, de son domaine et de sa
COS, plus l'attribut `ignore` de la requête SOAP. C'est le dictionnaire personnel de Zimbra : il vit dans
l'annuaire, et le service n'a rien à garder. mailboxd applique aussi `zimbraPrefSpellIgnorePattern`, après la
réponse.

**Le découpage**, dans l'ordre :
1. `stripslashes` ;
2. toute suite de caractères non blancs qui contient `@ / : # ~` disparaît en entier (adresses, URL, mots-dièse).
   Le motif est sans `u` : seuls les blancs ASCII séparent ;
3. `--` et plus deviennent une espace ;
4. le texte est coupé sur tout ce qui n'est ni une lettre, ni un caractère devanagari, ni un chiffre, ni `-`, ni
   `'` ;
5. pour chaque mot :
   - un mot de `ignore` est sauté (comparaison exacte, casse comprise) ;
   - un mot qui finit par `-` est sauté avec le suivant (césure en fin de ligne) ;
   - un mot qui contient un chiffre **ou un tiret** est sauté : « peut-être » n'est jamais vérifié ;
   - avec `ignoreAllCaps`, un mot tout en capitales est sauté, mais le test se fait octet par octet : ÉTÉ n'était
     jamais ignoré ;
   - les doublons sont sautés.

**La vérification.** `pspell_new($dictionary, "", "", "UTF-8")`, puis `pspell_check` et `pspell_suggest` mot par
mot.

**La réponse.** `text/plain; charset=UTF-8`, une ligne `mot:sugg1,sugg2` par mot inconnu, toutes les suggestions
d'aspell (jusqu'à 40 au banc), et un corps vide si tout va bien.
- Le jeu de caractères de l'en-tête compte : `EntityUtils.toString` de mailboxd lit en ISO-8859-1 sans lui.
- Sans texte, le script rend un formulaire d'essai.
- En cas d'erreur, il rend un 500 « Unable to check spelling. See httpd_error.log for details ».

**Côté mailboxd.** Il essaie chaque URL de `zimbraSpellCheckURL` jusqu'à un 200. Sans URL, il répond
`available="0"`. Sur un autre statut, il lève `service.FAILURE` avec le corps de la réponse. Il lit chaque ligne,
la coupe au premier `:`, et rend des éléments `<misspelled word suggestions>`.

**Côté Classic.** `ZmSpellChecker.js` envoie `CheckSpellingRequest` à mailboxd, avec seulement le texte et
`ignore`. `ZmHtmlEditor.js` coupe la liste à 5 suggestions (lignes 1934 et 1935). Le client HTML poste sur
`/h/checkspelling`, une page de l'application web ; qu'elle passe aussi par mailboxd est **supposé**.

### Qui appelle le port 7780

- mailboxd seul, par `zimbraSpellCheckURL`. Le navigateur ne joint jamais 7780.
- Une route du proxy vers 7780 n'a pas été cherchée dans les gabarits de `zm-nginx-conf` : **à vérifier**, mais
  rien côté client n'en a besoin.
- Le Modern UI n'a pas été regardé (salle blanche).

## Le front

Le front n'a pas besoin de ce service.
- Ses zones de rédaction ont `spellcheck="true"` : le navigateur corrige, avec les dictionnaires du système
  (macOS pour Safari). C'est mieux que aspell-fr.
- À corriger : `lang="fr"` est écrit en dur dans les gabarits. Il devrait suivre la langue de l'utilisateur
  (`zimbraPrefLocale`, ou `zimbraPrefSpellDictionary`), pour que le navigateur choisisse le bon dictionnaire.
- Les mots ignorés de Zimbra (`zimbraPrefSpellIgnoreWord`) ne sont pas connus du navigateur. C'est sans importance
  pour un dictionnaire personnel, mais une liste de domaine (noms de produits) n'y serait pas. Si un jour il le
  faut, le front peut appeler `CheckSpellingRequest` comme Classic, sans rien de plus côté serveur.
- **Supposé** : certains navigateurs envoient le texte à un service en ligne, quand l'utilisateur l'a activé
  (correction « améliorée » de Chrome, Editor d'Edge). Ça ne relève pas de nous, et `spellcheck` ne l'empêche pas.

## Le moteur

### Le banc (établi)

- **Environnement** : image `zcsng-build:jammy` (arm64, natif), paquets de l'archive ports aux versions exactes du
  snapshot Ubuntu du 2026-10-30, donc publiés depuis plus de 8 jours :
  - `php8.1-cli` et `php8.1-pspell` 8.1.2-1ubuntu2.28 ;
  - aspell 0.60.8-4build1, aspell-fr 0.50-3-8.1, aspell-en 2018.04.16-0-1 ;
  - hunspell 1.7.0-4build1, hunspell-fr 7.0-1 (variante « classique »), hunspell-en-us 2020.12.07-2.

  Le vrai `aspell.php` tournait sous `php -S`, à côté du prototype avec aspell et du prototype avec hunspell. Le
  corpus est synthétique, sans aucun vrai mail.
- **Piège** : sous Rosetta (image amd64), le serveur de PHP meurt à la première requête, sur
  `futex(FUTEX_LOCK_PI_PRIVATE)`. Le banc de PHP se fait en arm64.
- **Fidélité.** Le prototype avec aspell rend la même sortie qu'`aspell.php` sur les 14 cas : textes corrects et
  fautifs en français et en anglais, majuscules, adresses, URL, tirets, échappements, dictionnaire inconnu,
  dictionnaire par défaut. La sortie est identique octet pour octet, une fois coupée à 10 suggestions, sauf les
  deux cas d'apostrophe typographique (voir « Écarts »).

### Qualité

**Fautes courantes**, rang de la bonne suggestion :

| Corpus | aspell | hunspell |
|---|---|---|
| 28 fautes en français (apelle, dévelopement, bientot, recu, acceuil…) | 27 au 1er rang, 1 au 2e | 25 au 1er, 2 au 2e, 1 au 3e |
| 10 fautes en anglais | 10 au 1er rang | 9 au 1er, 1 au 2e |

**Français récent** (télétravail, visioconférence, cybersécurité, courriel, texto, blogue, internaute, smartphone,
covid, confinement, wifi, hashtag, webinaire, mail) :
- aspell refuse 11 mots, dont « courriel » ;
- hunspell n'en refuse qu'un, « covid », pour lequel il propose « Covid ».

**Orthographe de 1990** (évènement, nénufar, ognon, chaine, maitre, paraitre, cout, aout, weekend, relai) :
- aspell en refuse 9 ;
- hunspell, variante classique, en refuse 6. Les variantes « réforme 1990 » ou « toutes variantes » de hunspell-fr
  les acceptent (**supposé**, non mesuré).

**Élisions et sigles** :
- avec l'apostrophe ASCII, les deux acceptent un texte correct (l'équipe, s'est, jusqu'à, aujourd'hui) ;
- aspell refuse l'ONU et l'OTAN. hunspell accepte l'ONU et propose l’Otan.

**Suggestions.** Celles de hunspell sont plus courtes et mieux ciblées : connection donne connexion en tête, quand
aspell donne connections. aspell en rend jusqu'à 40, souvent sans rapport.

### Vitesse

Le texte long fait 29 Ko, 94 mots distincts dont 4 fautifs.

| Cas | `aspell.php` | prototype, aspell | prototype, hunspell |
|---|---|---|---|
| texte long | 5 à 6 ms | 4 à 5 ms | 502 à 505 ms |
| texte correct en français | 8 ms | 3 ms | 34 ms |
| 11 fautes en français | 9 ms | 6 ms | 498 ms |

hunspell coûte de 40 à 130 ms par mot fautif, pour chercher ses suggestions. Un cache par dictionnaire et par mot
l'effacerait en bonne partie : Classic renvoie tout le texte à chaque vérification, et les mêmes mots reviennent.

### Les trois voies

| | aspell en sous-processus | hunspell en sous-processus | bibliothèque Go |
|---|---|---|---|
| Résultat pour l'utilisateur | celui d'aujourd'hui | meilleur en français récent, suggestions plus justes | à construire |
| Dictionnaires | 23 langues, épinglées chez nous (`outils/miroir/fichiers.json`). aspell-fr 0.50-3 n'a pas bougé depuis des années | dictionnaires de LibreOffice, plus de 90 langues, entretenus. hunspell-fr 7.x (Grammalecte), variantes classique, 1990 et toutes | les mêmes que hunspell, à condition de lire leurs fichiers `.aff` |
| Vitesse | quelques ms | jusqu'à 0,5 s avec des fautes, sans cache | inconnue |
| Construction | déjà dans notre chaîne (`zimbra-aspell`) | hunspell (C++) et dictionnaires à ajouter à notre chaîne | rien de C |
| Sécurité | CVE-2019-25051 corrigée (aspell 0.60.8.3, recette 0057) ; processus isolé | CVE-2019-16707 en 1.7.0 (**supposé**, à recouper) ; même isolation | pas de code C ; mais un analyseur d'affixes à écrire et à éprouver |
| Licences | aspell LGPL ; dictionnaires variés (aspell-fr GPL) | hunspell MPL, GPL ou LGPL ; hunspell-fr MPL 2.0 | selon le code |

**Bibliothèque Go.** Aucune ne lit le français de hunspell avec ses suggestions. `client9/gospell` n'est plus
entretenue et ne suggère pas (**supposé**). Il faudrait écrire un moteur compatible hunspell : affixes, classes de
continuation, composés, ICONV, REP, MAP, KEY, TRY, n-grammes. Ce sont des semaines, et la qualité des suggestions
serait le plus dur. Ce n'est pas pour maintenant.

**Recommandation.**
1. Livrer d'abord avec **aspell**, qui ne change rien pour les utilisateurs, en corrigeant notre recette (0.60.8.1).
2. Mettre ensuite **hunspell-fr**, avec un cache, à l'essai sur le français, puisque le moteur se choisit par une
   option.
3. Décider du passage serveur par serveur, ou langue par langue.

## Le prototype

`cmd/fluid-ng-spell`, `internal/spell` et `internal/sdsocket`, sans aucune dépendance nouvelle.

```
fluid-ng-spell                                 aspell de Zimbra s'il existe, sinon /usr/bin/aspell
fluid-ng-spell -listen systemd                 sur le socket que tient fluid-ng-spell.socket
fluid-ng-spell -health 127.0.0.1:7780          interroge le service, puis s'arrête
fluid-ng-spell -engine hunspell -dictionaries fr_FR,en_US
```

| Option | Défaut | Rôle |
|---|---|---|
| `-listen` | `127.0.0.1:7780` | adresse d'écoute, ou `systemd` pour le socket que systemd tient |
| `-health` | | interroge un service en marche (`/healthz`, puis un mot inventé qui doit être signalé), puis s'arrête |
| `-health-dictionary` | `en_EN` | dictionnaire de cette vérification |
| `-allowed` | `127.0.0.0/8,::1/128` | réseaux autorisés à appeler ; 403 sinon |
| `-engine` | `aspell` | `aspell` ou `hunspell` |
| `-program` | `/opt/zimbra/common/bin/aspell`, sinon `/usr/bin/<moteur>` | chemin absolu du moteur |
| `-dictionaries` | avec aspell, la liste de `aspell dump dicts` | dictionnaires acceptés ; obligatoire avec hunspell |
| `-processes` | 2 | processus du moteur gardés par dictionnaire |
| `-timeout` | 10 s | durée maximale d'une vérification |
| `-max-size` | 1 Mio | taille d'une requête ; 413 au-delà |
| `-max-words` | 20 000 | mots vérifiés par requête ; le reste est laissé de côté et journalisé |
| `-max-suggestions` | 10 | suggestions par mot |

Ce sont les noms que montre `-h`. Les anciens noms français (`-ecoute`, `-sante`, `-moteur`…) restent acceptés,
cachés de l'aide, depuis le 2026-12-09, pour les unités et les scripts déjà posés ; ils partiront quand plus
rien d'installé ne les appelle.

**Points de sécurité**
- **Pas de shell.** Le moteur est lancé par `exec` avec un chemin absolu, des arguments fixes et un environnement
  minimal. `HOME=/nonexistent` : aucun dictionnaire personnel n'est lu ni écrit.
- **Dictionnaires sous contrôle.** Le nom demandé n'atteint le moteur que s'il est dans la liste. Il ne peut pas
  commencer par un tiret, donc il ne peut pas être lu comme une option. Résolution : le nom exact, puis la langue
  (`fr_FR` vers `fr`, `en_EN` vers `en`), puis un dictionnaire de la même langue (`en` vers `en_US` chez hunspell).
- **Un mot par ligne, préfixé par `^`** : le moteur ne le lit jamais comme une commande du protocole ispell. Un
  mot ne contient ni saut de ligne ni blanc.
- **Tout est borné** : taille du corps, nombre de mots, longueur d'un mot (128 octets), nombre de suggestions,
  durée, nombre de requêtes simultanées. Un moteur bloqué est tué à l'échéance et remplacé à la requête suivante.
- **Le format ne peut pas être cassé** : un mot qui contient `:` ou un saut de ligne, ou une suggestion qui
  contient `,`, ne passe pas.
- **Le journal ne garde que des nombres** (mots, fautes, durée), jamais le texte : c'est du courrier en cours de
  rédaction.
- **Écoute locale** par défaut, avec en plus la liste des réseaux autorisés.

**Écarts avec `aspell.php`**, tous voulus :
1. au plus 10 suggestions par mot, réglable. Classic n'en montre que 5 ;
2. l'apostrophe typographique ’ (U+2019, celle que tapent macOS et iOS) reste dans le mot. Le moteur reçoit une
   apostrophe ASCII, et la réponse rend le mot tel qu'il est écrit, pour que Classic le retrouve, avec des
   suggestions écrites de même. `aspell.php` signalait « aujourd » ;
3. avec `ignoreAllCaps`, les capitales accentuées sont ignorées aussi ;
4. le message d'erreur cite le journal du correcteur, et non `httpd_error.log` ;
5. un moteur qui découpe un mot (hunspell sur « l'étté ») renvoie la partie fautive : c'est elle qui est signalée.

**Les essais** (`go test -race ./internal/spell`)
- **Découpage** : un cas par règle d'`aspell.php`, dont `stripslashes`, le devanagari, les marques combinantes et
  l'UTF-8 invalide.
- **Moteur** : un faux aspell, joué par le binaire d'essai lui-même, couvre :
  - le protocole et la réutilisation des processus ;
  - la concurrence (au plus `-processes` par dictionnaire) ;
  - le moteur bloqué (tué, puis remplacé) et le moteur qui meurt en route ;
  - le moteur qui ne démarre pas (son stderr est journalisé) et le dictionnaire hors liste (rien n'est lancé).
- **HTTP** : la requête construite comme `CheckSpelling.java`, et la réponse relue comme lui. On y vérifie aussi :
  - le formulaire multipart, le formulaire d'essai et sa CSP ;
  - le refus des autres réseaux, les bornes (413, 405) ;
  - les gardes du format et l'apostrophe typographique.
- **Comparaison avec `aspell.php`** : les 14 réponses du vrai `aspell.php` au banc sont gardées dans
  `internal/spell/testdata/aspell-php.json`. `TestSameAsAspellPHP` les rejoue contre le prototype et un vrai aspell,
  quand `SPELL_ASPELL` nomme le programme. Il faut les dictionnaires de l'enregistrement (aspell-fr 0.50-3,
  aspell-en 2018.04.16). Sinon le test est sauté. Rejoué le 2026-11-08 dans `zcsng-build:jammy` : 12 cas
  identiques, 2 sautés (apostrophe typographique). C'est l'essai à garder en CI, dans une image qui a aspell.
- **Banc** : le client Go, le corpus et les scripts de conteneur vivent hors du dépôt. Il reste à
  les ranger dans `outils/` si la comparaison de hunspell doit être rejouée.

**Fait depuis le prototype** :
- le socket tenu par systemd (`-listen systemd`, `internal/sdsocket`) : 127.0.0.1:7780 reste à systemd pendant un
  arrêt ou une relance, et aucun autre compte local ne peut le prendre pour recevoir le texte des courriels ;
- `/healthz` (GET seulement) et `-health`, qui vérifie aussi un mot : la preuve que le moteur et le dictionnaire
  répondent ;
- un processus du moteur mort pendant son attente (tué, mémoire) : la vérification reprend une fois sur un processus
  neuf, au lieu de rendre une erreur ;
- le service refuse de tourner en root ; le journal est en français, toujours sans le texte.

**Pas fait** : cache des mots, métriques.

## Le livrer comme module

### Le paquet `fluid-ng-spell`

Il suit le contrat de `fluid-ng-eas` (`docs/fluid-ng-eas.md` de Fluid-NG) :
- un binaire statique, `/usr/lib/fluid-ng-spell` et `/usr/sbin/fluid-ng-spell-config install|status|remove` ;
- une configuration sans secret dans `/etc/fluid-ng-spell/`, et pas d'état ;
- un utilisateur dédié `fluid-ng-spell`, et rien sous `/opt/zimbra` sinon la lecture de l'aspell de Zimbra ;
- deux dépendances : `zimbra-aspell`, le moteur, et `zimbra-spell-components (>= 2.0.24)`, les dictionnaires. Depuis
  2.0.24, ce méta ne tire plus ni httpd ni PHP : un `apt install fluid-ng-spell` amène tout ce qu'il faut ;
- une unité durcie comme celle d'EAS :
  - `IPAddressAllow=localhost` et `IPAddressDeny=any` ;
  - `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX` ;
  - aucune écriture sur le disque ;
  - le moteur hérite du bac à sable ;
- une écoute en TCP local, car mailboxd joint une URL HTTP et ne sait pas parler à un socket Unix. Pas de route
  nginx : le navigateur n'en a pas besoin ;
- dans les termes de l'étude des modules, c'est un service du cœur : ni utilisateur, ni passerelle, ni portée.

### `install`

Ce que fait `fluid-ng-spell-config install` (fait, `paquets/fluid-ng-spell/` de Fluid-NG) :
1. Vérifier les prérequis : l'aspell de Zimbra, qui doit donner au moins un dictionnaire sous le compte
   `fluid-ng-spell`, Zimbra et le compte du service. Sinon, rien n'est changé (code 3).
2. Garder une fois la valeur de `zimbraSpellCheckURL` du serveur, dans `/etc/fluid-ng-spell/url-avant`, pour le
   retour arrière. Ce n'est jamais la nôtre.
3. Arrêter le correcteur de Zimbra s'il tourne (`zmspellctl stop`) : son httpd tient `*:7780`.
4. Poser `fluid-ng-spell.conf`, démarrer le socket puis le service, et contrôler sa santé (`fluid-ng-spell -health
   127.0.0.1:7780`, sous le compte du service). Sur un échec, l'état d'avant est remis (code 5).
5. Poser `zimbraSpellCheckURL` sur le serveur : `http://127.0.0.1:7780/aspell.php`.
6. Retirer le service `spell` de Zimbra : `zmprov ms <serveur> -zimbraServiceEnabled spell
   -zimbraServiceInstalled spell`. Sinon, `zmcontrol` relance son httpd.

Les appels à `zmprov` se font sous `zimbra`, bornés à 60 s.

`remove` arrête le socket et le service, retire `fluid-ng-spell.conf`, et vide `zimbraSpellCheckURL` si c'est la
nôtre. mailboxd répond alors `available="0"`, et Classic dit que la vérification n'est pas disponible. C'est sans
danger, et c'est la coupure d'urgence. `remove` ne relance pas le correcteur de Zimbra : il affiche l'adresse
d'avant, et le retour arrière se fait à la main (« Migration », point 4).

`status` dit l'état du socket, du service, de la santé, de l'URL et du correcteur de Zimbra.

### Les essais du paquet

- `paquets/fluid-ng-spell/ci.sh` de Fluid-NG : les essais Go, govulncheck, deux constructions comparées octet par octet,
  `verifier.py` (contenu, propriétaires, durcissement des unités), puis l'essai en conteneur.
- `essai-conteneur.sh`, sur Ubuntu 22.04 et 24.04 (images épinglées) : Zimbra, systemd et aspell y sont des
  doublures. Il vérifie :
  - l'installation, puis `install`, `status` et `remove` ;
  - les retours arrière (service muet, `zmprov ms` refusé, port tenu) ;
  - le verrou et un `zmprov` bloqué ;
  - la mise à jour, la suppression et la purge.

  Il est conforme sur les deux.
- `essais/reel/correcteur-reel.py`, sur une VM Zimbra, en sudoer : Classic corrige par `fluid-ng-spell`. Le
  script prend d'abord la réponse d'`aspell.php` comme référence, installe le paquet, puis compare en français
  et en anglais : mêmes mots et mêmes suggestions. Il vérifie aussi :
  - les mots ignorés du compte ;
  - l'écoute en boucle locale seulement, et le bac à sable (utilisateur, capacités, espace réseau) ;
  - la relance du service, et un moteur tué ;
  - un journal sans texte ;
  - `remove`, puis `install` de nouveau.

  À la fin, il remet le correcteur de Zimbra, sauf avec `--garder`. Ce que le conteneur ne montre pas, ce
  script le montre : `PrivateNetwork=yes` avec le socket de systemd, et `IPAddressAllow=localhost`.

### Plusieurs serveurs

`zimbraSpellCheckURL` se lit sur le serveur de boîtes local. Le plus simple est un `fluid-ng-spell` par serveur de
boîtes, en boucle locale : le service est léger. Sinon, il faut écouter sur une interface, avec `-allowed` limité
aux serveurs de boîtes.

### Retirer httpd et PHP de l'archive

Ne sont plus construits ni livrés :
- `zimbra-spell` et `zimbra-apache` (zm-build) ;
- `zimbra-spell-components`, `zimbra-apache-components`, `zimbra-apache-base` ;
- `zimbra-httpd` 2.4.62, `zimbra-apr` 1.5.2, `zimbra-apr-util` 1.6.1, `zimbra-php` 8.3.0.

Restent, si aspell reste le moteur :
- `zimbra-aspell` (sa bibliothèque et son programme) ;
- les `zimbra-aspell-*` et `zimbra-aspell-zimbra` ;
- `zimbra-spell-base`.

Avec hunspell, ils seraient remplacés par hunspell et ses dictionnaires.

**Supposé, à recouper avec la veille.** Les versions retirées portent des failles connues :
- apr 1.5.2 date de 2015, avant le correctif de CVE-2017-12613 ;
- apr-util 1.6.1 précède celui de CVE-2022-25147 ;
- PHP 8.3.0 est la première 8.3 ;
- httpd 2.4.62 a été suivi de plusieurs versions de sécurité.

**À changer dans la fabrication et l'installeur** :
- `zm-build` : `FOSS_package_list.pl` (`zimbra-spell`), `FOSS_staging_list.pl` (`zm-aspell`), les
  `bundling-scripts` `zimbra-spell.sh` et `zimbra-apache.sh` ;
- `robots.txt` (`zimbra-store.sh`) : à prendre ailleurs que dans `zm-aspell`, que l'on peut alors ne plus suivre ;
- `zmsetup.pl` :
  - liste des paquets (lignes 86, 87 et 110) et port 7780 (ligne 426) ;
  - `SPELLURL` (lignes 1484, 3143, 3359, 3498, 4425, 6028) ;
  - le saut de `zimbra-apache` (lignes 4692, 7143, 7162) ;
- `utilfunc.sh` (ligne 2554), `globals.sh` et `zmupgrade.pm` (ligne 202) ;
- `zmcontrol` et `zmrcd` : le service `spell`.

L'installeur de Fluid-NG pose `fluid-ng-spell` et appelle `install` après `zmsetup`, comme pour EAS.

### Migration d'un serveur existant

1. Installer `fluid-ng-spell`, puis lancer `fluid-ng-spell-config install`. httpd est arrêté, et l'URL est basculée.
2. Faire vérifier par un utilisateur, dans Classic, un texte avec une faute.
3. Après validation : `apt purge zimbra-spell zimbra-apache zimbra-apache-components zimbra-httpd zimbra-php
   zimbra-apr-util zimbra-apr`. On garde aspell et ses dictionnaires.
4. Retour arrière, avant la purge : `remove`, puis `zmprov ms <serveur> +zimbraServiceEnabled spell
   +zimbraServiceInstalled spell` et `zmspellctl start`.

## Décisions (2026-11-08)

1. httpd, apr, apr-util et PHP sont retirés de la distribution, au profit de `fluid-ng-spell`.
2. Le moteur est **aspell** : sa sortie est celle d'`aspell.php` au banc, et il est rapide. hunspell reste une option,
   pour plus tard.
3. Le paquet et la commande s'appellent `fluid-ng-spell` (`cmd/fluid-ng-spell`).
4. Le port reste 7780, sur 127.0.0.1 seulement : mailboxd le joint par `zimbraSpellCheckURL`, et rien ne doit
   l'atteindre de l'extérieur.
