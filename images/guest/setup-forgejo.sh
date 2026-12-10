#!/usr/bin/env bash
# Adds the Forgejo runner, and the node that most actions need, to an Ubuntu
# image. It is a script for images/build-qemu.sh, and runs in the guest.
set -euo pipefail
version=${FORGEJO_RUNNER_VERSION:-13.3.0}
case "$(uname -m)" in arm64|aarch64) arch=arm64 node=arm64 ;; *) arch=amd64 node=x64 ;; esac

sudo apt-get update -q
sudo apt-get install -yq git xz-utils
dist=https://nodejs.org/dist/latest-v24.x
file=$(curl -fsSL "$dist/SHASUMS256.txt" | grep -o "node-.*-linux-$node\.tar\.xz")
curl -fsSL "$dist/$file" | sudo tar xJ -C /usr/local --strip-components 1
curl -fsSL "https://code.forgejo.org/forgejo/runner/releases/download/v${version}/forgejo-runner-${version}-linux-${arch}" -o /tmp/forgejo-runner
sudo install -m 755 /tmp/forgejo-runner /usr/local/bin/
rm /tmp/forgejo-runner
