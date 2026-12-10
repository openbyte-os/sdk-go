package openapi

import (
	"encoding/json"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"
)

// checkValues checks a scalar schema's default and const each meet the
// schema: its type, enum, bounds, length, pattern and multipleOf.
func (c *checker) checkValues(at, typ string, m map[string]any) {
	for _, key := range []string{"default", "const"} {
		if value, ok := m[key]; ok {
			c.checkValue(at+"/"+key, typ, value, m)
		}
	}
	def, hasDefault := m["default"]
	if constant, hasConst := m["const"]; hasDefault && hasConst && !reflect.DeepEqual(def, constant) {
		c.fail(at+"/default", "is not the const")
	}
}

func (c *checker) checkValue(at, typ string, value any, m map[string]any) {
	switch {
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
	}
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
	if enum, isEnum := m["enum"].([]any); isEnum && !slices.Contains(enum, value) {
		c.fail(at, "%q is not one of the enum's values", shown(text))
	}
	if format, _ := m["format"].(string); format == "time" && !isTime(text) {
		c.fail(at, "is not a time, as RFC 3339 writes one: 15:04:05Z")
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
	if enum, isEnum := m["enum"].([]any); isEnum && !slices.Contains(enum, value) {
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

// isTime reports whether text is an RFC 3339 full-time, such as
// 15:04:05.5+01:00.
func isTime(text string) bool { return fullTime.MatchString(text) }
