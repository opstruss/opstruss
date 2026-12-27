package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/opstruss/opstruss/internal/schema"
)

// callPlace says what holds the key at the end of path, of what may call a
// task: "task", "step", "secret", "watch", or "" for anything else.
func callPlace(path []string) string {
	n := len(path)
	switch {
	case n == 3 && path[0] == "tasks", n == 5 && path[0] == "units" && path[2] == "tasks":
		return "task"
	case n == 3 && path[0] == "secrets", n == 5 && path[0] == "stacks" && path[2] == "secrets":
		return "secret"
	case n < 5:
		return ""
	}
	_, err := strconv.Atoi(path[n-2])
	switch {
	case err == nil && slices.Contains([]string{"steps", "block", "rescue", "always"}, path[n-3]):
		return "step"
	case path[n-3] == "on" && path[n-2] == "watch", err == nil && n > 5 && path[n-4] == "on" && path[n-3] == "watch":
		return "watch"
	}
	return ""
}

// formerCall says what to write for a key that names a task, which is how
// files called one before 0.2: a built-in task, or a name in uses: of
// these files.
func formerCall(f schema.Problem, uses map[string]any) (string, bool) {
	place := callPlace(f.Path)
	if place == "" {
		return "", false
	}
	key := f.Path[len(f.Path)-1]
	// global was a key as a boolean and a call as a map.
	if f.Message != "unknown key" && (key != "global" || f.Message != "expected boolean, got object") {
		return "", false
	}
	name, _, _ := strings.Cut(key, ".")
	if _, ok := uses[name]; !ok && Builtin(strings.TrimPrefix(key, "opstruss.")) == nil {
		return "", false
	}
	if place == "watch" {
		return fmt.Sprintf("%s is called in from: since 0.2; write from: {uses: %s, with: {...}}", key, key), true
	}
	return fmt.Sprintf("%s is called with uses: since 0.2; write uses: %s and its inputs in with:", key, key), true
}
