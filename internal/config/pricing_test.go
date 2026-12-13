package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfig_Pricing(t *testing.T) {
	for _, bad := range []string{
		"{input: 0}", "{input: 1, output: -1}", "{input: 0, output: 1, cacheRead: -0.01}",
		"{input: .nan, output: 2}", "{input: 1, output: 2, cacheWrite: 0.0000001}",
	} {
		_, err := LoadConfigFromReader(strings.NewReader("pricing:\n  chat: " + bad + "\nmodels:\n  chat:\n    cmd: fake --port ${PORT}\n"))
		require.ErrorContains(t, err, "pricing for", bad)
	}
}
