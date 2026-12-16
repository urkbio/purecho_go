//go:build windows

package main

import (
	"bufio"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode = kernel32.NewProc("GetConsoleMode")
	setConsoleMode = kernel32.NewProc("SetConsoleMode")
	readConsole    = kernel32.NewProc("ReadConsoleW")
)

const enableEchoInput = 0x0004

func isWindows() bool { return true }

func isTerminal(file *os.File) bool {
	var mode uint32
	r, _, _ := getConsoleMode.Call(file.Fd(), uintptr(unsafe.Pointer(&mode)))
	return r != 0
}

func readHiddenWindowsConsole() (string, error) {
	handle := os.Stdin.Fd()
	var mode uint32
	r, _, err := getConsoleMode.Call(handle, uintptr(unsafe.Pointer(&mode)))
	if r == 0 {
		return "", err
	}
	if r, _, err = setConsoleMode.Call(handle, uintptr(mode&^enableEchoInput)); r == 0 {
		return "", err
	}
	defer func() { setConsoleMode.Call(handle, uintptr(mode)) }()
	buf := make([]uint16, 4096)
	var read uint32
	r, _, err = readConsole.Call(handle, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&read)), 0)
	if r == 0 {
		return "", err
	}
	value := syscall.UTF16ToString(buf[:read])
	return strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r"), nil
}

func runTerminalCommand(...string) error { return nil }

func readLine() (string, error) {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), err
}
