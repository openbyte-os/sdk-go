package apidef

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// FormatOp runs formatting steps on the value at Path, in place.
type FormatOp struct {
	Path  string      `json:"path"`
	Steps FormatSteps `json:"steps"`
}

// FormatSteps are written as a list of step names, or of steps with their
// settings: [trim, {op: prefix, arg: "x-"}].
type FormatSteps []*Step

func (s *FormatSteps) UnmarshalJSON(raw []byte) error {
	var items []json.RawMessage
	if err := strictJSON(raw, &items); err != nil {
		return err
	}
	out := make(FormatSteps, len(items))
	for i, item := range items {
		out[i] = &Step{}
		if trimmed := bytes.TrimSpace(item); len(trimmed) > 0 && trimmed[0] == '"' {
			if err := json.Unmarshal(item, &out[i].Op); err != nil {
				return err
			}
			continue
		}
		if err := strictJSON(item, out[i]); err != nil {
			return err
		}
	}
	*s = out
	return nil
}

// ConvertOp changes the type of the value at Path with a named conversion,
// As, or maps its values with Enum, writing Fallback for a value Enum does
// not list.
type ConvertOp struct {
	Path     string            `json:"path"`
	As       string            `json:"as,omitempty"`
	Enum     map[string]string `json:"enum,omitempty"`
	Fallback *string           `json:"fallback,omitempty"`
}

// FlagsOp turns the list of labels at From into one boolean per label: each
// path of To, keyed by its label, is true when the list holds the label.
type FlagsOp struct {
	From string            `json:"from"`
	To   map[string]string `json:"to"`
}

// LabelsOp is the reverse of FlagsOp: each path of From that is true adds its
// label to the list written at To, in label order.
type LabelsOp struct {
	To   string            `json:"to"`
	From map[string]string `json:"from"`
}

// Limits on what the value ops carry, so a served step stays small.
const (
	maxFormatSteps = 16
	maxOpEntries   = 64
	maxEnumEntries = 256
	maxOpText      = 256
)

// formatSteps are the steps format runs, by what they read.
var (
	textSteps    = []string{"trim", "lower", "upper", "collapse", "digits", "prefix", "suffix", "replace", "truncate", "date"}
	numberSteps  = []string{"multiply", "divide", "round"}
	textTypes    = []string{TypeString, TypeID, TypeEnum, TypeTimestamp, TypeDate, TypeCurrency, TypeCountry, TypeLanguage, TypeDuration}
	numericTypes = []string{TypeInteger, TypeNumber}
)

// valueOpProblems describes what is wrong with a format, convert, flags or
// labels op without the shapes it reads and writes.
func (op *Op) valueOpProblems() []string {
	var out []string
	long := func(texts ...string) bool {
		return slices.ContainsFunc(texts, func(t string) bool { return len(t) > maxOpText })
	}
	switch {
	case op.Format != nil:
		if n := len(op.Format.Steps); n == 0 || n > maxFormatSteps {
			out = append(out, fmt.Sprintf("format runs 1 to %d steps", maxFormatSteps))
		}
		for i, step := range op.Format.Steps {
			if step == nil || !slices.Contains(textSteps, step.Op) && !slices.Contains(numberSteps, step.Op) {
				out = append(out, fmt.Sprintf("format step %d: one of %s", i+1, strings.Join(slices.Concat(textSteps, numberSteps), ", ")))
				continue
			}
			if len(step.Map) > maxOpEntries || long(step.Arg) || long(slices.Collect(maps.Keys(step.Map))...) || long(slices.Collect(maps.Values(step.Map))...) {
				out = append(out, fmt.Sprintf("format step %d: settings are at most %d entries of %d bytes", i+1, maxOpEntries, maxOpText))
			}
		}
		out = append(out, stepProblems(op.Format.Steps)...)
	case op.Convert != nil:
		c := op.Convert
		switch {
		case (c.As == "") == (len(c.Enum) == 0):
			out = append(out, "convert takes either as or enum")
		case c.As != "" && !slices.Contains(Conversions, c.As):
			out = append(out, "convert as: one of "+strings.Join(Conversions, ", "))
		case c.As != "" && c.Fallback != nil:
			out = append(out, "convert as takes no fallback")
		case len(c.Enum) > maxEnumEntries:
			out = append(out, fmt.Sprintf("convert enum has at most %d entries", maxEnumEntries))
		}
		if long(slices.Collect(maps.Keys(c.Enum))...) || long(slices.Collect(maps.Values(c.Enum))...) || c.Fallback != nil && long(*c.Fallback) {
			out = append(out, fmt.Sprintf("convert enum values are at most %d bytes", maxOpText))
		}
	case op.Flags != nil:
		out = append(out, labelMapProblems("flags to", op.Flags.To, true)...)
	case op.Labels != nil:
		out = append(out, labelMapProblems("labels from", op.Labels.From, false)...)
	}
	return out
}

