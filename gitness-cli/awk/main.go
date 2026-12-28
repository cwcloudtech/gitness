// Package main is the awk of the terminal of the Web IDE, compiled to WebAssembly: GoAWK, without the commands of a
// machine. It only reads the files of the project.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/benhoyt/goawk/interp"
	"github.com/benhoyt/goawk/parser"
)

const usage = "usage: awk [-F separator] [-v name=value] [-f file | 'program'] [file ...]"

// run reads the options, then runs the program. It gives its status.
func run(args []string) (int, error) {
	config := &interp.Config{Argv0: "awk", Stdin: os.Stdin, Output: os.Stdout, Error: os.Stderr, NoExec: true, NoFileWrites: true}
	var program []string
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		option, value := args[0][:2], args[0][2:]
		args = args[1:]
		if option == "--" {
			break
		}
		if !strings.Contains("Fvf", option[1:]) {
			return 2, fmt.Errorf("unknown option %s\n%s", option, usage)
		}
		if value == "" {
			if len(args) == 0 {
				return 2, errors.New(usage)
			}
			value, args = args[0], args[1:]
		}
		switch option {
		case "-F":
			config.Vars = append(config.Vars, "FS", value)
		case "-v":
			name, text, ok := strings.Cut(value, "=")
			if !ok {
				return 2, fmt.Errorf("%q isn't name=value", value)
			}
			config.Vars = append(config.Vars, name, text)
		case "-f":
			source, err := os.ReadFile(value) // #nosec G304 -- the user names it
			if err != nil {
				return 2, err
			}
			program = append(program, string(source))
		}
	}
	if program == nil {
		if len(args) == 0 {
			return 2, errors.New(usage)
		}
		program, args = args[:1], args[1:]
	}
	config.Args = args
	parsed, err := parser.ParseProgram([]byte(strings.Join(program, "\n")), nil)
	if err != nil {
		return 2, err
	}
	return interp.ExecProgram(parsed, config)
}

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "awk:", err)
		code = max(code, 2)
	}
	os.Exit(code)
}
