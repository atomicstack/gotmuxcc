package gotmuxcc

import (
	"strconv"
	"strings"
)

func checkSessionName(name string) bool {
	if name == "" {
		return false
	}
	// ":" and "." are rejected even though tmux itself allows them again since
	// 166267c8: gotmuxcc builds targets like "name:index" and falls back to
	// name-based lookups, both of which a separator in a name would break.
	// This is a deliberate gotmuxcc constraint, not a tmux one.
	if strings.ContainsAny(name, ":.\n\r\x00") {
		return false
	}
	return true
}

func isOne(value string) bool {
	return value == "1"
}

func parseList(value string) []string {
	if value == "" {
		return []string{}
	}
	return strings.Split(value, ",")
}

// findBy returns the first element of list satisfying match, or nil when none
// does. The gotmux-compatible API reports "not found" as a (nil, nil) result,
// so callers return the nil element alongside a nil error.
func findBy[T any](list []*T, match func(*T) bool) *T {
	for _, item := range list {
		if match(item) {
			return item
		}
	}
	return nil
}

func atoi(value string) int {
	n, _ := strconv.Atoi(value)
	return n
}

func atoi32(value string) int32 {
	return int32(atoi(value))
}

// literalName escapes a session name, window name or pane title so tmux
// stores it as given. tmux format-expands the name argument of new-session
// -s, new-window -n, rename-session, rename-window and select-pane -T, which
// rewrites "#S", "#{...}", "#(...)" and a trailing "#"; doubling every "#"
// makes the expansion yield the original text. The rename commands grew a -n
// flag for this in tmux 9759a5686 (2026-12-02), but the two creating commands
// have none and older servers reject it, while doubling works everywhere.
func literalName(name string) string {
	return strings.ReplaceAll(name, "#", "##")
}
