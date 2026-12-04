package apidef

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// SaveDraft makes draft the working copy of operation id. Nothing a caller can
// see changes until it is made live.
func (d *Document) SaveDraft(id string, draft *Revision) {
	if d.Operations == nil {
		d.Operations = map[string]*Operation{}
	}
	op := d.Operations[id]
	if op == nil {
		op = &Operation{}
		d.Operations[id] = op
	}
	draft = draft.Clone()
	draft.Draft, draft.Since, draft.Removed = true, "", false
	op.Draft = draft
}

// DiscardDraft drops the working copy of operation id. An operation that was
// never live goes with it.
func (d *Document) DiscardDraft(id string) {
	op := d.Operations[id]
	if op == nil {
		return
	}
	op.Draft = nil
	if len(op.Revisions) == 0 {
		delete(d.Operations, id)
	}
}

// Working returns what an editor changes next: the draft, or else a copy of
// the latest live shape. It is nil for an operation that is neither.
func (o *Operation) Working() *Revision {
	if o == nil {
		return nil
	}
	if o.Draft != nil {
		return o.Draft
	}
	if latest := o.Latest(); latest != nil && !latest.Removed {
		working := latest.Clone()
		working.Since = ""
		return working
	}
	return nil
}

// Check is one thing an operation needs before it can be made live.
type Check struct {
	Name string `json:"name"`
	Done bool   `json:"done"`
	// Blocking checks must be done. The others are advice.
	Blocking bool     `json:"blocking"`
	Problems []string `json:"problems,omitempty"`
}

// Checklist reports whether the draft of an operation is ready to be made
// live: its contract is complete, a transformer serves every field callers are
// promised, and its saved test cases pass. runner runs WASM transformers.
func (o *Operation) Checklist(ctx context.Context, runner Runner) []Check {
	draft := o.Draft
	if draft == nil {
		return nil
	}
	contract := Check{Name: "Contract", Blocking: true}
	if err := draft.Validate(); err != nil {
		contract.Problems = strings.Split(err.Error(), "\n")
	}
	if draft.Method == "" || draft.Path == "" {
		contract.Problems = append(contract.Problems, "a method and path are required")
	}
	contract.Done = len(contract.Problems) == 0

	transformer := Check{Name: "Transformer", Blocking: true}
	switch {
	case draft.Mapping == nil:
		transformer.Problems = []string{"nothing serves this operation yet: add a mapping to the app"}
	default:
		transformer.Problems = append(transformer.Problems, draft.MappingProblems()...)
		for _, missing := range draft.MissingSources() {
			transformer.Problems = append(transformer.Problems, missing+" is promised to callers and has no source")
		}
	}
	transformer.Done = len(transformer.Problems) == 0

	tests := Check{Name: "Test cases"}
	if len(draft.Tests) == 0 {
		tests.Problems = []string{"no test cases are saved, so nothing proves the transformer returns what the contract promises"}
	} else if transformer.Done && contract.Done {
		tests.Blocking = true
		for _, result := range draft.RunTests(ctx, o, runner) {
			for _, problem := range result.Problems {
				tests.Problems = append(tests.Problems, result.Name+": "+problem)
			}
		}
	} else {
		tests.Blocking = true
		tests.Problems = []string{"run once the contract and transformer are complete"}
	}
	tests.Done = len(tests.Problems) == 0
	return []Check{contract, transformer, tests}
}

// Live is the result of making a draft live.
type Live struct {
	Diff Diff `json:"diff"`
	// Since is the day the shape entered latest.
	Since Date `json:"since"`
	// Converted reports that the shape before this one now reaches the app
	// by converting to it.
	Converted bool `json:"converted,omitempty"`
	// Unconverted lists why the shape before this one keeps its own
	// transformer: what a conversion could not work out.
	Unconverted []string `json:"unconverted,omitempty"`
}

// MakeLive makes the draft of operation id the latest shape as of today, as
// Apply does. It fails while a blocking check is open.
//
// When the change breaks callers of the shape before it, that older shape is
// kept for them and, where every value can be worked out, is served by
// converting to the new shape, so only the new shape's transformer talks to
// the app.
func (d *Document) MakeLive(ctx context.Context, id string, today Date, runner Runner) (Live, error) {
	op := d.Operations[id]
	if op == nil || op.Draft == nil {
		return Live{}, errors.New("there is no draft to make live")
	}
	for _, check := range op.Checklist(ctx, runner) {
		if check.Blocking && !check.Done {
			return Live{}, fmt.Errorf("%s: %s", strings.ToLower(check.Name), strings.Join(check.Problems, "; "))
		}
	}
	draft := op.Draft
	op.Draft = nil
	diff, err := d.Apply(id, draft, today)
	if err != nil {
		op.Draft = draft
		return Live{}, err
	}
	out := Live{Diff: diff, Since: op.Latest().Since}
	if diff.Level > Docs {
		out.Converted, out.Unconverted = d.convertOlder(ctx, id, runner)
	}
	return out, nil
}

