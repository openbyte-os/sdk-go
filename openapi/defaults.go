package openapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/openbyte-os/sdk-go/apidef"
)

// checkValues checks a schema's default, const and example each meet it.
func (c *checker) checkValues(at string, m map[string]any) {
	for _, key := range []string{"default", "const"} {
		if value, ok := m[key]; ok {
			c.meets(at+"/"+key, value, m)
		}
	}
	examples, _ := m["examples"].([]any)
	for i, example := range examples {
		c.meets(fmt.Sprintf("%s/examples/%d", at, i), example, m)
	}
	def, hasDefault := m["default"]
	if constant, hasConst := m["const"]; hasDefault && hasConst && !reflect.DeepEqual(def, constant) {
		c.fail(at+"/default", "is not the const")
	}
}

// meets checks a value meets a schema: its model, when it is a $ref, and the
// variant its discriminator names, when it is a oneOf.
func (c *checker) meets(at string, value, schema any) {
	c.valueDepth++
	defer func() { c.valueDepth-- }()
	if c.valueDepth > maxDepth {
		c.fail(at, "a value nests more than %d deep", maxDepth)
		return
	}
	m := c.resolved(schema)
	if m == nil {
		c.fail(at, "its schema's $refs reach no model")
		return
	}
	if _, isOneOf := m["oneOf"]; isOneOf {
		c.variantValue(at, value, m)
		return
	}
	switch typ := typeName(m); {
	case value == nil:
		if !nullable(m) {
			c.fail(at, "is null, and the schema is not nullable")
		}
	case typ == "string":
		c.stringValue(at, value, m)
	case typ == "integer" || typ == "number":
		c.numberValue(at, typ, value, m)
	case typ == "boolean":
		if _, ok := value.(bool); !ok {
			c.fail(at, "is not true or false")
		}
	case typ == "array":
		c.arrayValue(at, value, m)
	case typ == "object":
		c.objectValue(at, value, m)
	}
}

// resolved is a schema, its $refs followed, or nil when one names no model.
func (c *checker) resolved(v any) map[string]any {
	for range maxDepth {
		m, _ := v.(map[string]any)
		ref, isRef := m["$ref"].(string)
		if !isRef {
			return m
		}
		v = c.models[strings.TrimPrefix(ref, componentSchemas)]
	}
	return nil
}

// variantValue checks a value meets the object model its discriminator
// names among a oneOf's.
func (c *checker) variantValue(at string, value any, m map[string]any) {
	object, isObject := value.(map[string]any)
	if !isObject {
		c.fail(at, "is not an object")
		return
	}
	d, _ := m["discriminator"].(map[string]any)
	property, _ := d["propertyName"].(string)
	mapping, _ := d["mapping"].(map[string]any)
	kind, isText := object[property].(string)
	if !isText {
		c.fail(at, "lacks its discriminator %s", shown(property))
		return
	}
	ref, _ := mapping[kind].(string)
	variant := c.resolved(c.models[strings.TrimPrefix(ref, componentSchemas)])
	if _, isOneOf := variant["oneOf"]; variant == nil || isOneOf {
		c.fail(at, "names no variant of the oneOf by its %s", shown(property))
		return
	}
	c.objectValue(at, object, variant)
}

func (c *checker) arrayValue(at string, value any, m map[string]any) {
	items, ok := value.([]any)
	if !ok {
		c.fail(at, "is not a list")
		return
	}
	if !c.spendItems(at, len(items)) {
		return
	}
	c.countWithin(at, len(items), m, "items", "minItems", "maxItems")
	if unique, _ := m["uniqueItems"].(bool); unique && !distinct(items) {
		c.fail(at, "holds an item twice, and its items are unique")
	}
	for i, item := range items {
		c.meets(fmt.Sprintf("%s/%d", at, i), item, m["items"])
	}
}

