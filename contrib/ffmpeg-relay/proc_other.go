//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func setProcAttrs(cmd *exec.Cmd) {}

func execFallback(path string, args []string) error {
	return syscall.Exec(path, append([]string{path}, args...), os.Environ())
}
