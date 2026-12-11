//go:build windows

package main

import (
	"errors"
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
}

func execFallback(path string, args []string) error {
	return errors.New("local fallback is only supported on Linux")
}
