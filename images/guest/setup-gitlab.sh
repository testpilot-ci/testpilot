#!/usr/bin/env bash
# Adds the GitLab runner to an Ubuntu image. It is a script for
# images/build-qemu.sh, and runs in the guest.
set -euo pipefail
. "$(dirname "$0")/fetch.sh"
version=${GITLAB_RUNNER_VERSION:-19.6.2}
case "$(uname -m)" in arm64|aarch64) arch=arm64 ;; *) arch=amd64 ;; esac

sudo apt-get update -q
sudo apt-get install -yq git git-lfs
# GitLab serves it from one bucket, which S3 answers for at two addresses.
fetch /tmp/gitlab-runner "https://s3.dualstack.us-east-1.amazonaws.com/gitlab-runner-downloads/v$version/binaries/gitlab-runner-linux-$arch" \
  "https://gitlab-runner-downloads.s3.amazonaws.com/v$version/binaries/gitlab-runner-linux-$arch"
sudo install -m 755 /tmp/gitlab-runner /usr/local/bin/
rm /tmp/gitlab-runner
