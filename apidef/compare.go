package apidef

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
)

// Level ranks how much a contract changed, from the caller's point of view.
type Level int

const (
	// Identical contracts describe the same shape and the same documentation.
	Identical Level = iota
	// Docs changes touch descriptions, examples, tags and deprecation only.
	Docs
	// Additive changes add optional request fields, response fields, or
	// response statuses. A released revision can take them in place.
	Additive
	// Breaking changes need a new dated version.
	Breaking
)

func (l Level) String() string {
	return [...]string{"identical", "docs", "additive", "breaking"}[l]
}

func (l Level) MarshalText() ([]byte, error) { return []byte(l.String()), nil }

func (l *Level) UnmarshalText(text []byte) error {
	for level := Identical; level <= Breaking; level++ {
		if level.String() == string(text) {
			*l = level
			return nil
		}
	}
	return fmt.Errorf("unknown change level %q", text)
}

// Change is one difference between two contracts.
type Change struct {
	Level  Level  `json:"level"`
	Path   string `json:"path"` // e.g. query.status, response.200.products[].id
	Detail string `json:"detail"`
}

// Diff is the result of Compare. Level is the highest level among Changes.
type Diff struct {
	Level   Level    `json:"level"`
	Changes []Change `json:"changes,omitempty"`
}

// Compare classifies the move from contract a to contract b.
func Compare(a, b *Contract) Diff {
	c := &comparer{a: a, b: b, seen: map[string]bool{}, refactoring: map[refactoring]bool{}}
	c.contract()
	sort.SliceStable(c.diff.Changes, func(i, j int) bool { return c.diff.Changes[i].Path < c.diff.Changes[j].Path })
	return c.diff
}

type comparer struct {
	a, b        *Contract
	diff        Diff
	seen        map[string]bool // model pairs already being compared
	refactoring map[refactoring]bool
}

func (c *comparer) add(level Level, path, format string, args ...any) {
	c.diff.Changes = append(c.diff.Changes, Change{level, path, fmt.Sprintf(format, args...)})
	c.diff.Level = max(c.diff.Level, level)
}

func (c *comparer) contract() {
	a, b := c.a, c.b
	if a.Method != b.Method || a.Path != b.Path {
		c.add(Breaking, "route", "%s %s became %s %s", a.Method, a.Path, b.Method, b.Path)
	}
	if a.Paginated != b.Paginated {
		c.add(Breaking, "route", "pagination changed")
	}
	if a.Summary != b.Summary || a.Description != b.Description || !slices.Equal(a.Tags, b.Tags) {
		c.add(Docs, "route", "summary, description or tags changed")
	}
	c.deprecation("route", a.Deprecated, b.Deprecated)

	params := func(list []*Param) map[string]*Param {
		out := map[string]*Param{}
		for _, p := range list {
			out[p.In+"."+p.Name] = p
		}
		return out
	}
	pa, pb := params(a.Params), params(b.Params)
	for _, key := range keys(pa, pb) {
		old, cur := pa[key], pb[key]
		switch {
		case cur == nil:
			c.add(Breaking, key, "removed")
		case old == nil && cur.Required:
			c.add(Breaking, key, "added as required")
		case old == nil:
			c.add(Additive, key, "added")
		default:
			if old.Required != cur.Required {
				c.add(Breaking, key, "required changed")
			}
			c.since(key, old.Since, cur.Since)
			c.schema(key, &old.Schema, &cur.Schema, true)
		}
	}

	switch {
	case a.Body == nil && b.Body == nil:
	case b.Body == nil:
		c.add(Breaking, "body", "removed")
	case a.Body == nil && b.Body.Required:
		c.add(Breaking, "body", "added as required")
	case a.Body == nil:
		c.add(Additive, "body", "added")
	default:
		if a.Body.Required != b.Body.Required || contentType(a.Body.ContentType) != contentType(b.Body.ContentType) {
			c.add(Breaking, "body", "required or content type changed")
		}
		c.schema("body", &a.Body.Schema, &b.Body.Schema, true)
	}

	for _, status := range keys(a.Responses, b.Responses) {
		old, cur, path := a.Responses[status], b.Responses[status], "response."+status
		switch {
		case cur == nil:
			c.add(Breaking, path, "removed")
		case old == nil:
			c.add(Additive, path, "added")
		default:
			if old.Description != cur.Description {
				c.add(Docs, path, "description changed")
			}
			if contentType(old.ContentType) != contentType(cur.ContentType) || (old.Schema == nil) != (cur.Schema == nil) {
				c.add(Breaking, path, "content changed")
			} else if old.Schema != nil {
				c.schema(path, old.Schema, cur.Schema, false)
			}
		}
	}

	errs := func(list []*ErrorCode) map[string]*ErrorCode {
		out := map[string]*ErrorCode{}
		for _, e := range list {
			out[e.Code] = e
		}
		return out
	}
	ea, eb := errs(a.Errors), errs(b.Errors)
	for _, code := range keys(ea, eb) {
		old, cur, path := ea[code], eb[code], "error."+code
		switch {
		case cur == nil:
			c.add(Breaking, path, "removed")
		case old == nil:
			// Error codes are an enum, and enum values are frozen on release.
			c.add(Breaking, path, "added")
		case old.Status != cur.Status:
			c.add(Breaking, path, "status changed")
		case old.Description != cur.Description:
			c.add(Docs, path, "description changed")
		}
	}
}

