# changelog

`changelog` embeds FancyLM's release notes, one markdown file per
release, so other programs can display them. It returns the raw
markdown; rendering is up to the consumer.

Entries through v279 record the release history of the upstream llama-swap project.

## Use

```go
import "github.com/TheFancyRobot/FancyLM/changelog"

versions := changelog.Versions() // ["v200", ..., "v271"]

latest, err := changelog.Latest() // "v271"

note, err := changelog.Get("v271") // raw markdown
```

Add the dependency by commit, since FancyLM's `v270` style tags are
not semantic versions:

```shell
go get github.com/TheFancyRobot/FancyLM@<commit>
```
