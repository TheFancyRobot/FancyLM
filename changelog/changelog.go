// Package changelog exposes FancyLM release notes as Markdown.
// Archived upstream releases live in a separate directory.
package changelog

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

// Files embeds top-level Markdown only. The README keeps the pattern valid
// before the first FancyLM release.
//
//go:embed *.md
var Files embed.FS

// Get returns the raw markdown of the release notes for version, which
// may be given with or without the leading "v", for example "v1" or
// "1".
func Get(version string) (string, error) {
	n, err := number(version)
	if err != nil {
		return "", err
	}
	b, err := Files.ReadFile(name(n))
	if err != nil {
		return "", fmt.Errorf("%s: %w", version, err)
	}
	return string(b), nil
}

// Versions lists FancyLM releases in ascending numeric order.
func Versions() []string {
	return versions(Files)
}

func versions(files fs.FS) []string {
	names, err := fs.Glob(files, "v*.md")
	if err != nil {
		return nil
	}

	nums := make([]int, 0, len(names))
	for _, file := range names {
		if n, err := number(strings.TrimSuffix(file, ".md")); err == nil {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)

	out := make([]string, len(nums))
	for i, n := range nums {
		out[i] = "v" + strconv.Itoa(n)
	}
	return out
}

// Latest returns the highest available version number.
func Latest() (string, error) {
	vs := Versions()
	if len(vs) == 0 {
		return "", errors.New("changelog: no releases")
	}
	return vs[len(vs)-1], nil
}

func name(n int) string {
	return fmt.Sprintf("v%d.md", n)
}

func number(v string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if err != nil {
		return 0, fmt.Errorf("changelog: %q: invalid version number", v)
	}
	return n, nil
}
