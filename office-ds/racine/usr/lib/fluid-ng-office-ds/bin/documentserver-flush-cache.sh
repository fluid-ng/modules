#!/bin/sh
# Fluid-NG: usr/bin/documentserver-flush-cache of ONLYOFFICE Document Server 10.0.0-169
# (SHA-256 in amont.json), adapted: paths /usr/lib/fluid-ng-office-ds, owner root, neither the system
# nginx nor a reload, no sudo. {{HASH_POSTFIX}} is not substituted in api.js: the editors'
# addresses stay without a version prefix, which docservice cannot serve on its own (it is the publisher's nginx
# that removes it). The options -h/--hash and -r/--restart are still accepted and have no
# effect: the value of --hash is never read (the upstream fix of 10.0.0 filters it before sed).

[ "$(id -u)" -eq 0 ] || { echo "Root privileges required" >&2; exit 1; }
umask 022

while [ "$1" != "" ]; do
	case $1 in
		-h | --hash | -r | --restart )
			if [ "$2" != "" ]; then
				shift
			fi
		;;
	esac
	shift
done

API_PATH="/usr/lib/fluid-ng-office-ds/documentserver/web-apps/apps/api/documents/api.js"
cp -f "${API_PATH}.tpl" "${API_PATH}"
rm -f "${API_PATH}.gz"