// labelMapProblems checks a flags or labels map: labels keyed to paths, or
// paths keyed to labels.
func labelMapProblems(where string, m map[string]string, labelKeys bool) []string {
	if len(m) == 0 || len(m) > maxOpEntries {
		return []string{fmt.Sprintf("%s holds 1 to %d entries", where, maxOpEntries)}
	}
	var out []string
	labels := m
	if !labelKeys {
		labels = map[string]string{}
		for path, label := range m {
			labels[label] = path
		}
	}
	for label := range labels {
		if label == "" || len(label) > maxOpText {
			out = append(out, fmt.Sprintf("%s: a label is 1 to %d bytes", where, maxOpText))
		}
	}
	return out
}

// valueOpPaths are the paths a format, convert, flags or labels op reads
// and writes.
func (op *Op) valueOpPaths() (reads, writes []string) {
	switch {
	case op.Format != nil:
		return []string{op.Format.Path}, []string{op.Format.Path}
	case op.Convert != nil:
		return []string{op.Convert.Path}, []string{op.Convert.Path}
	case op.Flags != nil:
		return []string{op.Flags.From}, sortedValues(op.Flags.To)
	case op.Labels != nil:
		return slices.Sorted(maps.Keys(op.Labels.From)), []string{op.Labels.To}
	}
	return nil, nil
}

func sortedValues(m map[string]string) []string {
	return slices.Sorted(maps.Values(m))
}

// applyValueOp runs a format, convert, flags or labels op on msg.
func (r *opRun) applyValueOp(op *Op, msg message) error {
	switch {
	case op.Format != nil:
		return r.change(msg, op.Format.Path, func(v any) (any, error) { return runSteps(op.Format.Steps, v) })
	case op.Convert != nil:
		c := op.Convert
		if c.As != "" {
			return r.change(msg, c.Path, func(v any) (any, error) { return convert(c.As, v) })
		}
		rule := &Rule{Enum: c.Enum, Fallback: c.Fallback}
		return r.change(msg, c.Path, rule.translate)
	case op.Flags != nil:
		return r.flags(op.Flags, msg)
	case op.Labels != nil:
		return r.labels(op.Labels, msg)
	}
	return nil
}

// change replaces the value at path with what change makes of it, counted
// against the budget. An absent value stays absent.
func (r *opRun) change(msg message, path string, change func(any) (any, error)) error {
	v, ok := msg.get(path)
	if !ok {
		return nil
	}
	next, err := change(v)
	if err != nil {
		return err
	}
	if err := r.spend(next); err != nil {
		return err
	}
	return msg.set(path, next)
}

