# The Linux runner image with the tools that workflows written for GitHub's
# own runners expect, and a browser.
#
#   docker build -t testpilot/runner-tools -f images/linux/tools.Dockerfile images
FROM testpilot/runner-linux
COPY guest/setup-tools.sh guest/fetch.sh /tmp/
RUN /tmp/setup-tools.sh
ENV CHROME_BIN=/usr/local/bin/chromium
