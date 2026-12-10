package openapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

const (
	componentSchemasAt   = "#/components/schemas"
	componentSchemas     = componentSchemasAt + "/"
	componentResponsesAt = "#/components/responses"
	componentResponses   = componentResponsesAt + "/"
)

// formats are the string formats of the profile.
var formats = []string{
	"id", "date-time", "date", "time", "currency", "country", "language",
	"email", "uuid", "uri", "hostname", "ip", "phone", "slug", "alphanumeric", "numeric", "plain",
}

// numberFormats are the formats of each number type.
var numberFormats = map[string][]string{"integer": {"int32", "int64"}, "number": {"float", "double"}}

// checker checks a served document's values against the profile.
type checker struct {
	models, shared map[string]any
	errs           problems
	// expanding are the variants being checked in place, which a variant
	// within them may not name again.
	expanding map[string]bool
	// variants are the models used as a oneOf's variant, which the platform
	// writes in place.
	variants map[string]bool
	// values counts the values the document holds once its variants and
	// shared responses are written out, each use in full, up to maxValues.
	values int
	// costs are each model's and shared response's valueCost, by $ref.
	costs map[string]int
	// depth is how deep the schema being checked nests.
	depth int
	// owner is the model being checked, or "" for the operations; uses are
	// the models each owner names, with where it first does.
	owner string
	uses  map[string]map[string]string
	// patterns are the patterns already read.
	patterns map[string]*pattern
	// usedShared are the shared responses an operation uses, and usedTags
	// the tags one names.
	usedShared, usedTags map[string]bool
}

// maxDepth bounds how deep a schema nests, variants included, far past any
// an API declares.
const maxDepth = 64

// stringBytes is the length of string that costs as much as a value.
const stringBytes = 64

// maxValues bounds the values a document is written out to, as valueCost
// counts them. A document costs its own values once; only a variant or
// shared response used again costs more, so a document built to multiply
// its work is refused.
const maxValues = 250000

// overBudget reports whether the budget is spent, so no more of the
// document is walked or counted.
func (c *checker) overBudget() bool { return c.values > maxValues }

// costOf is the valueCost of the model or shared response ref names.
func (c *checker) costOf(ref string, v any) int {
	cost, ok := c.costs[ref]
	if !ok {
		cost = valueCost(v)
		c.costs[ref] = cost
	}
	return cost
}

// spend counts n more values, and reports whether the document is still
// within maxValues; past it, it fails once.
func (c *checker) spend(at string, n int) bool {
	over := c.overBudget()
	c.values += n
	if c.overBudget() && !over {
		c.fail(at, "the definition is too large: more than %d values once its variants and shared responses are written out", maxValues)
	}
	return !c.overBudget()
}

// spendOn spends what one more use of the model or shared response ref
// names costs.
func (c *checker) spendOn(at, ref string, v any) bool {
	return !c.overBudget() && c.spend(at, c.costOf(ref, v))
}

// valueCost is what v costs the budget: one for each value it holds, and one
// for each stringBytes of each string, keys included, as a long string is
// copied or scanned on each use. It stops counting once past maxValues.
func valueCost(v any) int {
	cost := 0
	var walk func(v any)
	walk = func(v any) {
		if cost > maxValues {
			return
		}
		cost++
		switch t := v.(type) {
		case string:
			cost += len(t) / stringBytes
		case map[string]any:
			for k, item := range t {
				cost += len(k) / stringBytes
				walk(item)
			}
		case []any:
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(v)
	return cost
}

// spendItems charges n items whose locations each copy at, as a long
// location costs as a long string does.
func (c *checker) spendItems(at string, n int) bool {
	return c.spend(at, n*(len(at)/stringBytes))
}

func (c *checker) fail(at, format string, args ...any) {
	if len(c.errs.errs) >= maxProblems {
		c.errs.more++
		return
	}
	c.errs.add(fmt.Errorf("%s: %s", shownAt(at), fmt.Sprintf(format, args...)))
}

// docsExtension reports whether k is an x- key for the docs alone.
func docsExtension(k string) bool {
	return strings.HasPrefix(k, "x-") && !strings.HasPrefix(strings.ToLower(k), "x-ob-")
}

// allowKeys refuses each key of m that allowed doesn't name, apart from x-
// keys for the docs.
func (c *checker) allowKeys(at string, m map[string]any, allowed ...string) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !docsExtension(k) && !slices.Contains(allowed, k) {
			c.fail(at, "%s is not supported here", k)
		}
	}
}

