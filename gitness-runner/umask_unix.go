//go:build !windows

package main

import "syscall"

// openFiles lets the image of the job write the files of the helper: it may not be root.
func openFiles() { syscall.Umask(0) }
