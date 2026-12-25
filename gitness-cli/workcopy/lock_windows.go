package workcopy

import (
	"os"

	"golang.org/x/sys/windows"
)

// lock takes a file if no other client has it. It ends with the file, or with the program.
func lock(f *os.File) bool {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{}) == nil
}
