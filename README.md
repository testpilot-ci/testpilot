<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/testpilot-helmet-right-white.svg">
    <img src="brand/testpilot-helmet-right-black.svg" alt="Testpilot" height="56">
  </picture>
</h1>

Testpilot runs self-hosted GitHub Actions runners on machines you own or rent. Every job gets a fresh Linux, Windows or macOS machine, which is thrown away when the job is done. Jobs can also test on Android, iPhone, iPad, watch, TV and Vision Pro, using emulators and simulators.

Download a build for Linux, macOS or Windows from the [releases](https://github.com/testpilot-ci/testpilot/releases), or build it with Go 1.27.

```sh
go build -o testpilot .
./testpilot help
```

The program explains the rest, starting with `testpilot help setup`.

Apache 2.0
