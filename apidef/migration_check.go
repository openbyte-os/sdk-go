package apidef

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// CheckMigration lists everything wrong with step as the migration from older
// into next: each path an op reads is in the shape it reads from, each path
// it writes is in the shape it writes to, each value written fits there, and
// each error rename turns a code next declares into one older declares.
func CheckMigration(older, next *Revision, step *Migration) []string {
	out := step.Problems()
	fail := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	checkShapes(sideRequest, requestShape(older), requestShape(next), step.UpgradeRequest, fail)
	for status := range step.DowngradeResponse {
		if status != AnyStatus && older.Responses[status] == nil {
			fail("%s %s: not a response of the older shape", sideResponse, status)
		}
	}
	pairs := statusPairs(older, next)
	for _, pair := range pairs {
		where := fmt.Sprintf("%s %s (from %s)", sideResponse, pair.returned, pair.received)
		checkShapes(where, responseShape(next, next.Responses[pair.received]), responseShape(older, older.Responses[pair.returned]), step.DowngradeResponse.For(pair.returned), fail)
	}
	out = append(out, completeness(older, next, step, pairs)...)
	for _, code := range slices.Sorted(maps.Keys(step.Errors)) {
		if next.errorCode(code) == nil {
			fail("errors: %s is not an error code of the next shape", code)
		}
		if older.errorCode(step.Errors[code]) == nil {
			fail("errors: %s is not an error code of the older shape", step.Errors[code])
		}
	}
	return out
}

// statusPair is a success status of the next shape and the older status it
// is returned as, as Execute maps it: the returned status picks the ops.
type statusPair struct{ received, returned string }

func statusPairs(older, next *Revision) []statusPair {
	var out []statusPair
	for _, received := range successStatuses(next) {
		code, _ := strconv.Atoi(received)
		if returned := strconv.Itoa(older.statusFor(code)); older.Responses[returned] != nil {
			out = append(out, statusPair{received, returned})
		}
	}
	return out
}

func successStatuses(rev *Revision) []string {
	var out []string
	for _, status := range slices.Sorted(maps.Keys(rev.Responses)) {
		if isSuccessStatus(status) {
			out = append(out, status)
		}
	}
	return out
}

// shape is what one side of a step reads or writes: the schema at each root
// an op path names.
type shape struct {
	models map[string]*Schema
	roots  map[string]func(name string) *Schema
	body   *Schema
	// anyHeader allows every header, as response headers are not declared.
	anyHeader bool
}

func requestShape(rev *Revision) *shape {
	s := &shape{models: rev.Models, roots: map[string]func(string) *Schema{}}
	for root, in := range map[string]string{"$query": InQuery, "$path": InPath, "$header": InHeader} {
		s.roots[root] = func(name string) *Schema {
			for _, p := range rev.Params {
				if p.In == in && (p.Name == name || in == InHeader && strings.EqualFold(p.Name, name)) {
					return &p.Schema
				}
			}
			if in == InQuery && rev.Paginated && (name == ParamLimit || name == ParamCursor) {
				return &Schema{Type: TypeString}
			}
			return nil
		}
	}
	if rev.Body != nil {
		s.body = &rev.Body.Schema
	}
	return s
}

func responseShape(rev *Revision, response *Response) *shape {
	s := &shape{models: rev.Models, roots: map[string]func(string) *Schema{}, anyHeader: true, body: response.Schema}
	if rev.Paginated {
		s.roots["$nextCursor"] = func(string) *Schema { return &Schema{Type: TypeString} }
	}
	return s
}

// at returns the schema at an op path, or nil when the shape has none. A list
// body is addressed through its items.
func (s *shape) at(path string) *Schema {
	if strings.HasPrefix(path, "$") {
		root, rest, _ := strings.Cut(path, ".")
		if root == "$header" && s.anyHeader {
			return &Schema{Type: TypeString}
		}
		if lookup := s.roots[root]; lookup != nil {
			return lookup(rest)
		}
		return nil
	}
	return s.within(s.listItem(s.body), path)
}

func (s *shape) listItem(schema *Schema) *Schema {
	if r := resolve(schema, s.models); r != nil && r.Type == TypeArray {
		return r.Items
	}
	return schema
}