func (c *checker) object(at string, v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		c.fail(at, "must be an object")
	}
	return m
}

func (c *checker) list(at string, v any) []any {
	if v == nil {
		return nil
	}
	l, ok := v.([]any)
	if !ok {
		c.fail(at, "must be a list")
	}
	return l
}

func (c *checker) text(at string, v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		c.fail(at, "must be a string")
	}
	return s
}

func (c *checker) flag(at string, v any) bool {
	if v == nil {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		c.fail(at, "must be true or false")
	}
	return b
}

func (c *checker) number(at string, v any) *float64 {
	if v == nil {
		return nil
	}
	if n, ok := v.(json.Number); ok {
		if f, err := n.Float64(); err == nil {
			return &f
		}
	}
	c.fail(at, "must be a number")
	return nil
}

func (c *checker) texts(at string, v any) []string {
	items := c.list(at, v)
	if !c.spendItems(at, len(items)) {
		return nil
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = c.text(fmt.Sprintf("%s/%d", at, i), item)
	}
	return out
}

// hasDefault reports whether a schema sets a default, null included.
func hasDefault(schema map[string]any) bool {
	_, ok := schema["default"]
	return ok
}

func orEmpty(v any) any {
	if v == nil {
		return map[string]any{}
	}
	return v
}

// checkModels checks components: the models, each once, and the shared
// responses' names; each shared response is checked where it is used.
func (c *checker) checkModels(v any) {
	components := c.object("#/components", orEmpty(v))
	c.allowKeys("#/components", components, "schemas", "responses")
	c.models = c.object(componentSchemasAt, orEmpty(components["schemas"]))
	c.shared = c.object(componentResponsesAt, orEmpty(components["responses"]))
	for _, name := range slices.Sorted(maps.Keys(c.shared)) {
		if !pascalCase.MatchString(name) {
			c.fail(componentResponses+name, "shared response names are PascalCase")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.models)) {
		if !pascalCase.MatchString(name) {
			c.fail(componentSchemas+name, "model names are PascalCase")
		}
		if platform, ok := platformSchemas[name]; ok && !reflect.DeepEqual(c.models[name], platform) {
			c.fail(componentSchemas+name, "is the platform's %s; write it as platform.yaml does", name)
		}
		c.owner = name
		c.schema(componentSchemas+name, c.models[name])
	}
	c.owner = ""
}

// platformUse checks the platform's model name is in the document, where
// the envelope at uses it.
func (c *checker) platformUse(at, name string) {
	if c.models[name] == nil {
		c.fail(at, "names %s, which the document does not hold; add the platform's, from platform.yaml", name)
	}
}

