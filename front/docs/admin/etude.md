# Console d'administration : étude

Lot 1 du chantier « console d'administration », 2026-11-08. « Établi » : lu dans la source ou dans un paquet.
« Supposé » : déduit, pas encore vérifié sur un serveur.

## Ce qui a été lu

| Source | Version | Ce qu'on y a pris |
|---|---|---|
| `Zimbra/zm-admin-console` (GitHub) | tag `10.1.21`, `a5216ff` | les écrans, les requêtes SOAP, la façon dont la console s'adapte aux droits |
| `Zimbra/zm-mailbox` (GitHub) | tag `10.1.20`, `c80d2bb` (pas de tag 10.1.21) | l'API d'administration (`com.zimbra.cs.service.admin`), le moteur des droits (`accesscontrol`), les définitions de droits (`store-conf/conf/rights/`), les notes de conception (`store/docs/delegatedadmin.txt`, `rights.txt`, `soap-right.txt`) |
| `zextras/carbonio-prometheus` (GitHub) | `d3f1c5b`, 2026-11-03 | les exporteurs, leurs ports, leurs règles d'alerte |
| Guide d'administration Zimbra 10 (zimbra.github.io) | 10.0 et 10.1 | ce que la documentation publique dit de l'administration déléguée, de la licence et de la supervision |
| Paquet de la Network Edition `zimbra-patch` 10.1.21 | — | la liste de ses fichiers, puis, dans l'extension `com_zimbra_delegatedadmin`, le descripteur, les noms de fichiers, les requêtes SOAP appelées et les libellés anglais |

Salle blanche : du paquet de la Network Edition, on n'a retenu que le comportement (quels écrans, quelles requêtes).
Aucune ligne n'en est reprise ici, et rien n'en sera recopié. Le code du Modern UI n'a pas été ouvert. Carbonio n'a
servi que pour son empaquetage de Prometheus, et aucun de ses fichiers n'est repris ([supervision.md](supervision.md),
§ 3).

## Conclusions

1. **Le moteur de l'administration déléguée est dans la FOSS, au complet.** L'`AccessManager` par défaut est
   `ACLAccessManager` (`LC.zimbra_class_accessmanager`). Grants dans `zimbraACE`, droits refusés, droit de déléguer,
   groupes d'administrateurs, contraintes sur les valeurs, limites des domaines, administration entre domaines :
   tout est jugé par le serveur, à chaque requête. Aucune vérification d'édition ni de licence dans ce code.
2. **La Network Edition ajoute surtout une interface.** La console FOSS sait reconnaître un administrateur délégué
   et lui cacher ce qu'il ne peut pas faire, mais elle n'a aucun écran pour accorder un droit : elle n'appelle
   jamais `GrantRightRequest`, `RevokeRightRequest` ni `GetGrantsRequest`. Ces écrans sont dans une extension de la
   console livrée par la Network Edition. Côté serveur, la seule différence documentée est un compteur de licence
   sur le nombre d'administrateurs délégués.
3. **Notre console n'a donc pas besoin de sa propre couche de droits.** Elle peut s'appuyer sur `zimbraACE` et sur
   les requêtes de droits de la FOSS, en laissant le serveur juge. Les droits effectifs ne lui servent qu'à
   afficher ou cacher, comme le fait déjà Classic.
4. **Le journal d'audit de Zimbra est incomplet.** 48 des 217 gestionnaires d'administration écrivent dans
   `audit.log`. Les octrois et retraits de droits n'y sont pas, ni les actions sur les files d'attente, ni le
   déploiement de zimlets. Il faudra notre propre journal.
5. **Supervision : Carbonio n'a rien pour mailboxd.** Ses exporteurs sont, pour l'essentiel, les exporteurs
   officiels de Prometheus, déclarés dans Consul, qui n'existe pas chez Zimbra. Les compteurs propres à Zimbra
   (LMTP, SOAP, IMAP, POP, caches, sessions) existent déjà dans mailboxd, par `GetServerStatsRequest` et par les
   CSV de zmstat. Personne ne les expose encore à Prometheus.

## 1. La console Classic

