<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/testpilot-helmet-right-white.svg">
    <img src="brand/testpilot-helmet-right-black.svg" alt="Testpilot" height="56">
  </picture>
</h1>

[![Testpilot](https://badge.testpilot.ci/testpilot-ci/testpilot/test.yml)](https://testpilot.ci)
[![Join us on Discord](https://img.shields.io/badge/Discord-Join_us-5865F2?logo=discord&logoColor=white)](https://discord.gg/qZnNmYukcK)
[![Apache 2.0](https://img.shields.io/badge/License-Apache_2.0-black)](LICENSE)

Testpilot turns your own machines into CI runners for GitHub Actions, GitLab, Forgejo or any git service.

Yours have no bill by the minute, can be faster than rented ones, and can run Linux, Windows or macOS, with Android and Apple devices too. Every job gets a fresh machine, so nothing one job leaves behind can break the next.

Get a build from the [releases](https://github.com/testpilot-ci/testpilot/releases), or make one with Go 1.27.

```sh
go build -o testpilot .
./testpilot help setup
```

Each release is built from its tag and signed by GitHub's release workflow, once its author, Alex Gaetano Padula, approves it there. Check one with [release/key.gpg](release/key.gpg), whose fingerprint is 56449EC587288155E9334E5B9C2F1D25C8B2BA06, as also shown on [testpilot.ci](https://testpilot.ci), in the folder holding the download.

```sh
gpgv --keyring ./key.gpg checksums.txt.asc checksums.txt
sha256sum -c --ignore-missing checksums.txt
```

`testpilot help setup` says more, for Mac, Windows and hosts with no internet. Anyone can check that a release is what its tag builds with `release/check.sh v1.0.0`.

Once it is set up, people and AI agents can test their work before they push it.

```sh
testpilot try pools/linux.env make test
```

---

Apache 2.0
