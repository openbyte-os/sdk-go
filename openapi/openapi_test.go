package openapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// platformModelsYAML are the platform's models as a document's schemas hold
// them.
var platformModelsYAML = func() string {
	raw, err := PlatformFiles.ReadFile(PlatformFile)
	if err != nil {
		panic(err)
	}
	return strings.SplitN(string(raw), "  schemas:\n", 2)[1]
}()

// metaModelYAML is the platform's Meta as a document's schemas hold it.
var metaModelYAML = "    Meta:\n" + strings.SplitN(strings.SplitN(platformModelsYAML, "    Meta:\n", 2)[1], "    PageMeta:\n", 2)[0]

var servedThings = `openapi: 3.1.0
info:
  title: Things
  version: 1.2.0
servers:
  - url: /api
paths:
  /v1/things/{id}:
    get:
      operationId: getThing
      tags: [things]
      x-ob-permissions: [api.things.read]
      parameters:
        - {name: id, in: path, required: true, schema: {type: string, format: id}}
      responses:
        "200":
          description: The thing.
          content:
            application/json:
              schema:
                type: object
                required: [data, meta]
                properties:
                  data: {$ref: "#/components/schemas/Thing"}
                  meta: {$ref: "#/components/schemas/Meta"}
        "404": {$ref: "#/components/responses/NotFound"}
components:
  responses:
    NotFound:
      description: "` + "`thing_not_found`" + `: There is no thing with that ID."
      content:
        application/json:
          schema: {$ref: "#/components/schemas/ErrorEnvelope"}
  schemas:
    Thing:
      type: object
      required: [id]
      properties:
        id: {type: string, format: id}
        born: {type: string, format: date, examples: [2026-01-01]}
        size: {type: integer, minimum: 1}
` + platformModelsYAML

// listThings is a paginated operation whose page is written as the platform
// envelope: its items beside PageMeta.
const listThings = `  /v1/things:
    get:
      operationId: listThings
      tags: [things]
      x-ob-paginated: true
      parameters:
        - {name: limit, in: query, schema: {type: integer}}
        - {name: cursor, in: query, schema: {type: string}}
      responses:
        "200":
          description: A page.
          content: {application/json: {schema: {type: object, required: [data, meta], properties: {data: {type: array, items: {$ref: "#/components/schemas/Thing"}}, meta: {$ref: "#/components/schemas/PageMeta"}}}}}
`

func refuses(t *testing.T, doc, want string) {
	t.Helper()
	if _, err := Check([]byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("got %.400v, want %q", err, want)
	}
}

// A default or const that meets its schema is accepted.
func TestCheckAcceptsADefaultThatMeetsItsSchema(t *testing.T) {
	size := "        size: {type: integer, minimum: 1}\n"
	doc := strings.Replace(servedThings, size, size+`        a: {type: integer, minimum: 1, maximum: 9, multipleOf: 2, default: 4}
        b: {type: number, exclusiveMinimum: 0, multipleOf: 0.25, default: 1.5}
        c: {type: string, minLength: 2, maxLength: 4, pattern: "^[a-z]+$", default: abc}
        d: {type: string, enum: [x, y], default: y}
        e: {type: [string, "null"], default: null}
        f: {type: boolean, default: false}
        g: {type: number, default: 1000000.0}
        h: {type: string, minLength: 3, maxLength: 3, default: ééé}
        i: {type: string, enum: [x, y], const: x, default: x}
        j: {type: number, minimum: 0, const: 0.5, default: 5e-1}
        k: {type: boolean, const: true}
        l: {type: [string, "null"], const: null}
`, 1)
	if _, err := Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
}

func TestCheckAcceptsAnOperationIDOf128Bytes(t *testing.T) {
	id := "g" + strings.Repeat("a", 127)
	doc := strings.Replace(servedThings, "operationId: getThing", "operationId: "+id, 1)
	if spec, err := Check([]byte(doc)); err != nil || spec.Operations[id].Path == "" {
		t.Errorf("%v", err)
	}
}

