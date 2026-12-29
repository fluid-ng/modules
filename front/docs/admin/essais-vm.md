<!-- Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com> -->
# Essais sur la VM FOSS : commandes à jouer

Les 41 essais de la [conception, § 9](conception.md#9-essais-sur-la-vm-foss), puis la console contre le vrai
mailboxd. Les tableaux de la conception disent quoi attendre et pourquoi ; ici, les commandes, prêtes à coller.

## Le script

[`essais/admin-vm.py`](../../essais/admin-vm.py) joue tout ce document : une ligne `OK`, `ÉCHEC` ou `SAUTÉ` par
essai, numérotée comme ici, avec la valeur observée, et le code de retour 0 seulement si rien n'échoue, ménage
compris. Sur la VM, en utilisateur ordinaire avec `sudo` :

```bash
python3 admin-vm.py --essai-menage                                    # le ménage seul, en quelques secondes
python3 admin-vm.py --essai-journal                                   # C10 à C12 seuls, le paquet posé
python3 admin-vm.py --sans-console                                    # 1 à 41
python3 admin-vm.py --console https://<VM>:9071/ngadmin --preparer-nginx
python3 admin-vm.py --console unix:/run/fluid-ng-admin/admin.sock       # sans nginx
python3 admin-vm.py --console https://<VM>:9071/ngadmin --certificat-commercial   # C47 à C49 seuls, sur un instantané
python3 admin-vm.py --console https://<VM>:9071/ngadmin --appareils COMPTE   # C54 à C60, C82 et C83, sur la VM de fluid-ng-eas
python3 admin-vm.py --console https://<VM>:9071/ngadmin --colonne-avant RELEVE   # avant une mise à jour : le relevé de C86
python3 admin-vm.py --console https://<VM>:9071/ngadmin --colonne RELEVE         # C86 seul, après la mise à jour
python3 admin-vm.py --console https://<VM>:9071/ngadmin --delegue                 # C87 à C97 seuls
python3 admin-vm.py --console https://<VM>:9071/ngadmin --activesync              # C98 à C104 seuls, avec fluid-ng-eas
python3 admin-vm.py --console https://<VM>:9071/ngadmin --listes                  # C105 à C130 seuls
python3 admin-vm.py --console https://<VM>:9071/ngadmin --gestes-133              # C131 à C138 seuls
python3 admin-vm.py --console https://<VM>:9071/ngadmin --ca CONFIANCE --renouvellement UNITE   # A12 et A13, contre Pebble
```

- Domaines `essai-a-<n>.test` et `essai-b-<n>.test`, propres à chaque passage ; tout ce qui est créé est supprimé
  à la fin par SOAP, même après un échec. Le ménage part des noms que le script connaît, complétés par `gaa` et
  `gadl` : il révoque d'abord les grants globaux, ceux de la classe `default` et ceux du serveur dont le
  bénéficiaire est du passage (supprimer un compte ou une liste ne les révoque pas), puis supprime listes, comptes,
  domaines, et les classes de service de `--delegue`. Il dit chaque échec, et la ligne `ménage` est un `ÉCHEC` s'il
  reste un domaine, une classe ou un grant du passage, y compris un grant resté orphelin (son bénéficiaire supprimé
  avant le retrait), cherché par l'identifiant du bénéficiaire dans `gg` et dans le `zimbraACE` de la classe
  `default` et du serveur (`zmprov -l`). `--essai-menage` le joue seul,
  sur quelques objets jetables ; `essais/admin-vm_test.py` l'essaie contre un `zmprov` simulé, sans VM.
- Mots de passe tirés au hasard, passés à `zmprov` par l'entrée standard ou dans des fichiers d'un répertoire 0700
  de zimbra, jamais affichés ; second facteur activé par `EnableTwoFactorAuthRequest`, comme le fait le webmail
  (fluid-ng-2fa doit être posé), codes calculés par le script (TOTP).
- Les boîtes des comptes qui se connectent sont créées d'abord, en parallèle (`zmmailbox gaf`, jusqu'à 600 s).
- Les C passent par HTTP comme le navigateur : cookies, connexion en deux étapes, le jeton CSRF lu dans les pages de
  la session, et un en-tête `Origin` sur chaque POST, comme un navigateur sans Fetch Metadata. Une action sur un
  compte (C6, C33 à C35) passe par la seconde confirmation quand la console la demande : depuis la 0.6.6, pour le
  compte d'un administrateur, ou quand le délégué ne peut pas en lire les marques. Une seule attente de 5 minutes sert
  à C17, C23, C26 et C31 : des sessions ouvertes au début, chacune pour une confirmation. C36 à C46 en ouvrent cinq
  autres, une par confirmation (C38, C39, C42, C43, C46), et attendent au besoin que leur dernier code ait 5 minutes.
  Par le socket, les requêtes passent par un relais lancé en zimbra.
- `--preparer-nginx` pose l'include `*.admin.conf` tant que 0006 manque, `zimbraReverseProxyAdminEnabled`, et
  `fluid-ng-admin-config install` si besoin ; gabarits, réglage et installation sont remis en place à la fin.
- `SAUTÉ` : 28 et 29 (console Classic, de vrais clics), C13 (30 minutes d'inactivité), C8 sans nginx, C9 à C12
  sans le paquet. 41 est une observation : sa ligne dit ce que le serveur a fait.
- C36 à C46 changent des réglages du serveur de `zmhostname`, de la configuration globale et de la classe
  `default` : chacun est remis comme avant, par la console quand l'essai le prévoit, puis par `zmprov` s'il le faut ;
  un réglage qui n'a pas pu l'être est un `ÉCHEC`. C42 passe en dernier : nginx peut redémarrer après un changement
  de ses versions de TLS, et le script attend qu'il réponde de nouveau. C44 est `SAUTÉ` si la configuration globale
  permet déjà la connexion en clair d'IMAP ; C39 ne décoche un service secondaire (`spell`, `snmp`, `stats` ou
  `opendkim`) que s'il est activé.
- C47 à C49 (le certificat commercial) ne se jouent qu'avec `--certificat-commercial`, seuls, sur un instantané qui ne
  sert qu'à cela : la demande remplace la clé que l'annuaire garde pour le serveur, et le certificat d'essai reste
  déployé sur tous ses services, `zmcontrol restart` compris. Sans le drapeau, leurs lignes sont `SAUTÉ`.
  [`essais/autorite-essai.py`](../../essais/autorite-essai.py), posé à côté du script, signe la demande : une racine
  et un intermédiaire faits pour cette signature dans un répertoire temporaire 0700, effacé à la fin, leurs clés
  jamais affichées ; il rend le certificat, l'intermédiaire et la racine (`python3 autorite-essai.py demande.csr`, à la
  main aussi). La clé du serveur n'est jamais lue en clair : le script n'en compare qu'une empreinte.
- C61 à C68 ouvrent leur propre session d'`admin-g` : la fenêtre des gestes destructeurs s'ouvre par une
  confirmation, et les autres sessions du passage en ont donné. C67 crée et supprime un troisième domaine,
  `essai-c-<n>.test` ; le ménage le connaît aussi, ressources comprises (`gacr`, `dcr`), s'il en reste après un échec.
  C84 suit C68 : un lot d'`admin-b` qui rencontre un refus du serveur et un compte disparu. C85 passe après tout le
  reste : la session de C63, gardée en vie par une page lue toutes les quatre minutes, plus de 15 minutes après sa
  dernière confirmation ; le script attend si le passage a été plus court.
- C69 à C81 (la 0.7.5) passent après C68. Le transfert (C69 à C72) envoie de vrais messages par Postfix
  (`sendmail` de Zimbra) à des comptes `fwd-1` à `fwd-3` créés pour lui, et les cherche dans les boîtes par leur
  sujet (`zmmailbox s`) : le transfert caché s'applique dans Postfix, celui de l'utilisateur à la remise. C71 est une
  observation : sa ligne dit si le courrier part encore quand la fonction est coupée. La remise à zéro du second
  facteur (C73 à C75) demande zcs-ng-2fa 0.9.5-zcsng5 ; deux comptes `tfa-1` et `tfa-2` s'enrôlent comme le fait le
  webmail. C74 accorde à `admin-a` les cinq droits, depuis l'écran des droits d'`essai-a` ; C75 joue ensuite le geste
  en délégué. C81 passe en dernier de ces essais : s'il échouait, `admin-g` perdrait son second facteur (et C85, qui
  le demande, échouerait avec lui). C77 lit
  `/opt/zimbra/conf/zmconfigd.cf` ; C78 compare la page des modules à `dpkg-query`. C79 recrée `essai-c` vide, puis
  le supprime.
- `--appareils COMPTE` joue C54 à C60, C82 et C83 seuls, sur la VM de fluid-ng-eas, contre un compte qui garde un
  appareil (`eas-vm.py --garder-appareil`). Trois administrateurs dans le domaine de ce compte : `admin-c`, délégué
  qui lit les comptes sans le droit d'ActiveSync ; `admin-d`, « Admin de domaine » (`domainAdminRights`), qui fait
  l'effacement de C57 ; `global-d`, administrateur global, dont `admin-d` ne voit pas les appareils. Leurs droits sur
  ce domaine sont retirés à la fin, eux supprimés. C83 interroge aussi fluid-ng-eas sur son socket, avec le jeton
  d'`admin-d`, passé sur l'entrée standard d'un relais lancé en root, jamais sur une ligne de commande.
- `--colonne-avant RELEVE`, puis `--colonne RELEVE`, encadrent une mise à jour de la console (0.8.2 vers 0.8.3).
  Le premier relève sept pages sur la version d'avant et l'écrit dans `RELEVE`, qui ne doit pas exister ; le second
  joue C86 sur la nouvelle. Chaque passage fait ses domaines et ses comptes de la même façon : C86 compare les titres
  des cartes, sans leurs nombres, et les classes de la mise en page, jamais les noms. La file `deferred` ne montre
  son résumé que si elle contient des messages.
