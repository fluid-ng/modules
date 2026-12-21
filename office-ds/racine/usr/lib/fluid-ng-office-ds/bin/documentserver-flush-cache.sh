#!/bin/sh
# Fluid-NG : usr/bin/documentserver-flush-cache d'ONLYOFFICE Document Server 10.0.0-169
# (SHA-256 dans amont.json), adapté : chemins /usr/lib/fluid-ng-office-ds, propriétaire root, ni nginx
# système ni rechargement, ni sudo. {{HASH_POSTFIX}} n'est pas substitué dans api.js : les adresses
# des éditeurs restent sans préfixe de version, que docservice ne sait pas servir seul (c'est le nginx
# de l'éditeur qui le retire). Les options -h/--hash et -r/--restart restent acceptées et sont sans
# effet : la valeur de --hash n'est jamais lue (le correctif amont de la 10.0.0 la filtre avant sed).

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
