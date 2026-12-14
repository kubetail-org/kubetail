#!/bin/sh
# Fails if the Local Server binary links client-go's typed clients or any k8s.io/api package,
# for the GOOS and GOARCH it runs under: CI runs it once per platform.
# kubernetes/scheme registers every API group, so one import of discovery or the typed
# clientset adds about 16 MB. Test imports are not linked, so tests may use them.
set -eu

cd "$(dirname "$0")/../../../local-server"

pattern='^k8s\.io/api/|^k8s\.io/client-go/(discovery|kubernetes)(/|$)'
# Apart from the grep, so a failed go list fails the check.
deps=$(go list -deps .)
found=$(echo "$deps" | grep -E "$pattern" || true)
if [ -n "$found" ]; then
	echo "server ($(go env GOOS)/$(go env GOARCH)) links packages it must not:"
	echo "$found" | sed 's/^/  /'
	echo "Read the API with Dynamic or raw requests on kubeconn.Connection instead."
	exit 1
fi
