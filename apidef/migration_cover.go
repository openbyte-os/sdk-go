package apidef

import (
	"maps"
	"slices"
	"strings"
)

// coverage follows, op by op, which values of a shape a step's output holds:
// each leaf path, as contractLeaves writes it, with its schema.
type coverage map[string]held

type held struct {
	schema *Schema
	// sure is set when the value is always there: required where it came
	// from, or written by set or default.
	sure bool
	// whole marks a value set or default wrote, which fits everything the
	// target declares beneath it.
	whole bool
}

// requestCoverage is what an older request holds: its params and body.
func requestCoverage(rev *Revision) coverage {
	c := coverage{}
	for _, p := range rev.Params {
		c[paramLeaf(p)] = held{schema: resolve(&p.Schema, rev.Models), sure: p.Required}
	}
	if rev.Body != nil {
		for _, l := range contractLeaves("body", &rev.Body.Schema, rev.Models, rev.Body.Required, 0) {
			c[l.path] = held{schema: l.schema, sure: l.required}
		}
	}
	return c
}

// responseCoverage is what a next response holds: its body.
func responseCoverage(rev *Revision, response *Response) coverage {
	c := coverage{}
	if response.Schema != nil {
		for _, l := range contractLeaves("body", response.Schema, rev.Models, true, 0) {
			c[l.path] = held{schema: l.schema, sure: l.required}
		}
	}
	return c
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

func (c coverage) drop(path string) {
	maps.DeleteFunc(c, func(leaf string, _ held) bool { return under(leaf, path) })
}

func (c coverage) move(from, to string, keep bool) {
	moved := map[string]held{}
	for leaf, h := range c {
		if under(leaf, from) {
			moved[to+leaf[len(from):]] = h
		}
	}
	if len(moved) == 0 {
		return
	}
	if !keep {
		c.drop(from)
	}
	c.drop(to)
	maps.Copy(c, moved)
}

// simulate applies ops to c. target finds the schema a written path has in
// the shape the step writes to.
func (c coverage) simulate(base string, ops []*Op, target func(leaf string) *Schema) {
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
			c[leaf] = held{schema: target(leaf), sure: true, whole: true}
		case op.Remove != "":
			c.drop(leafPath(base, op.Remove))
		case op.Each != nil:
			c.simulate(leafPath(base, op.Each.Path)+"[]", op.Each.Ops, target)
		}
	}
}

func (c coverage) sureAt(path string) bool {
	for leaf, h := range c {
		if under(leaf, path) && h.sure {
			return true
		}
	}
	return false
}

// missing describes each required leaf of want that c does not always hold
// with a compatible schema.
func (c coverage) missing(want []leaf) []string {
	var out []string
	for _, l := range want {
		if !l.required || c.writtenAbove(l.path) {
			continue
		}
		h, ok := c[l.path]
		switch {
		case !ok:
			out = append(out, l.path+" is required and the step neither carries it over nor writes it")
		case h.schema == nil || !same(h.schema, l.schema):
			out = append(out, l.path+" is carried over with a different type or values")
		case !h.sure:
			out = append(out, l.path+" is required but carried over from a value that may be absent")
		}
	}
	return out
}

// writtenAbove reports whether set or default wrote path or a value holding it.
func (c coverage) writtenAbove(path string) bool {
	for leaf, h := range c {
		if h.whole && under(path, leaf) {
			return true
		}
	}
	return false
}

// requestLeaves are the values of a request: params, then the body.
func requestLeaves(rev *Revision) []leaf {
	var out []leaf
	for _, p := range rev.Params {
		out = append(out, leaf{paramLeaf(p), resolve(&p.Schema, rev.Models), p.Required})
	}
	if rev.Body != nil {
		out = append(out, contractLeaves("body", &rev.Body.Schema, rev.Models, rev.Body.Required, 0)...)
	}
	return out
}

// leafSchema finds the schema of a leaf path among leaves, or under a field
// of shape s for a path that is not a leaf.
func leafSchema(leaves []leaf, s *shape, base string) func(string) *Schema {
	return func(path string) *Schema {
		if i := slices.IndexFunc(leaves, func(l leaf) bool { return l.path == path }); i >= 0 {
			return leaves[i].schema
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
func completeness(older, next *Revision, step *Migration, pairs [][2]string) []string {
	var out []string
	var olderBody *Schema
	if older.Body != nil {
		olderBody = &older.Body.Schema
	}
	request := requestCoverage(older)
	base := bodyBase(olderBody, older.Models)
	want := requestLeaves(next)
	request.simulate(base, step.UpgradeRequest, leafSchema(want, requestShape(next), base))
	for _, problem := range request.missing(want) {
		out = append(out, sideRequest+": "+problem)
	}
	for _, pair := range pairs {
		received, status := pair[0], pair[1]
		answer, returned := next.Responses[received], older.Responses[status]
		if returned.Schema == nil {
			continue
		}
		response := responseCoverage(next, answer)
		base := bodyBase(answer.Schema, next.Models)
		want := contractLeaves("body", returned.Schema, older.Models, true, 0)
		response.simulate(base, step.DowngradeResponse.For(status), leafSchema(want, responseShape(older, returned), base))
		for _, problem := range response.missing(want) {
			out = append(out, sideResponse+" "+status+" (from "+received+"): "+problem)
		}
	}
	return out
}
