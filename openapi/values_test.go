package openapi

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// pickItems are a list's items, each a oneOf of one variant, Leaf.
const pickItems = `items: {oneOf: [{$ref: "#/components/schemas/Leaf"}], discriminator: {propertyName: kind, mapping: {l: "#/components/schemas/Leaf"}}}`

// Defaults and examples of every type, each meeting its schema, are
// accepted: lists, maps, objects, models, variants and each string format.
func TestCheckAcceptsValuesThatMeetTheirSchemas(t *testing.T) {
	fields := []string{
		`list: {type: array, items: {type: integer, maximum: 5}, minItems: 1, maxItems: 3, uniqueItems: true, default: [1, 2, 3], examples: [[5]]}`,
		`flags: {type: array, items: {type: boolean}, uniqueItems: true, default: [true, false]}`,
		`colours: {type: array, items: {$ref: "#/components/schemas/Colour"}, uniqueItems: true, default: [red]}`,
		`long_id: {type: string, format: id, default: ` + strings.Repeat("a", 255) + `}`,
		`map: {type: object, additionalProperties: {type: array, items: {type: string}}, default: {a: [x]}, examples: [{}]}`,
		`object: {type: object, required: [a], properties: {a: {type: string}, b: {type: [integer, "null"]}}, default: {a: x, b: null}, examples: [{a: y}]}`,
		`leaves: {type: array, items: {$ref: "#/components/schemas/Leaf"}, default: [{kind: l}]}`,
		`picks: {type: array, ` + pickItems + `, examples: [[{kind: l}]]}`,
	}
	for format, value := range map[string]string{
		"id": "a1", "date-time": "2026-12-16T14:31:00.5Z", "date": "2026-02-28", "time": "14:31:00Z",
		"currency": "GBP", "country": "GB", "language": "en-GB", "email": "team@example.com",
		"uuid": "123e4567-e89b-12d3-a456-426614174000", "uri": "https://example.com/a", "hostname": "api.example.com",
		"ip": "::1", "phone": "+447700900123", "slug": "a-b", "alphanumeric": "a1", "numeric": "12", "plain": "Plain text.",
	} {
		fields = append(fields, fmt.Sprintf(`format_%s: {type: string, format: %s, default: %q, examples: [%q]}`, strings.ReplaceAll(format, "-", "_"), format, value, value))
	}
	doc := edited(t, sizeLine, sizeLine+"        "+strings.Join(fields, "\n        ")+"\n", "    Thing:\n", leafModel+"    Colour: {type: string, enum: [red]}\n    Thing:\n")
	if _, err := Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
}