func TestCheckReadsTheServedDocument(t *testing.T) {
	doc := strings.Replace(servedThings, "paths:\n", "paths:\n"+listThings, 1)
	doc = strings.Replace(doc, "  version: 1.2.0\n", "  version: 1.2.0\n  x-ob-built: \"2026-12-09\"\n", 1)
	spec, err := Check([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Operation{"getThing": {"GET", "/v1/things/{id}"}, "listThings": {"GET", "/v1/things"}}
	if spec.Title != "Things" || spec.Version != "1.2.0" || spec.Built != "2026-12-09" || spec.BasePath != "/api" || fmt.Sprint(spec.Operations) != fmt.Sprint(want) {
		t.Fatalf("read %+v", spec)
	}
}

// What the YAML holds is refused as written, and the envelope and the
// models as the gateway reads them.
func TestCheckRefusesWhatTheGatewayCannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		old, new, want string
		once           bool
	}{
		"an anchor":                                {"    Thing:\n", "    Thing: &t\n", "anchor &t: a served document has no YAML anchors, aliases, << or tags", false},
		"an alias":                                 {"        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n    Base: &t {type: string}\n    Other: *t\n", "alias *t", false},
		"a merge":                                  {"        size: {type: integer, minimum: 1}\n", "        size: {<<: {type: integer}, minimum: 1}\n", "<<: a served document", false},
		"a repeated key":                           {"  title: Things\n", "  title: Things\n  title: Others\n", "title is written twice", false},
		"a $ref elsewhere":                         {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "things.yaml#/components/schemas/Thing"}`, `$ref "things.yaml#/components/schemas/Thing" is not the document's own`, false},
		"a nested $ref":                            {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "#/components/schemas/Thing/properties/id"}`, "is not the document's own", false},
		"an escaped $ref":                          {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "#/components/schemas/Th%69ng"}`, "is not the document's own", false},
		"a bad build day":                          {"  version: 1.2.0\n", "  version: 1.2.0\n  x-ob-built: soon\n", "#/info/x-ob-built: is the day the app was built", false},
		"a limit that isn't a number":              {"size: {type: integer, minimum: 1}", `size: {type: integer, minimum: "1"}`, "#/components/schemas/Thing/properties/size/minimum: must be a number", false},
		"a missing shared response":                {`"404": {$ref: "#/components/responses/NotFound"}`, `"404": {$ref: "#/components/responses/Gone"}`, "#/paths/~1v1~1things~1{id}/get/responses/404/$ref: names no shared response", false},
		"a $ref to no model":                       {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "#/components/schemas/Gone"}`, "#/paths/~1v1~1things~1{id}/get/responses/200/content/application~1json/schema/properties/data/$ref: names no model", false},
		"a tag":                                    {"  title: Things\n", "  title: !!str Things\n", "tag !!str: a served document has no YAML anchors, aliases, << or tags", false},
		"a binary key":                             {"      operationId: getThing\n", "      operationId: getThing\n      !!binary JHJlZg==: x\n", "tag !!binary", false},
		"a status in hex":                          {"        \"200\":\n", "        0xC8:\n", "key 0xC8: a key is text, or a status written as digits", false},
		"a status written twice":                   {"        \"200\":\n", "        200:\n          description: Again.\n        \"200\":\n", "200 is written twice", false},
		"a status with a leading zero":             {"        \"200\":\n", "        0310:\n", "key 0310: a key is text, or a status written as digits", false},
		"a number JSON cannot hold":                {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: .inf}", ".inf is not a JSON number", false},
		"a description for no enum value":          {"born: {type: string, format: date, examples: [2026-01-01]}", "born: {type: string, enum: [a], x-enum-descriptions: {b: B}}", "x-enum-descriptions/b: describes no value of the enum", false},
		"a payload outside the envelope":           {"              schema:\n                type: object\n                required: [data, meta]\n                properties:\n                  data: {$ref: \"#/components/schemas/Thing\"}\n                  meta: {$ref: \"#/components/schemas/Meta\"}\n", "              schema: {$ref: \"#/components/schemas/Thing\"}\n", "200/content/application~1json/schema: a response's content is the platform envelope", false},
		"an envelope with more than data and meta": {"                  meta: {$ref: \"#/components/schemas/Meta\"}\n", "                  meta: {$ref: \"#/components/schemas/Meta\"}\n                  more: {type: string}\n", "a response's content is the platform envelope: an object of a required data and meta", false},
		"an envelope whose data is optional":       {"required: [data, meta]", "required: [meta]", "a response's content is the platform envelope: an object of a required data and meta", false},
		"a page's meta on an answer":               {"                  meta: {$ref: \"#/components/schemas/Meta\"}\n", "                  meta: {$ref: \"#/components/schemas/PageMeta\"}\n", "schema/properties/meta: this response's meta is {$ref: '#/components/schemas/Meta'}", false},
		"a payload of the envelope's own":          {"data: {$ref: \"#/components/schemas/Thing\"}", "data: {$ref: \"#/components/schemas/ErrorEnvelope\"}", "uses the platform's ErrorEnvelope, which only the envelope holds", false},
		"a 4xx without the error envelope":         {"      content:\n        application/json:\n          schema: {$ref: \"#/components/schemas/ErrorEnvelope\"}\n", "", "#/components/responses/NotFound/content: an error response's content is the platform's error envelope", true},
		"a 4xx with a payload":                     {"schema: {$ref: \"#/components/schemas/ErrorEnvelope\"}", "schema: {$ref: \"#/components/schemas/Thing\"}", "an error response's content is the platform's error envelope", true},
		"an unknown keyword":                       {"        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1, allOf: [{type: integer}]}\n", "allOf is not supported here", false},
		"a platform model rewritten":               {"    Meta:\n      type: object\n", "    Meta:\n      type: object\n      required: [trace_id]\n", "#/components/schemas/Meta: is the platform's Meta; write it as platform.yaml does", false},
		"no Meta for the envelope":                 {metaModelYAML, "", "names Meta, which the document does not hold", false},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(servedThings, c.old) {
				t.Fatalf("no %q", c.old)
			}
			_, err := Check([]byte(strings.Replace(servedThings, c.old, c.new, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			if c.once && err != nil && strings.Contains(err.Error(), "\n") {
				t.Errorf("reported more than once: %v", err)
			}
		})
	}
}

// A platform model used outside the envelope is refused for that use alone,
// not for the platform models it holds.
func TestCheckRefusesAPlatformModelOutsideTheEnvelopeOnce(t *testing.T) {
	doc := strings.Replace(servedThings, "data: {$ref: \"#/components/schemas/Thing\"}", "data: {$ref: \"#/components/schemas/ErrorEnvelope\"}", 1)
	_, err := Check([]byte(doc))
	if err == nil || strings.Count(err.Error(), "uses the platform's") != 1 {
		t.Errorf("got %v", err)
	}
}

// The profile's rules for names, paths, params, statuses and schemas.
func TestCheckRefusesWhatTheProfileHasNoPlaceFor(t *testing.T) {
	get := "      operationId: getThing\n"
	idParam := "        - {name: id, in: path, required: true, schema: {type: string, format: id}}\n"
	size := "        size: {type: integer, minimum: 1}\n"
	for name, c := range map[string]struct{ old, new, want string }{
		"OpenAPI 3.0":                      {"openapi: 3.1.0\n", "openapi: 3.0.3\n", "#/openapi: the document is OpenAPI 3.1"},
		"a version that isn't semver":      {"  version: 1.2.0\n", "  version: v1.2\n", "#/info/version: is the app's version"},
		"a base path with a slash":         {"  - url: /api\n", "  - url: /api/\n", "#/servers/0/url: is empty or an absolute path"},
		"a relative path":                  {"  /v1/things/{id}:\n", "  v1/things/{id}:\n", "a path is absolute, of plain segments and {name} placeholders"},
		"an operationId in snake_case":     {get, "      operationId: get_thing\n", "operation IDs are camelCase"},
		"no operationId":                   {get, "", "needs an operationId"},
		"an operationId too long":          {get, "      operationId: g" + strings.Repeat("a", 128) + "\n", "an operation ID is at most 128 bytes"},
		"a route served twice":             {"paths:\n", "paths:\n  /v1/things/{key}:\n    get:\n      operationId: findThing\n      parameters:\n        - {name: key, in: path, required: true, schema: {type: string}}\n      responses: {\"204\": {description: Done.}}\n", "GET /v1/things/{key} is already served by"},
		"a param in camelCase":             {idParam, idParam + "        - {name: pageSize, in: query, schema: {type: integer}}\n", "parameter names are snake_case"},
		"a param declared twice":           {idParam, idParam + idParam, "path.id is declared twice"},
		"a reserved header":                {idParam, idParam + "        - {name: Authorization, in: header, schema: {type: string}}\n", "not a header an operation can declare"},
		"a cookie":                         {idParam, idParam + "        - {name: session, in: cookie, schema: {type: string}}\n", "/in: is query, path or header"},
		"an optional path param":           {idParam, "        - {name: id, in: path, schema: {type: string, format: id}}\n", "a path parameter is required"},
		"a placeholder with no param":      {idParam, "", "path placeholder {id} needs a path parameter"},
		"a path param not in the path":     {idParam, idParam + "        - {name: other, in: path, required: true, schema: {type: string}}\n", "path parameter other is not a placeholder"},
		"a GET with a body":                {idParam, idParam + "      requestBody: {content: {application/json: {schema: {type: object}}}}\n", "a GET operation has no body"},
		"a 600":                            {`"404": {$ref: "#/components/responses/NotFound"}`, "\"404\": {$ref: \"#/components/responses/NotFound\"}\n        \"600\": {description: Broken.}", "a response is keyed by its status"},
		"no 2xx":                           {"        \"200\":\n", "        \"302\":\n", "at least one 2xx response is required"},
		"an error code in camelCase":       {"`thing_not_found`", "`thingNotFound`", "codes are unique snake_case words"},
		"an error code twice":              {"`thing_not_found`: There is no thing with that ID.\"", "`thing_not_found`: Gone.\\n`thing_not_found`: Again.\"", "codes are unique snake_case words"},
		"a field in camelCase":             {size, size + "        bornAt: {type: string}\n", "field names are snake_case"},
		"a model in snake_case":            {"    Thing:\n", "    thing_x: {type: object, properties: {id: {type: string}}}\n    Thing:\n", "model names are PascalCase"},
		"an unused model":                  {"    Thing:\n", "    Spare: {type: object}\n    Thing:\n", "model Spare: no operation uses it"},
		"a type of none":                   {size, "        size: {type: whole}\n", "whole is not a type here"},
		"an unknown format":                {"{type: string, format: id}}\n", "{type: string, format: colour}}\n", "colour is not a format of the profile"},
		"a pattern that isn't one":         {size, size + "        code: {type: string, pattern: \"(\"}\n", "is not a regular expression"},
		"an empty enum":                    {size, size + "        kind: {type: string, enum: []}\n", "an enum needs at least one value"},
		"an enum value twice":              {size, size + "        kind: {type: string, enum: [a, a]}\n", "enum values are unique and not empty"},
		"no value within bounds":           {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: 5, maximum: 2}", "no value is within its bounds"},
		"an exclusive bound and not":       {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: 1, exclusiveMinimum: 0}", "takes minimum or exclusiveMinimum"},
		"lengths no string has":            {size, size + "        code: {type: string, minLength: 3, maxLength: 2}\n", "no value is within its bounds"},
		"a zero multipleOf":                {"size: {type: integer, minimum: 1}", "size: {type: integer, multipleOf: 0}", "multipleOf: must be greater than 0"},
		"unique objects":                   {size, size + "        parts: {type: array, uniqueItems: true, items: {type: object}}\n", "unique holds an array of scalars"},
		"a required field's default":       {"      required: [id]\n      properties:\n        id: {type: string, format: id}\n        born: {type: string, format: date, examples: [2026-01-01]}\n        size: {type: integer, minimum: 1}\n", "      required: [id, size]\n      properties:\n        id: {type: string, format: id}\n        born: {type: string, format: date, examples: [2026-01-01]}\n        size: {type: integer, minimum: 1, default: 2}\n", "a required field has no default"},
		"an unused shared response":        {"  responses:\n    NotFound:\n", "  responses:\n    Spare: {description: Spare.}\n    NotFound:\n", "shared response Spare: no operation uses it"},
		"an x-ob- key in mixed case":       {"      x-ob-permissions: [api.things.read]\n", "      x-Ob-permissions: [api.things.read]\n", "x-Ob-permissions is not supported here"},
		"a forwarded-for header":           {idParam, idParam + "        - {name: X-Forwarded-For, in: header, schema: {type: string}}\n", "not a header an operation can declare"},
		"a path with an empty segment":     {"  /v1/things/{id}:\n", "  /v1//things/{id}:\n", "a path is absolute, of plain segments"},
		"a path with a trailing slash":     {"  /v1/things/{id}:\n", "  /v1/things/{id}/:\n", "a path is absolute, of plain segments"},
		"a pattern too long":               {size, size + "        code: {type: string, pattern: \"" + strings.Repeat("a", 513) + "\"}\n", "a pattern is at most 512 bytes"},
		"a pattern too complex":            {size, size + "        code: {type: string, pattern: \"(?:ab|cd|ef|gh|ij|kl|mn|op|qr|st){1000}\"}\n", "is too complex a regular expression"},
		"a required field's null default":  {"      required: [id]\n      properties:\n        id: {type: string, format: id}\n", "      required: [id]\n      properties:\n        id: {type: [string, \"null\"], format: id, default: null}\n", "a required field has no default"},
		"a path param's null default":      {idParam, "        - {name: id, in: path, required: true, schema: {type: [string, \"null\"], default: null}}\n", "a required parameter has no default"},
		"an upper-case X- key":             {get, get + "      X-Docs: hi\n", "X-Docs is not supported here"},
		"a placeholder inside a segment":   {"  /v1/things/{id}:\n", "  /v1/things/x{id}:\n", "a path is absolute, of plain segments and {name} placeholders"},
		"a placeholder with a suffix":      {"  /v1/things/{id}:\n", "  /v1/things/{id}.json:\n", "a path is absolute, of plain segments and {name} placeholders"},
		"a default of another type":        {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: 1, default: \"7\"}", "default: is not a number"},
		"a fraction for an integer":        {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: 1, default: 1.5}", "default: is not a whole number"},
		"a default under its minimum":      {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: 1, default: 0}", "default: is outside its minimum"},
		"a default at its exclusive bound": {"size: {type: integer, minimum: 1}", "size: {type: integer, exclusiveMaximum: 9, default: 9}", "default: is outside its exclusiveMaximum"},
		"a default off its multiple":       {"size: {type: integer, minimum: 1}", "size: {type: number, multipleOf: 0.25, default: 1.3}", "default: is not a multiple of 0.25"},
		"a string default as a number":     {size, size + "        code: {type: string, default: 7}\n", "default: is not a string"},
		"a default outside the enum":       {size, size + "        kind: {type: string, enum: [a, b], default: c}\n", "\"c\" is not one of the enum's values"},
		"a default too short":              {size, size + "        code: {type: string, minLength: 3, default: ab}\n", "default: is shorter than minLength"},
		"a default too long":               {size, size + "        code: {type: string, maxLength: 1, default: ab}\n", "default: is longer than maxLength"},
		"a default off the pattern":        {size, size + "        code: {type: string, pattern: \"^[a-z]+$\", default: AB}\n", "default: does not match the pattern"},
		"a boolean default as text":        {size, size + "        on: {type: boolean, default: \"yes\"}\n", "default: is not true or false"},
		"a null default, not nullable":     {size, size + "        note: {type: string, default: null}\n", "default: is null, and the schema is not nullable"},
		"a const of another type":          {size, size + "        code: {type: string, const: 7}\n", "const: is not a string"},
		"a const outside the enum":         {size, size + "        kind: {type: string, enum: [a, b], const: c}\n", "const: \"c\" is not one of the enum's values"},
		"a const under its minimum":        {"size: {type: integer, minimum: 1}", "size: {type: integer, minimum: 1, const: 0}", "const: is outside its minimum"},
		"a const off the pattern":          {size, size + "        code: {type: string, pattern: \"^[a-z]+$\", const: AB}\n", "const: does not match the pattern"},
		"a null const, not nullable":       {size, size + "        note: {type: string, const: null}\n", "const: is null, and the schema is not nullable"},
		"a default other than the const":   {size, size + "        kind: {type: string, const: a, default: b}\n", "default: is not the const"},
		"a const on an array":              {size, size + "        tags: {type: array, items: {type: string}, const: [a]}\n", "const is not supported here"},
		"a const on an object":             {size, size + "        box: {type: object, const: {}}\n", "const is not supported here"},
		"a required param's default":       {idParam, "        - {name: id, in: path, required: true, schema: {type: string, default: x}}\n", "a required parameter has no default"},
		"a description twice":              {idParam, "        - {name: id, in: path, required: true, description: The ID., schema: {type: string, description: Its ID.}}\n", "description is set here and on the schema; keep one"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(servedThings, c.old) {
				t.Fatalf("no %q", c.old)
			}
			refuses(t, strings.Replace(servedThings, c.old, c.new, 1), c.want)
		})
	}
}

func TestCheckRefusesAPageThatIsNotOne(t *testing.T) {
	doc := strings.Replace(servedThings, "paths:\n", "paths:\n"+listThings, 1)
	if _, err := Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	limit := "        - {name: limit, in: query, schema: {type: integer}}\n"
	for name, c := range map[string]struct{ old, new, want string }{
		"an answer's meta": {"meta: {$ref: \"#/components/schemas/PageMeta\"}}}}}", "meta: {$ref: \"#/components/schemas/Meta\"}}}}}", "this response's meta is {$ref: '#/components/schemas/PageMeta'}"},
		"one item":         {"data: {type: array, items: {$ref: \"#/components/schemas/Thing\"}}", "data: {$ref: \"#/components/schemas/Thing\"}", "schema/properties/data: a page's data is the array of its items"},
		"no content":       {"          content: {application/json: {schema: {type: object, required: [data, meta], properties: {data: {type: array, items: {$ref: \"#/components/schemas/Thing\"}}, meta: {$ref: \"#/components/schemas/PageMeta\"}}}}}\n", "", "a paginated operation returns a page"},
		"no limit":         {limit, "", "a paginated operation declares the query parameter limit"},
		"a POST":           {"  /v1/things:\n    get:\n", "  /v1/things:\n    post:\n", "a paginated operation is a GET"},
		"no 200":           {"        \"200\":\n          description: A page.\n", "        \"206\":\n          description: A page.\n", "a paginated operation's 200 response is its page"},
	} {
		if !strings.Contains(doc, c.old) {
			t.Fatalf("%s: no %q", name, c.old)
		}
		if _, err := Check([]byte(strings.Replace(doc, c.old, c.new, 1))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestCheckChecksAOneOfsModels(t *testing.T) {
	shape := "    Shape:\n      oneOf: [{$ref: \"#/components/schemas/Thing\"}, %s]\n      discriminator: {propertyName: id, mapping: {a: \"#/components/schemas/Thing\", b: %s}}\n"
	user := "        size: {type: integer, minimum: 1}\n        shape: {$ref: \"#/components/schemas/Shape\"}\n"
	other := "    Other: {type: object, properties: {id: {type: string}}}\n"
	for name, c := range map[string]struct{ second, mapped, models, want string }{
		"a model listed twice":        {`{$ref: "#/components/schemas/Thing"}`, `"#/components/schemas/Thing"`, "", `lists "#/components/schemas/Thing" twice`},
		"a mapping outside the oneOf": {`{$ref: "#/components/schemas/Third"}`, `"#/components/schemas/Other"`, other + "    Third: {type: object, properties: {id: {type: string}}}\n", `names "#/components/schemas/Other", which is not one of the oneOf's models`},
		"a variant without the key":   {`{$ref: "#/components/schemas/Keyless"}`, `"#/components/schemas/Keyless"`, "    Keyless: {type: object, properties: {name: {type: string}}}\n", "names Keyless, which has no id property"},
		"well formed":                 {`{$ref: "#/components/schemas/Other"}`, `"#/components/schemas/Other"`, other, ""},
	} {
		doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", user, 1)
		doc = strings.Replace(doc, "    Thing:\n", fmt.Sprintf(shape, c.second, c.mapped)+c.models+"    Thing:\n", 1)
		_, err := Check([]byte(doc))
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestCheckRefusesAnOperationIDTwice(t *testing.T) {
	twice := "  /v1/others/{id}:\n    get:\n      operationId: getThing\n      parameters:\n        - {name: id, in: path, required: true, schema: {type: string}}\n      responses: {\"204\": {description: Done.}}\n"
	refuses(t, strings.Replace(servedThings, "paths:\n", "paths:\n"+twice, 1), "operationId getThing is used twice")
}

func TestCheckRefusesA4xxWhenTheDocumentHasNoErrorEnvelope(t *testing.T) {
	refuses(t, servedThings[:strings.Index(servedThings, "    ErrorEnvelope:\n")], "names ErrorEnvelope, which the document does not hold")
}

func TestCheckRefusesAOneOfOfNoneOrItself(t *testing.T) {
	user := "        size: {type: integer, minimum: 1}\n        shape: {$ref: \"#/components/schemas/Shape\"}\n"
	for name, c := range map[string]struct{ models, want string }{
		"no variants": {"    Shape:\n      oneOf: []\n      discriminator: {propertyName: kind, mapping: {}}\n",
			"maps each discriminator value to one of the oneOf's models"},
		"a variant in itself": {"    Shape:\n      oneOf: [{$ref: \"#/components/schemas/Node\"}]\n      discriminator: {propertyName: kind, mapping: {n: \"#/components/schemas/Node\"}}\n" +
			"    Node:\n      type: object\n      properties:\n        kind: {type: string}\n        child:\n          oneOf: [{$ref: \"#/components/schemas/Node\"}]\n          discriminator: {propertyName: kind, mapping: {n: \"#/components/schemas/Node\"}}\n",
			"names Node, which contains itself through a oneOf"},
	} {
		doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", user, 1)
		doc = strings.Replace(doc, "    Thing:\n", c.models+"    Thing:\n", 1)
		if _, err := Check([]byte(doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// A refusal past its first problems costs no more per problem, however long
// its locations: a deep schema of long names holding many unknown keys.
func TestCheckRefusesManyProblemsCheaply(t *testing.T) {
	var b strings.Builder
	b.WriteString(strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n        deep: {$ref: \"#/components/schemas/Deep\"}\n", 1))
	b.WriteString("    Deep: ")
	for level := 0; level < 60; level++ {
		b.WriteString("{type: object, properties: {n" + strings.Repeat("a", 250) + ": ")
	}
	b.WriteString("{type: string")
	for i := 0; i < 50_000; i++ {
		fmt.Fprintf(&b, ", k%d: 0", i)
	}
	b.WriteString("}" + strings.Repeat("}}", 60) + "\n")
	if b.Len() > MaxSize {
		t.Fatalf("%d bytes, over the cap", b.Len())
	}
	measured(t, 500*time.Millisecond, 300, func() { _, _ = Check([]byte(b.String())) })
}

// Many distinct patterns, each within its own bound, spend the document's
// budget as they cost to compile.
func TestCheckChargesEachPatternsProgram(t *testing.T) {
	var b strings.Builder
	b.WriteString(servedThings)
	b.WriteString("    Many:\n      type: object\n      properties:\n")
	for i := 0; i < 2_000; i++ {
		fmt.Fprintf(&b, "        p%d: {type: string, pattern: \"(?:ab|cd|ef|gh|ij|kl|mn|op|qr|%d){300}\"}\n", i, i)
	}
	within(t, "2000 patterns", time.Second, func() { refuses(t, b.String(), "the definition is too large") })
}

func TestIsOpenAPI(t *testing.T) {
	for raw, want := range map[string]bool{
		servedThings:                       true,
		`{"openapi": "3.1.0"}`:             true,
		`{"format": "openbyte.api/2"}`:     false,
		"<!doctype html><title>x</title>":  false,
		"# a comment\n\nopenapi: 3.1.0\n":  true,
		"<pre>\nopenapi: 3.1.0\n</pre>\n":  false,
		"":                                 false,
		"---\nopenapi: 3.1.0\n":            true,
		"---\n---\nopenapi: 3.1.0\n":       false,
		"%YAML 1.2\n---\nopenapi: 3.1.0\n": true,
		"\uFEFFopenapi: 3.1.0\n":           true,
		"---\n%YAML 1.2\nopenapi: 3.1.0\n": false,
	} {
		if got := IsOpenAPI([]byte(raw)); got != want {
			t.Errorf("IsOpenAPI(%.30q) = %v", raw, got)
		}
	}
}

func TestADocumentIsServedAsYAMLWithItsBuildDay(t *testing.T) {
	built := time.Date(2026, 12, 9, 23, 0, 0, 0, time.FixedZone("behind", -2*3600))
	handler, err := Handler([]byte(servedThings), built)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/_kubex/api", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != ContentType || !strings.Contains(w.Body.String(), "x-ob-built: \"2026-12-10\"") {
		t.Fatalf("served %d %s\n%s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	if !strings.Contains(w.Body.String(), "\ninfo:\n  title: Things\n") {
		t.Errorf("served without two-space indents:\n%s", w.Body)
	}
	if spec, err := Check(w.Body.Bytes()); err != nil || spec.Built != "2026-12-10" {
		t.Fatalf("checked %+v, %v", spec, err)
	}
	for method, want := range map[string]int{http.MethodHead: http.StatusOK, http.MethodPost: http.StatusMethodNotAllowed} {
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "/_kubex/api", nil))
		if w.Code != want {
			t.Errorf("%s answered %d", method, w.Code)
		}
	}
}

func TestAHandlerRefusesADocumentItCannotServe(t *testing.T) {
	own := strings.Replace(servedThings, "  version: 1.2.0\n", "  version: 1.2.0\n  x-ob-built: \"2026-01-01\"\n", 1)
	if _, err := Handler([]byte(own), time.Now()); err == nil || !strings.Contains(err.Error(), "info.x-ob-built is the platform's") {
		t.Errorf("an app's build day: %v", err)
	}
	invalid := strings.Replace(servedThings, "operationId: getThing", "operationId: get_thing", 1)
	if _, err := Handler([]byte(invalid), time.Now()); err == nil {
		t.Error("served an invalid document")
	}
}

// chainedVariants is a served document whose models each hold props
// oneOf fields naming the next model, depth models deep.
func chainedVariants(depth, props int) string {
	var b strings.Builder
	b.WriteString(strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n        chain: {$ref: \"#/components/schemas/M0\"}\n", 1))
	for i := 0; i <= depth; i++ {
		fmt.Fprintf(&b, "    M%d:\n      type: object\n      required: [t]\n      properties:\n        t: {type: string, enum: [m%d]}\n", i, i)
		if i == depth {
			continue
		}
		for p := 0; p < props; p++ {
			fmt.Fprintf(&b, "        p%d:\n          oneOf: [{$ref: \"#/components/schemas/M%d\"}]\n          discriminator: {propertyName: t, mapping: {m%d: \"#/components/schemas/M%d\"}}\n", p, i+1, i+1, i+1)
		}
	}
	return b.String()
}

// within fails the test when check takes longer than most.
func within(t *testing.T, name string, most time.Duration, check func()) {
	t.Helper()
	start := time.Now()
	check()
	if elapsed := time.Since(start); elapsed > most {
		t.Errorf("%s took %v", name, elapsed)
	}
}

// A small document whose variants multiply as they nest is refused quickly.
func TestCheckRefusesADocumentThatMultiplies(t *testing.T) {
	within(t, "a chain", time.Second, func() {
		_, err := Check([]byte(chainedVariants(12, 8)))
		if err == nil || !strings.Contains(err.Error(), "the definition is too large: more than 250000 values") || strings.Count(err.Error(), "more than 250000") != 1 {
			t.Errorf("got %v", err)
		}
	})
	if _, err := Check([]byte(chainedVariants(2, 2))); err != nil {
		t.Errorf("a small chain: %v", err)
	}
}

// A reply too large to be a bundled API is refused before it is parsed, and
// IsOpenAPI reads only the openapi key.
func TestCheckRefusesADocumentTooLargeToRead(t *testing.T) {
	huge := servedThings + "x-pad: [" + strings.Repeat("0,", MaxSize/2) + "0]\n"
	if !IsOpenAPI([]byte(huge)) {
		t.Error("not recognised as OpenAPI")
	}
	refuses(t, huge, "an OpenAPI document is at most 1024 KiB")
}

// distinctValues are n enum values, each once.
func distinctValues(n int) string {
	values := make([]string, n)
	for i := range values {
		values[i] = fmt.Sprintf("a%d", i)
	}
	return strings.Join(values, ",")
}

// pathsUsing are n GET operations whose 404 is the shared NotFound.
func pathsUsing(n int) string {
	var paths strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&paths, "  /v1/things%d:\n    get:\n      operationId: getThing%d\n      tags: [things]\n      responses:\n        \"204\": {description: Done.}\n        \"404\": {$ref: \"#/components/responses/NotFound\"}\n", i, i)
	}
	return paths.String()
}

// A heavy variant used many times over, a long shared response used by many
// operations, a long string carried by either, and a large document are
// refused as the chain of variants is.
func TestCheckRefusesAWrittenOutDocumentTooLarge(t *testing.T) {
	big := strings.Repeat("a", 400_000)
	heavy := strings.Replace(chainedVariants(5, 4), "        t: {type: string, enum: [m5]}\n", "        t: {type: string, enum: [m5]}\n        big: {type: string, enum: ["+distinctValues(3000)+"]}\n", 1)
	var codes strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&codes, "        `e%04d`: x\n", i)
	}
	many := strings.Replace(servedThings, "      description: \"`thing_not_found`: There is no thing with that ID.\"\n", "      description: |-\n"+codes.String(), 1)
	many = strings.Replace(many, "paths:\n", "paths:\n"+pathsUsing(500), 1)
	variant := strings.Replace(chainedVariants(5, 4), "        t: {type: string, enum: [m5]}\n", "        t: {type: string, enum: [m5]}\n        note: {type: string, default: "+big+"}\n", 1)
	line := strings.Replace(servedThings, "paths:\n", "paths:\n"+pathsUsing(300), 1)
	line = strings.Replace(line, "description: \"`thing_not_found`: There is no thing with that ID.\"", "description: \"`thing_not_found`: "+big+"\"", 1)
	huge := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n",
		"        size: {type: integer, minimum: 1}\n        kind: {type: string, enum: ["+strings.Repeat("a,", maxValues)+"a]}\n", 1)
	for name, doc := range map[string]string{
		"a heavy variant": heavy, "a shared response's many lines": many, "a long default in a variant": variant,
		"a long shared error line": line, "a large document": huge,
	} {
		within(t, name, 2*time.Second, func() { refuses(t, doc, "the definition is too large") })
	}
}

