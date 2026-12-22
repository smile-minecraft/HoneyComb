//go:build windows

// Command consolesize is a stand-in shell for the Windows PTY tests: it
// reports the console size it sees on each command line, prints the test
// markers, and exits with the code of an "exit N" line.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type coord struct {
	X int16
	Y int16
}

type smallRect struct {
	Left   int16
	Top    int16
	Right  int16
	Bottom int16
}

type consoleScreenBufferInfo struct {
	Size              coord
	CursorPosition    coord
	Attributes        uint16
	Window            smallRect
	MaximumWindowSize coord
}

func size() (rows, cols int, err error) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getInfo := kernel32.NewProc("GetConsoleScreenBufferInfo")
	handle, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if err != nil {
		return 0, 0, err
	}
	var info consoleScreenBufferInfo
	r1, _, callErr := getInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&info)))
	if r1 == 0 {
		return 0, 0, callErr
	}
	return int(info.Window.Bottom-info.Window.Top) + 1, int(info.Window.Right-info.Window.Left) + 1, nil
}

func main() {
	reader := bufio.NewReader(os.Stdin)
	for {
		line, readErr := reader.ReadString('\n')
		if line != "" {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "exit ") {
				code, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trimmed, "exit ")))
				os.Exit(code)
			}
			rows, cols, err := size()
			if err != nil {
				fmt.Printf("pty-size-unavailable %v\r\n", err)
				os.Exit(1)
			}
			fmt.Printf("pty-ok pty-round-trip pty-size %d %d\r\n", rows, cols)
		}
		if readErr != nil {
			return
		}
	}
}
