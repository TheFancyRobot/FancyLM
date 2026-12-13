//go:build !linux

package monitor

import (
	"context"
	"errors"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
)

// Sysfs reads GPU stats from Linux kernel interfaces. It fails on other
// platforms.
type Sysfs struct{ schedule }

var _ perf.Collector = (*Sysfs)(nil)

func NewSysfs() *Sysfs { return &Sysfs{} }

func (s *Sysfs) Name() string { return config.MonitorSysfs }

func (s *Sysfs) Collect(context.Context) ([]perf.Metric, error) {
	return nil, errors.New("sysfs is only available on Linux")
}