// Reading a document costs time linear in its size, however its values are
// arranged: 75k keys in one mapping, or many uses of one heavy model once
// the budget is spent.
func TestCheckReadsInLinearTime(t *testing.T) {
	var keys strings.Builder
	keys.WriteString(servedThings + "x-pad:\n")
	for i := 0; i < 75_000; i++ {
		fmt.Fprintf(&keys, "  k%d: 0\n", i)
	}
	var fanout strings.Builder
	fanout.WriteString(strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n        shape: {$ref: \"#/components/schemas/Shape\"}\n", 1))
	fanout.WriteString("    Heavy:\n      type: object\n      required: [kind]\n      properties:\n        kind: {type: string}\n      x-pad: [" + strings.Repeat("0,", 200_000) + "0]\n")
	fanout.WriteString("    Shape:\n      oneOf: [{$ref: \"#/components/schemas/Heavy\"}]\n      discriminator:\n        propertyName: kind\n        mapping:\n")
	for i := 0; i < 13_900; i++ {
		fmt.Fprintf(&fanout, "          v%d: \"#/components/schemas/Heavy\"\n", i)
	}
	for name, doc := range map[string]string{"75k keys": keys.String(), "a fan-out to a heavy model": fanout.String()} {
		if len(doc) > MaxSize {
			t.Fatalf("%s is %d bytes, over the cap", name, len(doc))
		}
		within(t, name, time.Second, func() { _, _ = Check([]byte(doc)) })
	}
}

