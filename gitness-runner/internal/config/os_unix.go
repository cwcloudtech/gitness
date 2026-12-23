//go:build !windows

package config

const (
	defaultDocker = "unix:///var/run/docker.sock"
	defaultShell  = "bash"
)
