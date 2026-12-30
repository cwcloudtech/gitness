package output

import (
	"io"
	"os"
	"strconv"
)

// terminalWidth is given by the terminal of the interface, when the output goes there.
func terminalWidth(w io.Writer) int {
	n, _ := strconv.Atoi(os.Getenv("COLUMNS"))
	if w != os.Stdout {
		return 0
	}
	return n
}
