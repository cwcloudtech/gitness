//go:build !js

package output

import (
	"io"
	"os"

	"golang.org/x/term"
)

// terminalWidth is 0 when it isn't a terminal: a file or another program gets every column.
func terminalWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) { // #nosec G115 -- a file descriptor
		return 0
	}
	n, _, err := term.GetSize(int(f.Fd())) // #nosec G115 -- a file descriptor
	if err != nil {
		return 0
	}
	return n
}