// distinct reports whether no scalar is listed twice.
func distinct(items []any) bool {
	seen := make(map[any]bool, len(items))
	for _, item := range items {
		if !keyable(item) {
			continue
		}
		if seen[item] {
			return false
		}
		seen[item] = true
	}
	return true
}

// keyable reports whether v is a scalar a map can be keyed by.
func keyable(v any) bool {
	switch v.(type) {
	case string, json.Number, bool:
		return true
	}
	return false
}

// objectValue checks a value meets a map's entry schema and bounds, or an
// object's fields: those it requires, and no others.
func (c *checker) objectValue(at string, value any, m map[string]any) {
	fields, ok := value.(map[string]any)
	if !ok {
		c.fail(at, "is not an object")
		return
	}
	if !c.spendItems(at, len(fields)) {
		return
	}
	if entry, isMap := m["additionalProperties"].(map[string]any); isMap {
		c.countWithin(at, len(fields), m, "entries", "minProperties", "maxProperties")
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			c.meets(at+"/"+escapePointer(key), fields[key], entry)
		}
		return
	}
	properties, _ := m["properties"].(map[string]any)
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if field, declared := properties[key]; declared {
			c.meets(at+"/"+escapePointer(key), fields[key], field)
		} else {
			c.fail(at, "%s is not a field of the object", shown(key))
		}
	}
	c.requiredFields(at, fields, m)
}

// requiredFields checks an object value holds each field its schema
// requires, reporting the first it lacks.
func (c *checker) requiredFields(at string, fields, m map[string]any) {
	required, _ := m["required"].([]any)
	for i, item := range required {
		// Past len(fields) names, all held, one must repeat, which
		// objectSchema refuses; stopping keeps this linear in the value.
		if i > len(fields) {
			return
		}
		name, _ := item.(string)
		if _, ok := fields[name]; !ok {
			c.fail(at, "lacks the required field %s", shown(name))
			return
		}
	}
}

// countWithin checks a count of a value's items or entries is within its
// schema's bounds on them.
func (c *checker) countWithin(at string, count int, m map[string]any, what, minKey, maxKey string) {
	if low := numberOf(m[minKey]); low != nil && float64(count) < *low {
		c.fail(at, "holds fewer %s than its %s", what, minKey)
	}
	if high := numberOf(m[maxKey]); high != nil && float64(count) > *high {
		c.fail(at, "holds more %s than its %s", what, maxKey)
	}
}

// setOf is a list's scalars as a set, made once for each list, so an enum
// checks each value in one step.
func (c *checker) setOf(list []any) map[any]bool {
	if len(list) == 0 {
		return nil
	}
	if set, ok := c.sets[&list[0]]; ok {
		return set
	}
	set := make(map[any]bool, len(list))
	for _, item := range list {
		if keyable(item) {
			set[item] = true
		}
	}
	c.sets[&list[0]] = set
	return set
}

// nullable reports whether a schema's type names null too.
func nullable(m map[string]any) bool {
	types, _ := m["type"].([]any)
	return slices.Contains(types, any("null"))
}

func (c *checker) stringValue(at string, value any, m map[string]any) {
	text, ok := value.(string)
	if !ok {
		c.fail(at, "is not a string")
		return
	}
	if enum, isEnum := m["enum"].([]any); isEnum && !c.setOf(enum)[value] {
		c.fail(at, "%q is not one of the enum's values", shown(text))
	}
	if format, _ := m["format"].(string); format != "" && !formatted(format, text) {
		c.fail(at, "is not of the format %s", format)
	}
	length := float64(utf8.RuneCountInString(text))
	if low := numberOf(m["minLength"]); low != nil && length < *low {
		c.fail(at, "is shorter than minLength")
	}
	if high := numberOf(m["maxLength"]); high != nil && length > *high {
		c.fail(at, "is longer than maxLength")
	}
	if source, isText := m["pattern"].(string); isText {
		if p := c.readPattern(at, source); p.re != nil && !c.matches(at, p, text) {
			c.fail(at, "does not match the pattern")
		}
	}
}

