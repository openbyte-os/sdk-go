package apidef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// decodeJSON reads one JSON value, keeping numbers exactly as written.
func decodeJSON(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("one JSON value expected")
	}
	return v, nil
}

// absent is the value of a path that leads nowhere.
type absentValue struct{}

var absent = absentValue{}

// fan holds one value per element a path iterated over with [] or {}.
type fan []any

// step is one dotted segment of a field path. each is '[' when the segment
// ends in [] and '{' when it ends in {}.
type step struct {
	name string
	each byte
}

// parsePath splits a field path such as body.products[].id into steps. The
// first step names the root.
func parsePath(path string) ([]step, error) {
	if path == "" {
		return nil, errors.New("empty path")
	}
	var steps []step
	for _, segment := range strings.Split(path, ".") {
		s := step{name: segment}
		switch {
		case strings.HasSuffix(segment, "[]"):
			s.name, s.each = strings.TrimSuffix(segment, "[]"), '['
		case strings.HasSuffix(segment, "{}"):
			s.name, s.each = strings.TrimSuffix(segment, "{}"), '{'
		}
		if s.name == "" || strings.ContainsAny(s.name, "[]{}") {
			return nil, fmt.Errorf("%q is not a field path", path)
		}
		steps = append(steps, s)
	}
	return steps, nil
}

// lookup reads path from roots. Header names match in any case. A path that
// iterates returns a fan, with one entry per element.
func lookup(roots map[string]any, path string) (any, error) {
	steps, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	for i := 1; i < len(steps) && i <= 2; i++ {
		if steps[i-1].name == "header" && steps[i-1].each == 0 {
			steps[i].name = strings.ToLower(steps[i].name)
		}
	}
	root, ok := roots[steps[0].name]
	if !ok {
		return absent, nil
	}
	return descend(root, steps[0].each, steps[1:]), nil
}

func descend(v any, each byte, rest []step) any {
	switch each {
	case '[':
		list, ok := v.([]any)
		if !ok {
			return absent
		}
		out := make(fan, len(list))
		for i, item := range list {
			out[i] = follow(item, rest)
		}
		return out
	case '{':
		entries, ok := v.(map[string]any)
		if !ok {
			return absent
		}
		out := make(fan, 0, len(entries))
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			out = append(out, follow(map[string]any{"key": key, "value": entries[key]}, rest))
		}
		return out
	}
	return follow(v, rest)
}

func follow(v any, rest []step) any {
	if len(rest) == 0 {
		return v
	}
	object, ok := v.(map[string]any)
	if !ok {
		return absent
	}
	next, ok := object[rest[0].name]
	if !ok {
		return absent
	}
	return descend(next, rest[0].each, rest[1:])
}

// store writes value at path inside roots. allowed lists the roots a rule may
// write. A fan written to a [] step fills one element per entry; any other
// value written to a [] step goes to every element already there.
func store(roots map[string]any, allowed []string, path string, value any) error {
	steps, err := parsePath(path)
	if err != nil {
		return err
	}
	if !slices.Contains(allowed, steps[0].name) {
		return fmt.Errorf("%s: writes go to %s", path, strings.Join(allowed, ", "))
	}
	if steps[0].name == "header" && len(steps) > 1 {
		steps[1].name = strings.ToLower(steps[1].name)
	}
	next, err := put(roots[steps[0].name], steps[0].each, steps[1:], value)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	roots[steps[0].name] = next
	return nil
}

func put(current any, each byte, rest []step, value any) (any, error) {
	switch each {
	case '{':
		return nil, errors.New("a destination iterates arrays with [], not maps")
	case '[':
		list, ok := current.([]any)
		if current != nil && !ok {
			return nil, errors.New("an earlier rule wrote a value that is not an array")
		}
		items, spread := value.(fan)
		if !spread {
			for i := range list {
				next, err := putRest(list[i], rest, value)
				if err != nil {
					return nil, err
				}
				list[i] = next
			}
			return list, nil
		}
		for len(list) < len(items) {
			list = append(list, nil)
		}
		for i, item := range items {
			if item == absent {
				if list[i] == nil && len(rest) > 0 {
					list[i] = map[string]any{}
				}
				continue
			}
			next, err := putRest(list[i], rest, item)
			if err != nil {
				return nil, err
			}
			list[i] = next
		}
		if list == nil {
			list = []any{}
		}
		return list, nil
	}
	return putRest(current, rest, value)
}

func putRest(current any, rest []step, value any) (any, error) {
	if len(rest) == 0 {
		return plain(value), nil
	}
	object, ok := current.(map[string]any)
	if current == nil {
		object = map[string]any{}
	} else if !ok {
		return nil, errors.New("an earlier rule wrote a value that is not an object")
	}
	next, err := put(object[rest[0].name], rest[0].each, rest[1:], value)
	if err != nil {
		return nil, err
	}
	object[rest[0].name] = next
	return object, nil
}

