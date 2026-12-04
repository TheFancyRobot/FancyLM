//go:build windows

package placement

import "os/exec"

func cancelTree(cmd *exec.Cmd) {}