// convertOlder serves the shape before the latest by converting to the
// latest, when moving between them would break a caller and a complete
// conversion can be generated. A conversion generated earlier is generated
// again; one a developer wrote is kept. The older shape's own test cases must
// still pass through it.
func (d *Document) convertOlder(ctx context.Context, id string, runner Runner) (bool, []string) {
	op := d.Operations[id]
	n := len(op.Revisions)
	if n < 2 || op.Revisions[n-1].Removed || op.Revisions[n-2].Removed {
		return false, nil
	}
	older, newer := op.Revisions[n-2], op.Revisions[n-1]
	switch own := older.Mapping; {
	case own != nil && own.ConvertTo != "" && !own.Generated:
		return false, nil
	case own != nil && own.ConvertTo != "":
	case Compare(&older.Contract, &newer.Contract).Level != Breaking:
		return false, nil
	}
	conversion, unresolved := Conversion(older, newer)
	if len(unresolved) > 0 {
		return false, unresolved
	}
	previous := older.Mapping
	older.Mapping = conversion
	for _, result := range older.RunTests(ctx, op, runner) {
		if !result.Passed() {
			older.Mapping = previous
			return false, []string{"test case " + result.Name + " of the older contract fails through the conversion: " + strings.Join(result.Problems, "; ")}
		}
	}
	return true, nil
}

// leaf is one value a contract carries, at a mapping path, with the models
// its schema refers to.
type leaf struct {
	path   string
	schema *Schema
	models map[string]*Schema
	presence
}

// presence is when a value is there. required is set when it always is;
// present when it is whenever guard, its nearest optional object or list,
// is. guard is empty when nothing above it is optional, and present is then
// required.
type presence struct {
	required, present bool
	guard             string
}

// needed reports whether the value must be there, given the paths that
// hold something.
func (l leaf) needed(holds map[string]bool) bool {
	return l.required || l.present && holds[l.guard]
}

// assures reports whether a value with presence p is there whenever a value
// with presence want must be: always, or whenever a guard at or above want's
// guard is.
func (p presence) assures(want presence) bool {
	return p.required || !want.required && p.present && p.guard != "" && under(want.guard, p.guard)
}

// maxContractNodes bounds the schemas one walk of a contract visits, so a
// model that refers to itself cannot make the walk exponential, and
// maxLeafPath bounds each value's path, so long field names cannot make
// the values it lists large.
const (
	maxContractNodes = 10_000
	maxLeafPath      = 1 << 10
)

// maxSchemaDepth is how deep a walk of a schema follows fields and items.
const maxSchemaDepth = 16

var errTooManyValues = fmt.Errorf("the contract has more than %d values to compare, or a value whose path is over %d bytes", maxContractNodes, maxLeafPath)

// contractLeaves lists the values of a schema under a mapping path. An object's
// fields and an array's elements are followed; everything else is one value.
func contractLeaves(path string, s *Schema, models map[string]*Schema, required bool) ([]leaf, error) {
	w := &leafWalk{models: models, left: maxContractNodes}
	out := w.walk(path, s, presence{required: true, present: true}, !required, 0)
	if w.left < 0 {
		return nil, errTooManyValues
	}
	return out, nil
}

type leafWalk struct {
	models map[string]*Schema
	left   int
}

// walk lists the values beneath path. An optional object or list becomes
// the guard of the values beneath it.
func (w *leafWalk) walk(path string, s *Schema, p presence, optional bool, depth int) []leaf {
	if w.left--; w.left < 0 || len(path) > maxLeafPath {
		w.left = -1
		return nil
	}
	s = resolve(s, w.models)
	if s == nil || depth > maxSchemaDepth {
		return nil
	}
	object := s.Type == TypeObject && len(s.Fields) > 0 && s.Keyed == ""
	list := s.Type == TypeArray && s.Items != nil
	switch {
	case optional && (object || list):
		p = presence{present: true, guard: path}
	case optional:
		p = presence{guard: p.guard}
	}
	switch {
	case object:
		var out []leaf
		for _, f := range s.Fields {
			out = append(out, w.walk(path+"."+f.Name, &f.Schema, p, !f.Required, depth+1)...)
		}
		return out
	case list:
		return w.walk(path+"[]", s.Items, p, false, depth+1)
	}
	return []leaf{{path: path, schema: s, models: w.models, presence: p}}
}

