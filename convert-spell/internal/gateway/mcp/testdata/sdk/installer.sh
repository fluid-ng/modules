#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Installs the MCP clients of TestSDKClients (../../sdk_test.go) in one directory, on a throwaway
# test machine (Linux, GNU date), never on a workstation or on a server with real mailboxes:
#   ts-sdk-1     @modelcontextprotocol/sdk 1.32.2, the 1.x line of the TypeScript SDK
#   ts-client-2  @modelcontextprotocol/client 2.4.0, its 2.x line
#   py-mcp-2     mcp 2.3.0, the Python SDK, in a virtual environment
#   py-mcp-1     mcp 1.30.0, the last of its 1.x line
# then writes versions.txt there: node, npm and python, and each package installed, at its version.
#
# Usage:  bash installer.sh <directory, absent or empty>
# then, in the repository:
#   ZCSNG_SDK=<directory> go test ./internal/gateway/mcp -run 'TestSDKClients|TestLeaveSchema' -count=1 -v
#
# Nothing published in the 8 days before the run comes in, neither a pinned package nor what it
# needs: npm install --before and pip install --uploaded-prior-to take nothing newer, and a pinned
# version younger than that fails the install. pip itself is pinned by its hash. Nothing runs at
# install: npm --ignore-scripts, and pip takes wheels only, no source to build. Needs node 20 or
# later (the 2.x line asks for it), npm, python3 3.10 or later with its venv module, and the
# network to the npm registry and PyPI.
set -euo pipefail

dir=${1:?usage: installer.sh <directory, absent or empty>}
if [ -e "$dir" ] && [ -n "$(ls -A -- "$dir")" ]; then
	echo "installer.sh: $dir is not empty" >&2
	exit 2
fi
node_major=$(node -p 'process.versions.node.split(".")[0]')
if [ "$node_major" -lt 20 ]; then
	echo "installer.sh: node $node_major; the 2.x line of the TypeScript SDK needs 20 or later" >&2
	exit 3
fi
cutoff=$(date -u -d '8 days ago' +%Y-%m-%dT%H:%M:%SZ)
mkdir -p -- "$dir"

npm_line() { # <directory> <package> <version>
	mkdir -- "$dir/$1"
	printf '{"private": true, "dependencies": {"%s": "%s"}}\n' "$2" "$3" >"$dir/$1/package.json"
	(cd -- "$dir/$1" && npm install --before="$cutoff" --ignore-scripts --no-audit --no-fund)
}

py_line() { # <directory> <version of mcp>
	python3 -m venv -- "$dir/$1"
	local py="$dir/$1/bin/python"
	# pip 26.3, published 2026-11-02, has --uploaded-prior-to; the venv's own pip may not.
	printf 'pip==26.3 --hash=sha256:%s\n' f3b60b20ffaadd4415ed7957212a38ac63fa4c5fa375bd0f4a797777940fad13 \
		>"$dir/$1/pip.txt"
	"$py" -I -m pip install --disable-pip-version-check --no-input --only-binary :all: --require-hashes \
		-r "$dir/$1/pip.txt"
	"$py" -I -m pip install --disable-pip-version-check --no-input --only-binary :all: \
		--uploaded-prior-to "$cutoff" "mcp==$2"
}

npm_line ts-sdk-1 @modelcontextprotocol/sdk 1.32.2
npm_line ts-client-2 @modelcontextprotocol/client 2.4.0
py_line py-mcp-2 2.3.0
py_line py-mcp-1 1.30.0

{
	echo "cutoff $cutoff"
	echo "node $(node --version), npm $(npm --version), $(python3 --version)"
	for d in ts-sdk-1 ts-client-2; do
		echo "== $d"
		(cd -- "$dir/$d" && npm ls --all && sha256sum package-lock.json)
	done
	for d in py-mcp-2 py-mcp-1; do
		echo "== $d"
		"$dir/$d/bin/python" -I -m pip freeze --all
	done
} >"$dir/versions.txt"
echo "installer.sh: done, $dir/versions.txt"