// keepServedModels refuses a model no operation uses, as nothing would
// check it, and a platform model an operation uses outside the envelope.
// A variant is checked in place, where its oneOf is.
func (c *checker) keepServedModels() {
	used := map[string]string{}
	var visit func(owner string)
	visit = func(owner string) {
		for _, name := range slices.Sorted(maps.Keys(c.uses[owner])) {
			if _, seen := used[name]; !seen {
				used[name] = c.uses[owner][name]
				if !slices.Contains(platformModels, name) {
					visit(name)
				}
			}
		}
	}
	visit("")
	for _, name := range platformModels {
		if where, ok := used[name]; ok {
			c.fail(where, "uses the platform's %s, which only the envelope holds", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.models)) {
		if _, ok := used[name]; !ok && !slices.Contains(platformModels, name) && !c.variants[name] {
			c.fail(componentSchemas+name, "model %s: no operation uses it; use it or remove it", shown(name))
		}
	}
}

// schema checks a schema.
func (c *checker) schema(at string, v any) {
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > maxDepth {
		if c.depth == maxDepth+1 {
			c.fail(at, "a schema nests more than %d deep", maxDepth)
		}
		return
	}
	if !c.spendItems(at, 1) {
		return
	}
	m := c.object(at, v)
	if _, ok := m["$ref"]; ok {
		c.ref(at, m)
		return
	}
	if _, ok := m["oneOf"]; ok {
		c.oneOf(at, m)
		return
	}
	c.text(at+"/description", m["description"])
	annotations := []string{"type", "title", "description", "externalDocs", "deprecated", "default", "examples"}
	scalar := slices.Concat(annotations, []string{"const"})
	switch typ := c.checkType(at, m["type"]); typ {
	case "string":
		c.allowKeys(at, m, append(scalar, "format", "enum", "x-enum-descriptions", "minLength", "maxLength", "pattern")...)
		c.stringSchema(at, m)
		c.checkValues(at, typ, m)
	case "integer", "number":
		c.allowKeys(at, m, append(scalar, "format", "enum", "x-enum-descriptions", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf")...)
		c.numberSchema(at, typ, m)
		c.checkValues(at, typ, m)
	case "boolean":
		c.allowKeys(at, m, scalar...)
		c.checkValues(at, typ, m)
	case "array":
		c.allowKeys(at, m, append(annotations, "items", "minItems", "maxItems", "uniqueItems")...)
		c.arraySchema(at, m)
	case "object":
		c.allowKeys(at, m, append(annotations, "properties", "required", "additionalProperties", "minProperties", "maxProperties")...)
		c.objectSchema(at, m)
	case "":
	default:
		c.fail(at+"/type", "%s is not a type here: string, integer, number, boolean, array or object", shown(typ))
	}
	c.annotate(at, m)
}

func (c *checker) ref(at string, m map[string]any) {
	c.allowKeys(at, m, "$ref", "description")
	c.text(at+"/description", m["description"])
	name, found := strings.CutPrefix(c.text(at+"/$ref", m["$ref"]), componentSchemas)
	if !found || c.models[name] == nil {
		c.fail(at+"/$ref", "names no model")
		return
	}
	if c.uses[c.owner] == nil {
		c.uses[c.owner] = map[string]string{}
	}
	if _, seen := c.uses[c.owner][name]; !seen {
		c.uses[c.owner][name] = at
	}
}

// annotate checks what any typed schema may carry: a title, a link to
// documentation, deprecation, a default and one example.
func (c *checker) annotate(at string, m map[string]any) {
	c.text(at+"/title", m["title"])
	c.externalDocs(at+"/externalDocs", m["externalDocs"])
	c.flag(at+"/deprecated", m["deprecated"])
	if examples := c.list(at+"/examples", m["examples"]); examples != nil && len(examples) != 1 {
		c.fail(at+"/examples", "give one example")
	}
}

// checkType reads type: one type, or [type, "null"] for a nullable one.
func (c *checker) checkType(at string, v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		if !c.spendItems(at, len(t)) {
			return ""
		}
		var types []string
		nullable := false
		for _, item := range t {
			if name := c.text(at+"/type", item); name == "null" {
				nullable = true
			} else {
				types = append(types, name)
			}
		}
		if len(types) == 1 && nullable {
			return types[0]
		}
	}
	c.fail(at+"/type", "name one type, or one type and \"null\"")
	return ""
}

// typeName is an inline schema's type, nullable or not, or "" when it has
// none.
func typeName(m map[string]any) string {
	switch t := m["type"].(type) {
	case string:
		return t
	case []any:
		for _, item := range t {
			if item != "null" {
				name, _ := item.(string)
				return name
			}
		}
	}
	return ""
}

// numberBounds are a number schema's bounds.
var numberBounds = []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"}

func (c *checker) numberSchema(at, typ string, m map[string]any) {
	c.bounds(at, m, "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum")
	if n := c.number(at+"/multipleOf", m["multipleOf"]); n != nil && *n <= 0 {
		c.fail(at+"/multipleOf", "must be greater than 0")
	}
	format := c.text(at+"/format", m["format"])
	if format != "" && !slices.Contains(numberFormats[typ], format) {
		c.fail(at+"/format", "%s is not a format of %s: %s", shown(format), typ, strings.Join(numberFormats[typ], ", "))
	}
	for _, key := range numberBounds {
		if bound, ok := m[key].(json.Number); ok {
			c.withinFormat(at+"/"+key, format, bound)
		}
	}
	if _, isEnum := m["enum"]; !isEnum {
		c.noEnumDescriptions(at, m)
		return
	}
	c.enumSchema(at, c.numberEnum(at, typ, m), m["x-enum-descriptions"])
}

// numberEnum is a number enum's values, each meeting the schema, as their
// decimal text.
func (c *checker) numberEnum(at, typ string, m map[string]any) []string {
	items := c.list(at+"/enum", m["enum"])
	if !c.spendItems(at+"/enum", len(items)) {
		return nil
	}
	// Each value is one of the enum, so it is checked against the rest of the
	// schema; against the enum, each would be compared with all the others.
	rest := maps.Clone(m)
	delete(rest, "enum")
	listed := make([]string, 0, len(items))
	for i, item := range items {
		c.numberValue(fmt.Sprintf("%s/enum/%d", at, i), typ, item, rest)
		if number, ok := item.(json.Number); ok {
			listed = append(listed, string(number))
		}
	}
	return listed
}

func (c *checker) noEnumDescriptions(at string, m map[string]any) {
	if _, ok := m["x-enum-descriptions"]; ok {
		c.fail(at+"/x-enum-descriptions", "describes the values of an enum, which this is not")
	}
}

// bounds checks a schema's lower and upper bounds leave a value within them;
// exclusive ones are given only for a number.
func (c *checker) bounds(at string, m map[string]any, minKey, maxKey string, exclusiveKeys ...string) {
	low, high := c.number(at+"/"+minKey, m[minKey]), c.number(at+"/"+maxKey, m[maxKey])
	exclusive := false
	if len(exclusiveKeys) == 2 {
		exLow, exHigh := c.number(at+"/"+exclusiveKeys[0], m[exclusiveKeys[0]]), c.number(at+"/"+exclusiveKeys[1], m[exclusiveKeys[1]])
		if low != nil && exLow != nil || high != nil && exHigh != nil {
			c.fail(at, "takes %s or %s, and %s or %s, not both", minKey, exclusiveKeys[0], maxKey, exclusiveKeys[1])
			return
		}
		if exLow != nil {
			low, exclusive = exLow, true
		}
		if exHigh != nil {
			high, exclusive = exHigh, true
		}
	}
	if low != nil && high != nil && (*low > *high || exclusive && *low == *high) {
		c.fail(at, "no value is within its bounds")
	}
}

func (c *checker) arraySchema(at string, m map[string]any) {
	c.schema(at+"/items", m["items"])
	c.bounds(at, m, "minItems", "maxItems")
	if c.flag(at+"/uniqueItems", m["uniqueItems"]) && !c.isScalar(m["items"]) {
		c.fail(at+"/uniqueItems", "unique holds an array of scalars to distinct items")
	}
}

// isScalar reports whether a schema, its $refs followed, is of a scalar type.
func (c *checker) isScalar(v any) bool {
	for range maxDepth {
		m, _ := v.(map[string]any)
		ref, isRef := m["$ref"].(string)
		if !isRef {
			typ := typeName(m)
			return m["oneOf"] == nil && typ != "" && typ != "object" && typ != "array"
		}
		v = c.models[strings.TrimPrefix(ref, componentSchemas)]
	}
	return false
}

func (c *checker) stringSchema(at string, m map[string]any) {
	if pattern := c.text(at+"/pattern", m["pattern"]); pattern != "" {
		if p := c.readPattern(at+"/pattern", pattern); p.problem != "" {
			c.fail(at+"/pattern", "%s", p.problem)
		}
	}
	c.bounds(at, m, "minLength", "maxLength")
	format := c.text(at+"/format", m["format"])
	if format != "" && !slices.Contains(formats, format) {
		c.fail(at+"/format", "%s is not a format of the profile: %s", shown(format), strings.Join(formats, ", "))
	}
	values, isEnum := m["enum"]
	if !isEnum {
		c.noEnumDescriptions(at, m)
		return
	}
	if format != "" {
		c.fail(at+"/format", "an enum's values are its format")
	}
	c.enumSchema(at, c.texts(at+"/enum", values), m["x-enum-descriptions"])
}

// enumSchema checks an enum's values, as text, and their
// x-enum-descriptions, keyed by that text.
func (c *checker) enumSchema(at string, listed []string, described any) {
	descriptions := c.object(at+"/x-enum-descriptions", orEmpty(described))
	if len(listed) == 0 {
		c.fail(at+"/enum", "an enum needs at least one value")
	}
	isListed := map[string]bool{}
	for _, value := range listed {
		if value == "" || isListed[value] {
			c.fail(at+"/enum", "enum values are unique and not empty")
		}
		isListed[value] = true
		c.text(at+"/x-enum-descriptions/"+escapePointer(value), descriptions[value])
	}
	if !c.spendItems(at, len(descriptions)) {
		return
	}
	for _, value := range slices.Sorted(maps.Keys(descriptions)) {
		if !isListed[value] {
			c.fail(at+"/x-enum-descriptions/"+escapePointer(value), "describes no value of the enum%s", decimalHint(value, isListed))
		}
	}
}

// mapBoundKeys bound how many entries a map holds.
var mapBoundKeys = []string{"minProperties", "maxProperties"}

// mapBounds checks a map's bounds on its entries are whole numbers, 0 or
// more, that leave a count within them, and that its default and example
// hold such a count.
func (c *checker) mapBounds(at string, m map[string]any) {
	for _, key := range mapBoundKeys {
		if bound, ok := m[key]; ok && !wholeCount(bound) {
			c.fail(at+"/"+key, "is a whole number, 0 or more")
		}
	}
	c.bounds(at, m, "minProperties", "maxProperties")
	c.entryCountsWithin(at, m)
}

// entryCountsWithin checks a map's default and example hold a count of
// entries within its bounds.
func (c *checker) entryCountsWithin(at string, m map[string]any) {
	values := slices.Clone(c.list(at+"/examples", m["examples"]))
	if def, ok := m["default"]; ok {
		values = append(values, def)
	}
	low, high := numberOf(m["minProperties"]), numberOf(m["maxProperties"])
	for _, value := range values {
		entries, isMap := value.(map[string]any)
		if !isMap {
			continue
		}
		count := float64(len(entries))
		if low != nil && count < *low || high != nil && count > *high {
			c.fail(at, "a default or example holds a count of entries outside minProperties and maxProperties")
		}
	}
}

// wholeCount reports whether v is a whole number, 0 or more.
func wholeCount(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	r, ok := new(big.Rat).SetString(string(n))
	return ok && r.IsInt() && r.Sign() >= 0
}

// decimalHint names the decimal text a description key written as a number
// is keyed by, when the enum lists that number, or is "".
func decimalHint(key string, isListed map[string]bool) string {
	f, err := strconv.ParseFloat(key, 64)
	if err != nil {
		return ""
	}
	decimal, err := json.Marshal(f)
	if err != nil || !isListed[string(decimal)] {
		return ""
	}
	return fmt.Sprintf("; a number's description is keyed by its decimal text: %s", decimal)
}

// objectSchema checks an object's fields, in name order, or a map's values.
func (c *checker) objectSchema(at string, m map[string]any) {
	properties := c.object(at+"/properties", orEmpty(m["properties"]))
	switch extra := m["additionalProperties"].(type) {
	case nil:
	case bool:
		if extra {
			c.fail(at+"/additionalProperties", "an object is closed; give a map its value schema")
		}
	default:
		if len(properties) > 0 {
			c.fail(at+"/additionalProperties", "a map has no properties")
		}
		c.schema(at+"/additionalProperties", extra)
		c.mapBounds(at, m)
		return
	}
	for _, key := range mapBoundKeys {
		if _, ok := m[key]; ok {
			c.fail(at+"/"+key, "bounds a map's entries; an object's fields are fixed")
		}
	}
	required := map[string]bool{}
	for _, name := range c.texts(at+"/required", m["required"]) {
		required[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(required)) {
		if _, ok := properties[name]; !ok {
			c.fail(at+"/required", "%s is not a property", shown(name))
		}
	}
	if !c.spendItems(at, len(properties)) {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		if c.overBudget() {
			break
		}
		fieldAt := at + "/properties/" + escapePointer(name)
		if !snakeCase.MatchString(name) {
			c.fail(fieldAt, "field names are snake_case")
		}
		c.schema(fieldAt, properties[name])
		if field, _ := properties[name].(map[string]any); required[name] && hasDefault(field) {
			c.fail(fieldAt, "a required field has no default; make it optional or drop the default")
		}
	}
}

// oneOf checks variants chosen by a discriminator. Each variant is an object
// model, which the platform writes in place.
func (c *checker) oneOf(at string, m map[string]any) {
	c.allowKeys(at, m, "oneOf", "discriminator", "title", "description", "externalDocs")
	c.text(at+"/title", m["title"])
	c.text(at+"/description", m["description"])
	c.externalDocs(at+"/externalDocs", m["externalDocs"])
	d, ok := m["discriminator"].(map[string]any)
	if !ok {
		c.fail(at, "oneOf needs a discriminator, with propertyName and mapping")
		return
	}
	c.allowKeys(at+"/discriminator", d, "propertyName", "mapping")
	property := c.text(at+"/discriminator/propertyName", d["propertyName"])
	mapping := c.object(at+"/discriminator/mapping", orEmpty(d["mapping"]))
	refs, listed := c.oneOfRefs(at, m["oneOf"])
	var mapped []string
	if !c.spendItems(at, len(mapping)) {
		return
	}
	for _, value := range slices.Sorted(maps.Keys(mapping)) {
		valueAt := at + "/discriminator/mapping/" + escapePointer(value)
		mapped = append(mapped, c.text(valueAt, mapping[value]))
		c.variant(valueAt, mapping[value], listed, property)
	}
	if len(mapping) == 0 || !sameSet(mapped, refs) {
		c.fail(at+"/discriminator/mapping", "maps each discriminator value to one of the oneOf's models, $refs alike")
	}
}

// oneOfRefs are the $refs a oneOf lists, each once.
func (c *checker) oneOfRefs(at string, v any) ([]string, map[string]bool) {
	var refs []string
	listed := map[string]bool{}
	items := c.list(at+"/oneOf", v)
	if !c.spendItems(at, len(items)) {
		return nil, listed
	}
	for i, item := range items {
		itemAt := fmt.Sprintf("%s/oneOf/%d", at, i)
		ref, _ := c.object(itemAt, item)["$ref"].(string)
		if ref != "" && listed[ref] {
			c.fail(itemAt, "lists %q twice", shown(ref))
		}
		refs, listed[ref] = append(refs, ref), true
	}
	return refs, listed
}

// variant checks the object model a discriminator value maps to, among the
// oneOf's refs, in place: it holds the discriminator property.
func (c *checker) variant(at string, v any, listed map[string]bool, property string) {
	ref := c.text(at, v)
	name, found := strings.CutPrefix(ref, componentSchemas)
	model, isModel := c.models[name].(map[string]any)
	properties, _ := model["properties"].(map[string]any)
	switch {
	case !found || !listed[ref] || !isModel:
		c.fail(at, "names %q, which is not one of the oneOf's models", shown(ref))
		return
	case model["oneOf"] != nil:
		c.fail(at, "names %s, a oneOf; a variant is an object model", name)
		return
	case c.expanding[name]:
		c.fail(at, "names %s, which contains itself through a oneOf; a variant cannot nest itself", name)
		return
	case properties[property] == nil:
		c.fail(at, "names %s, which has no %s property; each variant holds the discriminator", name, shown(property))
	}
	c.expanding[name] = true
	defer delete(c.expanding, name)
	c.variants[name] = true
	if !c.spendOn(at, componentSchemas+name, model) {
		return
	}
	c.schema(componentSchemas+name, model)
}
