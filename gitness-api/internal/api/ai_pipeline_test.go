package api

import "testing"

func TestCleanLog(t *testing.T) {
	for _, x := range []struct{ name, raw, want string }{
		{"colors", "\x1b[32;1m$ go test\x1b[0;m\nFAIL\n", "$ go test\nFAIL"},
		{"sections", "section_start:1700000000:build[collapsed=true]\r\x1b[0KBuild\nok\nsection_end:1700000001:build\r\x1b[0K", "Build\nok"},
		{"progress", "10%\r50%\r100%\r\ndone", "100%\ndone"},
		{"not a text", "a\xffb", "ab"},
	} {
		if got := cleanLog(x.raw); got != x.want {
			t.Errorf("%s: %q, not %q", x.name, got, x.want)
		}
	}
}