// maxCompareWork bounds the schemas and fields one check of a step or
// conversion compares, across all of its comparisons.
const maxCompareWork = 1_000_000

// compareBudget is the work left to one check's comparisons.
type compareBudget struct{ left int }

func newCompareBudget() *compareBudget { return &compareBudget{left: maxCompareWork} }

// spend takes n from the budget and reports whether any was left.
func (b *compareBudget) spend(n int) bool {
	b.left -= n
	return b.left >= 0
}

// same reports whether a value of schema a, with its models, can stand where
// b is expected. A map's or list's items, and an object's fields, must be the
// same too. A comparison once budget is spent, or past maxSchemaDepth deep,
// is not the same.
func same(a *Schema, aModels map[string]*Schema, b *Schema, bModels map[string]*Schema, budget *compareBudget) bool {
	c := &comparison{aModels: aModels, bModels: bModels, budget: budget, refs: map[[2]string]bool{}}
	return c.same(a, b, 0)
}

type comparison struct {
	aModels, bModels map[string]*Schema
	budget           *compareBudget
	// refs are the pairs of models already being compared. Meeting one again
	// takes it as the same: any difference fails the whole comparison where
	// it is found, so a model that refers to itself compares once.
	refs map[[2]string]bool
}

func (c *comparison) same(a, b *Schema, depth int) bool {
	if a != nil && b != nil && a.Type == TypeRef && b.Type == TypeRef {
		pair := [2]string{a.Ref, b.Ref}
		if c.refs[pair] {
			return true
		}
		c.refs[pair] = true
	}
	a, b = resolve(a, c.aModels), resolve(b, c.bModels)
	if a != nil && b != nil && a.Type == TypeEnum && b.Type == TypeString {
		// Every value of an enum is text.
		return c.budget.spend(1)
	}
	if !c.budget.spend(1) || a == nil || b == nil || a.Type != b.Type || depth > maxSchemaDepth {
		return false
	}
	switch a.Type {
	case TypeEnum:
		for _, value := range a.Enum {
			if !slices.ContainsFunc(b.Enum, func(other *EnumValue) bool { return other.Value == value.Value }) {
				return false
			}
		}
	case TypeMap, TypeArray:
		if a.Items != nil || b.Items != nil {
			return a.Items != nil && b.Items != nil && c.same(a.Items, b.Items, depth+1)
		}
	case TypeObject:
		return c.sameFields(a, b, depth)
	}
	return true
}

// sameFields reports whether object a carries every field b declares, with
// the same schema, and each field b requires.
func (c *comparison) sameFields(a, b *Schema, depth int) bool {
	if !c.budget.spend(len(a.Fields) + len(b.Fields)) {
		return false
	}
	fields := make(map[string]*Field, len(a.Fields))
	for _, f := range a.Fields {
		fields[f.Name] = f
	}
	for _, want := range b.Fields {
		got := fields[want.Name]
		switch {
		case got == nil:
			if want.Required {
				return false
			}
		case want.Required && !got.Required, !c.same(&got.Schema, &want.Schema, depth+1):
			return false
		}
	}
	return true
}

// defaultBeneath says why a default beneath an optional guard can't be
// written: a rule writes it whether or not the guard is there, and would
// make the guard without its other required values.
func defaultBeneath(guard string) string {
	return " is required whenever " + guard + " is there, and a conversion would write its default whether or not " + guard + " is"
}

