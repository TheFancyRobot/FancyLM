//go:build !windows

package monitor

import (
	"errors"

	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
)

// NewD3dkmt fails on platforms other than Windows.
func NewD3dkmt(*logmon.Monitor) (perf.Monitor, error) {
	return nil, errors.New("d3dkmt is only available on Windows")
}