// A refusal lists the first problems, cut short, and counts the rest.
func TestCheckListsABoundedRefusal(t *testing.T) {
	var keys strings.Builder
	keys.WriteString(servedThings + "x-pad:\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&keys, "  !!str k%d%s: x\n", i, strings.Repeat("k", 200))
	}
	_, err := Check([]byte(keys.String()))
	if err == nil || strings.Count(err.Error(), "\n") != maxProblems || !strings.HasSuffix(err.Error(), "and 90 more") || len(err.Error()) > 3000 {
		t.Errorf("got %d bytes:\n%v", len(fmt.Sprint(err)), err)
	}
	refuses(t, "- openapi: 3.1.0\n- info: {}\n", "not a YAML mapping")
	long := strings.Repeat("k", 200)
	_, err = Check([]byte(servedThings + "x-pad:\n  " + long + ": 1\n  " + long + ": 2\n"))
	if err == nil || !strings.Contains(err.Error(), "is written twice") || len(err.Error()) > 300 {
		t.Errorf("a long key written twice: %.300v", err)
	}
}

func TestCheckRefusesDepthAndMoreDocuments(t *testing.T) {
	deep := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n",
		"        size: {type: integer, minimum: 1}\n        nest: "+strings.Repeat("{type: array, items: ", 100)+"{type: string}"+strings.Repeat("}", 100)+"\n", 1)
	refuses(t, deep, "a schema nests more than 64 deep")
	refuses(t, servedThings+"---\nopenapi: 3.1.0\n", "a served document is one YAML document")
}

