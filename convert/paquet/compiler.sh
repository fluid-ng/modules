#!/bin/sh
# Compile l'extension dans le conteneur JDK, sans réseau (construire.py le lance).
#
#   /w/src      les sources extraites (git archive de « extension »), en lecture seule
#   /w/jars     le classpath figé de zimbra 10.1.21, en lecture seule, et jars.txt qui l'ordonne
#   /w/classes  la sortie
#
# -proc:none : aucun processeur d'annotations du classpath ne tourne. -implicit:none : seules les
# sources listées sont compilées. La liste des fichiers et le classpath sont triés par construire.py,
# pour que deux constructions lisent les mêmes entrées dans le même ordre.
set -eu
cd /w/src/extension/src
classpath=$(sed 's#^#/w/jars/#' /w/jars/jars.txt | paste -sd: -)
javac -proc:none -implicit:none --release 17 -encoding UTF-8 -g -nowarn \
  -d /w/classes -cp "$classpath" @/w/src/fichiers.txt
echo "javac $(javac -version 2>&1 | cut -d' ' -f2) : $(find /w/classes -name '*.class' | wc -l) classes"
