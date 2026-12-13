# FancyLM changelog

The Go package reads FancyLM release notes from `v<number>.md` in this
directory. The [upstream archive](upstream/) preserves llama-swap history
and is excluded from the package.

```go
import "github.com/TheFancyRobot/FancyLM/changelog"

versions := changelog.Versions()
latest, err := changelog.Latest()
note, err := changelog.Get("v1")
```

Before the first release, `Versions` is empty and `Latest` returns an error.
Use a commit when adding the dependency because the numeric release tags
do not follow Go's semantic version format.

```shell
go get github.com/TheFancyRobot/FancyLM@<commit>
```
