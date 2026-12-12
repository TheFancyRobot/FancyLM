# gensource

Writes FancyLM's Go and TypeScript source, without tests, to a gzipped tar
for the `docbot` package's `code__*` tools. It archives the FancyLM version
the current module's `go.mod` selects, or a directory given with `-dir`.

```shell
go get -tool github.com/TheFancyRobot/FancyLM/docbot/gensource
go tool gensource -o fancylm-src.tar.gz
```

See [../README.md](../README.md) for how to embed and serve the archive.
