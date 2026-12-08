package apidef

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// keywordProblems lists what is wrong with the keywords s's values are
// declared with: a pattern that is not a regular expression, a keyword its type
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

// keywords compares the keywords a value is declared with but the gateway
// does not enforce, so a change to one changes the documentation only.
func (c *comparer) keywords(path string, a, b *Schema) {
	var changed []string
	if !sameNumber(a.ExclusiveMin, b.ExclusiveMin) {
		changed = append(changed, "exclusiveMin")
	}
	if !sameNumber(a.ExclusiveMax, b.ExclusiveMax) {
		changed = append(changed, "exclusiveMax")
	}
	if !sameNumber(a.MultipleOf, b.MultipleOf) {
		changed = append(changed, "multipleOf")
	}
	if a.Unique != b.Unique {
		changed = append(changed, "unique")
	}
	if len(changed) > 0 {
		c.add(Docs, path, "%s changed", strings.Join(changed, ", "))
	}
}
