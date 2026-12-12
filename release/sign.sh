#!/usr/bin/env bash
# Signs a release that GitHub has built, after proving that it is what its
# tag builds. Run it in a checkout that has the tag, as the last step of a
# release.
#
#   release/sign.sh v1.0.0
#
# It downloads the release, checks every file against checksums.txt,
# builds the tag here with the Go that built the release, and compares each
# archive's files with its own. Only if all are the same does it sign
# checksums.txt with the key in release/key.gpg, and upload
# checksums.txt.asc. gpg asks for the key's passphrase itself.
set -euo pipefail
export LC_ALL=C
tag=${1:?usage: sign.sh tag}
cd "$(dirname "$0")/.."
die() { echo "$*, nothing signed" >&2; exit 1; }

[ -f release/key.gpg ] || die "there is no release/key.gpg"
key=$(gpg --show-keys --with-colons release/key.gpg | awk -F: '$1 == "pub" {p = 1} $1 == "fpr" && p {print $10; p = 0}')
[ -n "$key" ] && [ "$(grep -c . <<<"$key")" = 1 ] || die "release/key.gpg must hold one key"
gpg --list-secret-keys "$key" >/dev/null 2>&1 || die "this computer does not have the secret key $key"
commit=$(git rev-parse -q --verify "refs/tags/$tag^{commit}") || die "there is no tag $tag here, so git fetch --tags first"
echo "checking $tag at $commit"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gh release download "$tag" --dir "$tmp/release"
rm -f "$tmp/release/checksums.txt.asc"
names=$(ls "$tmp/release" | grep -vx checksums.txt) || die "the release has no archives"
[ "$names" = "$(awk '{print $2}' "$tmp/release/checksums.txt" | sort)" ] || die "the files of the release are not those in checksums.txt"
(cd "$tmp/release" && sha256sum --quiet -c checksums.txt) || die "a file does not match checksums.txt"

# The tag's own build.sh builds it, with nothing from this computer's Go
# settings, so that it builds as the workflow did.
mkdir "$tmp/src"
git archive "$commit" | tar -x -C "$tmp/src"
unpack() { mkdir -p "$2"; case $1 in *.zip) unzip -q "$1" -d "$2" ;; *) tar -xzf "$1" -C "$2" ;; esac; }
for name in $names; do unpack "$tmp/release/$name" "$tmp/got/$name"; done
go=$(go version "$tmp/got/testpilot-linux-amd64.tar.gz/testpilot-linux-amd64/testpilot" | awk '{print $NF}') || die "the release has no linux-amd64 binary"
env -i PATH="$PATH" HOME="$HOME" GOENV=off GOTOOLCHAIN="$go" "$tmp/src/release/build.sh" "$tag" >/dev/null
[ "$names" = "$(cd "$tmp/src/dist" && ls | grep -vx checksums.txt)" ] || die "the release does not have the archives that $tag builds"
for name in $names; do
  unpack "$tmp/src/dist/$name" "$tmp/want/$name"
  diff -rq "$tmp/want/$name" "$tmp/got/$name" || die "$name differs from what $tag builds with $go"
done

gpg --local-user "$key!" --armor --detach-sign "$tmp/release/checksums.txt"
gh release upload "$tag" "$tmp/release/checksums.txt.asc" --clobber
echo "signed $tag with $key"
