package apidef

import (
	"maps"
	"slices"
	"strconv"
)

// EnumMap translates one enum's values between the public API and the app.
// Several values may share one translation in either direction, so values
// can be merged as the app or the public API changes.
//
// It is part of the transformer, not the contract: it can change at any time.
// ApplyEnums writes it into the rules of every transformer that carries the
// enum.
type EnumMap struct {
	// In gives the app value a public value is sent as. A public value it
	// does not list is sent unchanged.
	In map[string]string `json:"in,omitempty"`
	// Out gives the public value an app value is read as. An app value it
	// does not list is read as Otherwise, or unchanged when Otherwise is empty
	// and Out lists nothing.
	Out map[string]string `json:"out,omitempty"`
	// Otherwise is the public value for an app value Out does not list. With
	// Out set and Otherwise empty, an unlisted app value fails the call.
	Otherwise string `json:"otherwise,omitempty"`
}

// EnumLeaf is one enum value a contract carries, at a mapping path.
type EnumLeaf struct {
	// Key names the enum in Document.Enums: a shared model's name, or
	// InlineEnumKey for an enum declared on the field itself.
	Key    string
	Shared bool
	// Status is the response the value is in; empty for a request value.
	Status string
	Path   string
	Schema *Schema // the enum itself, with its values
}

// InlineEnumKey names an enum declared on one field: the operation, the
// response status for a response field, and the field's mapping path.
func InlineEnumKey(operation, status, path string) string {
	if status == "" {
		return operation + " " + path
	}
	return operation + " " + status + " " + path
}

// EnumLeaves lists every enum value the revision's request and successful
// responses carry. Paths are written as mapping rules write them: query.name,
// body.items[].status.
func (r *Revision) EnumLeaves(operation string) []EnumLeaf {
	var out []EnumLeaf
	add := func(status, path string, s *Schema, models map[string]*Schema) {
		for _, leaf := range enumLeaves(path, s, "", models, 0) {
			leaf.Status = status
			if leaf.Key == "" {
				leaf.Key = InlineEnumKey(operation, status, leaf.Path)
			}
			out = append(out, leaf)
		}
	}
	for _, p := range r.Params {
		add("", p.In+"."+p.Name, &p.Schema, r.Models)
	}
	if r.Body != nil {
		add("", "body", &r.Body.Schema, r.Models)
	}
	for _, status := range slices.Sorted(maps.Keys(r.Responses)) {
		code, _ := strconv.Atoi(status)
		if response := r.Responses[status]; code >= 200 && code < 300 && response.Schema != nil {
			add(status, "body", response.Schema, r.Models)
		}
	}
	return out
}

// enumLeaves follows objects and arrays under path to the enums they hold.
// shared is the model a ref on the way named, when it leads to the enum.
func enumLeaves(path string, s *Schema, shared string, models map[string]*Schema, depth int) []EnumLeaf {
	if s == nil || depth > 16 {
		return nil
	}
	if s.Type == TypeRef {
		resolved := resolve(s, models)
		if resolved != nil && resolved.Type == TypeEnum {
			return []EnumLeaf{{Key: s.Ref, Shared: true, Path: path, Schema: resolved}}
		}
		return enumLeaves(path, resolved, "", models, depth+1)
	}
	switch {
	case s.Type == TypeEnum:
		return []EnumLeaf{{Key: shared, Shared: shared != "", Path: path, Schema: s}}
	case s.Type == TypeObject:
		var out []EnumLeaf
		for _, f := range s.Fields {
			out = append(out, enumLeaves(path+"."+f.Name, &f.Schema, "", models, depth+1)...)
		}
		return out
	case s.Type == TypeArray:
		return enumLeaves(path+"[]", s.Items, "", models, depth+1)
	}
	return nil
}

// ApplyEnums writes each translation in Enums into the rules of every
// transformer that carries the enum: the rules that send a public request
// value to the app, and those that read a public response field from it. The
// translation becomes the first step of each, replacing any enum step it had.
// Transformers served by a WASM file or by converting to a later contract are
// left alone, as are enums Enums does not name.
func (d *Document) ApplyEnums() {
	if len(d.Enums) == 0 {
		return
	}
	for _, id := range d.OperationIDs() {
		op := d.Operations[id]
		for _, rev := range append(slices.Clone(op.Revisions), op.Draft) {
			if rev == nil || rev.Removed || rev.Mapping == nil || rev.Mapping.Wasm != "" || rev.Mapping.ConvertTo != "" {
				continue
			}
			for _, leaf := range rev.EnumLeaves(id) {
				translation := d.Enums[leaf.Key]
				if translation == nil {
					continue
				}
				if leaf.Status == "" {
					step := translation.request(leaf.Schema)
					for _, call := range rev.Mapping.Calls {
						for _, rule := range call.Send {
							if rule.From == leaf.Path && len(rule.Value) == 0 {
								rule.setEnum(step)
							}
						}
					}
					continue
				}
				step := translation.response()
				for _, rule := range rev.Mapping.Response[leaf.Status] {
					if rule.To == leaf.Path && rule.From != "" {
						rule.setEnum(step)
					}
				}
			}
		}
	}
}

// request is the step that sends each public value as its app value, or nil
// when every value is sent unchanged.
func (m *EnumMap) request(enum *Schema) *Step {
	pairs, changes := map[string]string{}, false
	for _, value := range enum.Enum {
		pairs[value.Value] = value.Value
		if to := m.In[value.Value]; to != "" {
			pairs[value.Value] = to
			changes = changes || to != value.Value
		}
	}
	if !changes {
		return nil
	}
	return &Step{Op: "enum", Map: pairs}
}

// response is the step that reads each app value as its public value, or nil
// when app values are read unchanged.
func (m *EnumMap) response() *Step {
	if len(m.Out) == 0 && m.Otherwise == "" {
		return nil
	}
	return &Step{Op: "enum", Arg: m.Otherwise, Map: maps.Clone(m.Out)}
}

// setEnum makes step the rule's value translation: its first enum step, or
// none when step is nil.
func (r *Rule) setEnum(step *Step) {
	r.Enum, r.Fallback = nil, nil
	at := slices.IndexFunc(r.Steps, func(s *Step) bool { return s.Op == "enum" })
	switch {
	case step == nil && at >= 0:
		r.Steps = slices.Delete(slices.Clone(r.Steps), at, at+1)
	case step == nil:
	case at >= 0:
		r.Steps = slices.Clone(r.Steps)
		r.Steps[at] = step
	default:
		r.Steps = append([]*Step{step}, r.Steps...)
	}
	if len(r.Steps) == 0 {
		r.Steps = nil
	}
}