// plain turns a fan into the array of the values it holds.
func plain(v any) any {
	items, ok := v.(fan)
	if !ok {
		return v
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		if item != absent {
			out = append(out, plain(item))
		}
	}
	return out
}

// leaves applies change to v, or to every entry when v is a fan.
func leaves(v any, change func(any) (any, error)) (any, error) {
	items, ok := v.(fan)
	if !ok {
		return change(v)
	}
	out := make(fan, len(items))
	for i, item := range items {
		next, err := leaves(item, change)
		if err != nil {
			return nil, err
		}
		out[i] = next
	}
	return out, nil
}

// text is the string form of a scalar, as it appears in a query string, a
// header or an enum translation key.
func text(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

// translate applies a rule's enum table to one value. An array is translated
// value by value.
func (r *Rule) translate(v any) (any, error) {
	if v == absent || v == nil {
		return v, nil
	}
	if list, ok := v.([]any); ok {
		out := make([]any, len(list))
		for i, item := range list {
			next, err := r.translate(item)
			if err != nil {
				return nil, err
			}
			out[i] = next
		}
		return out, nil
	}
	key, ok := text(v)
	if !ok {
		return nil, errors.New("only text, numbers and booleans can be translated")
	}
	if to, listed := r.Enum[key]; listed {
		return to, nil
	}
	if r.Fallback != nil {
		return *r.Fallback, nil
	}
	return nil, fmt.Errorf("value %q has no translation", key)
}

// Conversions are the names a Rule's Convert accepts.
var Conversions = []string{
	"string:integer", "string:number", "string:boolean",
	"integer:string", "number:string", "boolean:string",
	"epochSeconds:timestamp", "epochMillis:timestamp", "timestamp:epochSeconds", "timestamp:epochMillis",
	"timestamp:date",
	"csv:array", "array:csv",
	"json:value", "value:json",
}

// convert applies the named conversion to one value.
func convert(name string, v any) (any, error) {
	if v == absent || v == nil {
		return v, nil
	}
	fail := func() (any, error) { return nil, fmt.Errorf("%s cannot convert %v", name, v) }
	s, isText := text(v)
	switch name {
	case "string:integer":
		if _, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); !isText || err != nil {
			return fail()
		}
		return json.Number(strings.TrimSpace(s)), nil
	case "string:number":
		if _, err := strconv.ParseFloat(strings.TrimSpace(s), 64); !isText || err != nil {
			return fail()
		}
		return json.Number(strings.TrimSpace(s)), nil
	case "string:boolean":
		b, err := strconv.ParseBool(strings.TrimSpace(s))
		if !isText || err != nil {
			return fail()
		}
		return b, nil
	case "integer:string", "number:string", "boolean:string":
		if !isText {
			return fail()
		}
		return s, nil
	case "epochSeconds:timestamp", "epochMillis:timestamp":
		n, err := strconv.ParseInt(s, 10, 64)
		if !isText || err != nil {
			return fail()
		}
		at := time.Unix(n, 0)
		if name == "epochMillis:timestamp" {
			at = time.UnixMilli(n)
		}
		return at.UTC().Format(time.RFC3339Nano), nil
	case "timestamp:epochSeconds", "timestamp:epochMillis", "timestamp:date":
		at, err := time.Parse(time.RFC3339Nano, s)
		if !isText || err != nil {
			return fail()
		}
		switch name {
		case "timestamp:epochSeconds":
			return json.Number(strconv.FormatInt(at.Unix(), 10)), nil
		case "timestamp:epochMillis":
			return json.Number(strconv.FormatInt(at.UnixMilli(), 10)), nil
		}
		return at.UTC().Format(time.DateOnly), nil
	case "csv:array":
		if !isText {
			return fail()
		}
		out := []any{}
		for _, part := range strings.Split(s, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out, nil
	case "array:csv":
		list, ok := v.([]any)
		if !ok {
			return fail()
		}
		parts := make([]string, len(list))
		for i, item := range list {
			part, ok := text(item)
			if !ok {
				return fail()
			}
			parts[i] = part
		}
		return strings.Join(parts, ","), nil
	case "json:value":
		if _, ok := v.(string); !ok {
			return fail()
		}
		out, err := decodeJSON([]byte(s))
		if err != nil {
			return fail()
		}
		return out, nil
	case "value:json":
		raw, err := json.Marshal(v)
		if err != nil {
			return fail()
		}
		return string(raw), nil
	}
	return nil, fmt.Errorf("unknown conversion %q", name)
}

// equalJSON reports whether two decoded JSON values are the same.
func equalJSON(a, b any) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	return err == nil && bytes.Equal(left, right)
}
