package apidef

import (
	"errors"
	"iter"
	"maps"
	"slices"
	"strings"
)

// coverage follows, op by op, which values of a shape a step's output holds:
// each leaf path, as contractLeaves writes it, with its schema.
type coverage struct {
	leaves map[string]held
	// written are the paths set or default wrote, each a value that fits
	// everything the target declares beneath it.
	written []string
	// blocked are the paths an op writes beneath a value that is not an
	// object, which fails at run time.
	blocked []string
	// targetModels are the models of the shape the step writes to.
	targetModels map[string]*Schema
}

type held struct {
	schema *Schema
	models map[string]*Schema
	// presence is when the value is there, carried from where it came. A
	// value set or default wrote is required.
	presence
}

// coverageOf is what a shape with leaves holds before any op runs.
func coverageOf(leaves []leaf, targetModels map[string]*Schema) *coverage {
	c := &coverage{leaves: map[string]held{}, targetModels: targetModels}
	for _, l := range leaves {
		c.leaves[l.path] = held{schema: l.schema, models: l.models, presence: l.presence}
	}
	return c
}

// responseLeaves are the values of a response body.
func responseLeaves(rev *Revision, response *Response) ([]leaf, error) {
	if response.Schema == nil {
		return nil, nil
	}
	return contractLeaves("body", response.Schema, rev.Models, true)
}

func paramLeaf(p *Param) string {
	if p.In == InHeader {
		return InHeader + "." + strings.ToLower(p.Name)
	}
	return p.In + "." + p.Name
}

// leafPath writes an op path as a leaf path. base is the body's leaf root:
// body, body[] for a list body, or the item root inside each.
func leafPath(base, path string) string {
	if root, rest, ok := strings.Cut(path, "."); ok && strings.HasPrefix(root, "$") {
		if root == "$header" {
			rest = strings.ToLower(rest)
		}
		return strings.TrimPrefix(root, "$") + "." + rest
	}
	return base + "." + path
}

// under reports whether leaf is at or beneath path.
func under(leaf, path string) bool {
	return leaf == path || strings.HasPrefix(leaf, path+".") || strings.HasPrefix(leaf, path+"[]")
}

func (c *coverage) drop(path string) {
	maps.DeleteFunc(c.leaves, func(leaf string, _ held) bool { return under(leaf, path) })
	c.written = slices.DeleteFunc(c.written, func(w string) bool { return under(w, path) })
}

// checkBeneath records path when a value held above it is not an object.
func (c *coverage) checkBeneath(path string) {
	for i := strings.LastIndexByte(path, '.'); i > 0; i = strings.LastIndexByte(path[:i], '.') {
		if _, isLeaf := c.leaves[path[:i]]; isLeaf {
			c.blocked = append(c.blocked, path)
			return
		}
	}
}

func (c *coverage) move(from, to string, keep bool) {
	moved := map[string]held{}
	for leaf, h := range c.leaves {
		if under(leaf, from) {
			if h.guard != "" && under(h.guard, from) {
				h.guard = to + h.guard[len(from):]
			}
			moved[to+leaf[len(from):]] = h
		}
	}
	var written []string
	for _, w := range c.written {
		if under(w, from) {
			written = append(written, to+w[len(from):])
		}
	}
	if len(moved)+len(written) == 0 {
		return
	}
	if !keep {
		c.drop(from)
	}
	c.drop(to)
	c.checkBeneath(to)
	maps.Copy(c.leaves, moved)
	c.written = append(c.written, written...)
}

// simulate applies ops to c. target finds the schema a written path has in
// the shape the step writes to.
func (c *coverage) simulate(base string, ops []*Op, target func(leaf string) *Schema) {
	for _, op := range ops {
		switch {
		case op == nil:
		case op.Rename != nil:
			c.move(leafPath(base, op.Rename.From), leafPath(base, op.Rename.To), false)
		case op.Copy != nil:
			c.move(leafPath(base, op.Copy.From), leafPath(base, op.Copy.To), true)
		case op.Set != nil, op.Default != nil:
			leaf := leafPath(base, op.write().Path)
			if op.Default != nil && c.sureAt(leaf) {
				continue
			}
			c.drop(leaf)
			c.checkBeneath(leaf)
			c.leaves[leaf] = held{schema: target(leaf), models: c.targetModels, presence: presence{required: true}}
			c.written = append(c.written, leaf)
		case op.Remove != "":
			c.drop(leafPath(base, op.Remove))
		case op.Each != nil:
			c.simulate(leafPath(base, op.Each.Path)+"[]", op.Each.Ops, target)
		default:
			c.simulateValueOp(base, op)
		}
	}
}

