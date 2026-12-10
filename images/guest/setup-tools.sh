#!/usr/bin/env bash
# Adds tools that workflows written for GitHub's own runners expect, along
# with a browser, to an Ubuntu image. It is a script for build-qemu.sh, and
# images/linux/tools.Dockerfile runs it too.
set -euo pipefail

packages=(
  build-essential clang cmake ninja-build autoconf automake libtool pkg-config gdb
  openjdk-21-jdk-headless maven ant
  python3-dev python3-pip python3-venv pipx ruby-full
  libssl-dev libffi-dev zlib1g-dev
  bc file gh gnuplot-nox graphviz imagemagick parallel rsync shellcheck sqlite3 time tree wget
  netcat-openbsd dnsutils iproute2 iputils-ping openssh-client
  postgresql-client default-mysql-client redis-tools
  xvfb fonts-liberation fonts-noto-color-emoji
)
export DEBIAN_FRONTEND=noninteractive
sudo apt-get update -q
sudo -E apt-get install -yq --no-install-recommends "${packages[@]}"

case "$(uname -m)" in arm64|aarch64) node=arm64 ;; *) node=x64 ;; esac
dist=https://nodejs.org/dist/latest-v24.x
file=$(curl -fsSL "$dist/SHASUMS256.txt" | grep -o "node-.*-linux-$node\.tar\.xz")
curl -fsSL "$dist/$file" | sudo tar xJ -C /usr/local --strip-components 1

# Google makes Chrome for x64 alone. The command chromium starts it with what
# a browser needs inside a container, where the container is its sandbox.
if [ "$node" = x64 ]; then
  curl -fsSL -o /tmp/chrome.deb https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb
  sudo -E apt-get install -yq --no-install-recommends /tmp/chrome.deb
  rm /tmp/chrome.deb
  printf '#!/bin/sh\nexec google-chrome --no-sandbox --disable-dev-shm-usage "$@"\n' | sudo tee /usr/local/bin/chromium >/dev/null
  sudo chmod 755 /usr/local/bin/chromium
fi
sudo rm -rf /var/lib/apt/lists/*
