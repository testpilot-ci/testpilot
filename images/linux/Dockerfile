# The Linux runner image for backends/docker.sh. Build it from the top of
# the repository.
#
#   docker build -t testpilot/runner-linux -f images/linux/Dockerfile images
FROM ubuntu:24.04

ARG RUNNER_VERSION=2.338.2
ARG TARGETARCH

RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git jq sudo tar unzip zip xz-utils zstd \
 && rm -rf /var/lib/apt/lists/* \
 && useradd -m -s /bin/bash runner \
 && echo 'runner ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/runner

WORKDIR /home/runner/actions-runner
RUN arch=$([ "$TARGETARCH" = arm64 ] && echo arm64 || echo x64) \
 && curl -fsSL "https://github.com/actions/runner/releases/download/v${RUNNER_VERSION}/actions-runner-linux-${arch}-${RUNNER_VERSION}.tar.gz" | tar xz \
 && ./bin/installdependencies.sh \
 && chown -R runner:runner /home/runner

COPY --chmod=755 guest/start-runner guest/testpilot-job-hook.sh /usr/local/bin/
USER runner
ENTRYPOINT ["/usr/local/bin/start-runner"]
