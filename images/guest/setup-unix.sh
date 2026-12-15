#!/usr/bin/env bash
# Prepares a Linux or macOS guest to be a runner image. Copy this folder into
# the guest and run it there as the user the runner should run as, giving it
# the Testpilot public key.
#
#   scp -r images/guest USER@VM:testpilot-guest
#   ssh USER@VM testpilot-guest/setup-unix.sh "$(cat vm_key.pub)"
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/fetch.sh"
pubkey=${1:?usage: setup-unix.sh "<ssh public key>"}
# GitHub stops sending jobs to old runners, so get the newest.
version=${RUNNER_VERSION:-}
[ -n "$version" ] || version=$(curl -fsSLo /dev/null -w '%{url_effective}' --connect-timeout 20 -m 60 --retry 3 https://github.com/actions/runner/releases/latest | sed 's/.*v//') ||
  { echo "github.com did not say which runner is the newest, as curl says above" >&2; exit 1; }

case "$(uname -s)" in Darwin) os=osx ;; *) os=linux ;; esac
case "$(uname -m)" in arm64|aarch64) arch=arm64 ;; *) arch=x64 ;; esac

mkdir -p ~/actions-runner ~/.ssh && chmod 700 ~/.ssh
fetch - "https://github.com/actions/runner/releases/download/v${version}/actions-runner-${os}-${arch}-${version}.tar.gz" | tar xz -C ~/actions-runner
[ "$os" = linux ] && sudo ~/actions-runner/bin/installdependencies.sh
grep -qxF "$pubkey" ~/.ssh/authorized_keys 2>/dev/null || echo "$pubkey" >> ~/.ssh/authorized_keys
chmod 600 ~/.ssh/authorized_keys
# A job that reaches another machine must not be able to guess its way in.
printf '%s no\n' PasswordAuthentication KbdInteractiveAuthentication | sudo tee /etc/ssh/sshd_config.d/00-testpilot.conf >/dev/null

# Git writes files much faster with a worker for each core.
if command -v git >/dev/null; then sudo git config --system checkout.workers 0; fi

sudo mkdir -p /usr/local/bin
sudo install -m 755 "$here/start-runner" "$here/start-bitbucket" "$here/start-forgejo" "$here/start-gitlab" "$here/testpilot-job-hook.sh" /usr/local/bin/
echo "Done. Shut the guest down and use its disk as the image."
