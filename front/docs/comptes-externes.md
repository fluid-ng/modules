# Comptes POP et IMAP externes

Note d'exploitation. Réglages › Comptes externes fait relever par le serveur de messagerie une
boîte POP ou IMAP dans un dossier du compte, comme Préférences › Comptes dans Classic. C'est le
serveur Zimbra qui se connecte au serveur distant, et c'est lui qui garde le mot de passe.

## Ce que le front propose

- **Une connexion chiffrée** : SSL/TLS (ports 995 et 993) ou STARTTLS obligatoire (110 et 143).
  Un compte créé ailleurs sans chiffrement, ou avec un chiffrement facultatif, est affiché comme
  tel. Il ne s'enregistre de nouveau qu'avec SSL/TLS ou STARTTLS, et « Relever maintenant » ne lui
  est pas offert.
- **Des adresses publiques** : le front résout le nom du serveur, et refuse si l'une des adresses
  obtenues n'est pas une adresse d'Internet, en IPv4 comme en IPv6. Sont refusées les adresses
  privées, de bouclage, de lien local, multicast, réservées et de documentation. Il le vérifie au
  test, à l'enregistrement, avant chaque « Relever maintenant », et de nouveau à chaque affichage
  de la liste : un compte dont le nom mène désormais ailleurs le dit, sans montrer ce que sa
  dernière relève a rapporté ni offrir de relève.
- **Les quatre ports standards** : 995, 110, 993 et 143.
- **L'IMAP en import seul par défaut** : ce qu'on fait dans le compte ne touche pas le compte
  distant. La synchronisation dans les deux sens se choisit à la création, sur une case qui
  l'explique, et ne change plus ensuite.
- **Un dossier neuf** à la racine pour chaque compte, du nom du compte.
- **L'intervalle de relève n'est pas écrit**, comme dans Classic : vaut celui de la classe de
  service, que la page affiche, ou « Aucune relève automatique ». « Relever maintenant » relève
  sans attendre.
- **Des essais bornés** : tests, relèves à la demande et enregistrements qui portent un mot de
  passe comptent ensemble : dix par quart d'heure et par compte de messagerie, tous comptes externes
  confondus, et cent par adresse réseau, partagés par tous les comptes derrière la même adresse.
- **La classe de service** : le front lit `zimbraFeaturePop3DataSourceEnabled` et
  `zimbraFeatureImapDataSourceEnabled` avant d'offrir un compte, et avant chaque écriture. Un
  compte d'un type retiré peut encore être supprimé.
- **Le mot de passe** n'est jamais affiché ni gardé par le front. Changer le serveur, le port, la
  sécurité ou l'utilisateur le fait retaper, et le test part toujours avec celui qui est tapé.

## Exceptions

Deux options du front ouvrent ce qu'il refuse par défaut, par exemple pour relever un ancien
serveur interne pendant une migration :

```
-comptes-externes-plages 10.1.2.0/24,192.0.2.10
-comptes-externes-ports 2110
```

La première prend des plages ou des adresses, séparées par des virgules. Elles s'ajoutent aux
adresses publiques. La seconde ajoute des ports aux quatre standards. N'y mettre que ce qui doit
être relevé, et le retirer une fois la migration faite.

## Filtrage réseau

Les règles ci-dessus sont celles du front. Il est conseillé de filtrer aussi, au pare-feu, les
connexions sortantes du serveur de messagerie vers les réseaux internes. N'ouvrir que les serveurs
POP et IMAP qu'il doit joindre.

## Certificats

- **La chaîne** du certificat distant est vérifiée par mailboxd, avec les autorités de la JVM et
  celles ajoutées à Zimbra. `ssl_allow_untrusted_certs` (zmlocalconfig) vaut faux par défaut. Un
  serveur au certificat auto-signé échoue donc au test : « La connexion chiffrée a échoué ».
- **Le nom** : `ssl_allow_mismatched_certs` (zmlocalconfig) vaut vrai par défaut. mailboxd ne
  compare alors pas le nom du certificat au nom du serveur joint. Ce réglage ne vaut pas que pour
  les comptes externes : il couvre toutes les connexions TLS sortantes que mailboxd ouvre par ses
  propres fabriques de sockets. Avant de le changer, vérifier sur une plateforme d'essai que
  chacun de ces serveurs, y compris ceux de la plateforme elle-même, présente un certificat au nom
  par lequel mailboxd le joint.
