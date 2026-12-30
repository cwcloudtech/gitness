package output

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

const (
	// widest is the width a column begins with, narrowest the one it keeps in a small terminal.
	widest, narrowest = 50, 12
	// deepest is how many lines a cell has.
	deepest = 4
	// kept is how many columns are always there.
	kept = 4
)

var numeric = regexp.MustCompile(`^-?[0-9]+([.,][0-9]+)?%?$`)

// printTable writes a table as cwc and qwctl do. room is the width of the terminal, 0 when it isn't one: the
// last columns are left out when they don't fit, then the others get narrower.
func printTable(w io.Writer, cols []column, rows [][]string, room int) error {
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = textWidth(c.title)
		for _, row := range rows {
			widths[i] = max(widths[i], min(textWidth(row[i]), widest))
		}
	}
	total := func() int {
		n := 1
		for _, x := range widths {
			n += x + 3
		}
		return n
	}
	for room > 0 && total() > room && len(widths) > kept {
		widths = widths[:len(widths)-1]
	}
	for room > 0 && total() > room {
		i := 0
		for j, x := range widths {
			if x > widths[i] {
				i = j
			}
		}
		if widths[i] <= narrowest {
			break
		}
		widths[i]--
	}

	var b strings.Builder
	border := func() {
		for _, x := range widths {
			b.WriteString("+" + strings.Repeat("-", x+2))
		}
		b.WriteString("+\n")
	}
	put := func(i int, text string, left int) {
		b.WriteString("| " + strings.Repeat(" ", left) + text + strings.Repeat(" ", max(0, widths[i]-left-textWidth(text))+1))
	}
	border()
	for i := range widths {
		title := strings.ToUpper(cols[i].title)
		put(i, title, (widths[i]-textWidth(title))/2)
	}
	b.WriteString("|\n")
	border()
	for _, row := range rows {
		cells, height := make([][]string, len(widths)), 1
		for i := range widths {
			cells[i] = wrap(row[i], widths[i])
			if len(cells[i]) > deepest && !cols[i].all {
				cells[i] = cells[i][:deepest]
				cells[i][deepest-1] = shorten(cells[i][deepest-1], widths[i])
			}
			height = max(height, len(cells[i]))
		}
		for n := range height {
			for i := range widths {
				text, left := "", 0
				if n < len(cells[i]) {
					text = cells[i][n]
				}
				if numeric.MatchString(row[i]) {
					left = max(0, widths[i]-textWidth(text))
				}
				put(i, text, left)
			}
			b.WriteString("|\n")
		}
	}
	border()
	if len(widths) < len(cols) {
		var names []string
		for _, c := range cols[len(widths):] {
			names = append(names, c.title)
		}
		fmt.Fprintf(&b, "Not shown, the terminal is too narrow: %s (-o raw, json or yaml has everything)\n", strings.Join(names, ", "))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// wrap cuts a text between its words, or inside the ones which are too long.
func wrap(text string, size int) []string {
	var lines []string
	line, used := "", 0
	for _, word := range strings.Fields(text) {
		n := textWidth(word)
		if used > 0 && used+1+n <= size {
			line, used = line+" "+word, used+1+n
			continue
		}
		if used > 0 {
			lines = append(lines, line)
		}
		for n > size {
			head := cut(word, size)
			lines = append(lines, head)
			word = word[len(head):]
			n = textWidth(word)
		}
		line, used = word, n
	}
	if used > 0 || len(lines) == 0 {
		lines = append(lines, line)
	}
	return lines
}

// cut is the start of a text which fits, with one character at least.
func cut(text string, size int) string {
	used := 0
	for i, r := range text {
		if used += runeWidth(r); used > size && i > 0 {
			return text[:i]
		}
	}
	return text
}

func shorten(text string, size int) string { return cut(text, size-1) + "…" }

func textWidth(text string) (n int) {
	for _, r := range text {
		n += runeWidth(r)
	}
	return n
}

// runeWidth is how many columns of a terminal a character takes.
func runeWidth(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}
	if slices.Contains([]width.Kind{width.EastAsianWide, width.EastAsianFullwidth}, width.LookupRune(r).Kind()) {
		return 2
	}
	return 1
}