func (c *coverage) sureAt(path string) bool {
	for leaf, h := range c.leaves {
		if under(leaf, path) && h.required {
			return true
		}
	}
	return false
}

// missing describes each path an op cannot write, and each required leaf
// of want that c does not always hold with a compatible schema.
func (c *coverage) missing(want []leaf) []string {
	var out []string
	for _, path := range c.blocked {
		out = append(out, path+" is written beneath a value that is not an object")
	}
	budget := newCompareBudget()
	// A guard set or default wrote beneath is always there, so a value
	// present only with it may be absent.
	forced := ancestorPaths(slices.Values(c.written))
	holds := ancestorPaths(maps.Keys(c.leaves))
	maps.Copy(holds, forced)
	for _, l := range want {
		if c.writtenAbove(l.path) {
			continue
		}
		h, ok := c.leaves[l.path]
		needed := l.needed(holds)
		switch {
		case ok && (h.schema == nil || !same(h.schema, h.models, l.schema, l.models, budget)):
			out = append(out, l.path+" is carried over with a different type or values")
		case !needed:
		case !ok:
			out = append(out, l.path+" is required"+whenThere(l)+" and the step neither carries it over nor writes it")
		case !h.assures(l.presence) || !h.required && forced[h.guard]:
			out = append(out, l.path+" is required"+whenThere(l)+" but carried over from a value that may be absent")
		}
	}
	return out
}

func whenThere(l leaf) string {
	if l.required {
		return ""
	}
	return " whenever " + l.guard + " is there"
}

// ancestorPaths are the objects and lists that hold each of paths.
func ancestorPaths(paths iter.Seq[string]) map[string]bool {
	out := map[string]bool{}
	for path := range paths {
		for i := range len(path) {
			if path[i] == '.' {
				out[path[:i]] = true
				out[strings.TrimSuffix(path[:i], "[]")] = true
			}
		}
		out[strings.TrimSuffix(path, "[]")] = true
	}
	return out
}

// writtenAbove reports whether set or default wrote path or a value holding it.
func (c *coverage) writtenAbove(path string) bool {
	return slices.ContainsFunc(c.written, func(w string) bool { return under(path, w) })
}

// requestLeaves are the values of a request: params, then the body.
func requestLeaves(rev *Revision) ([]leaf, error) {
	var out []leaf
	for _, p := range rev.Params {
		out = append(out, leaf{path: paramLeaf(p), schema: resolve(&p.Schema, rev.Models), models: rev.Models, presence: presence{required: p.Required, present: p.Required}})
	}
	if rev.Body == nil {
		return out, nil
	}
	body, err := contractLeaves("body", &rev.Body.Schema, rev.Models, rev.Body.Required)
	return append(out, body...), err
}

// leafSchema finds the schema of a leaf path among leaves, or under a field
// of shape s for a path that is not a leaf.
func leafSchema(leaves []leaf, s *shape, base string) func(string) *Schema {
	byPath := map[string]*Schema{}
	for _, l := range leaves {
		byPath[l.path] = l.schema
	}
	return func(path string) *Schema {
		if schema, ok := byPath[path]; ok {
			return schema
		}
		rest, ok := strings.CutPrefix(path, base+".")
		if !ok {
			return nil
		}
		return resolve(s.at(rest), s.models)
	}
}

// bodyBase is the leaf root of a body: body[] when it is a list.
func bodyBase(schema *Schema, models map[string]*Schema) string {
	if r := resolve(schema, models); r != nil && r.Type == TypeArray {
		return "body[]"
	}
	return "body"
}

