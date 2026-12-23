package executor

import (
	"os/exec"
	"strconv"
)

// ownGroup lets a command be stopped with its children.
func ownGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run() }
}

// killGroup kills what a command left. Windows doesn't know the children of a process that ended.
func killGroup(*exec.Cmd) {}