// A default or example that breaks its schema is refused, at the value
// that breaks it; so are counts that are no count and names that are none.
func TestCheckRefusesValuesThatBreakTheirSchemas(t *testing.T) {
	field := func(schema string) []string {
		return []string{sizeLine, sizeLine + "        f: " + schema + "\n", "    Thing:\n", leafModel + "    Thing:\n"}
	}
	for name, c := range map[string]struct {
		edits []string
		want  string
	}{
		"an example of another type":         {field(`{type: integer, maximum: 5, examples: ["x"]}`), "f/examples/0: is not a number"},
		"an example past its maximum":        {field(`{type: integer, maximum: 5, examples: [6]}`), "f/examples/0: is outside its maximum"},
		"an example outside its enum":        {field(`{type: string, enum: [a], examples: [b]}`), `f/examples/0: "b" is not one of the enum's values`},
		"a list default of another item":     {field(`{type: array, items: {type: integer}, default: [a]}`), "f/default/0: is not a number"},
		"a list default that is no list":     {field(`{type: array, items: {type: integer}, default: nope}`), "f/default: is not a list"},
		"a list default under minItems":      {field(`{type: array, items: {type: integer}, minItems: 2, default: [1]}`), "f/default: holds fewer items than its minItems"},
		"a list example over maxItems":       {field(`{type: array, items: {type: integer}, maxItems: 1, examples: [[1, 2]]}`), "f/examples/0: holds more items than its maxItems"},
		"a list example with a repeat":       {field(`{type: array, items: {type: integer}, uniqueItems: true, examples: [[1, 1]]}`), "f/examples/0: holds an item twice"},
		"an object default that is no map":   {field(`{type: object, properties: {a: {type: string}}, default: nope}`), "f/default: is not an object"},
		"an object example lacking a field":  {field(`{type: object, required: [a], properties: {a: {type: string}}, examples: [{}]}`), "f/examples/0: lacks the required field a"},
		"an object default with another key": {field(`{type: object, properties: {a: {type: string}}, default: {b: x}}`), "f/default: b is not a field of the object"},
		"an object field of another type":    {field(`{type: object, properties: {a: {type: string}}, default: {a: 1}}`), "f/default/a: is not a string"},
		"a null field, not nullable":         {field(`{type: object, properties: {a: {type: string}}, default: {a: null}}`), "f/default/a: is null"},
		"a map entry of another type":        {field(`{type: object, additionalProperties: {type: integer}, default: {a: x}}`), "f/default/a: is not a number"},
		"a model item that breaks it":        {field(`{type: array, items: {$ref: "#/components/schemas/Leaf"}, default: [{kind: 1}]}`), "f/default/0/kind: is not a string"},
		"a variant no mapping names": {field(`{type: array, ` + pickItems + `, default: [{kind: m}]}`),
			"f/default/0: names no variant of the oneOf by its kind"},
		"a variant that is no object": {field(`{type: array, ` + pickItems + `, default: [l]}`),
			"f/default/0: is not an object"},
		"a variant's field that breaks it": {field(`{type: array, ` + pickItems + `, default: [{kind: l, size: 1}]}`),
			"f/default/0: size is not a field of the object"},
		"a boolean list with a repeat":         {field(`{type: array, items: {type: boolean}, uniqueItems: true, default: [true, true]}`), "f/default: holds an item twice"},
		"an object in a unique list":           {field(`{type: array, items: {type: string}, uniqueItems: true, examples: [[{a: x}]]}`), "f/examples/0/0: is not a string"},
		"a default of an empty enum":           {field(`{type: string, enum: [], default: a}`), "f/enum: an enum needs at least one value"},
		"an object in an enum":                 {field(`{type: string, enum: [{a: x}], default: a}`), "f/enum/0: must be a string"},
		"a required field listed twice":        {field(`{type: object, required: [a, a], properties: {a: {type: string}}}`), "f/required: lists a twice"},
		"a variant lacking its discriminator":  {field("{type: array, " + pickItems + ", default: [{}]}"), "f/default/0: lacks its discriminator kind"},
		"a negative minLength":                 {field(`{type: string, minLength: -1}`), "f/minLength: is a whole number, 0 or more"},
		"a fractional maxLength":               {field(`{type: string, maxLength: 1.5}`), "f/maxLength: is a whole number, 0 or more"},
		"a negative minItems":                  {field(`{type: array, items: {type: string}, minItems: -1}`), "f/minItems: is a whole number, 0 or more"},
		"a fractional maxItems":                {field(`{type: array, items: {type: string}, maxItems: 1.5}`), "f/maxItems: is a whole number, 0 or more"},
		"an empty permission":                  {[]string{"x-ob-permissions: [api.things.read]", `x-ob-permissions: ["", api.things.read]`}, "x-ob-permissions/0: must be a name"},
		"a null permission":                    {[]string{"x-ob-permissions: [api.things.read]", "x-ob-permissions: [api.things.read, null]"}, "x-ob-permissions/1: must be a name"},
		"a blank permission":                   {[]string{"x-ob-permissions: [api.things.read]", `x-ob-permissions: [" \t"]`}, "x-ob-permissions/0: must be a name"},
		"a blank tag":                          {[]string{"tags: [things]", `tags: [things, " "]`}, "tags/1: must be a name"},
		"a permission with a space before it":  {[]string{"x-ob-permissions: [api.things.read]", `x-ob-permissions: [" api.things.read"]`}, "x-ob-permissions/0: must be a name"},
		"a tag with a space after it":          {[]string{"tags: [things]", `tags: [things, "things "]`}, "tags/1: must be a name"},
		"a null tag":                           {[]string{"tags: [things]", "tags: [things, null]"}, "tags/1: must be a name"},
		"an email default that is none":        {field(`{type: string, format: email, default: nope}`), "f/default: is not of the format email"},
		"a uuid example that is none":          {field(`{type: string, format: uuid, examples: [nope]}`), "f/examples/0: is not of the format uuid"},
		"a uri const that is relative":         {field(`{type: string, format: uri, const: /a}`), "f/const: is not of the format uri"},
		"a date default past the month":        {field(`{type: string, format: date, default: "2026-02-30"}`), "f/default: is not of the format date"},
		"a date-time default without a zone":   {field(`{type: string, format: date-time, default: "2026-12-16T14:31:00"}`), "f/default: is not of the format date-time"},
		"an empty id default":                  {field(`{type: string, format: id, default: ""}`), "f/default: is not of the format id"},
		"an id default past 255 bytes":         {field(`{type: string, format: id, default: ` + strings.Repeat("a", 256) + `}`), "f/default: is not of the format id"},
		"a currency default in lower case":     {field(`{type: string, format: currency, default: gbp}`), "f/default: is not of the format currency"},
		"a country default of three letters":   {field(`{type: string, format: country, default: GBR}`), "f/default: is not of the format country"},
		"a language default of one letter":     {field(`{type: string, format: language, default: e}`), "f/default: is not of the format language"},
		"a format checked in a list's example": {field(`{type: array, items: {type: string, format: email}, examples: [[nope]]}`), "f/examples/0/0: is not of the format email"},
	} {
		t.Run(name, func(t *testing.T) {
			refuses(t, edited(t, c.edits...), c.want)
		})
	}
}