// completeness lists what the step leaves out: each value the next request
// requires after upgradeRequest, and each value an older response requires
// after downgradeResponse.
func completeness(older, next *Revision, step *Migration, pairs []statusPair) []string {
	out := requestGaps(older, next, step)
	for _, pair := range pairs {
		out = append(out, responseGaps(older, next, step, pair)...)
	}
	return out
}

func requestGaps(older, next *Revision, step *Migration) []string {
	var olderBody *Schema
	if older.Body != nil {
		olderBody = &older.Body.Schema
	}
	have, err := requestLeaves(older)
	want, wantErr := requestLeaves(next)
	return gaps(sideRequest+": ", errors.Join(err, wantErr), have, want, next.Models, bodyBase(olderBody, older.Models), step.UpgradeRequest, requestShape(next))
}

func responseGaps(older, next *Revision, step *Migration, pair statusPair) []string {
	nextResponse, olderResponse := next.Responses[pair.received], older.Responses[pair.returned]
	if olderResponse.Schema == nil {
		return nil
	}
	where := sideResponse + " " + pair.returned + " (from " + pair.received + "): "
	have, err := responseLeaves(next, nextResponse)
	want, wantErr := responseLeaves(older, olderResponse)
	return gaps(where, errors.Join(err, wantErr), have, want, older.Models, bodyBase(nextResponse.Schema, next.Models), step.DowngradeResponse.For(pair.returned), responseShape(older, olderResponse))
}

// gaps runs ops over the values have holds, from a body rooted at base, and
// lists each value of want, in shape to, that the result leaves out.
func gaps(where string, err error, have, want []leaf, toModels map[string]*Schema, base string, ops []*Op, to *shape) []string {
	if err != nil {
		return []string{where + err.Error()}
	}
	c := coverageOf(have, toModels)
	c.simulate(base, ops, leafSchema(want, to, base))
	var out []string
	for _, problem := range c.missing(want) {
		out = append(out, where+problem)
	}
	return out
}

// simulateValueOp follows a format, convert, flags or labels op: each value
// it writes takes the type the op makes and the presence of what it read.
func (c *coverage) simulateValueOp(base string, op *Op) {
	switch {
	case op.Format != nil:
		c.retype(leafPath(base, op.Format.Path), func(s *Schema) *Schema {
			out, _ := afterFormat(s, op.Format.Steps)
			return out
		})
	case op.Convert != nil:
		c.retype(leafPath(base, op.Convert.Path), func(s *Schema) *Schema {
			out, _ := afterConvert(s, op.Convert)
			return out
		})
	case op.Flags != nil:
		list, ok := c.leaves[leafPath(base, op.Flags.From)+"[]"]
		if !ok {
			return
		}
		for _, path := range sortedValues(op.Flags.To) {
			c.put(leafPath(base, path), held{schema: &Schema{Type: TypeBoolean}, presence: list.presence})
		}
	case op.Labels != nil:
		var p presence
		found := false
		for path := range op.Labels.From {
			if h, ok := c.leaves[leafPath(base, path)]; ok {
				found, p.required = true, p.required || h.required
			}
		}
		if found {
			c.put(leafPath(base, op.Labels.To)+"[]", held{schema: labelsSchema(op.Labels).Items, presence: p})
		}
	}
}

// retype replaces the value at leaf, or the items of the list there, with
// what change makes of its schema, keeping its presence. A value the step
// does not hold stays absent.
func (c *coverage) retype(leaf string, change func(*Schema) *Schema) {
	h, ok := c.leaves[leaf]
	input := h.schema
	if !ok {
		if h, ok = c.leaves[leaf+"[]"]; !ok {
			return
		}
		input = &Schema{Type: TypeArray, Items: h.schema}
	}
	out := change(input)
	c.drop(leaf)
	if out != nil && out.Type == TypeArray && out.Items != nil {
		c.leaves[leaf+"[]"] = held{schema: out.Items, models: h.models, presence: h.presence}
		return
	}
	c.leaves[leaf] = held{schema: out, models: h.models, presence: h.presence}
}

// put writes h at leaf, in place of whatever was there.
func (c *coverage) put(leaf string, h held) {
	c.drop(strings.TrimSuffix(leaf, "[]"))
	c.checkBeneath(leaf)
	c.leaves[leaf] = h
}
