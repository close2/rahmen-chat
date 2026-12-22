#!/bin/sh
# Builds the archive of a release in dist/. Usage: ./build-release.sh v1.2.3
# The server installs it automatically: keep its name and layout.
set -eu
version=${1:?usage: build-release.sh VERSION}
cd "$(dirname "$0")"
rm -rf dist
mkdir -p dist/files
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$version" -o dist/files/rahmen-chat .
cp -R seeds docs/deployment.md LICENSE dist/files/
# The licences of the libraries require passing them on.
find vendor \( -name 'LICENSE*' -o -name 'NOTICE*' \) -type f | while read -r file; do
	mkdir -p "dist/files/licences/$(dirname "${file#vendor/}")"
	cp "$file" "dist/files/licences/${file#vendor/}"
done
cp "$(go env GOROOT)/LICENSE" dist/files/licences/LICENSE-Go
cd dist
tar -C files --owner=0 --group=0 --numeric-owner -czf rahmen-chat-linux-x86_64.tar.gz rahmen-chat seeds deployment.md LICENSE licences
rm -r files
sha256sum rahmen-chat-linux-x86_64.tar.gz >SHA256SUMS
cat SHA256SUMS
