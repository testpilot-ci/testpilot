#!/usr/bin/env bash
# Checks that a published release is what its tag builds. Anyone can run it,
# on Linux or a Mac, in a checkout that has the tag, with gh, gpgv, zip and
# Go.
#
#   release/check.sh v1.0.0
#
# It downloads the release, checks checksums.txt.asc with release/key.gpg
# and every file against checksums.txt, builds the tag here with the Go
# that built the release, and compares each archive's files with its own.
# The Windows and macOS programs carry signatures that a build lacks, so
# release/unsign.go takes those off before comparing them.
set -euo pipefail
export LC_ALL=C
tag=${1:?usage: check.sh tag}
cd "$(dirname "$0")/.."
die() { echo "$*, so $tag is not proven" >&2; exit 1; }

commit=$(git rev-parse -q --verify "refs/tags/$tag^{commit}") || die "there is no tag $tag here, so git fetch --tags first"
echo "checking $tag at $commit"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/unsign" ./release
gh release download "$tag" --dir "$tmp/release"
gpgv --keyring "$PWD/release/key.gpg" "$tmp/release/checksums.txt.asc" "$tmp/release/checksums.txt" || die "checksums.txt.asc is not a good signature by release/key.gpg"
names=$(ls "$tmp/release" | grep -vx -e checksums.txt -e checksums.txt.asc) || die "the release has no archives"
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
  case $name in
  *windows*) program=${name%.zip}/testpilot.exe ;;
  *darwin*) program=${name%.tar.gz}/testpilot ;;
  *) program= ;;
  esac
  if [ -n "$program" ]; then
    "$tmp/unsign" "$tmp/got/$name/$program" "$tmp/want/$name/$program" || die "$name holds a program that is not what $tag builds with $go, signed"
    rm "$tmp/got/$name/$program" "$tmp/want/$name/$program"
  fi
  diff -rq "$tmp/want/$name" "$tmp/got/$name" || die "$name differs from what $tag builds with $go"
done

cat <<END
$tag is what $commit builds with $go, and release/key.gpg signed its checksums.txt.
Linux: every file is the same byte for byte.
Windows: testpilot.exe is the build with an Authenticode signature added, and every other file is the same.
macOS: testpilot is the build with a code signature added, in place of any Go's linker made, and every other file is the same.
Whose signatures those two are, Windows and macOS check, and testpilot help setup says how to see them.
END
