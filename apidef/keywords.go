package apidef

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// keywordProblems lists what is wrong with the keywords that constrain s's
// values: a pattern that is not a regular expression, a keyword its type
// cannot take, bounds no value can meet, and a default its own schema
// refuses.
func (c *Contract) keywordProblems(s *Schema) []string {
	var out []string
	fail := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if s.Pattern != "" {
		if _, err := regexp.Compile(s.Pattern); err != nil {
			fail("pattern %q is not a regular expression: %v", s.Pattern, err)
		}
	}
	numeric := s.Type == TypeInteger || s.Type == TypeNumber
	if !numeric && (s.ExclusiveMin != nil || s.ExclusiveMax != nil || s.MultipleOf != nil) {
		fail("exclusiveMin, exclusiveMax and multipleOf bound a number, not a %s", s.Type)
	}
	if s.Min != nil && s.ExclusiveMin != nil || s.Max != nil && s.ExclusiveMax != nil {
		fail("takes min or exclusiveMin, and max or exclusiveMax, not both")
	}
	if low, high, exclusive, both := s.bounds(); both && (low > high || exclusive && low == high) {
		fail("no value is within its bounds")
	}
	if s.MultipleOf != nil && *s.MultipleOf <= 0 {
		fail("multipleOf must be greater than 0")
	}
	if s.Unique && (s.Type != TypeArray || !c.scalar(s.Items)) {
		fail("unique holds an array of scalars to distinct items")
	}
	if len(s.Default) > 0 {
		out = append(out, c.defaultProblems(s)...)
	}
	return out
}

// bounds are s's lower and upper bound, whether either excludes itself, and
// whether s has both.
func (s *Schema) bounds() (low, high float64, exclusive, both bool) {
	lower, upper := s.Min, s.Max
	if s.ExclusiveMin != nil {
		lower, exclusive = s.ExclusiveMin, true
	}
	if s.ExclusiveMax != nil {
		upper, exclusive = s.ExclusiveMax, true
	}
	if lower == nil || upper == nil {
		return 0, 0, exclusive, false
	}
	return *lower, *upper, exclusive, true
}

// scalar reports whether values of s are compared whole: not objects, lists
// or maps.
func (c *Contract) scalar(s *Schema) bool {
	s = resolve(s, c.Models)
	return s != nil && !slices.Contains([]string{TypeObject, TypeArray, TypeMap, TypeOneOf, TypeMoney, TypeMetadata}, s.Type)
}

func (c *Contract) defaultProblems(s *Schema) []string {
	value, err := decodeJSON(s.Default)
	if err != nil {
		return []string{fmt.Sprintf("default %s is not JSON", s.Default)}
	}
	k := &checker{models: c.Models}
	k.value("default", s, value)
	if len(k.problems) > 0 {
		return []string{fmt.Sprintf("default %s does not meet its own schema: %s", s.Default, k.summary())}
	}
	return nil
}

// multipleOf reports whether number is an exact multiple of m.
func multipleOf(number json.Number, m float64) bool {
	value, ok := new(big.Rat).SetString(number.String())
	divisor, okDivisor := new(big.Rat).SetString(strconv.FormatFloat(m, 'g', -1, 64))
	if !ok || !okDivisor || divisor.Sign() == 0 {
		return false
	}
	return value.Quo(value, divisor).IsInt()
}

// itemKey identifies a scalar item, so equal values share a key: numbers by
// value, whatever their spelling.
func itemKey(item any) string {
	if number, ok := item.(json.Number); ok {
		if value, ok := new(big.Rat).SetString(number.String()); ok {
			return "n" + value.RatString()
		}
	}
	raw, _ := json.Marshal(item)
	return "j" + string(raw)
}

// keywords compares the keywords that bound a value. A tighter bound
// refuses what a request sent before, and a looser one lets a response hold
// what a caller has not seen.
func (c *comparer) keywords(path string, a, b *Schema, request bool) {
	tightened, loosened := tighterBound(a.ExclusiveMin, b.ExclusiveMin, 1)
	t, l := tighterBound(a.ExclusiveMax, b.ExclusiveMax, -1)
	tightened, loosened = append(tightened, t...), append(loosened, l...)
	t, l = tighterMultiple(a.MultipleOf, b.MultipleOf)
	tightened, loosened = append(tightened, t...), append(loosened, l...)
	switch {
	case !a.Unique && b.Unique:
		tightened = append(tightened, "unique")
	case a.Unique && !b.Unique:
		loosened = append(loosened, "unique")
	}
	narrow, widen := Breaking, Additive
	if !request {
		narrow, widen = Additive, Breaking
	}
	if len(tightened) > 0 {
		c.add(narrow, path, "%s tightened", strings.Join(tightened, ", "))
	}
	if len(loosened) > 0 {
		c.add(widen, path, "%s loosened", strings.Join(loosened, ", "))
	}
}

// tighterBound compares an exclusive bound, which tightens as it moves in
// direction (1 for a lower bound, -1 for an upper one).
func tighterBound(a, b *float64, direction float64) (tightened, loosened []string) {
	name := "exclusiveMin"
	if direction < 0 {
		name = "exclusiveMax"
	}
	switch {
	case sameNumber(a, b):
	case a == nil:
		return []string{name}, nil
	case b == nil:
		return nil, []string{name}
	case (*b-*a)*direction > 0:
		return []string{name}, nil
	default:
		return nil, []string{name}
	}
	return nil, nil
}

// tighterMultiple compares multipleOf: a multiple of the old one allows
// fewer values, and a divisor of it more. Any other change is both.
func tighterMultiple(a, b *float64) (tightened, loosened []string) {
	const name = "multipleOf"
	switch {
	case sameNumber(a, b):
		return nil, nil
	case a == nil:
		return []string{name}, nil
	case b == nil:
		return nil, []string{name}
	}
	older, newer := json.Number(strconv.FormatFloat(*a, 'g', -1, 64)), json.Number(strconv.FormatFloat(*b, 'g', -1, 64))
	switch {
	case multipleOf(newer, *a):
		return []string{name}, nil
	case multipleOf(older, *b):
		return nil, []string{name}
	}
	return []string{name}, []string{name}
}
