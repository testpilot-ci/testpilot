# The Linux runner image for backends/docker.sh. Build it from the top of
# the repository.
#
#   docker build -t testpilot/runner-linux -f images/linux/Dockerfile images
FROM ubuntu:24.04

# GitHub stops sending jobs to old runners, so get the newest.
ARG RUNNER_VERSION

# Git writes files much faster with a worker for each core.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git jq sudo tar unzip zip xz-utils zstd \
 && rm -rf /var/lib/apt/lists/* \
 && git config --system checkout.workers 0 \
 && useradd -m -s /bin/bash runner \
 && echo 'runner ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/runner

WORKDIR /home/runner/actions-runner
COPY guest/fetch.sh /tmp/
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
RUN . /tmp/fetch.sh \
 && arch=$(dpkg --print-architecture | sed s/amd64/x64/) \
 && version=${RUNNER_VERSION:-$(curl -fsSLo /dev/null -w '%{url_effective}' --connect-timeout 20 -m 60 --retry 3 https://github.com/actions/runner/releases/latest | sed 's/.*v//')} \
 && fetch - "https://github.com/actions/runner/releases/download/v${version}/actions-runner-linux-${arch}-${version}.tar.gz" | tar xz \
 && ./bin/installdependencies.sh \
 && chown -R runner:runner /home/runner

COPY guest/start-runner guest/testpilot-job-hook.sh /usr/local/bin/
USER runner
ENTRYPOINT ["/usr/local/bin/start-runner"]
