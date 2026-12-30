package output

import (
	"encoding/json"
	"strings"
	"testing"
)

func decode(t *testing.T, text string) (v any) {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPrint(t *testing.T) {
	const list = `[{"id":7,"name":"a\tb\nc","tags":["x","y"],"user":{"username":"ann"}},{"id":1234,"name":"日本 🚀","tags":[],"ok":true}]`
	cols := []string{"ID:id", "Name:name", "Tags:tags", "User:user.username"}
	for _, x := range []struct{ format, value, want string }{
		{"pretty", list, `
+------+---------+------+------+
|  ID  |  NAME   | TAGS | USER |
+------+---------+------+------+
|    7 | a b c   | x, y | ann  |
| 1234 | 日本 🚀 |      |      |
+------+---------+------+------+
`},
		{"pretty", `[]`, "\nNothing found\n"},
		{"pretty", `{"id":7,"name":"a","web":"w"}`, "\na:\n  ➤ ID: 7\n  ➤ Name: a\n  ➤ web: w\n"},
		{"raw", list, "\nID\tName\tTags\tUser\n7\ta b c\tx, y\tann\n1234\t日本 🚀\t\t\n"},
		{"TABS", `[]`, "\nID\tName\tTags\tUser\n"},
		{"raw", `{"id":7}`, "\nID\tName\tTags\tUser\n7\t\t\t\n"},
		{"table", list, "\nID     NAME    TAGS   USER\n7      a b c   x, y   ann\n1234   日本 🚀           \n"},
		{"json", `{"id":7,"a":"<b>"}`, "\n{\n  \"a\": \"<b>\",\n  \"id\": 7\n}\n"},
		{"yaml", `[{"id":12345678901234567890,"f":1.50,"v":"1.10","y":"yes","n":null,"l":["a"],"t":"a\nb"}]`,
			"\n- f: 1.50\n  id: 12345678901234567890\n  l:\n    - a\n  \"n\": null\n  t: |-\n    a\n    b\n  v: \"1.10\"\n  \"y\": \"yes\"\n"},
	} {
		var b strings.Builder
		if err := Print(&b, decode(t, x.value), cols, x.format); err != nil {
			t.Fatal(err)
		}
		if got := "\n" + b.String(); got != x.want {
			t.Errorf("%s of %s:%s\nwant%s", x.format, x.value, got, x.want)
		}
	}
	if err := Print(&strings.Builder{}, nil, nil, "xml"); err == nil || !strings.Contains(err.Error(), "yaml") {
		t.Error(err)
	}
}

// In a small terminal, no line is too long and nothing essential is lost.
func TestTableWidth(t *testing.T) {
	cols := parse([]string{"ID:id", "Title:t", "State:s", "Author:a", "URL:u", "Comment:c:all"})
	long := strings.Repeat("word ", 100)
	rows := [][]string{{"1", long, "opened", "ann", "https://git.example.com/" + strings.Repeat("a", 90), long}}
	for _, room := range []int{0, 200, 100, 60, 40} {
		var b strings.Builder
		if err := printTable(&b, cols, rows, room); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(b.String()), "\n")
		size := len(lines[0])
		if room > 0 && size > room {
			t.Errorf("%d columns for a terminal of %d", size, room)
		}
		hidden := strings.HasPrefix(lines[len(lines)-1], "Not shown")
		if hidden {
			lines = lines[:len(lines)-1]
		}
		if hidden == strings.Contains(b.String(), "COMMENT") {
			t.Errorf("room %d: %s", room, b.String())
		}
		for _, l := range lines {
			if textWidth(l) != size {
				t.Errorf("room %d, a line of %d instead of %d: %s", room, textWidth(l), size, l)
			}
		}
		if n := strings.Count(b.String(), "word"); room == 0 && n < 100+4*9 {
			t.Errorf("the comment is cut: %d words", n)
		}
	}
}
