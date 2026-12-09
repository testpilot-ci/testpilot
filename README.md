<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/testpilot-helmet-right-white.svg">
    <img src="brand/testpilot-helmet-right-black.svg" alt="Testpilot" height="56">
  </picture>
</h1>

Testpilot runs self-hosted GitHub Actions runners on machines you own. Every job gets a fresh Linux, Windows or macOS machine, which is thrown away when the job is done.

```sh
go build -o testpilot .
./testpilot help
```

The program explains the rest, starting with `testpilot help setup`.

Apache 2.0