// measured runs check and fails the test when it takes longer than most or
// allocates more than megabytes.
func measured(t *testing.T, most time.Duration, megabytes uint64, check func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	check()
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; elapsed > most || allocated > megabytes<<20 {
		t.Errorf("took %v and %d MB", elapsed, allocated>>20)
	}
}

// A long key is refused before its length is repeated under every location
// below it.
func TestCheckRefusesALongKeyCheaply(t *testing.T) {
	var b strings.Builder
	b.WriteString(servedThings)
	b.WriteString("    ? L" + strings.Repeat("a", 300_000) + "\n    : type: object\n      properties:\n")
	for i := 0; i < 14_000; i++ {
		fmt.Fprintf(&b, "        p%d: {type: string}\n", i)
	}
	if b.Len() > MaxSize {
		t.Fatalf("%d bytes, over the cap", b.Len())
	}
	measured(t, 500*time.Millisecond, 200, func() { refuses(t, b.String(), fmt.Sprintf("a key is at most %d bytes", maxKeyLength)) })
}

// A deep schema of long names costs its locations, so one built to repeat
// them is refused quickly.
func TestCheckChargesLongLocations(t *testing.T) {
	var b strings.Builder
	b.WriteString(strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n        deep: {$ref: \"#/components/schemas/Deep\"}\n", 1))
	b.WriteString("    Deep: ")
	for level := 0; level < 40; level++ {
		b.WriteString("{type: object, properties: {n" + strings.Repeat("a", 250) + ": ")
	}
	b.WriteString("{type: object, properties: {")
	for i := 0; i < 20_000; i++ {
		fmt.Fprintf(&b, "p%d: {type: string}, ", i)
	}
	b.WriteString("}}" + strings.Repeat("}}", 40) + "\n")
	if b.Len() > MaxSize {
		t.Fatalf("%d bytes, over the cap", b.Len())
	}
	measured(t, 500*time.Millisecond, 300, func() { refuses(t, b.String(), "the definition is too large") })
}