// An example is checked in time linear in its size and its schema's: each
// item against its enum, and its items for repeats, in one step each.
func TestCheckReadsALargeExampleQuickly(t *testing.T) {
	values := make([]string, 60000)
	for i := range values {
		values[i] = "v" + strconv.FormatInt(int64(i), 36)
	}
	list := strings.Join(values, ", ")
	doc := edited(t, sizeLine, sizeLine+"        f: {type: array, uniqueItems: true, items: {type: string, enum: ["+list+"]}, examples: [["+list+"]]}\n")
	start := time.Now()
	if _, err := Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
}

// An object value is reported once, for the first required field it lacks.
func TestCheckReportsTheFirstRequiredFieldLacking(t *testing.T) {
	_, err := Check([]byte(edited(t, sizeLine, sizeLine+"        f: {type: object, required: [a, b, c], properties: {a: {type: string}, b: {type: string}, c: {type: string}}, default: {c: x}}\n")))
	if err == nil || !strings.Contains(err.Error(), "f/default: lacks the required field a") || strings.Contains(err.Error(), "field b") {
		t.Errorf("got %v", err)
	}
}

// Each object value is checked for its required fields in time linear in
// its own size, even where the schema lists a name many times.
func TestCheckReadsARepeatedRequiredNameQuickly(t *testing.T) {
	names := strings.Repeat("a, ", 50000)
	values := strings.Repeat("{a: x}, ", 50000)
	doc := edited(t, sizeLine, sizeLine+"        f: {type: array, items: {type: object, required: ["+names+"a], properties: {a: {type: string}}}, examples: [["+values+"{a: x}]]}\n")
	start := time.Now()
	refuses(t, doc, "lists a twice")
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
}

