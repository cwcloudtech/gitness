//go:build !windows

package workcopy

import (
	"os"
	"syscall"
)

// lock takes a file if no other client has it. It ends with the file, or with the program.
func lock(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}