// Conversion generates the mapping that serves an older shape of an operation
// through a newer one. A value both shapes carry under the same name is
// copied; a value only the newer request takes is set to its default; a value
// only the older response promises is set to the older shape's default.
//
// The second result lists what could not be worked out. A mapping returned
// with anything unresolved is a starting point for a developer, not something
// to serve callers from.
func Conversion(older, newer *Revision) (*Mapping, []string) {
	m := &Mapping{ConvertTo: newer.Since, Generated: true, Response: map[string][]*Rule{}}
	var unresolved []string

	// Request: build what the newer shape takes from what the older one was given.
	budget := newCompareBudget()
	leavesOf := func(where string, s *Schema, models map[string]*Schema, required bool) []leaf {
		out, err := contractLeaves("body", s, models, required)
		if err != nil {
			unresolved = append(unresolved, where+": "+err.Error())
		}
		return out
	}
	given := map[string]leaf{}
	for _, p := range older.Params {
		given[p.In+"."+p.Name] = leaf{schema: resolve(&p.Schema, older.Models), presence: presence{required: p.Required, present: p.Required}}
	}
	if older.Body != nil {
		for _, l := range leavesOf("request", &older.Body.Schema, older.Models, older.Body.Required) {
			given[l.path] = l
		}
	}
	givenHolds := ancestorPaths(maps.Keys(given))
	want := func(l leaf) {
		source, found := given[l.path]
		switch {
		case found && !same(source.schema, older.Models, l.schema, newer.Models, budget):
			unresolved = append(unresolved, "request "+l.path+" has a different type or values in the new contract")
		case found && l.needed(givenHolds) && !source.assures(l.presence):
			unresolved = append(unresolved, "request "+l.path+" is required by the new contract and may be absent from the older one")
		case found:
			m.Request = append(m.Request, &Rule{To: l.path, From: l.path})
		case len(l.schema.Default) > 0 && l.guard == "":
			m.Request = append(m.Request, &Rule{To: l.path, Value: l.schema.Default})
		case len(l.schema.Default) > 0 && l.needed(givenHolds):
			unresolved = append(unresolved, "request "+l.path+defaultBeneath(l.guard))
		case l.needed(givenHolds):
			unresolved = append(unresolved, "request "+l.path+" is required by the new contract and has no default")
		}
	}
	for _, p := range newer.Params {
		want(leaf{path: p.In + "." + p.Name, schema: resolve(&p.Schema, newer.Models), models: newer.Models, presence: presence{required: p.Required, present: p.Required}})
	}
	if newer.Body != nil {
		for _, l := range leavesOf("request", &newer.Body.Schema, newer.Models, newer.Body.Required) {
			want(l)
		}
	}
	if older.Paginated && newer.Paginated {
		m.Request = append(m.Request, &Rule{To: "query." + ParamLimit, From: "query." + ParamLimit}, &Rule{To: "query." + ParamCursor, From: "query." + ParamCursor})
	} else if older.Paginated != newer.Paginated {
		unresolved = append(unresolved, "one contract is a paginated list and the other is not")
	}

	// Response: build what the older shape promises from what the newer one returns.
	for _, status := range keys(older.Responses, nil) {
		response := older.Responses[status]
		if response.Schema == nil {
			continue
		}
		answer := newer.Responses[status]
		if answer == nil || answer.Schema == nil {
			unresolved = append(unresolved, "response "+status+" has no body in the new contract")
			continue
		}
		returned := map[string]leaf{}
		for _, l := range leavesOf("response "+status, answer.Schema, newer.Models, true) {
			returned[l.path] = l
		}
		returnedHolds := ancestorPaths(maps.Keys(returned))
		for _, l := range leavesOf("response "+status, response.Schema, older.Models, true) {
			source, found := returned[l.path]
			switch {
			case found && !same(source.schema, newer.Models, l.schema, older.Models, budget):
				unresolved = append(unresolved, "response "+status+" "+l.path+" has a different type or values in the new contract")
			case found && l.needed(returnedHolds) && !source.assures(l.presence):
				unresolved = append(unresolved, "response "+status+" "+l.path+" is promised by the older contract and may be absent from the new one")
			case found:
				m.Response[status] = append(m.Response[status], &Rule{To: l.path, From: "response." + l.path})
			case len(l.schema.Default) > 0 && l.guard == "":
				m.Response[status] = append(m.Response[status], &Rule{To: l.path, Value: l.schema.Default})
			case len(l.schema.Default) > 0 && l.needed(returnedHolds):
				unresolved = append(unresolved, "response "+status+" "+l.path+defaultBeneath(l.guard))
			case l.needed(returnedHolds):
				unresolved = append(unresolved, "response "+status+" "+l.path+" is promised by the older contract and the new contract does not return it")
			}
		}
		if older.Paginated && newer.Paginated {
			m.Response[status] = append(m.Response[status], &Rule{To: "nextCursor", From: "response.nextCursor"})
		}
	}
	for _, status := range keys(newer.Responses, nil) {
		if older.Responses[status] == nil && len(newer.Responses) != len(older.Responses) {
			unresolved = append(unresolved, "response "+status+" of the new contract is not one the older contract declares")
		}
	}
	slices.Sort(unresolved)
	return m, slices.Compact(unresolved)
}

// WorkingModels returns every model the working copies of the operations
// carry, by name: an operation's draft where it has one, else its latest live
// shape. Where copies of a name differ, the copy of the operation that sorts
// first is returned.
func (d *Document) WorkingModels() map[string]*Schema {
	out := map[string]*Schema{}
	for _, id := range d.OperationIDs() {
		working := d.Operations[id].Working()
		if working == nil {
			continue
		}
		for name, model := range working.Models {
			if out[name] == nil {
				out[name] = model
			}
		}
	}
	return out
}
