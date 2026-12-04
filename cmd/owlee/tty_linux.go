package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// isTerminal is Rust's IsTerminal: /dev/null is a character device, not a terminal.
func isTerminal(file *os.File) bool {
	_, err := unix.IoctlGetTermios(int(file.Fd()), unix.TCGETS)
	return err == nil
}