// A value nests up to maxDepth deep, and no deeper.
func TestCheckHoldsAValueToMaxDepth(t *testing.T) {
	nested := func(depth int) string {
		return edited(t, sizeLine, sizeLine+"        f: {$ref: \"#/components/schemas/Nest\"}\n",
			"    Thing:\n", "    Nest: {type: array, items: {$ref: \"#/components/schemas/Nest\"}, examples: ["+strings.Repeat("[", depth)+strings.Repeat("]", depth)+"]}\n    Thing:\n")
	}
	if _, err := Check([]byte(nested(maxDepth))); err != nil {
		t.Errorf("maxDepth deep: %v", err)
	}
	refuses(t, nested(maxDepth+1), "a value nests more than 64 deep")
}

// A value whose schema reaches its model through maxDepth-1 $refs, the most
// the walk follows, is held to that model.
func TestCheckFollowsAnAliasChainToItsModel(t *testing.T) {
	var models strings.Builder
	// The items' $ref is the first; the aliases are the rest.
	last := maxDepth - 2
	for i := range last {
		fmt.Fprintf(&models, "    A%d: {$ref: \"#/components/schemas/A%d\"}\n", i, i+1)
	}
	fmt.Fprintf(&models, "    A%d: {type: string}\n", last)
	doc := func(value string) string {
		return edited(t, sizeLine, sizeLine+"        f: {type: array, items: {$ref: \"#/components/schemas/A0\"}, default: ["+value+"]}\n",
			"    Thing:\n", models.String()+"    Thing:\n")
	}
	if _, err := Check([]byte(doc("x"))); err != nil {
		t.Errorf("a string: %v", err)
	}
	refuses(t, doc("1"), "f/default/0: is not a string")
}

// A value nesting past maxDepth, through a model that holds itself, is
// refused once, where it passes the bound.
func TestCheckRefusesADeepValueOnce(t *testing.T) {
	deep := strings.Repeat("[", 70) + strings.Repeat("]", 70)
	doc := edited(t, sizeLine, sizeLine+"        f: {$ref: \"#/components/schemas/Nest\"}\n",
		"    Thing:\n", "    Nest: {type: array, items: {$ref: \"#/components/schemas/Nest\"}, examples: ["+deep+"]}\n    Thing:\n")
	_, err := Check([]byte(doc))
	if err == nil || strings.Count(err.Error(), "a value nests more than 64 deep") != 1 {
		t.Errorf("got %.600v", err)
	}
}

// Each item of a value is charged as an item of a schema is: by the length of
// its location, so a long one spends the budget.
func TestCheckChargesAValueAtALongLocation(t *testing.T) {
	key := strings.Repeat("a", 250)
	at := func(schema string) string {
		return key + ": {type: object, properties: {" + key + ": {type: object, properties: {" + key + ": " + schema + "}}}}"
	}
	items := strings.TrimSuffix(strings.Repeat("0, ", 30000), ", ")
	refuses(t, edited(t, sizeLine, sizeLine+"        "+at("{type: array, items: {type: integer}, examples: [["+items+"]]}")+"\n"),
		"the definition is too large")
	entries := make([]string, 30000)
	for i := range entries {
		entries[i] = fmt.Sprintf("b%d: x", i)
	}
	fields := strings.Join(entries, ", ")
	refuses(t, edited(t, sizeLine, sizeLine+"        "+at("{type: object, additionalProperties: {type: string}, examples: [{"+fields+"}]}")+"\n"),
		"the definition is too large")
}

// A value whose schema's $refs pass maxDepth models, so reach none, is
// refused.
func TestCheckRefusesAValueBeyondALongRefChain(t *testing.T) {
	var models strings.Builder
	for i := range 65 {
		fmt.Fprintf(&models, "    A%d: {$ref: \"#/components/schemas/A%d\"}\n", i, i+1)
	}
	models.WriteString("    A65: {type: string}\n")
	doc := edited(t, sizeLine, sizeLine+"        f: {type: array, items: {$ref: \"#/components/schemas/A0\"}, default: [1]}\n",
		"    Thing:\n", models.String()+"    Thing:\n")
	refuses(t, doc, "f/default/0: its schema's $refs reach no model")
}