func (c *comparer) deprecation(path string, a, b *Deprecation) {
	if (a == nil) != (b == nil) || (a != nil && a.Note != b.Note) {
		c.add(Docs, path, "deprecation changed")
	}
}

// since compares the app version that introduced a field or parameter, which
// is documentation until it is set, and fixed from then on.
func (c *comparer) since(path, a, b string) {
	switch {
	case a == b:
	case a == "" || b == "":
		c.add(Docs, path, "since %q became %q", shownSince(a), shownSince(b))
	default:
		c.add(Breaking, path, "since %q became %q: the version that introduced it is fixed", shownSince(a), shownSince(b))
	}
}

// schema compares one value. request says which direction it travels: a new
// field is additive in a response, and in a request only when optional.
func (c *comparer) schema(path string, a, b *Schema, request bool) {
	if (a.Type == TypeRef || b.Type == TypeRef) && (a.Type != b.Type || a.Ref != b.Ref) {
		c.refactored(path, a, b, request)
		return
	}
	if a.Description != b.Description || !sameJSON(a.Example, b.Example) {
		c.add(Docs, path, "description or example changed")
	}
	c.deprecation(path, a.Deprecated, b.Deprecated)
	if a.Type != b.Type {
		c.add(Breaking, path, "type %s became %s", a.Type, b.Type)
		return
	}
	if a.Nullable != b.Nullable || !sameJSON(a.Default, b.Default) || !sameNumber(a.Min, b.Min) || !sameNumber(a.Max, b.Max) || a.Pattern != b.Pattern {
		c.add(Breaking, path, "constraints or default changed")
	}
	c.keywords(path, a, b)

	switch a.Type {
	case TypeRef:
		if a.Ref != b.Ref {
			c.add(Breaking, path, "model %s became %s", a.Ref, b.Ref)
			return
		}
		ma, mb := c.a.Models[a.Ref], c.b.Models[b.Ref]
		pair := fmt.Sprint(request, " ", a.Ref)
		if ma == nil || mb == nil || c.seen[pair] {
			return
		}
		c.seen[pair] = true
		c.schema(path, ma, mb, request)
		delete(c.seen, pair)

	case TypeEnum:
		if a.Open != b.Open && !request {
			c.add(Breaking, path, "open changed")
		}
		values := func(list []*EnumValue) map[string]*EnumValue {
			out := map[string]*EnumValue{}
			for _, v := range list {
				out[v.Value] = v
			}
			return out
		}
		va, vb := values(a.Enum), values(b.Enum)
		for _, value := range keys(va, vb) {
			old, cur := va[value], vb[value]
			switch {
			case cur == nil:
				c.add(Breaking, path, "enum value %q removed", value)
			case old == nil && (request || b.Open):
				// A request may send more values; a caller of an open enum
				// accepts values it does not know.
				c.add(Additive, path, "enum value %q added", value)
			case old == nil:
				c.add(Breaking, path, "enum value %q added", value)
			default:
				if old.Description != cur.Description {
					c.add(Docs, path, "enum value %q description changed", value)
				}
				c.deprecation(path, old.Deprecated, cur.Deprecated)
			}
		}

	case TypeObject:
		if a.Keyed != b.Keyed {
			c.add(Breaking, path, "keyed field changed")
		}
		fields := func(list []*Field) map[string]*Field {
			out := map[string]*Field{}
			for _, f := range list {
				out[f.Name] = f
			}
			return out
		}
		fa, fb := fields(a.Fields), fields(b.Fields)
		for _, name := range keys(fa, fb) {
			old, cur, sub := fa[name], fb[name], path+"."+name
			switch {
			case cur == nil:
				c.add(Breaking, sub, "removed")
			case old == nil && request && cur.Required:
				c.add(Breaking, sub, "added as required")
			case old == nil:
				c.add(Additive, sub, "added")
			default:
				if old.Required != cur.Required {
					c.add(Breaking, sub, "required changed")
				}
				c.since(sub, old.Since, cur.Since)
				c.schema(sub, &old.Schema, &cur.Schema, request)
			}
		}

	case TypeArray, TypeMap:
		if a.Items != nil && b.Items != nil {
			suffix := "[]"
			if a.Type == TypeMap {
				suffix = "{}"
			}
			c.schema(path+suffix, a.Items, b.Items, request)
		}

	case TypeOneOf:
		if a.Discriminator != b.Discriminator {
			c.add(Breaking, path, "discriminator changed")
		}
		for _, name := range keys(a.Variants, b.Variants) {
			old, cur, sub := a.Variants[name], b.Variants[name], path+"<"+name+">"
			switch {
			case cur == nil:
				c.add(Breaking, sub, "variant removed")
			case old == nil:
				c.add(Breaking, sub, "variant added")
			default:
				c.schema(sub, old, cur, request)
			}
		}
	}
}