### 1.1 Technique (établi)

- 197 fichiers JavaScript (AjaxTk et XForms), servis sous `/zimbraAdmin` sur le port d'administration de mailboxd
  (`zimbraAdminPort`, 7071 par défaut), ou derrière nginx (`zimbraAdminProxyPort`, 9071, si
  `zimbraReverseProxyAdminEnabled`).
- L'API d'administration ne répond que sur ce port : `allowed.ports` du servlet `AdminServlet` vaut
  `zimbraAdminPort`, le port d'authentification du MTA, 7071 et 7073 (`store/conf/web.xml.production`). Chemin
  `/service/admin/soap/`, espace `urn:zimbraAdmin`, jeton donné par `AuthRequest` dans cet espace. Le front
  actuel ne parle qu'à `/service/soap/` : la console devra joindre le port d'administration.
- `admin_soap_white_list` (localconfig) peut restreindre les requêtes d'administration acceptées par un serveur.
  Le document `store/docs/admin_soap_white_list.txt` donne la liste d'un « niveau admin de domaine ».
- **Plusieurs serveurs** : la console parle à un seul mailboxd, qui relaie vers le bon serveur. Pour les files
  d'attente, mailboxd ouvre lui-même une session SSH vers le MTA et y lance `zmqstat` ou `zmqaction` par `zmrcd`
  (`rmgmt/RemoteManager.java`). La console n'a besoin ni de SSH ni d'accès direct aux autres serveurs.

### 1.2 Comment la console s'adapte à l'administrateur (établi)