- `--delegue` joue C87 à C97 seuls : un administrateur délégué fait en un geste, `deleg-1@essai-a`, créé par la
  console. Il crée pour eux deux classes de service, `essai-<n>` (1 Gio, faite classe par défaut d'`essai-a`) et
  `essai2-<n>` (sans limite), et deux groupes d'administrateurs d'`essai-b`, `role-b`, qui tient `domainAdminRights`
  sur `essai-b`, et `parent-b`, dont `role-b` est membre. C88 accorde à `parent-b` un droit sur `essai-a`, un compte,
  une classe, le serveur et le niveau global, chacun retiré avant le suivant : le ménage cherche aussi les grants du
  passage sur le serveur. Le ménage supprime classes et groupes ; C92 remet la classe qu'il change.
- `--activesync` joue C98 à C104 seuls : ActiveSync ouvert et fermé par la console, sur la classe `essai-<n>`, qu'il
  crée et donne à `user-a1`, et sur `user-a1`. Il donne à `admin-c` `getAccountInfo` et `getAccount` sur `essai-a`,
  qui partent avec le domaine, et permet le second facteur à `admin-a` et `admin-c`
  (`zimbraFeatureTwoFactorAuthAvailable`) : la préparation commune ne le leur donne pas, et la console l'exige. Deux
  sessions d'`admin-g` : la seconde garde un code de plus de 5 minutes pour la classe. Il faut fluid-ng-eas et son
  socket pour la console : sans eux, la carte ne paraît pas, et tout est `SAUTÉ`. Le ménage supprime la classe.
  L'attribut d'`user-a1` est lu par `zmprov ga -e`, sans la classe : `zmprov ga` l'applique, et donnerait la valeur
  de la classe pour un compte qui n'a rien de propre.
- `--listes` joue C105 à C130 seuls. C105 à C118 (console 0.12.0) : les listes de distribution par la console. Le script
  crée par `zmprov`, dans `essai-a`, `liste-2`, `liste-3`, `liste-4`, `liste-r` (membre du rôle `admins-a`, créé aussi)
  et `liste-dyn` (groupe dynamique), et `liste-b` dans `essai-b` ; `admin-g` crée `liste-1`, y joue chaque geste, puis
  la renomme et la supprime. Trois sessions d'`admin-g` : deux gardent un code de plus de 5 minutes, pour le
  propriétaire (C110) et la liste dans un rôle (C111) ; une seule attente sert aux deux. Les délégués ont le second
  facteur permis (`zimbraFeatureTwoFactorAuthAvailable`) : `admin-a` tient `domainAdminRights` sur `essai-a` (la
  préparation commune) ; `admin-b` le reçoit sur `essai-a` et `essai-b` ; `admin-c` reçoit sur `essai-a`
  `listDistributionList`, `addDistributionListMember` et `get.dl.displayName`. Ces droits partent avec les domaines ; le
  ménage supprime les listes par leur nom. C115 et C117 disent ce que fait le serveur quand deux réponses sont justes :
  la ligne nomme la sienne. C119 à C130 suivent, même si C105 à C118 s'arrêtent : qui peut écrire à une liste,
  posé par la console, et ce qu'en fait le milter du serveur de messagerie, sur de vrais envois SMTP depuis 127.0.0.1,
  par le port 25 sans authentification et par le port 587 avec STARTTLS et AUTH (jamais `sendmail` : par `pickup`, le
  milter de `smtpd` ne s'applique pas). Le script crée par `zmprov`, dans `essai-a`, `liste-e`, `liste-f`, `liste-g` et
  `liste-h`, chacune avec `user-b1` pour seul membre : il reçoit ce qui passe, cherché dans toute sa boîte
  (`is:anywhere`). Les expéditeurs extérieurs sont `externe@example.org` et `autre@example.org`. Le milter
  (`zimbraMilterServerEnabled` du serveur) est lu au départ, éteint s'il est allumé, allumé pour C122 et éteint pour
  C130 comme le fait un administrateur (`zmprov ms`, `zmmtactl restart`, puis `zmmilterctl start` ou `stop`) ; la valeur
  propre du serveur est remise à la fin quoi qu'il arrive, et le côté messagerie suit. Chaque bascule redémarre le MTA :
  pas sur un serveur qui sert. Le milter garde sa copie d'une liste lue jusqu'à `ldap_cache_group_maxage` (15 minutes
  par défaut) : après un changement de règle sur une liste qu'il a lue, le script la lui fait relire par `zmmilterctl
  refresh` ; C126 dit ce qu'il fait avant. C124 et C129 disent ce que fait le serveur quand deux réponses sont justes :
  la ligne nomme la sienne.
- `--gestes-133` joue C131 à C138 seuls (console 0.12.0) : une classe de service renommée puis supprimée, un message retenu puis libéré, la recherche dans l'annuaire. Le script crée par `zmprov` trois classes, `gest1-<run>` à `gest3-<run>` (la première devient `gest1r-<run>`), et donne `domainAdminCosRights` à `admin-a` sur la première et la troisième ; pour C135 et C136 il pose le relais injoignable des essais de file, envoie un message d'`user-a1`, et remet le relais comme il était ; il supprime le message par son identifiant. Le ménage supprime les classes par leur nom.
- `--essai-journal` joue C10 à C12 seuls, contre le paquet posé et sa console en marche, sans domaine ni compte :
  après une mise à jour du paquet, la rotation se rejoue sans le reste. Une seconde rotation forcée le même jour
  passe depuis 0.6.1, les secondes étant dans le nom du fichier tourné.
- C30 prend les identifiants dans ce que lit le serveur, `zmqstat deferred` lancé directement, et non dans `mailq` :
  `mailq` montre un message dès son dépôt, sans marque comme un message en attente, et son identifiant change en route
  (cleanup, puis amavis). Le script attend que les deux messages y soient et que `mailq` les montre en attente sous
  les mêmes identifiants. C30 dit aussi ce que lit le serveur à la fin (identifiants, durée, erreurs), et les erreurs
  `rmgmt` de `mailbox.log` depuis la lecture. Si la console ne liste pas les messages, C31 est `SAUTÉ` (elle ne peut
  rien supprimer de ce qu'elle ne voit pas) et C32 se joue quand même ; C31 dit dans quelle file le message se trouve
  après (`deferred`, `active`, `hold` ou aucune). C32 remet le relais là où C30 l'a posé, sur le serveur : ses valeurs
  propres d'avant (`gs -e`), ou, s'il n'en avait pas, le retrait de celle que C30 a posée (`-zimbraMtaRelayHost
  valeur`). Jamais par une valeur vide : `sudo -u zimbra -i` perd un argument vide, et zmprov répond alors par son
  usage, sans rien changer. C'était la cause des échecs de C32 en 0.5.0, 0.6.2 et 0.6.3, et non zmconfigd, qui vide
  `relayhost` une fois la valeur retirée, en une à deux minutes : moins de 70 s à la main sur la GA.5 ; lors du
  passage de la 0.6.5, écrit par zmconfigd lui-même en 99 s (C30, le relais posé) et en 48 s (C32, le relais retiré).
  Au passage de la 0.6.4, l'attente et `zmmtactl reload` avaient pris 311 s ensemble, sans dire lequel des deux avait
  écrit. Le script refuse désormais tout argument vide passé à `sudo -i`. C32 lit les deux niveaux, serveur et global,
  avant et après, et attend que `postconf` montre de nouveau le relais effectif, 240 s au plus, puis lance `zmmtactl
  reload`, qui réécrit `main.cf` depuis LDAP. C30 et C32 disent lequel des deux a écrit `relayhost` : zmconfigd
  pendant l'attente, ou le rechargement après elle. C32 suit les messages par leur identifiant, dans toutes les
  files : un message relancé reste actif (`*`) un moment, ce que l'ancien compte des seuls messages sans marque
  prenait pour un départ. C34 et C45 tiennent compte d'imapd (voir leurs lignes). C46 et C47 disent le message de la
  console sur un refus. C48 et C49 sont `SAUTÉ` si C47 n'a pas fait de demande.
- 25 et 26 disent aussi ce que voit le serveur : droits effectifs, `GetAccountRequest` de admin-a, lignes « No cross
  domain right » de `mailbox.log`. 26 lit de plus l'ACE `crossDomainAdmin` dans LDAP (`zmprov -l`) et dit si elle
  nomme bien essai-a en `dom` ; refusé, il rejoue le changement de mot de passe après `zmprov fc -a domain` et
  `fc -a acl`. Pendant 26, la catégorie `zimbra.acl` passe en debug pour admin-a seul (`zmprov aal`, retirée par
  `ral` même après une erreur) ; ses lignes de `mailbox.log` vont dans `admin-vm-26-acl-<passage>.log`, à côté du
  script. Son verdict reste celui du premier essai.

## Règles

- Sous l'utilisateur `zimbra`, dans bash (`su - zimbra`).
- **Aucun mot de passe sur une ligne de commande.** `zmprov` sans commande lit les siennes sur son entrée standard
  (`ProvUtil.interactive`, établi) : le mot de passe passe par un tube, depuis `printf`, une commande interne de
  bash. Il n'apparaît donc ni dans `ps`, ni dans `/proc/*/cmdline`, ni dans l'historique. Les administrateurs
  d'essai se connectent avec `-P fichier`, que `zmprov` et `zmsoap` lisent eux-mêmes.
- Pas de `-v` à `zmprov` sur l'entrée standard : il recopierait chaque ligne, mot de passe compris.
- Sans `-l` : les commandes passent par mailboxd, les droits s'appliquent.
- En mode entrée standard, `zmprov` affiche `prov>` avant chaque résultat et continue après une erreur. Un refus se
  lit `ERROR: service.PERM_DENIED (permission denied: …)` : noter le message exact à chaque fois.

## Préparation (§ 9.1)

```bash
umask 077; D=$(mktemp -d)
for n in admin-a admin-b admin-c exporter; do openssl rand -hex 24 > "$D/$n"; done
mdp() { openssl rand -hex 24; }      # mot de passe jetable, que personne n'aura à saisir

ZA() { zmprov -a admin-a@essai-a.test -P "$D/admin-a" "$@"; }
ZB() { zmprov -a admin-b@essai-a.test -P "$D/admin-b" "$@"; }
ZC() { zmprov -a admin-c@essai-a.test -P "$D/admin-c" "$@"; }

{
  echo 'cd essai-a.test'
  echo 'cd essai-b.test'
  printf 'ca admin-a@essai-a.test %s zimbraIsDelegatedAdminAccount TRUE\n' "$(cat "$D/admin-a")"
  printf 'ca admin-b@essai-a.test %s zimbraIsDelegatedAdminAccount TRUE\n' "$(cat "$D/admin-b")"
  printf 'ca admin-c@essai-a.test %s zimbraIsDelegatedAdminAccount TRUE\n' "$(cat "$D/admin-c")"
  printf 'ca user-a1@essai-a.test %s\n' "$(mdp)"
  printf 'ca user-a2@essai-a.test %s\n' "$(mdp)"
  printf 'ca user-b1@essai-b.test %s\n' "$(mdp)"
  echo 'grr domain essai-a.test usr admin-a@essai-a.test domainAdminRights'
  echo 'grr cos default usr admin-a@essai-a.test domainAdminCosRights'
} | zmprov
zmprov gg -t domain essai-a.test        # doit montrer le grant de admin-a
```

`$(cat "$D/admin-a")` est développé par bash dans les arguments de `printf`, qui est interne : aucun processus ne
reçoit le mot de passe en argument. `cat` ne reçoit que le nom du fichier.

## Admin de domaine (§ 9.2)

```bash
# 1 — attendu : seulement essai-a.test
ZA gad
# 2 — attendu : créé
printf 'ca user-a3@essai-a.test %s\n' "$(mdp)" | ZA
# 3 — attendu : refus, need right: createAccount for domain essai-b.test
printf 'ca user-b2@essai-b.test %s\n' "$(mdp)" | ZA
# 4 — attendu : accepté
printf 'sp user-a1@essai-a.test %s\n' "$(mdp)" | ZA
# 5 — attendu : refus
printf 'sp user-b1@essai-b.test %s\n' "$(mdp)" | ZA
# 6 — attendu : refus, et zimbraIsAdminAccount inchangé (pas d'élévation). Pour un délégué, Zimbra 10.1 masque
#     tout refus sur un compte en « can not access account <id> » (DEFEND_ACCOUNT_HARVEST)
ZA ma user-a1@essai-a.test zimbraIsAdminAccount TRUE
zmprov ga user-a1@essai-a.test zimbraIsAdminAccount
# 7 — attendu : refus, un admin de domaine ne retire pas le 2FA
ZA ma user-a1@essai-a.test zimbraFeatureTwoFactorAuthRequired FALSE
# 8 — attendu : accepté deux fois
ZA ma user-a1@essai-a.test zimbraAccountStatus locked
ZA ma user-a1@essai-a.test zimbraAccountStatus active
# 9 — attendu : accepté, puis remis à FALSE
ZA ma user-a1@essai-a.test zimbraIsDelegatedAdminAccount TRUE
ZA ma user-a1@essai-a.test zimbraIsDelegatedAdminAccount FALSE
# 10 — attendu : refus
ZA mcf zimbraMtaMaxMessageSize 1
# 11 — attendu : refus (il voit la COS, il ne la modifie pas)
ZA mc default zimbraMailQuota 1
# 12 — attendu : refus, le message cite zimbraDomainAdminMaxMailQuota
zmprov ma admin-a@essai-a.test zimbraDomainAdminMaxMailQuota 104857600
ZA ma user-a1@essai-a.test zimbraMailQuota 209715200
# 13 — attendu : accepté
ZA ma user-a1@essai-a.test zimbraMailQuota 52428800
```

## Refus explicite, délégation, suspension (§ 9.3)

```bash
# 14 — attendu : refus, le refus sur le compte l'emporte sur le droit du domaine
zmprov grr account user-a2@essai-a.test usr admin-a@essai-a.test -setAccountPassword
printf 'sp user-a2@essai-a.test %s\n' "$(mdp)" | ZA
# 15 — attendu : accepté, le refus ne vise que user-a2
printf 'sp user-a1@essai-a.test %s\n' "$(mdp)" | ZA
# 16 — attendu : refus, admin-a n'a pas le droit de déléguer
ZA grr domain essai-a.test usr admin-b@essai-a.test domainAdminRights
# 17 — attendu : refus, il ne peut pas donner plus qu'il n'a (refus sur user-a2)
zmprov rvr domain essai-a.test usr admin-a@essai-a.test domainAdminRights
zmprov grr domain essai-a.test usr admin-a@essai-a.test +domainAdminRights
ZA grr domain essai-a.test usr admin-b@essai-a.test domainAdminRights
# 18 — attendu : accepté
zmprov rvr account user-a2@essai-a.test usr admin-a@essai-a.test -setAccountPassword
ZA grr domain essai-a.test usr admin-b@essai-a.test domainAdminRights
# 19 — attendu : créé, admin-b a reçu le droit
printf 'ca user-a4@essai-a.test %s\n' "$(mdp)" | ZB
# 20 — attendu : refus à la connexion, not an admin account
zmprov ma admin-a@essai-a.test zimbraIsDelegatedAdminAccount FALSE
ZA gad
# 21 — attendu : essai-a.test, les grants sont revenus sans rien refaire
zmprov ma admin-a@essai-a.test zimbraIsDelegatedAdminAccount TRUE
ZA gad
```

## Groupe d'administrateurs (§ 9.4)

```bash
# 22 — attendu : créé, le droit vient du groupe
zmprov cdl admins-a@essai-a.test zimbraIsAdminGroup TRUE
zmprov grr domain essai-a.test grp admins-a@essai-a.test domainAdminRights
zmprov adlm admins-a@essai-a.test admin-c@essai-a.test
printf 'ca user-a5@essai-a.test %s\n' "$(mdp)" | ZC
# 23 — attendu : refus, les grants du groupe sont suspendus
zmprov mdl admins-a@essai-a.test zimbraIsAdminGroup FALSE
printf 'ca user-a6@essai-a.test %s\n' "$(mdp)" | ZC
# 24 — attendu : créé
zmprov mdl admins-a@essai-a.test zimbraIsAdminGroup TRUE
printf 'ca user-a6@essai-a.test %s\n' "$(mdp)" | ZC
```

## Entre domaines (§ 9.5)

```bash
# 25 — attendu : refus, le membre est d'un autre domaine
zmprov cdl liste-a@essai-a.test
zmprov adlm liste-a@essai-a.test user-b1@essai-b.test
# zmprov sp cherche d'abord le compte (GetAccountRequest : getAccountInfo, et au moins un attribut lisible, d'où
# getAccount), puis change le mot de passe par son identifiant (setAccountPassword) : les trois droits, par la liste
zmprov grr dl liste-a@essai-a.test usr admin-a@essai-a.test getAccountInfo
zmprov grr dl liste-a@essai-a.test usr admin-a@essai-a.test getAccount
zmprov grr dl liste-a@essai-a.test usr admin-a@essai-a.test setAccountPassword
printf 'sp user-b1@essai-b.test %s\n' "$(mdp)" | ZA
# 26 — attendu : accepté
zmprov grr domain essai-b.test dom essai-a.test crossDomainAdmin
# l'ACE telle que LDAP la garde : l'identifiant de essai-a.test, dom, crossDomainAdmin
zmprov -l gd essai-b.test zimbraACE
zmprov -l gd essai-a.test zimbraId
zmprov aal admin-a@essai-a.test zimbra.acl debug
printf 'sp user-b1@essai-b.test %s\n' "$(mdp)" | ZA
# refusé : une seconde fois, les caches du domaine et des droits vidés
zmprov fc -a domain essai-b.test
zmprov fc -a acl
printf 'sp user-b1@essai-b.test %s\n' "$(mdp)" | ZA
zmprov ral admin-a@essai-a.test zimbra.acl
# 27 — retiré, pour la suite
zmprov rvr domain essai-b.test dom essai-a.test crossDomainAdmin
```

## Console Classic (§ 9.6)

28 et 29 se font avec de vrais clics, dans Safari puis Chrome : `https://<VM>:7071`, compte `admin-a@essai-a.test`.
Le mot de passe se colle depuis le fichier, sans l'afficher : sur la VM, `xclip` n'existe pas ; le plus simple est
de le lire du poste par la session ssh, `ssh <VM> sudo cat …/admin-a | pbcopy`, puis de vider le presse-papiers.

## Compte de l'exporteur (§ 9.7)

```bash
{
  printf 'ca zcs-ng-exporter@essai-a.test %s zimbraIsDelegatedAdminAccount TRUE zimbraIsSystemAccount TRUE zimbraHideInGal TRUE zimbraPasswordLockoutEnabled FALSE\n' "$(cat "$D/exporter")"
  for r in getServerStats getServiceStatus listServer get.server.zimbraServiceHostname get.server.zimbraServiceEnabled; do
    echo "grr global usr zcs-ng-exporter@essai-a.test $r"
  done
} | zmprov
ZE() { zmsoap -a zcs-ng-exporter@essai-a.test -P "$D/exporter" -t admin "$@"; }

# 30 — attendu : la liste des compteurs (lmtp_rcvd_msgs, soap_count…)
ZE GetServerStatsRequest
# 31 — attendu : l'état des services
ZE GetServiceStatusRequest
# 32 — attendu : les serveurs, avec seulement les attributs accordés
ZE GetAllServersRequest
# 33 — attendu : refus (manageMailQueue)
ZE GetMailQueueInfoRequest/server @name="$(zmhostname)"
# 34 — attendu : refus
ZE GetAccountRequest/account=user-a1@essai-a.test @by=name
# 35 — attendu : liste vide
ZE GetAllDomainsRequest
# 36 — attendu : refus
S=$(zmprov gs "$(zmhostname)" zimbraId | awk '/^zimbraId/{print $2}')
ZE ModifyServerRequest/id="$S" ../a=essai @n=description
```

## Double authentification (§ 9.8, une fois Maldua installé)

```bash
# 37 — attendu : refus account.TWO_FACTOR_SETUP_REQUIRED
zmprov ma admin-b@essai-a.test zimbraFeatureTwoFactorAuthAvailable TRUE zimbraFeatureTwoFactorAuthRequired TRUE
ZB gad
# 38 — admin-b active son second facteur dans le webmail, puis ; attendu : répond. zmsoap --totp n'achève pas la
#      connexion en deux temps (AUTH_EXPIRED) : le script la fait comme la console, AuthRequest avec le mot de
#      passe, puis avec le jeton provisoire (verifyAccount) et le code, avant GetVersionInfoRequest
zmsoap -a admin-b@essai-a.test -P "$D/admin-b" -t admin --totp <code> GetVersionInfoRequest
# 39 — attendu : refus, le serveur exige le code
zmsoap -a admin-b@essai-a.test -P "$D/admin-b" -t admin GetVersionInfoRequest
# 40 — attendu : le champ ua montre l'agent de zmsoap
grep -a 'GetVersionInfoRequest' /opt/zimbra/log/mailbox.log | tail -n 3
# 41 — à observer : avec le 2FA actif mais pas exigé, le serveur demande-t-il le code ?
zmprov ma admin-a@essai-a.test zimbraFeatureTwoFactorAuthAvailable TRUE
#      (admin-a active son second facteur dans le webmail, sans Required)
ZA gad
```

Pour l'activation dans le webmail (38, 41), même chose que pour 28 : le mot de passe se colle, il ne se tape pas.

## La console contre le vrai mailboxd

Après 37 à 41 : la console n'ouvre de session qu'avec un second facteur, et sur cette VM seul Maldua en donne. On
garde donc les comptes d'essai jusqu'ici, le nettoyage vient à la fin.

### Le binaire

```bash
# en root, le .deb copié sur la VM
dpkg-deb -f zcs-ng-admin_0.3.0-zcsng1_amd64.deb Description | grep SHA-256   # empreinte du binaire
```

### A. Sans le paquet : la console seule, en quelques minutes

Rien n'est installé ; le zimbra-proxy n'a pas à connaître `*.admin.conf`.

```bash
# en root
Z=$(mktemp -d); chmod 0755 "$Z"; dpkg-deb -x zcs-ng-admin_0.3.0-zcsng1_amd64.deb "$Z"
install -d -o zimbra -g zimbra -m 0700 /tmp/console-essai
su - zimbra -c "$Z/usr/lib/fluid-ng-admin/fluid-ng-admin -zimbra https://127.0.0.1:7071 \
  -zimbra-nom \$(zmhostname) -zimbra-ca /opt/zimbra/conf/ca/ca.pem \
  -audit /tmp/console-essai/audit.jsonl -ecoute 127.0.0.1:7098"
```

Puis, du poste : `ssh -L 7098:127.0.0.1:7098 <VM>`, et `http://127.0.0.1:7098/ngadmin/` dans Safari et dans Chrome.
Sans proxy, la console voit 127.0.0.1 pour tous : l'adresse de l'administrateur ne se vérifie qu'en B.

Si la VM a un certificat commercial sur 7071, `-zimbra-ca /opt/zimbra/conf/ca/ca.pem` marche quand même : il s'ajoute aux autorités du système, qui valident la chaîne. Le retirer marche aussi.

### B. Avec le paquet, derrière nginx sur 9071

Il faut le point d'inclusion `*.admin.conf` dans les deux gabarits d'administration, que porte le patch 0006 de
`zm-nginx-conf` ([zm-nginx-conf/](zm-nginx-conf/)). Tant que l'archive ne l'a pas, on l'ajoute à la main sur la
VM : c'est ce que vérifie `fluid-ng-admin-config install`, qui sort en 3 sans lui.

```bash
# en root
T=/opt/zimbra/conf/nginx/templates
for f in nginx.conf.web.admin.default.template nginx.conf.web.admin.template; do
  cp -p "$T/$f" "/root/$f.avant-0006"
  # même place que le patch : avant le premier « location / »
  awk '!fait && /^    location \/$/ { print "    include                 /etc/fluid-ng/nginx.d/*.admin.conf;\n"; fait=1 } { print }' \
    "/root/$f.avant-0006" > "$T/$f"
done
grep -n 'admin.conf' "$T"/nginx.conf.web.admin*.template     # une ligne par gabarit
su - zimbra -c 'zmproxyctl restart'
grep -n 'admin.conf' /opt/zimbra/conf/nginx/includes/nginx.conf.web.admin.default

dpkg -i zcs-ng-admin_0.3.0-zcsng1_amd64.deb      # n'active rien
fluid-ng-admin-config status                       # code 3, tout à non
fluid-ng-admin-config install                      # nom tiré de zimbra_server_hostname, CA de Zimbra, 12 mois
fluid-ng-admin-config status                       # code 0, cinq fois oui
systemd-analyze security fluid-ng-admin.service    # exposition : à noter dans le compte rendu
lsattr /var/log/fluid-ng/admin/audit.jsonl         # ----a---…
```

Puis `https://<VM>:9071/ngadmin/`, dans Safari et dans Chrome.

Pour revenir en arrière : `fluid-ng-admin-config remove`, `dpkg --purge fluid-ng-admin`, remettre les deux gabarits de
`/root/*.avant-0006`, `zmproxyctl restart`. Le journal d'audit reste dans `/var/log/fluid-ng/admin` : `chattr -a`
sur chaque fichier avant de l'effacer.

### Ce qu'il faut voir

| # | Geste | Attendu |
|---|---|---|
| C1 | se connecter avec `admin-c` (pas de second facteur) | avec `-require-second-factor` : refus « sans second facteur », et `mailbox.log` montre un `EndSessionRequest` juste après l'`AuthRequest` ; sans l'option (le défaut) : session ouverte, et le journal d'audit dit « without a second factor » |
| C2 | se connecter avec `fluid-ng-exporter` | refus 403 qui nomme le compte technique ; `EndSessionRequest` au journal. L'exporteur ne lit pas son propre `zimbraIsSystemAccount` (pas `accountInfo`) : la console ne peut pas le distinguer d'un compte sans second facteur, et son message couvre les deux cas |
| C3 | se connecter avec `admin-b`, puis le code | session ouverte ; seul `essai-a.test` est listé |
| C4 | créer un compte dans `essai-a.test` | créé ; deux lignes au journal, `intention` puis `resultat` `ok` |
| C5 | ouvrir `user-b1@essai-b.test` par son adresse | refus du serveur, affiché tel quel |
| C6 | `zmprov ma admin-b@essai-a.test zimbraDomainAdminMaxMailQuota 104857600`, puis dans la console le quota de `user-a1` à 200 Mo | refus qui cite `zimbraDomainAdminMaxMailQuota`, la saisie reste dans le formulaire ; à 50 Mo, accepté |
| C7 | `grep -a 'fluid-ng-admin' /opt/zimbra/log/mailbox.log \| tail` | `ua=fluid-ng-admin…;req=<id>` : l'`id` est celui de la ligne d'audit |
| C8 | (B seulement) même `grep` | `oip=` porte l'adresse du poste, pas 127.0.0.1 |
| C9 | (B) `journalctl -u fluid-ng-admin FLUIDNG_AUDIT_ACTION=account.create -o verbose` | l'entrée, avec ses champs `FLUIDNG_AUDIT_*` et la ligne entière |
| C10 | (B) `/usr/lib/fluid-ng-admin/fluid-ng-admin audit verifier /var/log/fluid-ng/admin/audit.jsonl` | « chaîne intacte » |
| C11 | (B) `logrotate -f /etc/logrotate.d/fluid-ng-admin`, puis C10 sur le fichier tourné et le nouveau | « chaîne intacte » ; le nouveau commence par `journal.join` ; les deux en `+a` |
| C12 | (B) en root : `: > /var/log/fluid-ng/admin/audit.jsonl` | `Operation not permitted` |
| C13 | inactivité de 30 minutes, puis un clic | retour à la connexion |

Écran des droits, avec un administrateur global qui a son second facteur (Maldua). Le compte `admin` créé par
l'installation l'a s'il l'a activé dans le webmail ; sinon, l'activer d'abord.

| # | Geste | Attendu |
|---|---|---|
| C14 | `essai-a.test`, « Droits » | les grants posés par 9.1 à 9.3 : `admin-a` et `admin-b` en `domainAdminRights` ; les mêmes que `zmprov gg -t domain essai-a.test` |
| C15 | moins de 5 minutes après la connexion, accorder `setAccountPassword` à `admin-c@essai-a.test` | accordé sans rien redemander ; `zmprov gg -t domain essai-a.test` le montre ; au journal, `right.grant` avec le bénéficiaire dès l'intention |
| C16 | accorder un droit à `user-a1@essai-a.test` | refus en français (« doit être un administrateur délégué… »), la réponse de `RightCommand` en détail, la saisie gardée |
| C17 | plus de 5 minutes après, retirer le droit de C15 | la console demande mot de passe et code ; un mauvais code : refus, rien ne change ; le bon : retiré. `mailbox.log` : deux `AuthRequest`, un `GetInfoRequest` puis un `EndSessionRequest`, avec le même `req=` que la ligne `confirmation` du journal |
| C18 | se connecter avec `admin-b` (délégué, second facteur de 38), ouvrir `essai-a.test` | le lien « Droits » et la page s'accordent : `viewGrants` est la lecture de `zimbraACE`, que `domainAdminRights` donne par `getDomain` ; le lien est là, la page s'ouvre. Sans ce droit : pas de lien, et la page à la main montre le refus du serveur |
| C19 | « Droits globaux », après 9.7 | `getServerStats`, `getServiceStatus`, `listServer` et les deux `get.server.*` du compte de l'exporteur ; retirer `get.server.zimbraServiceEnabled` par sa ligne ; « Autre droit » le refuse (« Ce droit n'est pas dans la liste du serveur. »), sans appeler le serveur ; le remettre par `zmprov grr`, comme 9.7 ; l'exporteur (30 à 32) répond comme avant |

Administrateurs et rôles (tranche 2) : avec la version qui les porte, après la 0.2.0. Même administrateur global.

| # | Geste | Attendu |
|---|---|---|
| C20 | « Administrateurs » | `admin` en global ; `admin-a`, `admin-b`, `admin-c` et `fluid-ng-exporter` en délégué, l'exporteur en « compte technique » ; le second facteur comme `zmprov ga <compte> zimbraTwoFactorAuthEnabled zimbraFeatureTwoFactorAuthRequired` ; le rôle `admins-a@essai-a.test` de 22 |
| C21 | fiche de `admin-c`, puis droits effectifs sur `essai-a.test` | le rôle `admins-a@essai-a.test` ; `domainAdminRights` sur `essai-a.test`, « rôle admins-a@essai-a.test » ; les droits effectifs, les mêmes que `zmprov ger domain essai-a.test admin-c@essai-a.test` |
| C22 | fiche du rôle `admins-a@essai-a.test` ; puis `zmprov mdl admins-a@essai-a.test zimbraIsAdminGroup FALSE`, la recharger, et le remettre à `TRUE` | membre `admin-c`, droit `domainAdminRights` ; à `FALSE`, le rôle sort de la liste et sa fiche dit « pas un rôle » |
| C23 | plus de 5 minutes après la connexion, « Nommer » `user-a1@essai-a.test`, second facteur exigé | la console demande mot de passe et code ; un mauvais code : rien ne change (`zmprov ga user-a1@essai-a.test zimbraIsDelegatedAdminAccount` vide) ; le bon : nommé, et `zmprov ga` montre `zimbraIsDelegatedAdminAccount`, `zimbraFeatureTwoFactorAuthRequired` et `zimbraFeatureTwoFactorAuthAvailable` à `TRUE`. Au journal : `confirmation`, puis `administrator.name` avec l'avant et l'après. `mailbox.log` : deux `AuthRequest`, `GetInfoRequest`, `EndSessionRequest`, puis `ModifyAccountRequest` |
| C24 | fiche de `user-a1`, « Retirer la qualité d'administrateur délégué » | retiré sans rien redemander s'il reste du temps à la confirmation de C23 ; `zimbraIsDelegatedAdminAccount` à `FALSE` ; au journal `administrator.remove` |
| C25 | se connecter avec `admin-b` (droits de 18, second facteur de 38) ; « Administrateurs », fiche de `admin-c`, puis « Nommer » `user-a2@essai-a.test` | la liste ne montre que ce que le serveur lui laisse voir ; sur la fiche, chaque partie refusée le dit à sa place (noter lesquelles : `viewGrants`, `checkRightUsr`) ; pas de case du second facteur ; nommé, comme au n° 9 ; le remettre à `FALSE` |

Rôles donnés, retirés et créés : avec la version qui les porte, après la 0.3.0. Même administrateur global.

| # | Geste | Attendu |
|---|---|---|
| C26 | « Nouveau rôle » `assistance@essai-a.test`, modèle Assistance, domaine `essai-a.test`, plus de 5 minutes après la connexion | confirmation demandée ; un mauvais code : rien de créé (`zmprov gdl assistance@essai-a.test` : introuvable) ; le bon : créé, et `zmprov gdl` montre `zimbraIsAdminGroup`, `zimbraHideInGal` à `TRUE` et `zimbraMailStatus` à `disabled` ; `zmprov gg -t domain essai-a.test` montre ses cinq droits en `grp`. Au journal : `confirmation`, `role.create`, puis cinq `right.grant` |
| C27 | sur sa fiche, le donner à `admin-c@essai-a.test` | `zmprov gdlm assistance@essai-a.test` montre `admin-c` ; au journal `role.give` avec les membres avant et après ; la fiche d'`admin-c` montre les deux rôles |
| C28 | depuis la fiche d'`admin-c`, « Retirer » ce rôle ; puis le donner à `user-a1@essai-a.test` (pas administrateur) | retiré, `role.remove` au journal ; pour `user-a1`, la confirmation prévient que le rôle ne lui donnera rien tant qu'il n'est pas nommé |
| C29 | « Services », en administrateur global ; puis `zmcontrol status` en zimbra, et la même page en `admin-b` | les services de `zmcontrol status`, un relevé de moins de 2 minutes ; pour `admin-b`, « Aucun service visible » sans refus, ou les serveurs sur lesquels il tient `getServiceStatus` |
| C30 | `zmprov ms <MTA> zimbraMtaRelayHost injoignable.invalid:25` (ou un domaine sans MX), envoyer deux messages vers l'extérieur, puis « Files d'attente » | la file « En attente » les compte comme `zmqstat deferred`, et les liste une fois sa lecture faite (le script la relit jusqu'à 100 s) ; le résumé donne le domaine et la raison ; un clic sur le domaine filtre |
| C31 | plus de 5 minutes après la connexion, « Supprimer » l'un d'eux | le message tel que le serveur le voit, puis mot de passe et code ; `mailq` ne le montre plus ; au journal `confirmation` puis `queue.delete` avec l'expéditeur et l'identifiant ; un `POST` à la main avec `id=ALL` : refusé par la console, `mailq` inchangé |
| C32 | remettre `zimbraMtaRelayHost` là où C30 l'a posé, puis « Relancer toute la file » | serveur (`gs -e`) et global (`gcf`) comme avant, `postconf` revenu au relais effectif ; les messages partis de toutes les files (`mailq`, par identifiant) ; au journal `queue.requeue_all` |
| C33 | `zmprov ma user-a3@essai-a.test zimbraPasswordLockoutEnabled TRUE zimbraPasswordLockoutMaxFailures 3`, puis trois `AuthRequest` avec un mauvais mot de passe (le script les envoie ; à la main : trois fois `zmsoap -m user-a3@essai-a.test -p mauvais GetInfoRequest`) ; « Sessions et verrou » de `user-a3`, puis « Débloquer » | « Bloqué (échecs) », 3 échecs, « après 3 échecs, pour 1h » ; débloqué : `zmprov ga user-a3@essai-a.test zimbraAccountStatus zimbraPasswordLockoutFailureTime zimbraPasswordLockoutLockedTime` ne donne plus que `active` ; au journal `account.unlock` avec `lockout` et 3 échecs dans l'intention |
| C34 | donner à `user-a4` un mot de passe tiré dans `$D/user-a4` (par stdin) ; ouvrir une session webmail (le script : `AuthRequest`, puis une requête qui demande une session, comme le webmail), et une session IMAP qui dure, sur un dossier sélectionné (Zimbra n'ouvre la session qu'au `SELECT`) : `python3 -c 'import imaplib,sys,time; m=imaplib.IMAP4_SSL("localhost"); m.login(sys.argv[1], open(sys.argv[2]).read().strip()); m.select("INBOX"); time.sleep(900)' user-a4@essai-a.test "$D/user-a4" &` ; « Sessions et verrou » de `user-a4`, puis « Fermer ses sessions » | avant : une session « Webmail et SOAP » et une « IMAP », ou, si imapd sert l'IMAP, la page qui dit que ses sessions n'y sont pas ; après : `zimbraAuthTokenValidityValue` augmenté de un ; le webmail renvoie à sa connexion au clic suivant (le script : l'ancien jeton est refusé) ; la session IMAP reste ouverte ; noter combien de temps la session webmail reste listée ; au journal `account.sessions.close` avec la valeur avant et après, en clair |
| C35 | se connecter avec `admin-b` ; « Sessions et verrou » de `user-a1`, puis « Fermer ses sessions » | la partie des sessions dit le refus à sa place (`getSessions`) ; la politique s'affiche, ou « que vous ne pouvez pas lire » si `admin-b` ne lit pas la classe `default` (noter laquelle) ; fermées : `zimbraAuthTokenValidityValue` de `user-a1` augmenté de un |
| C36 | « Serveurs », en administrateur global | les serveurs de `zmprov gas`, chacun avec ses services activés comme `zmprov gs <serveur> zimbraServiceEnabled` ; chacun avec son point d'état et son libellé, « la console lui parle » nulle part |
| C37 | sur la fiche de ce serveur, « Délai SMTP » à 90, puis vidé | `zmprov gs <serveur> zimbraSmtpTimeout` donne 90, puis la valeur de `zmprov gcf zimbraSmtpTimeout` ; la fiche dit « Propre au serveur », puis « Hérité » ; au journal `server.modify`, avant `null` et après `"90"` ; pas de confirmation |
| C38 | « Réseaux de confiance » : y ajouter `0.0.0.0/0`, puis `[2001:db8::]/31`, puis `192.0.2.0/24`, plus de 5 minutes après la connexion | les deux premiers refusés, rien d'écrit (`zmprov gs <serveur> zimbraMtaMyNetworks` inchangé) ; le troisième : le récapitulatif dit « Ajoutés : 192.0.2.0/24 », « Retirés : aucun », puis mot de passe et code ; écrit, et `postconf mynetworks` le montre une fois zmconfigd passé ; le retirer ensuite de même |
| C39 | « Services » de ce serveur : un `POST` à la main sans `service-mailbox` (la case est grisée), puis décocher `spell` (ou un service secondaire installé) | `mailbox` : refus, même confirmé, `zimbraServiceEnabled` inchangé ; `spell` : récapitulatif, confirmation, retiré de `zimbraServiceEnabled` ; le recocher |
| C40 | les volumes de la fiche, puis la même fiche en `admin-b` | les volumes de `zmvolume -l` (nom, type, chemin, courant) ; pour `admin-b`, les réglages « illisibles », aucun formulaire, et les volumes refusés à leur place (`manageVolume`) |
| C41 | « Réglages globaux », en administrateur global ; « Résultats de la GAL » à 200, puis le vider | `zmprov gcf zimbraGalMaxResults` donne 200 ; vidé : refus « une valeur est nécessaire », rien d'écrit ; au journal `settings.modify`, avant et après |
| C42 | « Versions de TLS du proxy » : ajouter `TLSv1.1`, plus de 5 minutes après la connexion ; puis la remettre comme avant | le récapitulatif avertit (obsolète), puis mot de passe et code ; `zmprov gcf zimbraReverseProxySSLProtocols` le montre ; remis de même |
| C43 | « Adresses de confiance » : ajouter `0.0.0.0/0`, puis `192.0.2.10` | le premier refusé, rien d'écrit ; le second : récapitulatif « Ajoutés : 192.0.2.10 », confirmation, `zmprov gcf zimbraMailTrustedIP` le montre ; le retirer |
| C44 | « Connexion en clair » d'IMAP à oui, sans continuer ; `zmprov gs <serveur> zimbraImapCleartextLoginEnabled` sur un serveur qui la règle lui-même | le récapitulatif avertit (mots de passe en clair) et nomme les serveurs qui ont leur propre valeur ; Annuler : rien d'écrit |
| C45 | « Certificats », en administrateur global, une fois les certificats lus (`?wait=1`) ; puis `zmcertmgr viewdeployedcrt` en zimbra | les mêmes certificats par service (noms, émetteur, `notAfter`) ; l'état suit la date ; un serveur sans MTA n'a pas de ligne `mta` ; `zmcertmgr` montre aussi `imapd`, même sans le service : la carte de chaque serveur dit qu'il n'est pas lu, à la place d'une ligne |
| C46 | la fiche de la classe `default`, plus de 5 minutes après la connexion : le quota, puis la longueur minimale du mot de passe de 6 à 8 (de sa valeur à une autre) | le quota s'écrit sans confirmation ; pour la longueur, mot de passe et code demandés, le résumé dit « 6 → 8 », un mauvais code n'écrit rien ; `zmprov gc default zimbraPasswordMinLength` donne 8 ; remettre les deux |
| C47 | sur un instantané de la VM : « Certificat commercial » du serveur, une demande pour `<serveur>` et `webmail-<passage>.<domaine du serveur>` (Zimbra refuse un nom sans suffixe public, comme `.test`), organisation `Essai "A"`, puis `Essai A` ; plus de 5 minutes après la connexion | le guillemet refusé, rien de créé ; puis récapitulatif, mot de passe et code ; `zmcertmgr viewcsr comm` en zimbra montre le sujet et les deux noms ; `zmprov -l gs -e <serveur> zimbraSSLPrivateKey` a changé (lu dans LDAP : par SOAP, mailboxd répond depuis son cache du serveur) ; au journal `certificate.csr` |
| C48 | « Télécharger la demande », la signer avec `autorite-essai.py`, puis coller le certificat et l'intermédiaire seuls ; puis ajouter une clé privée ; puis le tout avec la racine | la demande téléchargée est celle de `/opt/zimbra/ssl/zimbra/commercial/commercial.csr` ; racine manquante nommée ; clé privée refusée et non réaffichée ; puis récapitulatif (noms, émetteur, empreinte SHA-256 comme `openssl x509 -fingerprint -sha256`) |
| C49 | « Déployer », plus de 5 minutes après la connexion : mot de passe et code ; puis `zmcertmgr viewdeployedcrt` en zimbra ; `zmcontrol restart` ; `openssl s_client -connect 127.0.0.1:443 -servername <serveur>`, de même sur 9071 | déployé : les quatre services portent le nouveau certificat (émetteur, `notAfter`) ; au journal `certificate.deploy` avec l'empreinte du certificat et de sa chaîne ; les identifiants d'envoi que mailbox.log écrit lui-même (`Received plain: Upload: { … uploadId=… }`) n'apparaissent ni dans le journal d'audit ni dans `journalctl -u fluid-ng-admin` ; après le redémarrage, 443 et 9071 servent le nouveau certificat |
| C50 | la fiche de `user-a5` demandée comme une image d'un autre site (`Sec-Fetch-Site: same-site`, `Sec-Fetch-Dest: image`), puis comme un lien suivi d'un clic (`cross-site`, `navigate`, `document`, `Sec-Fetch-User: ?1`) | 403 avec un lien « L'ouvrir », aucune lecture au journal ; puis 200, et une ligne `account.view` |
| C51 | modifier `user-a5` par un POST sans `Origin` ni Fetch Metadata ; puis avec un cookie `ngadmin_csrf` posé à la main et la même valeur dans le formulaire | 403 les deux fois ; `zmprov ga` inchangé |
| C52 | « Nom affiché » de `user-a5` avec un saut de ligne | 400, « Saisie refusée », rien d'envoyé à Zimbra |
| C53 | « Droits » du domaine, puis une page de la file `deferred` filtrée par domaine | au journal `rights.view`, puis `queue.view` avec la file, la page et le filtre |
| C54 | sur la VM de fluid-ng-eas, un compte avec un appareil laissé par `eas-vm.py --garder-appareil` : sa fiche, puis « Appareils ActiveSync », en administrateur global | le lien sur la fiche ; l'appareil, avec son identifiant ; au journal `account.devices.view` |
| C55 | « Appareils ActiveSync » du domaine du compte : permettre l'effacement à distance (si l'option était déjà là : la retirer puis la remettre) | « effacement à distance permis » ; au journal `domain.remote_wipe`, `effacement_permis` avant et après |
| C56 | un `POST` « compte seul » sur un appareil du compte | 409, « nécessite une montée de protocole », aucune confirmation demandée, aucune intention au journal |
| C57 | « Effacer : remise à l'état d'usine », par `admin-d`, juste après sa connexion ; un mauvais code, puis le bon | le récapitulatif nomme l'appareil et l'état d'usine, la confirmation est demandée malgré le code frais ; 401, puis 303 ; « effacement demandé » sur la ligne ; au journal l'intention d'`admin-d` avec les 8 premiers caractères de l'identifiant, et le résultat `ok`. Puis `eas-vm.py --apres-effacement <compte> <identifiant>` : l'appareil reçoit `RemoteWipe`, l'accuse, et quitte le registre |
| C58 | les appareils du même compte, par `admin-c`, administrateur délégué qui a `getAccount` sur le domaine mais pas le droit de poser `zimbraFeatureMobileSyncEnabled` | pas de lien sur la fiche ; 403 de fluid-ng-eas (« le droit set.account.zimbraFeatureMobileSyncEnabled ») ; au journal `account.devices.view`, `refuse`, `eas.droit` |
| C59 | l'option du domaine remise comme avant C55 | « non permis » si elle l'était, sinon inchangée |
| C60 | « Modules Fluid-NG » en administrateur global, puis par `admin-c` | EAS « répond » ; l'exporteur et le correcteur « écoute » ou « non joignable d'ici » ; le webmail selon `fluid-ng-front-config status` : avec `sante_console=oui`, « répond » puis « joint Zimbra », seul passage qui prouve que l'unité de la console atteint le socket ; sinon « socket absent » (ou « ne répond pas » avec le groupe), la commande montrée, et la note dit que ce passage n'est pas cette preuve ; un module que `dpkg-query` ne tient pas pour installé, « non installé sur ce serveur » ; 403 pour `admin-c` |
| C82 | `admin-d`, « Admin de domaine » du domaine du compte : la fiche, « Appareils ActiveSync », puis la page du domaine et un changement de son option | le lien et les mêmes appareils qu'en C54, au journal sa consultation `ok` ; l'option lue, sans formulaire ; le changement refusé par fluid-ng-eas (403, « le droit modifyDomain »), l'option inchangée |
| C83 | `admin-d` sur les appareils de `global-d`, administrateur global du même domaine : par la console, puis à fluid-ng-eas directement, avec son propre jeton ; le même appel sur le compte de l'appareil | refusé par la console, rien de listé ; 403 de fluid-ng-eas, `{"raison":"droit","droit":"set.account.zimbraFeatureMobileSyncEnabled"}` ; 200 sur le compte de l'appareil |
| C61 | la fiche du domaine `essai-a`, avec une session neuve d'`admin-g` | une case par compte, désactivée pour `admin-g` et pour `fluid-ng-exporter` (compte technique) ; le formulaire « Supprimer la sélection » |
| C62 | « Supprimer la sélection » de `lot-1`, `lot-2`, `admin-g`, `fluid-ng-exporter` et d'une adresse qui n'existe pas ; puis 3 comme nombre retapé | le récapitulatif : « 2 comptes à supprimer », les trois autres écartés avec leur raison ; 400, `lot-1` et `lot-2` toujours là |
| C63 | le nombre 2 ; un mauvais code, puis le bon | la confirmation est demandée malgré le code de la connexion ; 401, puis 303 ; la page du lot finit sur « Terminé », les deux « supprimé » ; `zmprov ga` : plus de compte ; au journal, quatre lignes `account.delete` (intention et résultat) qui portent l'identifiant du lot, deux `ok` |
| C64 | aussitôt, un lot de `lot-3` | pas de confirmation (la fenêtre de 15 minutes) ; 303, `lot-3` supprimé |
| C65 | `admin-b`, délégué d'`essai-a` : un lot de `user-b1@essai-b` ; la fiche d'`essai-a` ; un `POST` de suppression d'`essai-a` | `user-b1` écarté, sans formulaire de confirmation, toujours là ; pas de carte « Supprimer le domaine » ; 409 (son propre compte est dans le domaine) |
| C66 | renommer `ren-1` en `ren-1x`, l'ancienne adresse gardée ; puis renommer `admin-g` lui-même | 303 ; `ren-1x` existe avec l'alias `ren-1` ; au journal `account.rename` et `account.alias.add`, `ok` ; 409 pour son propre compte |
| C67 | un domaine `essai-c` : deux comptes (un avec un alias), une liste avec un alias, une ressource, et un alias `ext-c@essai-c` d'`user-a1@essai-a` ; « Supprimer le domaine », un nom faux, puis `essai-c` | le récapitulatif compte 2 comptes, 1 ressource, 1 liste ; 400 sur le nom faux ; 303, sans confirmation si la fenêtre de C63 est encore ouverte ; le lot fini, `zmprov gd` : plus de domaine, `user-a1` sans `ext-c` ; au journal, dans le lot : `alias.remove` 1, `list.delete` 1, `resource.delete` 1, `account.delete` 2, `domain.delete` 1, tous `ok` |
| C68 | un `POST` de suppression d'`essai-a` par `admin-g` | 409 (son propre compte est dans le domaine), le domaine intact |
| C84 | `admin-b` : un lot de `lot-4` à `lot-7` ; après le récapitulatif, `zmprov grr account lot-5 usr admin-b -deleteAccount` et `zmprov da lot-6` ; puis le nombre 4 | le récapitulatif : « 4 comptes à supprimer » ; 303, le lot va jusqu'au bout : `lot-4` et `lot-7` « supprimé », `lot-5` « refusé » et toujours là, `lot-6` « refusé » lui aussi et disparu (`zmprov ga` : introuvable), car à un délégué le serveur fait la même réponse pour un compte disparu et pour un droit qui manque ; au journal, huit lignes `account.delete` du lot, deux `ok` |
| C69 | la carte « Transfert » de `fwd-1`, en administrateur global : « oui », transférer à `fwd-2` ; puis un message à `fwd-1` | les quatre champs offerts ; 303 ; `zmprov ga` : `zimbraFeatureMailForwardingEnabled` TRUE, `zimbraPrefMailForwardingAddress` `fwd-2` ; au journal `account.forwarding`, `ok` ; le message dans les deux boîtes |
| C70 | « Ne pas garder de copie » ; un message ; puis la même case sans adresse ; puis la copie remise | 303 ; le message chez `fwd-2` seul ; sans adresse : 400, « le courrier n'irait nulle part », l'adresse gardée ; 303 |
| C71 | la fonction à « non » sur le compte, l'adresse gardée ; un message ; puis « celle de la classe », sans adresse | à observer : la ligne dit si `fwd-2` reçoit encore le message ; `fwd-1` le reçoit ; 303 |
| C72 | plus de 5 minutes après le dernier code de la session : le transfert caché vers `fwd-3` ; un mauvais code, puis le bon ; la fiche ; un message ; puis le transfert caché retiré | le récapitulatif : « part aussi vers `fwd-3`, sans que `fwd-1` le voie » ; la confirmation demandée, 401, puis 303 ; `zimbraMailForwardingAddress` `fwd-3` ; la fiche le montre ; le message chez `fwd-1` et `fwd-3` ; retiré sans confirmation, l'attribut vide |
| C73 | `tfa-1` enrôlé ; sa fiche, en administrateur global, dans une session neuve : « Remettre à zéro le second facteur… », puis la confirmation, un mauvais code, puis le bon | la carte ; le récapitulatif ; la confirmation demandée malgré le code de la connexion, 401, puis 303 ; `zmprov ga` : plus de second facteur ni de secret ni de codes de secours ; au journal `account.second_factor.reset`, dans `avant` l'état et les données présentes, jamais une valeur, puis `ok` ; `ClearTwoFactorAuthDataRequest` dans `mailbox.log` |
| C74 | les droits d'`essai-a` : « Ajouter la remise à zéro du second facteur » pour `admin-a` | `admin-a` proposé, puis 303 ; `zmprov gg` : les cinq `set.account.*` ; au journal cinq `right.grant`, `ok` ; `admin-a` n'est plus proposé |
| C75 | `admin-a`, connecté après C74 : le second facteur de `tfa-2` (enrôlé) ; puis la fiche d'`admin-b` et un `POST` sur son second facteur ; puis `admin-b`, sans les cinq droits, sur `tfa-1` | la carte ; la confirmation demandée, 303 ; `tfa-2` sans second facteur ; au journal le geste d'`admin-a`, `ok` ; pour `admin-b` : « le compte d'un administrateur », 403, son second facteur intact ; `admin-b` : 403, le message cite les droits `set.account.*` |
| C76 | `listAccount` accordé à `admin-a` sur `essai-b` ; sa fiche d'administrateur ; puis le droit retiré | l'avertissement : « listAccount (domaine essai-b…) », « d'autres administrent ce domaine » ; retiré, la fiche ne le dit plus |
| C77 | la page du serveur et les réglages globaux ; `/opt/zimbra/conf/zmconfigd.cf` | chaque champ dit appliqué par zmconfigd est nommé dans une section de `zmconfigd.cf` qui a une ligne `RESTART` ; à observer : la ligne `RESTART` de la section `mailbox` |
| C78 | « Modules Fluid-NG » ; `dpkg-query -W 'fluid-ng-*' 'zcs-ng-*'` | chaque module installé avec la version de dpkg, fluid-ng-2fa « installé » ; un module absent, « non installé sur ce serveur » ; un autre paquet `fluid-ng-*` ou `zcs-ng-*`, sa version et « installé » |
| C79 | `essai-c` recréé vide : sa fiche, en administrateur global ; les classes de service vues par `admin-b` | « Aucun compte. » ; « Aucune classe visible avec vos droits. » |
| C80 | `admin-b`, session neuve : le menu ; `/services` ; `getServiceStatus` accordé au global ; le menu de la même session, puis d'une nouvelle | ni Serveurs, ni Réglages globaux, ni Certificats, ni Services, ni Files d'attente ; `/services` servi (200) ; même session : pas de Services ; nouvelle session : Services seul ; le droit retiré |
| C81 | en administrateur global, un `POST` sur son propre second facteur | 403, « Votre propre second facteur se gère dans le webmail. » ; son second facteur intact |
| C85 | la session de C63, plus de 15 minutes après sa dernière confirmation (C63, ou C67 s'il l'a demandée) : un lot de `lot-8` | la confirmation est redemandée (la fenêtre est fermée) ; 303, `lot-8` supprimé |
| C86 | `--colonne-avant` sur la version d'avant, puis `--colonne` après la mise à jour, en administrateur global : la page du serveur, les réglages globaux, la fiche de `user-a1` et ses sessions, la classe `default`, la fiche d'administrateur d'`admin-g` (un délégué gagne des cartes en 0.8.3, pas un global), la file `deferred` | chaque page 200 ; plus aucune `grille` ; une `pile` là où était chaque grille ; autant de cartes, et les mêmes titres `h2` dans le même ordre, qu'avant |
| C87 | `--delegue`, en administrateur global : « Nouvel administrateur délégué », nouveau compte `deleg-1`, domaine `essai-a`, second facteur exigé ; la première étape d'abord avec `essai2-<n>` cochée, puis sans ; le récapitulatif, le mot de passe du compte deux fois, la confirmation | avec `essai2-<n>` : plafond vide, « sans limite » non coché ; sinon `essai-<n>` cochée seule, plafond 1024 ; le récapitulatif : créer le compte, le nommer et exiger son second facteur, créer le rôle `admin-domaine@essai-a`, la classe, le plafond, et la carte « hors de portée » ; 303 vers sa fiche ; `zmprov` : délégué, second facteur exigé, plafond 1073741824, membre du rôle, qui tient `domainAdminRights` sur `essai-a`, et `domainAdminCosRights` sur `essai-<n>` à son compte ; au journal, chaque action avec un résultat `ok`, et nulle part le mot de passe |
| C88 | le récapitulatif seul, pour `user-b1` sur `essai-b` ; puis `parent-b` reçoit tour à tour `listAccount` sur `essai-a`, `getAccountInfo` sur `user-a1`, `listCos` sur `essai-<n>`, `listServer` sur le serveur, `getServerStats` au niveau global, chacun retiré après son récapitulatif | sans ces droits : « Lui donner le rôle role-b@essai-b, qui administre déjà essai-b » ; avec chacun : une note « … mais aussi <droit> <cible> … Il n'est pas réutilisé. », et le rôle n'est pas donné ; réutilisé de nouveau une fois le dernier retiré |
| C89 | `deleg-1` active son second facteur, puis entre dans la console | 303 ; `essai-a` listé, pas `essai-b` |
| C90 | `deleg-1` : crée `deleg-u1` dans `essai-a` avec la classe `essai-<n>`, nommée dans le formulaire, change son nom, lui donne la classe `default`, un quota de 500 Mo puis de 2048 Mo, puis le supprime par un lot | créé, avec `essai-<n>` ; nom changé ; `default` refusée, sa classe inchangée ; 500 Mo pris, 2048 Mo refusé (`zimbraDomainAdminMaxMailQuota`) ; le lot « fait », le compte supprimé |
| C91 | `deleg-1` : la page d'`essai-b`, un compte créé dans `essai-b`, le catalogue des droits | 403 ou 404 ; refusé, rien de créé ; 403 |
| C92 | `essai2-<n>`, que `deleg-1` ne tient pas, faite par `zmprov` classe par défaut d'`essai-a` et classe d'`user-a1` : les deux écrans, puis chacun enregistré par `deleg-1` (la classe par défaut vers `essai-<n>` ; le nom d'`user-a1`, et sa classe vide) | les deux écrans montrent la classe en lecture seule ; 303 ; la classe par défaut et celle d'`user-a1` inchangées, le nom changé ; remises ensuite |
| C93 | la fiche de `deleg-1` : « Ajouter un domaine » `essai-b`, les deux étapes ; puis « Retirer » `essai-b` | prérempli : ses classes, plafond 1024 ; « Lui donner le rôle role-b@essai-b, qui administre déjà essai-b » ; 303, membre de `role-b` ; le retrait : « Lui retirer le rôle role-b@essai-b… », 303 ; plus membre de `role-b`, toujours d'`admin-domaine@essai-a` ; `role-b` garde `domainAdminRights` |
| C94 | la carte « Classes et plafond » de sa fiche : `essai-<n>` et `default` cochées, « sans limite » ; puis `default` décochée et 512 Mo ; puis 1024 Mo | le formulaire sur la fiche ; `domainAdminCosRights` sur `default`, plafond 0 ; le récapitulatif dit le retrait de `default`, qui n'est plus accordé, plafond 536870912 ; puis 1073741824 |
| C95 | « Retirer » `essai-a`, son dernier domaine | le récapitulatif dit que ses classes et son plafond lui sont retirés aussi ; 303 ; plus membre d'`admin-domaine@essai-a`, aucune classe, plus de plafond ; toujours administrateur délégué |
| C96 | `essai-<n>` et 1024 Mo de nouveau, depuis sa fiche ; puis « Retirer la qualité d'administrateur délégué » | 303 ; `zimbraIsDelegatedAdminAccount` à `FALSE`, plus de plafond, aucune classe ; au journal, le retrait de la classe (`right.revoke`, `ok`) avant l'intention d'`administrator.remove`, elle-même `ok` |
| C97 | le catalogue des droits, comme l'écran des droits le demande, sur `essai-a`, `essai-<n>` et au niveau global, sans puis avec une recherche (`domainadmin`, `cosrights`, `server`) | 200 ; des droits, décrits ; `domainAdminRights` décrit sur le domaine, `domainAdminCosRights` sur la classe ; la recherche en garde moins, chacun contenant le mot |
| C98 | `--activesync` : la classe `essai-<n>`, faite par `zmprov cc` (ActiveSync fermé ou non posé), donnée à `user-a1` ; `admin-c` reçoit `getAccountInfo` et `getAccount` sur `essai-a` ; `admin-a` et `admin-c` reçoivent `zimbraFeatureTwoFactorAuthAvailable`, puis leur second facteur. La fiche d'`user-a1`, en administrateur global ; la fiche de la classe | la carte « ActiveSync » avec son formulaire, « hérité de la classe (fermé) », l'avertissement « … par sa classe de service » ; la case « ActiveSync » de la classe, non cochée |
| C99 | plus de 5 minutes après le dernier code de la session : « fermé » ; la fiche ; la page des appareils d'`user-a1` | 303 sans confirmation ; `zimbraFeatureMobileSyncEnabled` `FALSE` ; la carte « fermé », l'avertissement sans « par sa classe » ; la page des appareils : « fluid-ng-eas refuse ses appareils » ; au journal `account.activesync`, avant vide, après `FALSE`, `ok` |
| C100 | « ouvert » : la confirmation, un mauvais code, puis le bon | la confirmation demandée, qui dit « fermé → ouvert » et l'accès par mot de passe ; 401, l'attribut toujours `FALSE` ; 303, `TRUE` ; la carte « ouvert », sans avertissement ; au journal, `FALSE` puis `TRUE`, `ok` |
| C101 | une seconde session d'`admin-g`, dont le code a plus de 5 minutes : la case « ActiveSync » de `essai-<n>` cochée | la confirmation demandée, « ActiveSync : non → oui » (ou « non réglé → oui ») ; 303 ; `zmprov gc` : `TRUE` ; au journal `cos.modify`, après `TRUE`, `ok` |
| C102 | « hérité de la classe » pour `user-a1` | 303 ; l'attribut vide (`zmprov ga -e`) ; la carte « hérité de la classe (ouvert) », sans avertissement ; la page des appareils, sans avertissement ; au journal un `account.activesync` d'`admin-g`, avant `TRUE`, après absent (`null`, relu sur le compte sans sa classe ; une ligne sans l'attribut est « inconnu »), `ok` |
| C103 | `admin-a`, « Admin de domaine » d'`essai-a`, dont le code a plus de 5 minutes : la fiche d'`user-a1`, « fermé », puis « ouvert » | la carte avec son formulaire ; fermer : 303 sans confirmation, `FALSE` ; ouvrir : la confirmation, puis 303, `TRUE` ; au journal deux `account.activesync` d'`admin-a`, `ok` |
| C104 | `admin-c`, qui lit le compte sans le droit de poser l'attribut : la fiche d'`user-a1`, puis un `POST` « fermé » | la carte en lecture, « ouvert » ; 403, « le droit de poser zimbraFeatureMobileSyncEnabled » ; l'attribut toujours `TRUE` ; rien au journal sous son nom |
| C105 | `admin-g` : la page d'`essai-a`, puis « Listes de distribution » ; une liste `liste 1` (avec une espace), puis `liste-1`, nom affiché « Liste un » | le lien vers les listes ; 400, « …avant le @, sans espace », rien de créé ; 303 vers la page de `liste-1`, « Liste … créée. » ; `zmprov gdl` : le nom affiché, pas de `zimbraIsAdminGroup` ; les listes d'`essai-a` : `liste-1` « liste », `admins-a` « rôle » (lien vers sa page de rôle), `liste-dyn` « groupe dynamique », rien d'`essai-b` ; au journal `list.create` `ok` |
| C106 | les réglages de `liste-1`, comme la page les envoie : nom affiché, description, « ne reçoit pas de courrier », cachée du carnet, adhésion « sur validation » | 303, « Liste enregistrée. » ; `zmprov gdl` : les cinq valeurs (`zimbraMailStatus` `disabled`, `zimbraHideInGal` `TRUE`, `APPROVAL`) ; l'étiquette « ne reçoit pas de courrier » ; `list.modify` `ok` |
| C107 | trois membres, un par ligne : `user-a1`, `user-b1` (l'autre domaine) et `externe@example.org` ; puis `pas-une-adresse` ; puis `user-b1` retiré par sa case | 303, « Membres ajoutés à … », `zmprov gdlm` les trois, chacun avec sa case ; 400, « Adresse invalide : pas-une-adresse » ; 303, « Membres retirés de … », deux membres ; `list.member.add` `ok` avec les trois, `list.member.remove` `ok` |
| C108 | `liste-2` en membre de `liste-1` ; puis `zmprov adlm liste-1 liste-2`, la page, et le retrait de `liste-2` | 400, « La console n'imbrique pas de listes : … est une liste. », rien d'ajouté ; `liste-2` montrée « liste », sans case ; son retrait : 400, « …ne change pas l'imbrication des listes… », toujours membre ; rien au journal |
| C109 | l'alias `liste-1-alias` ; puis l'adresse d'`user-a1` en alias ; puis l'alias retiré | 303, « Alias … ajouté. », dans `zimbraMailAlias` ; 409, « Ce nom est déjà pris… » ; 303, « Alias … retiré. », plus d'alias ; `list.alias.add` `ok` puis refusé, `list.alias.remove` `ok` |
| C110 | une session dont le code a plus de 5 minutes : `user-a1` propriétaire de `liste-1`, un mauvais code, puis le bon ; puis retiré aussitôt | la confirmation, « Faire de … un propriétaire de … » ; 401, rien d'accordé ; 303, `zmprov gg -t dl liste-1` : `ownDistList` à `user-a1`, la page le nomme ; le retrait sans confirmation (le code est frais), 303, plus de droit ; `list.owner.add` `ok` (`usr`), `list.owner.remove` `ok` |
| C111 | `liste-r`, membre du rôle `admins-a` : l'adresse du rôle sous `/listes`, la page de `liste-r`, puis `user-a2` en membre (code de plus de 5 minutes) ; puis un `POST` de membre sur `admins-a` depuis les listes | 303 vers la page du rôle ; « Rôles dont elle est membre » : `admins-a`, « directement » ; la confirmation, qui nomme le rôle, puis 303, `user-a2` membre ; 403, « Ce groupe est un rôle, ou peut l'être… », le rôle inchangé |
| C112 | `liste-dyn`, groupe dynamique (`zmprov cddl`) : sa page, puis un `POST` de membre | 200, l'étiquette « groupe dynamique », aucun formulaire ; 400, « Groupe dynamique : … », rien au journal |
| C113 | `liste-1` renommée `liste-1x`, l'ancienne adresse gardée ; `liste-2` renommée `liste-2x` sans elle ; puis un `POST` de renommage de `liste-1x` avec l'identifiant de `liste-2x` | 303, « …reste un alias. », le même `zimbraId`, `liste-1` en alias ; 303, « …ne reçoit plus de courrier. », `liste-2` n'existe plus ; 409, « Cette liste a changé entre-temps… », rien de renommé ; `list.rename` `ok` deux fois, `list.alias.add` `ok` |
| C114 | « Supprimer cette liste… » sur `liste-1x`, par la session qui n'a rien confirmé ; un mauvais code, puis le bon | mot de passe et code demandés (le code de la connexion ne compte pas), le résumé nomme l'alias `liste-1` ; 401, la liste là ; 303 vers les listes d'`essai-a`, « Liste … supprimée. » ; ni `liste-1x` ni `liste-1` ; `user-a1` toujours là ; `list.delete` : l'alias sur la ligne d'intention, `ok` |
| C115 | `admin-a`, délégué d'`essai-a` seul : les listes d'`essai-a`, celles d'`essai-b`, la page de `liste-b@essai-b` ; puis `liste-b` en membre de `liste-3` | `liste-3` listée, pas `liste-b` ; 403 ; 403 ou 404, sans membres ; `liste-b`, qu'il ne voit pas : ajoutée comme une adresse (la limite que dit la console), refusée par le serveur, ou reconnue comme une liste ; la ligne dit lequel |
| C116 | `admin-b`, délégué d'`essai-a` et d'`essai-b` : les listes d'`essai-b`, puis `liste-b` en membre de `liste-4@essai-a` | `liste-b` listée ; 400, « La console n'imbrique pas de listes : liste-b@… est une liste. », rien d'ajouté (n5 de la relecture : sinon, la recherche ne voit pas l'autre domaine) |
| C117 | `admin-a` : `user-a2` propriétaire de `liste-3` | accepté (`ownDistList` dans `zmprov gg`), ou refusé par le serveur et dit (« Le serveur a refusé… », rien d'accordé) ; la ligne dit lequel |
| C118 | `admin-c`, qui a sur `essai-a` `listDistributionList`, `addDistributionListMember` et `get.dl.displayName`, sans la lecture de `zimbraIsAdminGroup` : la page de `liste-3`, puis `user-b1` en membre | « peut-être un rôle », aucun formulaire ; 403, « Ce groupe est un rôle, ou peut l'être… », les membres inchangés ; si le serveur refuse la page à `admin-c`, le `POST` ne change rien non plus |
| C119 | `admin-g` : la page de `liste-e`, sans règle, milter éteint | la carte « Qui peut écrire » : « Tout le monde peut écrire à cette liste, l'extérieur compris. » ; l'avertissement « Le serveur de messagerie ne contrôle pas encore les expéditeurs (le nom du serveur)… » ; le formulaire ; aucune ligne, rien dans `zmprov gg -t dl` |
| C120 | la première règle : l'adresse d'`user-a1` permise | la page d'effet : « Permis d'écrire : user-a1@… » et « Désormais, la liste n'accepte plus que… » ; puis 303, « Règle ajoutée. » ; `gg` : `sendToDistList` à `usr` `user-a1` ; sa ligne sur la carte, avec « Retirer » ; au journal `list.sender.add` `ok`, `usr`, sans refus |
| C121 | milter éteint : `externe@example.org` écrit à `liste-e` par le port 25 | pris ; `user-b1` le reçoit : la règle n'a pas d'effet, comme la carte le dit |
| C122 | le milter allumé | `smtpd_milters` le nomme, `zmmilterctl status` le trouve, son port répond, et tout tient encore après un tour de `zmconfigd` ; la carte n'avertit plus |
| C123 | port 25 : `externe@example.org`, puis `user-a1` en enveloppe, sans authentification (c4) | refusé au RCPT par le milter (« …not allowed to email this distribution list… ») ; pris et reçu : le milter juge l'enveloppe (MAIL FROM) |
| C124 | port 587, STARTTLS et AUTH : `user-a2` sous sa propre adresse ; `user-a1` sous la sienne ; `user-a2` sous l'adresse d'`user-a1` | refusé par le milter ; pris et reçu ; pris (l'enveloppe est jugée) ou refusé par Postfix (l'expéditeur tenu à son identifiant : un 5xx « Sender address rejected »), la ligne dit lequel ; toute autre réponse, le milter compris, est un échec ; `SAUTÉ` si le port 587 ne répond pas |
| C125 | « tout le monde » refusé en plus (r1 : sans page d'effet), puis `zmmilterctl refresh` ; `user-a1`, `user-a2` et `externe@example.org` par le port 25 | 303, « Règle ajoutée. » ; `gg` : `usr` `user-a1`, et `-sendToDistList` à `pub` ; la ligne « tout le monde, l'extérieur compris » marquée « refusé » ; `user-a1` pris et reçu (une adresse est plus précise que tout le monde), les deux autres refusés par le milter ; `list.sender.add` `ok`, `pub`, refus |
| C126 | les deux règles retirées par leur « Retirer » ; `externe@example.org` avant, puis après `zmmilterctl refresh` | « Règle retirée. », puis « Règle retirée : tout le monde peut de nouveau écrire à cette liste, l'extérieur compris. » ; plus rien dans `gg`, la carte ouverte ; avant le refresh, ce que fait le milter est dit (sa copie de la liste) ; après, pris et reçu ; `list.sender.remove` `ok` deux fois |
| C127 | `liste-f` : l'adresse `externe@example.org` permise ; `autre@example.org` ; puis le domaine `example.org`, et `autre@example.org` après `zmmilterctl refresh` | la page d'effet, « Permis d'écrire : l'adresse externe@example.org. » ; `gg` : `email` ; `externe` pris et reçu, `autre` refusé par le milter ; le domaine sans page d'effet, `gg` : `edom` ; `autre` pris et reçu |
| C128 | `liste-f` : tout compte de ce serveur, tout le monde, les membres de la liste, puis tout le monde une seconde fois | « Règle ajoutée. » trois fois, puis « Cette règle est déjà sur la liste. » ; `gg` : `all` et `pub` sans nom, `grp` `liste-f` ; les cinq lignes dites en mots ; `list.sender.add` `ok` pour `all`, `grp` et `pub` |
| C129 | `admin-a`, délégué d'`essai-a`, sur `liste-g` (n3, c3) : `user-a2`, tout compte, tout le monde, `user-b1@essai-b`, `dehors@example.org`, le domaine `example.org` | la carte : « La console ne sait pas si le serveur de messagerie contrôle les expéditeurs. », ou rien si elle lit le serveur ; chaque règle posée (son type dans `gg`), refusée par le serveur et dite, ou, pour l'adresse et le domaine extérieurs, « La console ne sait pas ce qu'est … » ; `user-b1`, qu'il ne lit pas : « La console ne sait pas ce qu'est user-b1@… : rien n'a été fait. », rien d'accordé ; la ligne dit ce que fait le serveur |
| C130 | `liste-h` : tout le monde refusé, seule règle ; `externe@example.org` et `user-a1` ; puis le milter éteint, et `externe@example.org` de nouveau | la page d'effet : « Refusé : tout le monde, l'extérieur compris. » et « Ce refus seul ferme la liste à tout le monde… » ; `gg` : `-sendToDistList` à `pub` ; les deux refusés par le milter ; le milter éteint (`smtpd_milters` sans lui, arrêté, port fermé) ; la carte avertit de nouveau ; `externe` pris et reçu malgré le refus |
| C131 | `admin-g` renomme `gest1` en `gest1r` (`POST /cos/gest1/renommer`) | 303 vers la page de `gest1r`, « Classe gest1 renommée en gest1r. » ; `zmprov gc` : `gest1r` a l'identifiant de `gest1`, `gest1` n'existe plus ; `cos.rename` : `ok` |
| C132 | `default` renommée ; `gest2` renommée `default` ; `gest2` renommée du nom de `gest3` ; puis la liste des classes d'`admin-a`, qui tient `domainAdminCosRights` sur `gest1` | 400, 400, 400 ou 409 ; `default`, `gest2` et `gest3` inchangées ; aucune ligne `cos.rename` pour les deux refus de `default` (ils partent avant le journal) ; pour le nom pris, une intention puis un résultat « refuse », rien d'autre ; la liste d'`admin-a` montre `gest1r` et plus `gest1` (le droit est sur l'entrée) |
| C133 | `gest2` donnée à `user-a1` (`zmprov ma … zimbraCOSId`) : `admin-g` la supprime ; puis `admin-a`, qui lit `gest3` (libre), la supprime | 409, « La classe … est encore portée par … », pas de seconde confirmation, la classe est là ; `admin-a` lit `gest3` (200) puis 403, « Seul un administrateur global… » (la règle de la console, non une lecture refusée), la classe est là, aucune ligne `cos.delete` |
| C134 | `user-a1` remise sur `default` : `admin-g` supprime `gest2`, un mauvais code puis le bon | le résumé et la confirmation ; 401 puis 303, « Classe gest2 supprimée. » ; `gest2` n'existe plus, `default` inchangée ; `cos.delete` : intention puis `ok` |
| C135 | un message d'`user-a1` en attente (relais injoignable) : « Retenir » sur la file des messages en attente | récapitulatif (« file des messages retenus »), 303 ; `mailq` le marque `!` ; la file des retenus de la console le liste ; `queue.hold` : `ok` |
| C136 | le même message : « Libérer », depuis la file des retenus | récapitulatif (« file des messages en attente »), 303 ; `mailq` le montre sans marque (ou actif) ; la file des messages en attente de la console le liste ; celle des retenus ne le liste plus (une lecture demandée, puis la page relue jusqu'à ce que « Le serveur la lit encore » ait disparu) ; la ligne dit la file d'arrivée, lue dès la réponse de la console par `postqueue -j` et le journal du MTA : `deferred` ou `incoming` sans aucune ligne « (queue active) » de l'identifiant depuis la libération = file d'arrivée certaine ; `active`, ou une ligne = pas tranché, écrit tel quel ; sans ligne « (queue active) » avant la libération, « journal du MTA illisible » et rien de conclu (observation, non condition) ; `queue.release` : `ok` ; le relais remis, tout message de l'essai supprimé par identifiant |
| C137 | `admin-a`, délégué d'`essai-a` seul : `/recherche?q=user-` | 200, `user-a1` listé, aucun compte d'`essai-b` ; un 403 est un ÉCHEC (« branche (b) du plan à écrire » : le serveur refuse la recherche sans domaine à un délégué), toute autre réponse aussi |
| C138 | `admin-g` : `/recherche?q=user-`, puis `q=u`, puis un texte sans réponse | `user-a1` et `user-b1` ; 400, « au moins deux caractères » ; 200, « Aucun compte ne correspond » |

## Nettoyage (§ 9.9)

Supprimer un compte ne révoque pas ses grants globaux : les révoquer d'abord, par l'identifiant du bénéficiaire.

```bash
zmprov gg -t global | grep -i essai          # chaque ligne : global globalacltarget usr <id> <nom> <droit>
#   zmprov rvr global usr <id> <droit>       # pour chacune
zmprov gg -t cos default | grep -i essai     # de même : zmprov rvr cos default usr <id> <droit>
zmprov gg -t server "$(zmhostname)" | grep -i essai   # de même (C88) : zmprov rvr server <id> grp <id> <droit>
{
  echo 'ddl admins-a@essai-a.test'
  echo 'ddl liste-a@essai-a.test'
  echo 'ddl assistance@essai-a.test'
  echo 'ddl admin-domaine@essai-a.test'        # --delegue
  echo 'ddl role-b@essai-b.test'
  echo 'ddl parent-b@essai-b.test'
  for a in admin-a admin-b admin-c admin-g user-a1 user-a2 user-a3 user-a4 user-a5 user-a6 user-a7 fluid-ng-exporter deleg-1 deleg-u1; do echo "da $a@essai-a.test"; done
  echo 'da user-b1@essai-b.test'
  echo 'dd essai-a.test'
  echo 'dd essai-b.test'
  echo 'dc essai-<n>'                          # --delegue, après les domaines
  echo 'dc essai2-<n>'
} | zmprov
zmprov gg -t global | grep -i essai          # rien
zmprov gg -t cos default | grep -i essai     # rien
zmprov gg -t server "$(zmhostname)" | grep -i essai   # rien
rm -rf "$D"
```

En A, arrêter la console (Ctrl-C) et effacer `/tmp/console-essai`, qui n'est pas en ajout seul.