// refactored compares a value that moved into, out of or between models by
// the shape each side describes, since the wire carries no model names.
func (c *comparer) refactored(path string, a, b *Schema, request bool) {
	// The nodes themselves, not their model names, tell one comparison from
	// another: every inline shape has the same empty name.
	pair := refactoring{a, b, request}
	if c.refactoring[pair] {
		return
	}
	shapeA, shapeB := inlined(a, c.a.Models), inlined(b, c.b.Models)
	if shapeA == nil || shapeB == nil {
		c.add(Breaking, path, "refers to an unknown model")
		return
	}
	c.add(Docs, path, "%s", movedBetweenModels(a.Ref, b.Ref))
	c.refactoring[pair] = true
	c.schema(path, shapeA, shapeB, request)
	delete(c.refactoring, pair)
}

type refactoring struct {
	a, b    *Schema
	request bool
}

func movedBetweenModels(from, to string) string {
	switch {
	case from == "":
		return "moved into model " + to
	case to == "":
		return "moved out of model " + from
	}
	return "model " + from + " became " + to
}

// inlined is s with the model it refers to in its place, keeping what s
// says of itself: nullable, a default, a description or a deprecation.
func inlined(s *Schema, models map[string]*Schema) *Schema {
	if s.Type != TypeRef {
		return s
	}
	model := resolve(s, models)
	if model == nil {
		return nil
	}
	out := *model
	out.Nullable = out.Nullable || s.Nullable
	if len(s.Default) > 0 {
		out.Default = s.Default
	}
	if s.Description != "" {
		out.Description = s.Description
	}
	if s.Deprecated != nil {
		out.Deprecated = s.Deprecated
	}
	return &out
}

// keys returns the sorted union of both maps' keys.
func keys[V any](a, b map[string]V) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func contentType(s string) string {
	if s == "" {
		return "application/json"
	}
	return s
}

func sameNumber(a, b *float64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func sameJSON(a, b json.RawMessage) bool {
	compact := func(raw json.RawMessage) []byte {
		var out bytes.Buffer
		if len(raw) == 0 || json.Compact(&out, raw) != nil {
			return bytes.TrimSpace(raw)
		}
		return out.Bytes()
	}
	return bytes.Equal(compact(a), compact(b))
}
