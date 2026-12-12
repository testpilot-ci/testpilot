#!/usr/bin/env bash
# Puts signed programs into the archives of a release, and writes its
# checksums.txt anew over the final files. The release workflow runs it
# once the programs are signed.
#
#   release/repack.sh signed dist
#
# signed holds a folder named for each archive to change, such as
# testpilot-windows-amd64, with the signed program in it.
set -euo pipefail
signed=$(cd "$1" && pwd)
cd "$2"
for dir in $(ls "$signed"); do
  archive=$dir.tar.gz
  [ -f "$archive" ] || archive=$dir.zip
  case $archive in *.zip) unzip -q "$archive" ;; *) tar -xzf "$archive" ;; esac
  # Copying onto the program keeps its mode, which artifacts lose.
  cp "$signed/$dir"/* "$dir/"
  rm "$archive"
  case $archive in *.zip) zip -qr "$archive" "$dir" ;; *) tar -czf "$archive" "$dir" ;; esac
  rm -r "$dir"
done
sha256sum *.tar.gz *.zip > checksums.txt