// A float is read as encoding/json writes it, so a whole one stays whole.
func TestDecodeReadsFloatsAsJSONWritesThem(t *testing.T) {
	doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n        weight: {type: number, default: 1000000.0, maximum: 0.5e7}\n        ratio: {type: number, default: 0.5}\n", 1)
	values, err := Decode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	thing := values["components"].(map[string]any)["schemas"].(map[string]any)["Thing"].(map[string]any)["properties"].(map[string]any)
	weight, ratio := thing["weight"].(map[string]any), thing["ratio"].(map[string]any)
	if weight["default"] != json.Number("1000000") || weight["maximum"] != json.Number("5000000") || ratio["default"] != json.Number("0.5") {
		t.Errorf("weight %v, ratio %v", weight, ratio)
	}
}

// A document opening with a byte order mark and a --- marker is read as any
// other; one with a YAML directive is refused as such.
func TestCheckReadsADocumentsPreamble(t *testing.T) {
	served := "\uFEFF---\n" + servedThings
	if !IsOpenAPI([]byte(served)) {
		t.Fatal("not recognised")
	}
	if _, err := Check([]byte(served)); err != nil {
		t.Fatal(err)
	}
	directed := "%YAML 1.2\n---\n" + servedThings
	if !IsOpenAPI([]byte(directed)) {
		t.Fatal("a directive: not recognised")
	}
	refuses(t, directed, "a served document has no YAML directives")
	quoted := strings.Replace(servedThings, "  title: Things\n", "  title: \"Cat\n%dog\"\n", 1)
	if _, err := Check([]byte(quoted)); err != nil {
		t.Errorf("a %% in a quoted string: %v", err)
	}
}

func TestThePlatformFileHoldsTheEnvelopesModels(t *testing.T) {
	for _, name := range []string{MetaName, PageMetaName, ErrorEnvelopeName} {
		if platformSchemas[name] == nil {
			t.Errorf("no %s", name)
		}
	}
	if len(platformSchemas) != 3 {
		t.Errorf("%d models", len(platformSchemas))
	}
}
