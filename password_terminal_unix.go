//go:build !windows

package main

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

func isWindows() bool { return false }

func isTerminal(file *os.File) bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&termios)))
	return errno == 0
}

func runTerminalCommand(args ...string) error {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func readLine() (string, error) {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), err
}

func readHiddenWindowsConsole() (string, error) {
	return "", os.ErrInvalid
}