`ZaSettings.initRights` :
1. Si le compte a `zimbraIsAdminAccount`, tout est affiché (`CARTE_BLANCHE_UI`).
2. Sinon, la console lit `zimbraAdminConsoleUIComponents` du compte, puis `GetAdminConsoleUICompRequest` (le
   même attribut, réuni sur le compte et ses groupes d'administrateurs).
3. Puis `GetAllEffectiveRightsRequest` sur le compte connecté : la liste des domaines et des COS visibles en
   découle. Pour un administrateur délégué, la console précharge les domaines.
4. Sur chaque objet, `GetEffectiveRightsRequest` décide des onglets et des champs actifs, et
   `GetCreateObjectAttrsRequest` des champs d'un assistant de création.

Ce n'est que de l'affichage : le serveur refuse de toute façon ce qui n'est pas permis.

### 1.3 Les écrans

Relevé dans `ZaOverviewPanelController.js` et dans la liste des 195 composants d'interface
(`store-conf/conf/rights/adminconsole-ui.xml`, qui décrit chaque écran par son chemin). Dernière colonne : FOSS,
ou NE si l'écran n'existe qu'avec la Network Edition.

| Section | Écran | Onglets, fonctions | Requêtes principales | Édition |
|---|---|---|---|---|
| Accueil | tableau de bord | résumé (nombre de comptes, domaines, COS et serveurs), état des services, longueur des files, sessions actives, dernier nettoyage ; raccourcis pour démarrer (domaine, GAL, authentification, COS, comptes) | `GetServiceStatus`, `GetMailQueueInfo`, `GetSessions`, `GetAllServers` | FOSS |
| Surveiller | État des serveurs | services par serveur, en marche ou arrêtés | `GetServiceStatus` | FOSS |
| | Statistiques | messages (nombre, volume), antispam, antivirus ; statistiques avancées tirées de zmstat ; quotas des boîtes ; sessions | `GetLoggerStats`, `GetQuotaUsage`, `GetSessions`, `DumpSessions` | FOSS (graphiques dynamiques sous Flash, selon le guide) |
| | Files d'attente | par MTA : files entrante, active, différée, retenue, corrompue ; retenir, libérer, remettre en file, supprimer, vider | `GetMailQueueInfo`, `GetMailQueue`, `MailQueueAction`, `MailQueueFlush` | FOSS |
| Gérer | Comptes | Informations générales, Coordonnées, Membre de, Fonctions, Préférences, Alias, Transfert, Disponibilités (interopérabilité), Thèmes, Zimlets, Avancé (quotas, mot de passe, verrouillage après échecs, délais de session, rétention, transport, interception légale) ; assistant de création, changer le mot de passe, renommer, supprimer, voir la boîte, réindexer | `CreateAccount`, `GetAccount`, `ModifyAccount`, `SetPassword`, `RenameAccount`, `DeleteAccount`, `Add/RemoveAccountAlias`, `DelegateAuth`, `ReIndex`, `GetMailbox` | FOSS |
| | Alias | liste, recherche | `SearchDirectory` | FOSS |
| | Listes de distribution | Membres, Notes, Membre de, Alias, Partages ; groupes dynamiques | `Create/Modify/DeleteDistributionList`, `Add/RemoveDistributionListMember`, `DistributionListAction` | FOSS |
| | Ressources | Propriétés, Lieu et coordonnées | `Create/Modify/DeleteCalendarResource` | FOSS |
| Configurer | Classes de service | Informations générales, Fonctions, Préférences, Thèmes, Zimlets, Serveurs (pool), Avancé (mêmes groupes que le compte) | `CreateCos`, `CopyCos`, `ModifyCos`, `RenameCos`, `DeleteCos` | FOSS ; onglet Accès mobile : NE |
| | Domaines | Informations générales, GAL, Authentification, Hôtes virtuels, Disponibilités, Thèmes, Zimlets, Certificat, Quota des boîtes, Limites de comptes ; assistants GAL et authentification | `CreateDomain`, `ModifyDomain`, `CheckGalConfig`, `CheckAuthConfig`, `CreateGalSyncAccount`, `CheckDomainMXRecord` | FOSS ; l'écran des Limites de comptes et du quota maximal des admins de domaine : NE (voir 2.3), le serveur FOSS applique ces limites |
| | Serveurs | Informations générales, Services, MTA, IMAP, POP, Volumes | `ModifyServer`, `Create/Modify/DeleteVolume`, `SetCurrentVolume`, `GetServerNIfs` | FOSS ; HSM, Sauvegarde : NE |
| | Réglages globaux | Informations générales, Pièces jointes, MTA, IMAP, POP, Antispam et antivirus, Thèmes, Disponibilités ; politique de rétention | `GetAllConfig`, `ModifyConfig`, `*SystemRetentionPolicy` | FOSS ; Licence, Sauvegarde, HSM : NE |
| | Zimlets, Extensions d'administration | déployer, activer, désactiver, ACL | `GetAllZimlets`, `DeployZimlet`, `ModifyZimlet`, `UndeployZimlet` | FOSS |
| | Certificats | par serveur | extension `zm-certificate-manager-admin-zimlet` | FOSS |
| | Droits, ACL globale | liste des droits, octrois globaux | — | **NE** (voir 2.3) |
| Outils et migration | Téléchargements | outils de migration et connecteurs | — | FOSS |
| | Migration de comptes, Sauvegardes, Recherche dans les boîtes, Mises à jour | | | NE |
| Rechercher | recherche de l'annuaire | filtres : simple, statut, dernière connexion, adresse externe, COS, serveur, domaine ; recherches enregistrées | `SearchDirectory`, `Get/ModifyAdminSavedSearches` | FOSS |

Extensions FOSS de la console, dans `zm-build` : provisionnement en masse (`zm-bulkprovision-admin-zimlet`),
certificats, configuration du proxy, contrôle de version, consultation d'une boîte (`zm-viewmail-admin-zimlet`),
bulles d'aide.

### 1.4 L'API d'administration (établi)

`AdminService` enregistre 203 gestionnaires (217 fichiers dans `service/admin`). Les familles utiles à une
première tranche :

- **Comptes** : `CreateAccount`, `GetAccount`, `GetAccountInfo`, `ModifyAccount`, `RenameAccount`,
  `DeleteAccount`, `SetPassword`, `CheckPasswordStrength`, `ResetAccountPassword`, `ChangePrimaryEmail`,
  `AddAccountAlias`, `RemoveAccountAlias`, `GetAccountMembership`, `SearchAccounts`, `SearchDirectory`,
  `CountAccount`, `LockoutMailbox`, `DelegateAuth`.
- **Domaines** : `CreateDomain`, `GetDomain`, `GetDomainInfo`, `GetAllDomains`, `ModifyDomain`, `DeleteDomain`,
  `CheckDomainMXRecord`, `CountObjects`.
- **COS** : `CreateCos`, `CopyCos`, `GetCos`, `GetAllCos`, `ModifyCos`, `RenameCos`, `DeleteCos`.
- **Droits** : `GrantRight`, `RevokeRight`, `CheckRight`, `GetGrants`, `GetEffectiveRights`,
  `GetAllEffectiveRights`, `GetCreateObjectAttrs`, `GetRight`, `GetAllRights`, `GetRightsDoc`,
  `GetAdminConsoleUIComp`, `GetDelegatedAdminConstraints`, `ModifyDelegatedAdminConstraints`.
- **Supervision** : `GetServiceStatus`, `GetServerStats`, `GetLoggerStats`, `GetQuotaUsage`,
  `GetAggregateQuotaUsageOnServer`, `GetMailboxStats`, `GetMailQueueInfo`, `GetSessions`, `CheckHealth`.

Chaque gestionnaire documente les droits qu'il vérifie (`docRights`), et `store/docs/rights.txt` en est la liste
complète, générée par `zmprov getRightsDoc`.

La console Classic appelle aussi `ModifyDomainStatusRequest`, `ParseSAMLMetadataRequest` et
`GenerateSamlTestRequest`, absents de `AdminService` en 10.1.20. Supposé : gestionnaires ajoutés par une extension
de la Network Edition.

## 2. Multi-admin et administration déléguée

### 2.1 Les administrateurs (établi, `delegatedadmin.txt` § 4)

| Sorte | Marque | Ce qu'il peut |
|---|---|---|
| Administrateur global | `zimbraIsAdminAccount=TRUE` | tout, sans qu'aucune ACL ne soit lue, même un refus. Lui accorder un droit est une erreur de manipulation. |
| Administrateur délégué | `zimbraIsDelegatedAdminAccount=TRUE` | ce que lui accordent ses grants et ceux de ses groupes d'administrateurs |
| Groupe d'administrateurs | liste avec `zimbraIsAdminGroup=TRUE` | ses grants valent pour tous ses membres, directs ou non |
| Admin de domaine historique | `zimbraIsDomainAdminAccount` | ignoré par `ACLAccessManager` ; ne vaut qu'avec l'ancien `DomainACLAccessManager`, non supporté |

Un grant ne vaut que tant que la marque est posée : retirer `zimbraIsDelegatedAdminAccount`, ou
`zimbraIsAdminGroup`, suspend tous les grants sans les effacer. Les remettre les rétablit. Seuls les
administrateurs délégués et les groupes d'administrateurs peuvent recevoir un droit d'administration.

`zmprov -l` (LDAP direct) n'est soumis à aucune ACL : il demande déjà le mot de passe root du LDAP.

### 2.2 Le modèle (établi)

**Un grant** : « qui peut, ou ne peut pas, faire quoi, sur quoi ». Il est stocké sur l'objet cible, dans
l'attribut multivalué et indexé `zimbraACE`, sous la forme `{id du bénéficiaire} {type} [{modificateur}]{droit}`.
Les droits sur ce qui n'existe pas encore, ou sur tout le système (`createTopDomain`, `createCos`), vont sur
l'entrée `cn=globalgrant,cn=zimbra`.

- **Bénéficiaires** d'un droit d'administration : `usr` (compte), `grp` (groupe), `egp` (groupe externe, par
  exemple dans un annuaire Active Directory), `dom` (domaine, seulement pour `crossDomainAdmin`). Les autres types
  (`all`, `pub`, `gst`, `key`, `email`, `edom`) servent aux droits des utilisateurs : partages, envoi à une liste.
- **Modificateurs** : rien (permis), `-` (refusé), `+` (permis, et délégable).
- **Cibles** : compte, ressource, COS, liste ou groupe, domaine, configuration globale, grant global, serveur,
  composant XMPP, zimlet (et, d'après `zimbraACE`, grappe AlwaysOn et service UC).
- **Portée** : un droit de compte accordé sur un domaine vaut pour tous ses comptes ; sur une liste, pour tous ses
  membres directs ou indirects ; sur le grant global, pour tout le système. Un sous-domaine n'hérite de rien.

**Les droits** (`store-conf/conf/rights/`) :

| Fichier | Droits | Types |
|---|---|---|
| `zimbra-rights.xml` | 159 | 124 `preset`, 21 `setAttrs`, 14 `getAttrs` |
| `zimbra-rights-domainadmin.xml` | 12 | 8 `combo`, 4 `setAttrs` (461 attributs au total) |
| `zimbra-rights-adminconsole.xml` | 214 | 87 `combo`, 64 `setAttrs`, 63 `getAttrs`, un par onglet de la console |
| `zimbra-rights-adminconsole-domainadmin.xml` | 58 | 23 `combo`, 19 `getAttrs`, 16 `setAttrs` |
| `zimbra-rights-roles.xml` | combos | `mailQueueRights`, `crossMailboxSearchRights`, `migrationAdmin*`, `besAdmin*` |
| `zimbra-user-rights.xml` | 11 | droits des utilisateurs |

- `preset` : une opération précise sur un type de cible (`createAccount` sur un domaine, `setAccountPassword` sur
  un compte). Indépendant des autres droits : `setPassword` ne demande pas `modifyAccount`.
- `getAttrs`, `setAttrs` : lire, ou lire et écrire, une liste d'attributs. `get{Objet}` et `modify{Objet}` couvrent
  tous les attributs, `view…` et `configure…` une partie.
- `combo` : un ensemble d'autres droits. `domainAdminRights`, accordé sur un domaine, avec
  `domainAdminCosRights` sur les COS visibles et `domainAdminZimletRights` sur le grant global, reproduit
  l'ancien admin de domaine.
- Droits en ligne : `get.account.zimbraMailQuota`, `set.cos.zimbraMailQuota`, écrits directement dans le grant.
- Une opération qui touche plusieurs cibles demande un droit sur chacune : créer `alias@d2` pour `compte@d1`
  demande `addAccountAlias` sur le compte et `createAlias` sur `d2`.

**Résolution** (`delegatedadmin.txt` § 6) :
1. La cible la plus précise l'emporte : compte, puis ses listes, puis son domaine, puis le grant global.
2. À cible égale, le bénéficiaire le plus précis l'emporte : le compte avant ses groupes.
3. La précision de la cible passe avant celle du bénéficiaire.
4. À égalité, le refus l'emporte.
5. Un `Get…` ou `Modify…` est refusé en entier dès qu'un seul attribut demandé n'est pas permis.

**Déléguer** : un droit reçu avec `+` peut être redonné, en tout ou en partie, sur la même cible ou sur ce qui en
hérite. Le serveur refuse l'octroi si le délégant se voit refuser une partie de ce droit quelque part sous la
cible : personne ne peut donner plus qu'il n'a.

**Entre domaines** : `crossDomainAdmin`, accordé à un domaine sur un autre, ferme le trou d'un compte d'un autre
domaine glissé dans une liste qu'on administre.

**Limites sur les valeurs** :
- `zimbraConstraint`, sur la COS (attributs des comptes et des COS) ou sur la configuration globale (domaines et
  serveurs) : bornes `min`, `max`, valeurs permises. Seul celui qui peut modifier `zimbraConstraint` passe outre.
  Requêtes `GetDelegatedAdminConstraints` et `ModifyDelegatedAdminConstraints`.
- `zimbraDomainAdminMaxMailQuota`, sur le compte de l'administrateur ou sa COS : quota maximal qu'il peut donner,
  vérifié par `ACLAccessManager`.
- `zimbraDomainMaxAccounts`, `zimbraDomainCOSMaxAccounts`, `zimbraDomainFeatureMaxAccounts` : nombre de comptes
  par domaine, par COS dans un domaine, par fonction ; vérifiés par `Validators.java` à la création et à la
  modification. `zimbraDomainAggregateQuota` : quota total d'un domaine.

**Vues d'administration** : `zimbraAdminConsoleUIComponents` (compte, liste, groupe) dit quels écrans afficher,
même si les droits en permettent plus.

### 2.3 Ce que la Network Edition ajoute

**Ce que dit la documentation publique** (guide Zimbra 10, établi) :
- « Delegated Admin » est une fonction de la licence 10.1, avec la limite `DelegatedAdminAccountsLimit` (code
  `DAAL`, « Delegated Admin Accounts you can create »), et les comptes d'administrateur comptent dans la licence.
  Sans licence installée, les fonctions limitées par la licence retombent à un seul utilisateur.
- Le guide ne dit pas que la fonction est réservée à la Network Edition, ni qu'elle existe en Open Source.
- Il nomme dans la console : « New Administrator », « View Rights », « Configure Grants », « Global ACL », et des
  rôles prédéfinis (« Domain Administration Group », « Distribution List Administration Group »).
- La page wiki « Delegated Administration » n'existe plus (404).

**Ce que contient le paquet** (établi) : une extension de la console, `com_zimbra_delegatedadmin` (64 fichiers,
dont environ 11 000 lignes de JavaScript), étiquetée « Zimbra Collaboration Suite, Network Edition ». Elle ajoute :
- **Droits** : la liste des droits du système et la fiche d'un droit (`GetAllRights`, `GetRight`) ;
- **ACL globale** : les grants posés sur le grant global (`GetGrants`) ;
- **Configurer les grants** sur n'importe quel objet : afficher, ajouter, retirer (`GetGrants`, `GrantRight`,
  `RevokeRight`) ;
- **Droits effectifs** d'un administrateur (`GetAllEffectiveRights`) ;
- **Assistant « Nouvel administrateur »** : compte ou groupe, rôle, vues d'administration, puis grants
  (`CreateAccount` ou `CreateDistributionList`, `ModifyAccount` ou `ModifyDistributionList`, `GrantRight`) ;
- sur le domaine, **Limites de comptes** et **quota maximal des admins de domaine** ;
- des octrois tout faits (« réinitialiser les mots de passe », « modifier les coordonnées ») et l'octroi à un
  groupe externe.

Toutes ces requêtes sont celles de la FOSS, sauf `DeleteRightRequest`, qu'aucun gestionnaire FOSS ne porte
(supposé : reste d'un ancien chantier de droits personnalisés).

**Côté serveur** : aucun droit, aucun gestionnaire de droits propre à la Network Edition n'a été vu. Le compteur
`DAAL` est supposé tenu par l'extension de licence, par les points d'accroche que la FOSS offre déjà
(`Provisioning.register(ProvisioningValidator)`, notification `com.zimbra.cs.service.admin.Auth:validate`). En
FOSS, rien ne limite le nombre d'administrateurs délégués.

Le même paquet porte les autres extensions de console de la Network Edition : sauvegarde, HSM, licence,
recherche dans les boîtes, synchronisation mobile, archivage, certificats S/MIME, communications unifiées.

### 2.4 Conséquences pour nous

- Le multi-admin « comme dans la NE », c'est une interface au-dessus d'API qui existent déjà. On la réécrit
  d'après ce comportement, sans lire plus loin dans l'extension.
- Le serveur reste juge : notre console n'ajoute pas de couche de droits. Elle lit les droits effectifs pour
  l'affichage, et traite le refus du serveur (`service.PERM_DENIED`) comme une réponse normale.
- Les rôles prédéfinis se construisent avec les combos existants (`domainAdminRights`, `mailQueueRights`…) posés
  sur un groupe d'administrateurs : donner un rôle à quelqu'un, c'est l'ajouter au groupe.
- À vérifier sur la VM FOSS : un administrateur délégué créé par `zmprov`, avec `domainAdminRights` sur un domaine
  d'essai, ouvre-t-il bien la console Classic, et le serveur refuse-t-il ce qui sort de son domaine ?

### 2.5 Double authentification des administrateurs (établi, sauf mention)

- `AuthRequest` d'administration (`service/admin/Auth.java`) demande le code quand
  `twoFactorAuthRequired() && twoFactorAuthEnabled()`. Si le 2FA est exigé mais pas encore activé, le serveur
  refuse avec `account.TWO_FACTOR_SETUP_REQUIRED`. Le protocole est celui que le front porte déjà : mot de passe,
  puis jeton provisoire avec `twoFactorCode`.
- En FOSS seule, `TwoFactorAuthUnavailable` répond `false` aux deux questions : sans extension (Maldua ou celle de la
  Network Edition), il n'y a pas de 2FA du tout, même exigé.
- Le guide : le 2FA vaut pour les administrateurs et les administrateurs délégués, il se configure depuis le
  client web, et un administrateur délégué ne pilote le 2FA des autres qu'avec des droits explicites
  (`set.account.zimbraFeatureTwoFactorAuthRequired`, `set.account.zimbraTwoFactorAuthEnabled`…).
- Supposé, à vérifier avec Maldua : le sens exact de `twoFactorAuthRequired()` dépend de l'extension. Le chemin
  utilisateur (`service/account/Auth.java`) ne regarde que lui, le chemin admin regarde aussi
  `twoFactorAuthEnabled()`.

### 2.6 Journal d'audit (établi)

- `zimbra.security` va dans `audit.log` (`log4j.properties.production`). Le guide le présente comme le journal des
  authentifications et des actions d'administration.
- 48 gestionnaires sur 217 y écrivent (`cmd=…` et les attributs touchés) : créations, modifications, suppressions
  et renommages de comptes, domaines, COS, serveurs, listes et ressources, alias, `SetPassword`, `DelegateAuth`,
  `ModifyConfig`, `ModifyDelegatedAdminConstraints`.
- N'y écrivent pas : `GrantRight`, `RevokeRight`, `ResetAccountPassword`, `MailQueueAction`, `DeployZimlet`, ni les
  lectures (qui a regardé quoi).
- Le journal est local à chaque serveur de boîtes.

## 3. Supervision

### 3.1 Ce que Zimbra produit déjà (établi)

- **mailboxd** tient des compteurs (`stats/ZimbraPerf.java`) : connexions et fils LMTP, IMAP, POP, HTTP ;
  messages LMTP reçus et livrés, en nombre et en octets ; nombre et durée moyenne des requêtes SOAP, IMAP, POP ;
  sessions SOAP ; caches (boîtes, messages, fichiers, comptes, COS, domaines, ACL) et leurs taux de succès ; pool
  de connexions à la base ; écritures de l'index.
- Il les écrit chaque minute dans des CSV (`mailboxd.csv`, `soap.csv`, `imap.csv`, `pop3.csv`…), sous le
  répertoire de zmstat, qui y ajoute les siens (`cpu.csv`, `io.csv`, `mtaqueue.csv`, `proc.csv`…).
- Il les donne aussi en direct par `GetServerStatsRequest`, contre le seul droit `getServerStats` sur le serveur,
  et par JMX (`JmxServerStats`).
- La console Classic dessine ses statistiques à partir de `GetLoggerStats` (service logger) et de zmstat.

### 3.2 Ce que fait Carbonio (établi, `carbonio-prometheus`)

| Paquet | Exporteur amont | Version | Port | Licence amont |
|---|---|---|---|---|
| `carbonio-prometheus` | Prometheus | 3.14.0 | 9090 | Apache-2.0 |
| `-alertmanager` | Alertmanager | 0.34.0 | 9095 | Apache-2.0 |
| `-node-exporter` | `prometheus/node_exporter` | 1.12.1 | 9100 | Apache-2.0 |
| `-blackbox-exporter` | `prometheus/blackbox_exporter` | 0.28.0 | 9115 | Apache-2.0 |
| `-mysqld-exporter` | `prometheus/mysqld_exporter` | 0.20.0 | | Apache-2.0 |
| `-nginx-exporter` | `nginx/nginx-prometheus-exporter` | 1.5.3 | | Apache-2.0 |
| `-openldap-exporter` | `markusmazurczak/openldap_exporter` | 2.0.1 (3.0.0 est le numéro du paquet de Carbonio) | 9330 | MIT |
| `-postfix-exporter` | script Python de Zextras, `postqueue -j` et `-p` sous son propre utilisateur, sans sudo ; compte les messages par file, sans adresse | 1.0.0 | 9154 | aucune mention dans le fichier |
| `-process-exporter` | `ncabatoff/process-exporter` | 0.8.7 | 9256 | MIT |
| `-clamav-exporter` | `r3kzi/clamav-prometheus-exporter` | 1.0.1 | | Apache-2.0 |
| `-haproxy`, `-consul`, `-postgres` | exporteurs officiels | | | propres à Carbonio |

- Chaque exporteur se déclare dans **Consul**, et Prometheus les trouve par `consul_sd_configs`. Zimbra n'a pas
  Consul. Mais son LDAP sait déjà quels services tournent sur quel serveur (`zimbraServiceEnabled`) : de quoi
  écrire les cibles de Prometheus dans des fichiers (`file_sd_configs`), d'un serveur à plusieurs.
- **Sondes `blackbox`** : IMAP, LDAP, MySQL, Postfix, et date d'expiration des certificats.
- **Règles d'alerte** : service tombé depuis 1 ou 5 minutes, certificat qui expire dans 5, 10 ou 20 jours, files
  Postfix.
- **Rien pour mailboxd** dans ses exporteurs, ni pour LMTP, SOAP ou les sessions : Carbonio lit son propre serveur de
  boîtes sur `/service/metrics`, que zm-mailbox 10.1.20 n'a pas.
- Le `node_exporter` lit en plus un répertoire de fichiers texte (`--collector.textfile.directory`), alimenté par
  un script qui liste les paquets installés.

Les tableaux de bord de Carbonio (grafana.com) n'ont pas de licence et restent exclus : la décision du 2026-11-07
est d'écrire les nôtres.

### 3.3 Comment nos tableaux s'y brancheraient

- **Système et services tiers** : reprendre les exporteurs officiels (node, mysqld, nginx, openldap, blackbox), sous
  leur propre licence, construits par notre chaîne et à une version de plus de 8 jours ; aucun fichier de
  l'empaquetage de Carbonio ([supervision.md](supervision.md), § 3).
- **Propre à Zimbra** : un exporteur à nous, en Go (`fluid-ng-exporter` en attendant le nom), qui lit
  `GetServerStatsRequest`, ou les CSV de zmstat, et l'état des files Postfix. Avec la première voie, il s'identifie
  comme un administrateur délégué qui n'a que `getServerStats` et le droit de lire les files : les droits de la
  FOSS servent déjà à le limiter. À trancher au lot 2.
- **Cibles** : un fichier par serveur, écrit depuis le LDAP (`GetAllServers` et `zimbraServiceEnabled`). En mono
  serveur, un seul fichier ; en multiserveur, le même mécanisme.
- **Grafana** : livré sans modification, avec ses sources de données et nos tableaux posés par son mécanisme de
  provisionnement (fichiers YAML et JSON), sans rien changer à son code.
- **Exposition** : les exporteurs écoutent par défaut sur toutes les interfaces. Ils doivent se limiter à
  `127.0.0.1`, ou au réseau entre serveurs fermé par le pare-feu de l'installeur.

## 4. Questions pour le lot 2

1. Où vit la console : `cmd/admin` dans ce dépôt, qui réutilise `internal/zimbra` et `internal/web`, ou un dépôt à
   part ?
2. Comment la console joint le port d'administration (7071 ou 9071) sans l'exposer au-delà des réseaux
   d'administration.
3. Le journal d'audit à nous : tout ce que la console fait, octrois et lectures compris, avec l'administrateur,
   l'adresse et le résultat ; où il est gardé, et comment il survit au multiserveur.
4. La double authentification obligatoire : `zimbraFeatureTwoFactorAuthRequired` sur les comptes d'administrateur,
   et une console qui refuse d'ouvrir une session sans second facteur, même si le serveur l'accepte.
5. Les rôles proposés par défaut, et leurs groupes d'administrateurs.
6. L'exporteur Zimbra : `GetServerStats` ou les CSV de zmstat.