// within follows a body-relative path from schema.
func (s *shape) within(schema *Schema, path string) *Schema {
	for _, name := range strings.Split(path, ".") {
		r := resolve(schema, s.models)
		switch {
		case r == nil:
			return nil
		case r.Type == TypeMap:
			schema = r.Items
		case r.Field(name) != nil:
			schema = &r.Field(name).Schema
		default:
			return nil
		}
	}
	return schema
}

// item is the shape of one item of the list at path.
func (s *shape) item(path string) *shape {
	list := resolve(s.at(path), s.models)
	if list == nil || list.Type != TypeArray {
		return nil
	}
	return &shape{models: s.models, body: list.Items}
}

// origin is where path came from in the input, following the renames and
// copies before it back.
func origin(path string, before []*Op) string {
	for i := len(before) - 1; i >= 0; i-- {
		if move := before[i].moved(); move != nil {
			if rest, ok := moveRest(path, move.To); ok {
				path = move.From + rest
			}
		}
	}
	return path
}

// destination is where path ends up in the output, following the renames
// after it.
func destination(path string, after []*Op) string {
	for _, op := range after {
		if op != nil && op.Rename != nil {
			if rest, ok := moveRest(path, op.Rename.From); ok {
				path = op.Rename.To + rest
			}
		}
	}
	return path
}

// moveRest is what path holds beneath prefix, when it is at or beneath it.
func moveRest(path, prefix string) (string, bool) {
	if path == prefix {
		return "", true
	}
	rest, ok := strings.CutPrefix(path, prefix+".")
	return "." + rest, ok
}

// checkShapes checks one op list against the shape it reads from and the one
// it writes to. A path an earlier op wrote may be read.
func checkShapes(where string, from, to *shape, ops []*Op, fail func(string, ...any)) {
	var written []string
	for i, op := range ops {
		if op == nil {
			continue
		}
		at := fmt.Sprintf("%s op %d", where, i+1)
		read := func(p string) {
			if from.at(p) == nil && !slices.ContainsFunc(written, func(w string) bool { return within(p, w) }) {
				fail("%s: %s is not in the shape it reads from", at, p)
			}
		}
		write := func(p string) *Schema {
			written = append(written, p)
			target := to.at(p)
			if target == nil {
				fail("%s: %s is not in the shape it writes to", at, p)
			}
			return target
		}
		switch {
		case op.Rename != nil:
			read(op.Rename.From)
			write(op.Rename.To)
		case op.Copy != nil:
			read(op.Copy.From)
			write(op.Copy.To)
		case op.Set != nil, op.Default != nil:
			w := op.write()
			if target := write(w.Path); target != nil {
				if problem := fits(to.models, w.Path, target, w.Value); problem != "" {
					fail("%s: %s", at, problem)
				}
			}
		case op.Remove != "":
			read(op.Remove)
		case op.Each != nil:
			read(op.Each.Path)
			inner, outer := from.item(origin(op.Each.Path, ops[:i])), to.item(destination(op.Each.Path, ops[i+1:]))
			if inner == nil || outer == nil {
				fail("%s: each needs a list at %s in both shapes", at, op.Each.Path)
				continue
			}
			checkShapes(at+" each", inner, outer, op.Each.Ops, fail)
		default:
			earlier := func(p string) bool { return slices.ContainsFunc(written, func(w string) bool { return within(p, w) }) }
			for _, problem := range op.valueOpShapeProblems(from, to, earlier) {
				fail("%s: %s", at, problem)
			}
			reads, writes := op.valueOpPaths()
			for _, p := range reads {
				read(p)
			}
			for _, p := range writes {
				write(p)
			}
		}
	}
}

// fits describes how a JSON value does not meet schema, or returns "". A
// parameter or header is read from text, so a value for one is coerced first.
func fits(models map[string]*Schema, path string, schema *Schema, raw []byte) string {
	v, err := decodeJSON(raw)
	if err != nil {
		return path + ": value must be JSON"
	}
	k := &checker{models: models}
	if strings.HasPrefix(path, "$") {
		v = k.coerce(schema, v)
	}
	k.value(path, schema, v)
	if len(k.problems) > 0 {
		return "the value does not fit " + k.summary()
	}
	return ""
}
