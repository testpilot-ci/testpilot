#!/usr/bin/env bash
# Adds the Bitbucket runner, and the Java it needs, to an Ubuntu image. It is
# a script for images/build-qemu.sh, and runs in the guest.
set -euo pipefail
. "$(dirname "$0")/fetch.sh"
# start-bitbucket stops the runner by what this version prints, and ends any
# other. Try a newer one before you change both. Atlassian publishes no
# checksum, so this is the one of the file that was tried.
version=8.0.0
sum=f50f7a0af1fb397818928a926d0da8408b198b2e03f99a2376e2e7c296d589de

sudo apt-get update -q
sudo apt-get install -yq git git-lfs openjdk-25-jre-headless
FETCH_CHECKED=yes FETCH_SUM=$sum fetch /tmp/runner.tar.gz "https://runners.bitbucket.org/downloads/runner-$version.tar.gz"
echo "$sum  /tmp/runner.tar.gz" | sha256sum -c -
mkdir -p ~/bitbucket-runner
tar xzf /tmp/runner.tar.gz -C ~/bitbucket-runner
rm /tmp/runner.tar.gz
