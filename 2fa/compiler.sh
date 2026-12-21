#!/bin/sh
# Compiles the extension inside the JDK container, without network (construire.py starts it).
#
#   /w/src      the patched sources, read-only
#   /w/jars     the pinned classpath of zimbra 10.1.21, read-only, and jars.txt listing it in order
#   /w/classes  the output
#
# -proc:none: no annotation processor from the classpath runs during the build. -implicit:none:
# only the listed sources are compiled. The file list and the classpath are sorted by construire.py,
# so that two builds read the same inputs in the same order.
set -eu
cd /w/src/extension/src
classpath=$(sed 's#^#/w/jars/#' /w/jars/jars.txt | paste -sd: -)
javac -proc:none -implicit:none --release 17 -encoding UTF-8 -g -nowarn \
  -d /w/classes -cp "$classpath" @/w/src/fichiers.txt
echo "javac $(javac -version 2>&1 | cut -d' ' -f2) : $(find /w/classes -name '*.class' | wc -l) classes"