func (c *checker) numberValue(at, typ string, value any, m map[string]any) {
	number, ok := value.(json.Number)
	if !ok {
		c.fail(at, "is not a number")
		return
	}
	exact, ok := new(big.Rat).SetString(string(number))
	if !ok {
		c.fail(at, "is not a number")
		return
	}
	if enum, isEnum := m["enum"].([]any); isEnum && !c.setOf(enum)[value] {
		c.fail(at, "%s is not one of the enum's values", number)
	}
	format, _ := m["format"].(string)
	c.withinFormat(at, format, number)
	if typ == "integer" && !exact.IsInt() {
		c.fail(at, "is not a whole number")
	}
	f, _ := exact.Float64()
	for _, bound := range []struct {
		key  string
		over func(f, bound float64) bool
	}{
		{"minimum", func(f, b float64) bool { return f < b }},
		{"maximum", func(f, b float64) bool { return f > b }},
		{"exclusiveMinimum", func(f, b float64) bool { return f <= b }},
		{"exclusiveMaximum", func(f, b float64) bool { return f >= b }},
	} {
		if b := numberOf(m[bound.key]); b != nil && bound.over(f, *b) {
			c.fail(at, "is outside its %s", bound.key)
		}
	}
	if divisor, isNumber := m["multipleOf"].(json.Number); isNumber {
		if d, ok := new(big.Rat).SetString(string(divisor)); ok && d.Sign() > 0 && !new(big.Rat).Quo(exact, d).IsInt() {
			c.fail(at, "is not a multiple of %s", divisor)
		}
	}
}

// numberOf is a JSON number as a float, or nil when v is none.
func numberOf(v any) *float64 {
	n, ok := v.(json.Number)
	if !ok {
		return nil
	}
	f, err := n.Float64()
	if err != nil {
		return nil
	}
	return &f
}

type formatRange struct{ min, max *big.Rat }

// formatRanges are the values each sized integer format holds.
var formatRanges = map[string]formatRange{
	"int32": {new(big.Rat).SetInt64(math.MinInt32), new(big.Rat).SetInt64(math.MaxInt32)},
	"int64": {new(big.Rat).SetInt64(math.MinInt64), new(big.Rat).SetInt64(math.MaxInt64)},
}

// withinFormat checks a number is within its format's range, if it has one:
// a float is one that rounds to a float32 short of infinity.
func (c *checker) withinFormat(at, format string, number json.Number) {
	if format == "float" {
		if f, _ := strconv.ParseFloat(string(number), 32); math.IsInf(f, 0) {
			c.fail(at, "is outside float")
		}
		return
	}
	within, sized := formatRanges[format]
	if !sized {
		return
	}
	exact, ok := new(big.Rat).SetString(string(number))
	if ok && (exact.Cmp(within.min) < 0 || exact.Cmp(within.max) > 0) {
		c.fail(at, "is outside %s", format)
	}
}

// fullTime is RFC 3339's full-time: hours 00-23, a leap second at :60, and
// an offset of Z or hours 00-23 and minutes.
var fullTime = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]:([0-5][0-9]|60)(\.[0-9]+)?([Zz]|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

// formatted reports whether text has one of the profile's string formats,
// as the gateway holds a value to it.
func formatted(format, text string) bool {
	switch format {
	case "id":
		return apidef.IsID(text)
	case "date-time":
		return apidef.IsTimestamp(text)
	case "date":
		return apidef.Date(text).Valid()
	case "time":
		return isTime(text)
	case "currency":
		return apidef.CurrencyCode.MatchString(text)
	case "country":
		return apidef.CountryCode.MatchString(text)
	case "language":
		return apidef.LanguageTag.MatchString(text)
	}
	return apidef.Formatted(format, text)
}

// isTime reports whether text is an RFC 3339 full-time, such as
// 15:04:05.5+01:00.
func isTime(text string) bool { return fullTime.MatchString(text) }
