package openapi

import (
	"encoding/json"
	"math/big"
	"slices"
	"unicode/utf8"
)

// checkDefault checks a scalar schema's default meets the schema: its type,
// enum, bounds, length, pattern and multipleOf.
func (c *checker) checkDefault(at, typ string, m map[string]any) {
	value, ok := m["default"]
	if !ok {
		return
	}
	at += "/default"
	switch {
	case value == nil:
		if !nullable(m) {
			c.fail(at, "is null, and the schema is not nullable")
		}
	case typ == "string":
		c.stringDefault(at, value, m)
	case typ == "integer" || typ == "number":
		c.numberDefault(at, typ, value, m)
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

func (c *checker) stringDefault(at string, value any, m map[string]any) {
	text, ok := value.(string)
	if !ok {
		c.fail(at, "is not a string")
		return
	}
	if enum, isEnum := m["enum"].([]any); isEnum && !slices.Contains(enum, value) {
		c.fail(at, "%q is not one of the enum's values", shown(text))
	}
	length := float64(utf8.RuneCountInString(text))
	if low := numberOf(m["minLength"]); low != nil && length < *low {
		c.fail(at, "is shorter than minLength")
	}
	if high := numberOf(m["maxLength"]); high != nil && length > *high {
		c.fail(at, "is longer than maxLength")
	}
	if source, isText := m["pattern"].(string); isText {
		if p := c.readPattern(at, source); p.re != nil && !p.re.MatchString(text) {
			c.fail(at, "does not match the pattern")
		}
	}
}

func (c *checker) numberDefault(at, typ string, value any, m map[string]any) {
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
