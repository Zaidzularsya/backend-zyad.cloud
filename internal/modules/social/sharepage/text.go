package sharepage

import "strings"

// Truncate cuts s to at most maxRunes runes and appends "…" when it cut.
func Truncate(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// NormalizeChannel maps a utm_source value to wa|ig|fb|x|copy|other.
// Empty input stays empty.
func NormalizeChannel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "":
		return ""
	case "wa", "ig", "fb", "x", "copy":
		return s
	default:
		return "other"
	}
}
