package trace

import (
	"slices"
	"strings"
)

const masked = "[MASKED]"

// Masker hides secrets in a stream, a secret split between two writes included.
type Masker struct {
	secrets  [256][]string // by first byte, the longest first
	prefixes [256][]string
	pending  []byte
	inToken  bool // after a prefix, until the end of the token
}

// NewMasker hides the secrets, and what follows the prefixes of the server's tokens (glpat- and so on).
func NewMasker(secrets, prefixes []string) *Masker {
	m := &Masker{}
	fill := func(table *[256][]string, list []string) {
		list = slices.Clone(list)
		slices.SortFunc(list, func(a, b string) int { return len(b) - len(a) })
		for _, s := range slices.Compact(list) {
			if s != "" {
				table[s[0]] = append(table[s[0]], s)
			}
		}
	}
	fill(&m.secrets, secrets)
	fill(&m.prefixes, prefixes)
	return m
}

func tokenChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-' || b == '.'
}

// Write takes a chunk and returns what can be shown. The end of the chunk is kept when a secret may start in it.
func (m *Masker) Write(p []byte) []byte {
	m.pending = append(m.pending, p...)
	return m.run(false)
}

// Flush returns what was kept.
func (m *Masker) Flush() []byte { return m.run(true) }

func (m *Masker) run(final bool) []byte {
	text := string(m.pending)
	out, i := make([]byte, 0, len(text)), 0
scan:
	for i < len(text) {
		if m.inToken {
			if tokenChar(text[i]) {
				i++
				continue
			}
			m.inToken = false
		}
		rest := text[i:]
		secrets, prefixes := m.secrets[text[i]], m.prefixes[text[i]]
		if !final {
			for _, list := range [][]string{secrets, prefixes} {
				for _, s := range list {
					if len(s) > len(rest) && strings.HasPrefix(s, rest) {
						break scan
					}
				}
			}
		}
		for _, s := range secrets {
			if strings.HasPrefix(rest, s) {
				out, i = append(out, masked...), i+len(s)
				continue scan
			}
		}
		for _, s := range prefixes {
			if strings.HasPrefix(rest, s) {
				out, i, m.inToken = append(append(out, s...), masked...), i+len(s), true
				continue scan
			}
		}
		out, i = append(out, text[i]), i+1
	}
	m.pending = append(m.pending[:0], text[i:]...)
	return out
}
