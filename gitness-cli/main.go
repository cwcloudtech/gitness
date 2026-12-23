// Package main is the gitness command line.
package main

import "gitness-cli/cmd"

// Version is set by the linker.
var Version = "dev"

func main() {
	cmd.Execute(Version)
}
