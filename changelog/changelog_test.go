package changelog

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestChangelog_ReleaseSequence(t *testing.T) {
	files := fstest.MapFS{
		"README.md":        {},
		"upstream/v279.md": {},
	}
	require.Empty(t, versions(files))
	files["v1.md"] = &fstest.MapFile{}
	require.Equal(t, []string{"v1"}, versions(files))
	files["v10.md"] = &fstest.MapFile{}
	files["v2.md"] = &fstest.MapFile{}
	require.Equal(t, []string{"v1", "v2", "v10"}, versions(files))
}

func TestChangelog_Get(t *testing.T) {
	for _, version := range Versions() {
		note, err := Get(version)
		require.NoError(t, err)
		heading, _, _ := strings.Cut(note, "\n")
		// The release template includes a date after the version.
		require.True(t, heading == "## "+version || strings.HasPrefix(heading, "## "+version+" ("), heading)
		byNumber, err := Get(" " + strings.TrimPrefix(version, "v") + " ")
		require.NoError(t, err)
		require.Equal(t, note, byNumber)
	}

	_, err := Get("abc")
	require.ErrorContains(t, err, "invalid version number")
	_, err = Get("v0")
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestChangelog_Latest(t *testing.T) {
	versions := Versions()
	latest, err := Latest()
	if len(versions) == 0 {
		require.ErrorContains(t, err, "no releases")
		return
	}
	require.NoError(t, err)
	require.Equal(t, versions[len(versions)-1], latest)
	_, err = Get(latest)
	require.NoError(t, err)
}