func (r *opRun) flags(f *FlagsOp, msg message) error {
	v, ok := msg.get(f.From)
	if !ok {
		return nil
	}
	list, isList := v.([]any)
	if !isList {
		return fmt.Errorf("%s is not a list of labels", f.From)
	}
	held := map[string]bool{}
	for _, item := range list {
		if label, ok := text(item); ok {
			held[label] = true
		}
	}
	for _, label := range slices.Sorted(maps.Keys(f.To)) {
		if err := r.spend(true); err != nil {
			return err
		}
		if err := msg.set(f.To[label], held[label]); err != nil {
			return err
		}
	}
	return nil
}

func (r *opRun) labels(l *LabelsOp, msg message) error {
	var out []any
	found := false
	for _, path := range slices.Sorted(maps.Keys(l.From)) {
		v, ok := msg.get(path)
		if !ok {
			continue
		}
		found = true
		set, isBool := v.(bool)
		if !isBool {
			return fmt.Errorf("%s is not true or false", path)
		}
		if set && !slices.Contains(out, any(l.From[path])) {
			out = append(out, l.From[path])
		}
	}
	if !found {
		return nil
	}
	slices.SortFunc(out, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
	if out == nil {
		out = []any{}
	}
	if err := r.spend(out); err != nil {
		return err
	}
	return msg.set(l.To, out)
}

// afterFormat is the schema of a value of schema s after steps, or a problem
// when a step cannot run on it.
func afterFormat(s *Schema, steps []*Step) (*Schema, string) {
	for _, step := range steps {
		switch {
		case s == nil:
			return nil, ""
		case slices.Contains(textSteps, step.Op):
			if !slices.Contains(textTypes, s.Type) {
				return nil, fmt.Sprintf("format %s needs text, not %s", step.Op, s.Type)
			}
			s = textStepResult(s, step)
		case slices.Contains(numberSteps, step.Op):
			if !slices.Contains(numericTypes, s.Type) {
				return nil, fmt.Sprintf("format %s needs a number, not %s", step.Op, s.Type)
			}
			s = &Schema{Type: numberStepType(s.Type, step)}
		}
	}
	return s, ""
}

// textStepResult is what a text step makes of s: date writes the layout it
// names, and any other step keeps the type, except that an enum's values
// change into plain text.
func textStepResult(s *Schema, step *Step) *Schema {
	if step.Op == "date" {
		_, to, _ := strings.Cut(step.Arg, ">")
		switch to {
		case "date":
			return &Schema{Type: TypeDate}
		case "rfc3339":
			return &Schema{Type: TypeTimestamp}
		}
		return &Schema{Type: TypeString}
	}
	if s.Type == TypeEnum {
		return &Schema{Type: TypeString}
	}
	return &Schema{Type: s.Type}
}

// numberStepType is the type a number step makes: an integer stays one when
// multiplied by a whole number or rounded to no places.
func numberStepType(in string, step *Step) string {
	whole := !strings.ContainsAny(step.Arg, ".eE")
	if _, err := strconv.ParseInt(step.Arg, 10, 64); err != nil {
		whole = false
	}
	switch {
	case step.Op == "round" && step.Arg == "0":
		return TypeInteger
	case in == TypeInteger && step.Op == "multiply" && whole:
		return TypeInteger
	}
	return TypeNumber
}

// conversionTypes are the types each named conversion reads and the schema
// it writes. json:value writes a value of no known type.
var conversionTypes = map[string]struct {
	reads  []string
	writes *Schema
}{
	"string:integer":         {textTypes, &Schema{Type: TypeInteger}},
	"string:number":          {textTypes, &Schema{Type: TypeNumber}},
	"string:boolean":         {textTypes, &Schema{Type: TypeBoolean}},
	"integer:string":         {[]string{TypeInteger}, &Schema{Type: TypeString}},
	"number:string":          {numericTypes, &Schema{Type: TypeString}},
	"boolean:string":         {[]string{TypeBoolean}, &Schema{Type: TypeString}},
	"epochSeconds:timestamp": {[]string{TypeInteger}, &Schema{Type: TypeTimestamp}},
	"epochMillis:timestamp":  {[]string{TypeInteger}, &Schema{Type: TypeTimestamp}},
	"timestamp:epochSeconds": {[]string{TypeTimestamp}, &Schema{Type: TypeInteger}},
	"timestamp:epochMillis":  {[]string{TypeTimestamp}, &Schema{Type: TypeInteger}},
	"timestamp:date":         {[]string{TypeTimestamp}, &Schema{Type: TypeDate}},
	"csv:array":              {textTypes, &Schema{Type: TypeArray, Items: &Schema{Type: TypeString}}},
	"array:csv":              {[]string{TypeArray}, &Schema{Type: TypeString}},
	"json:value":             {textTypes, nil},
	"value:json":             {nil, &Schema{Type: TypeString}},
}

// afterConvert is the schema of a value of schema s after c, or a problem when
// c cannot convert it.
func afterConvert(s *Schema, c *ConvertOp) (*Schema, string) {
	if s == nil {
		return nil, ""
	}
	if c.As != "" {
		types := conversionTypes[c.As]
		if types.reads != nil && !slices.Contains(types.reads, s.Type) {
			return nil, fmt.Sprintf("convert %s cannot read %s", c.As, s.Type)
		}
		return types.writes, ""
	}
	values := slices.Sorted(maps.Values(c.Enum))
	if c.Fallback != nil {
		values = append(values, *c.Fallback)
	}
	mapped := &Schema{Type: TypeEnum}
	for _, v := range slices.Compact(values) {
		mapped.Enum = append(mapped.Enum, &EnumValue{Value: v})
	}
	switch {
	case s.Type == TypeArray && s.Items != nil:
		return &Schema{Type: TypeArray, Items: mapped}, ""
	case slices.Contains(textTypes, s.Type), slices.Contains(numericTypes, s.Type), s.Type == TypeBoolean:
		return mapped, ""
	}
	return nil, fmt.Sprintf("convert enum cannot read %s", s.Type)
}

// labelsSchema is the list labels writes.
func labelsSchema(l *LabelsOp) *Schema {
	items := &Schema{Type: TypeEnum}
	for _, label := range slices.Compact(slices.Sorted(maps.Values(l.From))) {
		items.Enum = append(items.Enum, &EnumValue{Value: label})
	}
	return &Schema{Type: TypeArray, Items: items}
}

// valueOpShapeProblems describes how a format, convert, flags or labels op
// does not fit the shape it reads from or the one it writes to. A value an
// earlier op wrote is not judged by the shape it reads from.
func (op *Op) valueOpShapeProblems(from, to *shape, earlier func(string) bool) []string {
	input := func(path string) *Schema {
		if earlier(path) {
			return nil
		}
		return resolve(from.at(path), from.models)
	}
	is := func(s *Schema, kind string) bool { return s == nil || s.Type == kind }
	var out []string
	switch {
	case op.Format != nil:
		if _, problem := afterFormat(input(op.Format.Path), op.Format.Steps); problem != "" {
			out = append(out, problem)
		}
	case op.Convert != nil:
		if _, problem := afterConvert(input(op.Convert.Path), op.Convert); problem != "" {
			out = append(out, problem)
		}
	case op.Flags != nil:
		if !is(input(op.Flags.From), TypeArray) {
			out = append(out, "flags reads a list of labels at "+op.Flags.From)
		}
		for _, path := range sortedValues(op.Flags.To) {
			if !is(resolve(to.at(path), to.models), TypeBoolean) {
				out = append(out, "flags writes true or false, which "+path+" is not")
			}
		}
	case op.Labels != nil:
		for _, path := range slices.Sorted(maps.Keys(op.Labels.From)) {
			if !is(input(path), TypeBoolean) {
				out = append(out, "labels reads true or false, which "+path+" is not")
			}
		}
		if !is(resolve(to.at(op.Labels.To), to.models), TypeArray) {
			out = append(out, "labels writes a list, which "+op.Labels.To+" is not")
		}
	}
	return out
}
