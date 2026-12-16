package openapi

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	versionLine = "  version: 1.2.0\n"
	sizeLine    = "        size: {type: integer, minimum: 1}\n"
	notFound    = `        "404": {$ref: "#/components/responses/NotFound"}` + "\n"
	getThingOp  = "      operationId: getThing\n"
	leafModel   = "    Leaf: {type: object, required: [kind], properties: {kind: {type: string}}}\n"
	errorBody   = `content: {application/json: {schema: {$ref: "#/components/schemas/ErrorEnvelope"}}}`
)

// edited is servedThings with each old text replaced by its new one.
func edited(t *testing.T, pairs ...string) string {
	t.Helper()
	doc := servedThings
	for i := 0; i+1 < len(pairs); i += 2 {
		if !strings.Contains(doc, pairs[i]) {
			t.Fatalf("no %q", pairs[i])
		}
		doc = strings.Replace(doc, pairs[i], pairs[i+1], 1)
	}
	return doc
}

// Documentation, tags, titles, number enums and formats, and 5xx and
// default responses are served.
func TestCheckAcceptsTheDocumentationAndSmallGaps(t *testing.T) {
	doc := edited(t,
		versionLine, versionLine+"  summary: Things to keep.\n  description: Keeps things.\n  termsOfService: https://example.com/terms\n"+
			"  contact: {name: Team, url: https://example.com, email: team@example.com}\n  license: {name: MIT, identifier: MIT}\n",
		"servers:\n", "tags: [{name: things, description: Things., externalDocs: {url: https://example.com/things, description: More.}}]\n"+
			"externalDocs: {url: https://example.com/docs}\nservers:\n",
		getThingOp, getThingOp+"      externalDocs: {url: https://example.com/get}\n",
		notFound, notFound+`        "500": {description: Broken., `+errorBody+"}\n"+
			`        default: {description: Something failed., `+errorBody+"}\n",
		"      required: [id]\n", "      title: A thing\n      externalDocs: {url: https://example.com/thing}\n      required: [id]\n",
		sizeLine, "        size: {type: integer, format: int32, title: Size, minimum: 1, enum: [1, 2, 4], x-enum-descriptions: {\"1\": One.}, default: 2, const: 2}\n"+
			"        weight: {type: number, format: double, enum: [0.5, 1.5]}\n"+
			"        ratio: {type: number, format: float}\n"+
			"        large: {type: integer, format: int64, maximum: 9007199254740992}\n"+
			"        at: {type: string, format: time, default: \"12:30:00.5+01:00\"}\n"+
			"        leap: {type: string, format: time, default: \"23:59:60Z\"}\n"+
			"        midnight: {type: string, format: time, const: \"00:00:00z\"}\n"+
			"        labels: {type: object, additionalProperties: {type: string, pattern: \"\\\\S\"}, minProperties: 1, maxProperties: 3, default: {a: x}, examples: [{a: x, b: y}]}\n"+
			"        float_max: {type: number, format: float, maximum: 3.4028235e38, minimum: -3.4028235e38}\n"+
			"        top: {type: integer, format: int32, default: 2147483647}\n"+
			"        bottom: {type: integer, format: int64, default: -9223372036854775808}\n"+
			"        pick: {title: Pick, externalDocs: {url: https://example.com/pick}, oneOf: [{$ref: \"#/components/schemas/Leaf\"}], discriminator: {propertyName: kind, mapping: {l: \"#/components/schemas/Leaf\"}}}\n",
		"    Thing:\n", leafModel+"    Thing:\n")
	if _, err := Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRefusesWhatTheSmallGapsRule(t *testing.T) {
	field := func(schema string) []string { return []string{sizeLine, sizeLine + "        f: " + schema + "\n"} }
	info := func(text string) []string { return []string{versionLine, versionLine + text} }
	for name, c := range map[string]struct {
		edits []string
		want  string
	}{
		"an integer enum value out of bounds":  {field("{type: integer, minimum: 1, enum: [0, 1]}"), "f/enum/0: is outside its minimum"},
		"an integer enum fraction":             {field("{type: integer, enum: [1.5]}"), "f/enum/0: is not a whole number"},
		"an enum value of another type":        {field("{type: integer, enum: [a]}"), "f/enum/0: is not a number"},
		"a number enum value twice":            {field("{type: number, enum: [1, 1]}"), "enum values are unique"},
		"a default outside a number enum":      {field("{type: integer, enum: [1, 2], default: 3}"), "f/default: 3 is not one of the enum's values"},
		"a description of no number value":     {field("{type: integer, enum: [1], x-enum-descriptions: {\"2\": Two.}}"), "describes no value of the enum"},
		"descriptions without a number enum":   {field("{type: integer, x-enum-descriptions: {\"2\": Two.}}"), "describes the values of an enum, which this is not"},
		"an int32 bound past its range":        {field("{type: integer, format: int32, maximum: 3000000000}"), "f/maximum: is outside int32"},
		"an int32 default past its range":      {field("{type: integer, format: int32, default: -2147483649}"), "f/default: is outside int32"},
		"an int64 on a number":                 {field("{type: number, format: int64}"), "f/format: int64 is not a format of number: float, double"},
		"a float on an integer":                {field("{type: integer, format: float}"), "f/format: float is not a format of integer: int32, int64"},
		"time on an integer":                   {field("{type: integer, format: time}"), "is not a format of integer"},
		"a time default that isn't one":        {field("{type: string, format: time, default: noon}"), "f/default: is not of the format time"},
		"a title that isn't text":              {field("{type: string, title: 5}"), "f/title: must be a string"},
		"externalDocs without a url":           {field("{type: string, externalDocs: {description: More.}}"), "externalDocs needs a url"},
		"a $ref with a title":                  {[]string{"data: {$ref: \"#/components/schemas/Thing\"}", "data: {$ref: \"#/components/schemas/Thing\", title: T}"}, "title is not supported here"},
		"a 5xx with a success envelope":        {[]string{notFound, notFound + `        "500": {description: Broken., content: {application/json: {schema: {type: object}}}}` + "\n"}, "500/content: an error response's content is the platform's error envelope"},
		"a default response with no content":   {[]string{notFound, notFound + "        default: {description: Broken.}\n"}, "default/content: an error response's content is the platform's error envelope"},
		"a 4xx description of prose":           {[]string{"There is no thing with that ID.", "There is no thing with that ID.\\nTry another."}, "list each error code on its own line"},
		"a 5xx code that isn't snake_case":     {[]string{notFound, notFound + `        "500": {description: "` + "`Broken`" + `: Down.", ` + errorBody + "}\n"}, "error code Broken: codes are unique snake_case words"},
		"a contact key it has no place for":    {info("  contact: {name: Team, phone: \"1\"}\n"), "#/info/contact: phone is not supported here"},
		"a license key it has no place for":    {info("  license: {name: MIT, year: \"2026\"}\n"), "#/info/license: year is not supported here"},
		"a license without a name":             {info("  license: {identifier: MIT}\n"), "#/info/license: a license needs a name"},
		"a license identifier and url":         {info("  license: {name: MIT, identifier: MIT, url: https://example.com}\n"), "takes an identifier or a url, not both"},
		"a tag no operation uses":              {[]string{"servers:\n", "tags: [{name: things}, {name: spare}]\nservers:\n"}, "#/tags: tag spare: no operation uses it"},
		"a tag listed twice":                   {[]string{"servers:\n", "tags: [{name: things}, {name: things}]\nservers:\n"}, "#/tags/1/name: tag things is listed twice"},
		"a tag without a name":                 {[]string{"servers:\n", "tags: [{name: things}, {description: D.}]\nservers:\n"}, "#/tags/1: a tag needs a name"},
		"a link that isn't http":               {info("  termsOfService: \"javascript:alert(1)\"\n"), "#/info/termsOfService: is an absolute http or https URL"},
		"a link without a host":                {info("  contact: {url: \"https:/nohost\"}\n"), "#/info/contact/url: is an absolute http or https URL"},
		"a relative link":                      {info("  contact: {url: /about}\n"), "#/info/contact/url: is an absolute http or https URL"},
		"a license link that isn't http":       {info("  license: {name: MIT, url: \"ftp://example.com\"}\n"), "#/info/license/url: is an absolute http or https URL"},
		"an externalDocs link that isn't http": {field("{type: string, externalDocs: {url: \"javascript:x\"}}"), "f/externalDocs/url: is an absolute http or https URL"},
		"an email that isn't one":              {info("  contact: {email: \"Team <team@example.com>\"}\n"), "#/info/contact/email: is an email address"},
		"a time with a one-digit hour":         {field("{type: string, format: time, default: \"1:04:05Z\"}"), "f/default: is not of the format time"},
		"a time with a comma":                  {field("{type: string, format: time, default: \"15:04:05,5Z\"}"), "f/default: is not of the format time"},
		"map bounds on an object":              {field("{type: object, properties: {a: {type: string}}, minProperties: 1}"), "f/minProperties: bounds a map's entries"},
		"a negative minProperties":             {field("{type: object, additionalProperties: {type: string}, minProperties: -1}"), "f/minProperties: is a whole number, 0 or more"},
		"a fractional maxProperties":           {field("{type: object, additionalProperties: {type: string}, maxProperties: 1.5}"), "f/maxProperties: is a whole number, 0 or more"},
		"minProperties past maxProperties":     {field("{type: object, additionalProperties: {type: string}, minProperties: 3, maxProperties: 2}"), "f: no value is within its bounds"},
		"a default with too few entries":       {field("{type: object, additionalProperties: {type: string}, minProperties: 2, default: {a: x}}"), "f/default: holds fewer entries than its minProperties"},
		"an example with too many entries":     {field("{type: object, additionalProperties: {type: string}, maxProperties: 1, examples: [{a: x, b: y}]}"), "f/examples/0: holds more entries than its maxProperties"},
		"an hour past 23":                      {field("{type: string, format: time, default: \"24:00:00Z\"}"), "f/default: is not of the format time"},
		"a minute past 59":                     {field("{type: string, format: time, default: \"12:60:00Z\"}"), "f/default: is not of the format time"},
		"an offset of 24 hours":                {field("{type: string, format: time, default: \"12:00:00+24:00\"}"), "f/default: is not of the format time"},
		"a float bound past float32":           {field("{type: number, format: float, maximum: 1e300}"), "f/maximum: is outside float"},
		"a float just past float32":            {field("{type: number, format: float, maximum: 3.5e38}"), "f/maximum: is outside float"},
		"a float default past float32":         {field("{type: number, format: float, default: -1e39}"), "f/default: is outside float"},
		"an int32 one past its max":            {field("{type: integer, format: int32, default: 2147483648}"), "f/default: is outside int32"},
		"a description keyed by 1e20":          {field("{type: number, enum: [1e20], x-enum-descriptions: {\"1e20\": Big.}}"), "describes no value of the enum; a number's description is keyed by its decimal text: 100000000000000000000"},
		"a tag with an unknown key":            {[]string{"servers:\n", "tags: [{name: things, foo: 1}]\nservers:\n"}, "#/tags/0: foo is not supported here"},
		"a oneOf's externalDocs not a link": {[]string{sizeLine, sizeLine + "        pick: {externalDocs: {url: \"javascript:x\"}, oneOf: [{$ref: \"#/components/schemas/Leaf\"}], discriminator: {propertyName: kind, mapping: {l: \"#/components/schemas/Leaf\"}}}\n",
			"    Thing:\n", leafModel + "    Thing:\n"}, "pick/externalDocs/url: is an absolute http or https URL"},
	} {
		t.Run(name, func(t *testing.T) {
			refuses(t, edited(t, c.edits...), c.want)
		})
	}
}

// A tag without a name is refused once, as that.
func TestCheckRefusesANamelessTagOnce(t *testing.T) {
	_, err := Check([]byte(edited(t, "servers:\n", "tags: [{name: things}, {description: D.}]\nservers:\n")))
	if err == nil || strings.Contains(err.Error(), "no operation uses it") {
		t.Errorf("got %v", err)
	}
}

// A number enum is checked in time linear in its values.
func TestCheckReadsALargeNumberEnumQuickly(t *testing.T) {
	values := make([]string, 120000)
	for i := range values {
		values[i] = strconv.Itoa(i)
	}
	doc := edited(t, sizeLine, "        size: {type: integer, enum: ["+strings.Join(values, ", ")+"]}\n")
	start := time.Now()
	if _, err := Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v", took)
	}
}

// A description keyed by a number the enum doesn't list gets no hint.
func TestCheckHintsOnlyAtAListedNumber(t *testing.T) {
	_, err := Check([]byte(edited(t, sizeLine, sizeLine+"        f: {type: integer, enum: [1], x-enum-descriptions: {\"2\": Two.}}\n")))
	if err == nil || !strings.HasSuffix(err.Error(), "x-enum-descriptions/2: describes no value of the enum") {
		t.Errorf("got %v", err)
	}
}
