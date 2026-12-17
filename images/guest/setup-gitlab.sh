#!/usr/bin/env bash
# Adds the GitLab runner to an Ubuntu image, or a macOS one. It is a script
# for images/build-qemu.sh or build-tart.sh, and runs in the guest.
set -euo pipefail
. "$(dirname "$0")/fetch.sh"
version=${GITLAB_RUNNER_VERSION:-19.6.2}
case "$(uname -m)" in arm64|aarch64) arch=arm64 ;; *) arch=amd64 ;; esac
os=linux
[ "$(uname -s)" != Darwin ] || os=darwin

if [ "$os" = linux ]; then
  sudo apt-get update -q
  sudo apt-get install -yq git git-lfs
else
  # A macOS image has Xcode's git, and Homebrew for git-lfs.
  command -v git-lfs >/dev/null || brew install -q git-lfs
fi
# GitLab serves it from one bucket, which S3 answers for at two addresses.
fetch /tmp/gitlab-runner "https://s3.dualstack.us-east-1.amazonaws.com/gitlab-runner-downloads/v$version/binaries/gitlab-runner-$os-$arch" \
  "https://gitlab-runner-downloads.s3.amazonaws.com/v$version/binaries/gitlab-runner-$os-$arch"
sudo install -m 755 /tmp/gitlab-runner /usr/local/bin/
rm /tmp/gitlab-runner
