# Fluid-NG modules

The source code of the Fluid-NG modules as it is in the packages of the GA 150, with the internal references removed from the comments (the code
itself is unchanged). Three directories, each a Go module with its own licence file:

- `front/`: webmail, administration console and gateway;
- `convert-spell/`: convert and spell, built from the whole front of the GA 149 (it carries the webmail, the console and the gateway of that date too);
- `eas/`: ActiveSync.

Issues are opened in this repository; a security flaw is reported privately, as `SECURITY.md` describes.
