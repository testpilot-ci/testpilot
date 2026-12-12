#!/usr/bin/env bash
# Builds a release into dist, with an archive for each system and
# checksums.txt. The release workflow runs it, and so does release/sign.sh
# to prove that a release is what its tag builds.
#
#   release/build.sh v1.0.0
#
# The binaries come out the same byte for byte wherever they are built from
# the same source with the same Go. -buildvcs=false keeps out the state of
# the git checkout, which the folders made here would mark as modified.
set -euo pipefail
tag=${1:?usage: build.sh tag}
cd "$(dirname "$0")/.."
mkdir dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${target%/*} arch=${target#*/} dir=testpilot-$os-$arch exe=testpilot
  [ "$os" = windows ] && exe=testpilot.exe
  mkdir "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X main.version=${tag#v}" -o "$dir/$exe" .
  cp -r LICENSE NOTICE README.md backends services deploy images "$dir/"
  if [ "$os" = windows ]; then zip -qr "dist/$dir.zip" "$dir"; else tar -czf "dist/$dir.tar.gz" "$dir"; fi
done
(cd dist && sha256sum *.tar.gz *.zip > checksums.txt)
