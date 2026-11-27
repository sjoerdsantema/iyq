#!/usr/bin/env bash
# Tag a release and point the Homebrew formula at it.
#   ./release.sh v0.2.0
set -euo pipefail

VERSION="${1:?usage: ./release.sh vX.Y.Z}"
[[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "version must look like v1.2.3"; exit 1; }
REPO=sjoerdsantema/iyq
TAP=sjoerdsantema/homebrew-tap

cd "$(dirname "$0")"
[[ -z "$(git status --porcelain)" ]] || { echo "working tree not clean"; exit 1; }
go vet ./... && go test ./...

git tag -a "$VERSION" -m "iyq $VERSION"
git push origin HEAD "$VERSION"

URL="https://github.com/$REPO/archive/refs/tags/$VERSION.tar.gz"
SHA=$(curl -fsSL "$URL" | shasum -a 256 | cut -d' ' -f1)

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
gh repo clone "$TAP" "$WORK/tap" -- --quiet
sed -i.bak -E \
  -e "s|^  url \".*\"|  url \"$URL\"|" \
  -e "s|^  sha256 \".*\"|  sha256 \"$SHA\"|" \
  "$WORK/tap/Formula/iyq.rb"
rm "$WORK/tap/Formula/iyq.rb.bak"
git -C "$WORK/tap" commit -qam "iyq $VERSION"
git -C "$WORK/tap" push -q

echo "Released $VERSION. Teammates update with: brew update && brew upgrade iyq"
