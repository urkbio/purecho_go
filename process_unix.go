//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func isProcessLockHeld(err error) bool { return errors.Is(err, syscall.EWOULDBLOCK) }

func lockProcessFile(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func configureBackgroundProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
