# Fluid-NG modules

The source code of the Fluid-NG modules, one entry per module. Each module is a package of the Fluid-NG apt repository. The code that several modules share is in
`front/`, once: the packages of one release are built from one commit of it.

| Module | What it does | Package | Where its code is |
|---|---|---|---|
| **front** | The webmail: mail, calendar, contacts, tasks and files, in Zimbra's nginx under `/ng/` | `fluid-ng-front` | `front/cmd/front`; recipe: `front/paquet/` |
| **admin** | The administration console: domains, accounts, delegated administrators, certificates, services, audit log | `fluid-ng-admin` | `front/cmd/admin`, `front/cmd/admin-acme`, `front/cmd/admin-acme-gestes`; recipe: `admin/paquet/` |
| **gateway** | The MCP gateway: the administrator opens it domain by domain; each user creates, in the webmail, the accesses that let an AI client (Model Context Protocol) read the mail of their own mailbox, read-only | `fluid-ng-gateway` | `front/cmd/fluid-ng-gateway`; recipe: `gateway/paquet/` |
| **convert** | The attachment converter: the preview of attachments in the webmail, and the plain text of attachments that the search index reads | `fluid-ng-convert` | `front/cmd/convert`; recipe: `convert/paquet/` |
| **spell** | The spell checker of Zimbra's classic web client, served on 127.0.0.1:7780 to the mailbox server, without Apache or PHP | `fluid-ng-spell` | `front/cmd/fluid-ng-spell`; recipe: `spell/paquet/` |
| **eas** | An Exchange ActiveSync 14.1 server for Zimbra's open-source edition: mail and calendar on phones and tablets; closed until mobile sync is opened for an account or a class | `fluid-ng-eas` | `eas/`; recipe: `eas/paquet/` |
| **2fa** | Second authentication factor and application passwords for Zimbra's open-source edition: the free extension of Maldua (BTACTIC), built with our patches, its source shipped in the package | `fluid-ng-2fa` | `2fa/` |
| **migrer** | Renames a server from its `zcs-ng-*` names to its `fluid-ng-*` names: one script, no mailbox is moved | `fluid-ng-migrer` | `migrer/` |
| **office** | Documents in the webmail, with ONLYOFFICE | `fluid-ng-office` | `office/` |
| **office-ds** | ONLYOFFICE Document Server (Community), on the same machine or on a separate one: the publisher's own `.deb`, pinned by its sha256 | `fluid-ng-office-ds` | `office-ds/` |

- **convert and spell**: the source of the published packages (convert 0.3.0 and spell 0.2.4, built from a commit of the earlier front) is at the tag `ga150` of this repository, in the
  directory `convert-spell/`. From the next release, they are built from `front/`.
- **eas**: `eas/` is the tree of the commit that the published package names; it carries the webmail files that commit was built with, and its `go.mod` declares the same module path as `front/`.
- The programs that play a test machine are not here.
- `front/` and `eas/` are two Go modules, each with its own licence file. Issues are opened in this repository; a security flaw is reported privately, as `SECURITY.md` describes.

- **migrer and 2fa**: this repository is their only home; from the next release, `fluid-ng-migrer` and `fluid-ng-2fa` are built from `migrer/` and `2fa/` here, and
  the published packages (`fluid-ng-migrer` 0.1.1, `fluid-ng-2fa` 0.9.5.5) were born at the GA 150 from recipes identical to `migrer/` and `2fa/` here;
  a package built from this tree is not byte for byte the published one.
- **Licences, folder by folder.** `LICENSE` at the root (AGPL-3.0-or-later) covers `front/`, `eas/` (each also has its own copy), `migrer/`, `office/`, `office-ds/`, the recipes
  `<module>/paquet/` and `outils/`. In `2fa/`, the patches in `patches/` are under GPL-2.0-only, the licence of the extension they change; the recipe around them is AGPL-3.0-or-later. `2fa/patches/LICENSE.md` says so where the patches are.
  `office-ds/` ships no ONLYOFFICE code: the publisher's `.deb` is downloaded and checked against its pinned sha256, under the publisher's own licence.
