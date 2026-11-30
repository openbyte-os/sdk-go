package apidef

import (
	"maps"
	"slices"
	"strings"
)

// Route is the operation a method and path select.
type Route struct {
	ID       string
	Revision *Revision
	// Params are the values of the path's {name} placeholders.
	Params map[string]string
}

// Match finds the operation that serves method and path among operations, one
// revision per operation ID. path is relative to the app's public prefix. A
// literal segment is preferred to a placeholder. When the path exists but not
// for this method, Match returns nil and the methods it does exist for.
func Match(operations map[string]*Revision, method, path string) (*Route, []string) {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	var best *Route
	bestLiterals := -1
	var allow []string
	for _, id := range slices.Sorted(maps.Keys(operations)) {
		rev := operations[id]
		if rev == nil || rev.Removed {
			continue
		}
		pattern := strings.Split(strings.Trim(rev.Path, "/"), "/")
		if len(pattern) != len(segments) {
			continue
		}
		params := map[string]string{}
		literals := 0
		matched := true
		for i, part := range pattern {
			switch {
			case strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}"):
				if segments[i] == "" {
					matched = false
				}
				params[part[1:len(part)-1]] = segments[i]
			case part == segments[i]:
				literals++
			default:
				matched = false
			}
		}
		if !matched {
			continue
		}
		if rev.Method != method {
			if !slices.Contains(allow, rev.Method) {
				allow = append(allow, rev.Method)
			}
			continue
		}
		if literals > bestLiterals {
			best, bestLiterals = &Route{ID: id, Revision: rev, Params: params}, literals
		}
	}
	if best != nil {
		return best, nil
	}
	slices.Sort(allow)
	return nil, allow
}
