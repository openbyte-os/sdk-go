package apidef

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

const servedThings = `openapi: 3.1.0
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
    Meta: {type: object}
    PageMeta:
      type: object
      required: [has_more]
      properties:
        has_more: {type: boolean}
        next_cursor: {type: [string, "null"]}
    ErrorEnvelope:
      type: object
      required: [error, meta]
      properties:
        error: {type: object, required: [code], properties: {code: {type: string}, message: {type: string}}}
        meta: {$ref: "#/components/schemas/Meta"}
`

func TestParseOpenAPIReadsTheServedDocument(t *testing.T) {
	api, err := ParseOpenAPI([]byte(servedThings))
	if err != nil {
		t.Fatal(err)
	}
	get := api.Operations["getThing"]
	if api.Format != FormatAPI || api.AppVersion != "1.2.0" || api.BasePath != "/api" || get == nil ||
		get.Path != "/v1/things/{id}" || get.Errors[0].Code != "thing_not_found" || get.Params[0].Since != "1.2.0" {
		t.Fatalf("read %+v", api)
	}
	if thing := api.Models["Thing"]; thing == nil || !thing.Field("id").Required || thing.Field("size").Required || *thing.Field("size").Min != 1 || string(thing.Field("born").Example) != `"2026-01-01"` || api.Models["ErrorEnvelope"] != nil || api.Models["Meta"] != nil || api.Models["PageMeta"] != nil || get.Responses["200"].Schema.Ref != "Thing" {
		t.Errorf("models %+v", api.Models)
	}
}

func TestParseOpenAPIRefuses(t *testing.T) {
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
		"a missing shared response":                {`"404": {$ref: "#/components/responses/NotFound"}`, `"404": {$ref: "#/components/responses/Gone"}`, "#/paths/~1v1~1things~1{id}/get/responses/404/$ref: names no shared response", true},
		"a page that names no model":               {"paths:\n", "paths:\n  /v1/things:\n    get:\n      operationId: listThings\n      tags: [things]\n      x-ob-paginated: true\n      parameters:\n        - {name: limit, in: query, schema: {type: integer}}\n        - {name: cursor, in: query, schema: {type: string}}\n      responses:\n        \"200\":\n          description: A page.\n          content: {application/json: {schema: {$ref: \"#/components/schemas/ThingPage\"}}}\n", "#/paths/~1v1~1things/get/responses/200/content/application~1json/schema/$ref: names no model", false},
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
		"a payload of the envelope's own":          {"data: {$ref: \"#/components/schemas/Thing\"}", "data: {$ref: \"#/components/schemas/Meta\"}", "uses the platform's Meta, which only the envelope holds", false},
		"a 4xx without the error envelope":         {"      content:\n        application/json:\n          schema: {$ref: \"#/components/schemas/ErrorEnvelope\"}\n", "", "#/components/responses/NotFound/content: a 4xx response's content is the platform's error envelope", true},
		"a 4xx with a payload":                     {"schema: {$ref: \"#/components/schemas/ErrorEnvelope\"}", "schema: {$ref: \"#/components/schemas/Thing\"}", "a 4xx response's content is the platform's error envelope", true},
		"an unknown keyword":                       {"        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1, allOf: [{type: integer}]}\n", "allOf is not supported here", false},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(servedThings, c.old) {
				t.Fatalf("no %q", c.old)
			}
			_, err := ParseOpenAPI([]byte(strings.Replace(servedThings, c.old, c.new, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			if c.once && err != nil && strings.Contains(err.Error(), "\n") {
				t.Errorf("reported more than once: %v", err)
			}
		})
	}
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

func TestAnOpenAPIDocumentIsServedAsYAMLWithItsBuildDay(t *testing.T) {
	built := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	handler, err := Handler([]byte(servedThings), built)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/_kubex/api", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/yaml" || !strings.Contains(w.Body.String(), "x-ob-built: \"2026-12-09\"") {
		t.Fatalf("served %d %s\n%s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	if !strings.Contains(w.Body.String(), "\ninfo:\n  title: Things\n") {
		t.Errorf("served without two-space indents:\n%s", w.Body)
	}
	served, err := ParseServed(w.Body.Bytes())
	if err != nil || served.Built != "2026-12-09" || served.Operations["getThing"] == nil {
		t.Fatalf("parsed %+v, %v", served, err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/_kubex/api", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST answered %d", w.Code)
	}
}

func TestAnOpenAPIHandlerRefuses(t *testing.T) {
	if _, err := Handler([]byte(servedThings), time.Now(), []byte("wasm")); err == nil || !strings.Contains(err.Error(), "names no transformer files") {
		t.Errorf("files: %v", err)
	}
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

// A small document whose variants multiply as they nest is refused quickly,
// before it is built out.
func TestParseOpenAPIRefusesADefinitionThatMultiplies(t *testing.T) {
	start := time.Now()
	_, err := ParseOpenAPI([]byte(chainedVariants(12, 8)))
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("took %v", elapsed)
	}
	if err == nil || !strings.Contains(err.Error(), "the definition is too large: more than 250000 values") || strings.Count(err.Error(), "more than 250000") != 1 {
		t.Errorf("got %v", err)
	}
	if _, err := ParseOpenAPI([]byte(chainedVariants(2, 2))); err != nil {
		t.Errorf("a small chain: %v", err)
	}
}

// A reply too large to be a bundled API is refused before it is parsed, and
// IsOpenAPI reads only the openapi key.
func TestParseOpenAPIRefusesADocumentTooLargeToRead(t *testing.T) {
	huge := servedThings + "x-pad: [" + strings.Repeat("0,", MaxOpenAPISize/2) + "0]\n"
	if !IsOpenAPI([]byte(huge)) {
		t.Error("not recognised as OpenAPI")
	}
	if _, err := ParseOpenAPI([]byte(huge)); err == nil || !strings.Contains(err.Error(), "an OpenAPI document is at most 1024 KiB") {
		t.Errorf("got %v", err)
	}
}

// A heavy variant used many times over, or a long shared error response
// used by many operations, is refused as the chain of variants is.
func TestParseOpenAPIRefusesAWrittenOutDefinitionTooLarge(t *testing.T) {
	heavy := chainedVariants(5, 4)
	heavy = strings.Replace(heavy, "        t: {type: string, enum: [m5]}\n", "        t: {type: string, enum: [m5]}\n        big: {type: string, enum: ["+strings.Repeat("a,", 3000)+"a]}\n", 1)
	many := strings.Replace(servedThings, "  responses:\n    NotFound:\n      description: \"`thing_not_found`: There is no thing with that ID.\"\n",
		"  responses:\n    NotFound:\n      description: |-\n"+strings.Repeat("        `thing_not_found`: Gone.\n", 2000), 1)
	var paths strings.Builder
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&paths, "  /v1/things%d:\n    get:\n      operationId: getThing%d\n      tags: [things]\n      responses:\n        \"200\": {description: Done.}\n        \"404\": {$ref: \"#/components/responses/NotFound\"}\n", i, i)
	}
	many = strings.Replace(many, "paths:\n", "paths:\n"+paths.String(), 1)
	for name, doc := range map[string]string{"a heavy variant": heavy, "a long shared response": many} {
		start := time.Now()
		_, err := ParseOpenAPI([]byte(doc))
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("%s took %v", name, elapsed)
		}
		if err == nil || !strings.Contains(err.Error(), "the definition is too large") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestParseOpenAPIRefusesALargeDocumentOrSharedSuccess(t *testing.T) {
	huge := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n",
		"        size: {type: integer, minimum: 1}\n        kind: {type: string, enum: ["+strings.Repeat("a,", maxValues)+"a]}\n", 1)
	var paths strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&paths, "  /v1/lists%d:\n    get:\n      operationId: getList%d\n      tags: [things]\n      responses:\n        \"200\": {$ref: \"#/components/responses/Big\"}\n", i, i)
	}
	shared := strings.Replace(servedThings, "paths:\n", "paths:\n"+paths.String(), 1)
	shared = strings.Replace(shared, "  responses:\n    NotFound:\n", "  responses:\n    Big:\n      description: A list.\n      content:\n        application/json:\n          schema: {type: object, required: [data, meta], properties: {data: {type: string, enum: ["+strings.Repeat("a,", 1000)+"a]}, meta: {$ref: \"#/components/schemas/Meta\"}}}\n    NotFound:\n", 1)
	for name, doc := range map[string]string{"a large document": huge, "a large shared success": shared} {
		if _, err := ParseOpenAPI([]byte(doc)); err == nil || !strings.Contains(err.Error(), "the definition is too large") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestParseOpenAPIChecksAOneOfsModels(t *testing.T) {
	shape := "    Shape:\n      oneOf: [{$ref: \"#/components/schemas/Thing\"}, %s]\n      discriminator: {propertyName: id, mapping: {a: \"#/components/schemas/Thing\", b: %s}}\n"
	user := "        size: {type: integer, minimum: 1}\n        shape: {$ref: \"#/components/schemas/Shape\"}\n"
	for name, c := range map[string]struct{ second, mapped, want string }{
		"a model listed twice":        {`{$ref: "#/components/schemas/Thing"}`, `"#/components/schemas/Thing"`, `lists "#/components/schemas/Thing" twice`},
		"a mapping outside the oneOf": {`{$ref: "#/components/schemas/Third"}`, `"#/components/schemas/Other"`, `names "#/components/schemas/Other", which is not one of the oneOf's models`},
	} {
		doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", user, 1)
		doc = strings.Replace(doc, "    Meta: {type: object}\n", fmt.Sprintf(shape, c.second, c.mapped)+"    Other: {type: object, properties: {id: {type: string}}}\n    Third: {type: object, properties: {id: {type: string}}}\n    Meta: {type: object}\n", 1)
		if _, err := ParseOpenAPI([]byte(doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// A long string costs by its length, so one carried by a variant or shared
// response used many times over is refused too.
func TestParseOpenAPIRefusesALongStringUsedManyTimes(t *testing.T) {
	big := strings.Repeat("a", 400_000)
	variant := strings.Replace(chainedVariants(5, 4), "        t: {type: string, enum: [m5]}\n", "        t: {type: string, enum: [m5]}\n        note: {type: string, default: "+big+"}\n", 1)
	var paths strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&paths, "  /v1/things%d:\n    get:\n      operationId: getThing%d\n      tags: [things]\n      responses:\n        \"200\": {description: Done.}\n        \"404\": {$ref: \"#/components/responses/NotFound\"}\n", i, i)
	}
	response := strings.Replace(servedThings, "paths:\n", "paths:\n"+paths.String(), 1)
	response = strings.Replace(response, "description: \"`thing_not_found`: There is no thing with that ID.\"", "description: \"`thing_not_found`: "+big+"\"", 1)
	for name, doc := range map[string]string{"a long default in a variant": variant, "a long shared error line": response} {
		start := time.Now()
		_, err := ParseOpenAPI([]byte(doc))
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("%s took %v", name, elapsed)
		}
		if err == nil || !strings.Contains(err.Error(), "the definition is too large") {
			t.Errorf("%s: got %.200v", name, err)
		}
	}
}

// Reading a document costs time linear in its size, however its values are
// arranged: 75k keys in one mapping, or many uses of one heavy model once
// the budget is spent.
func TestParseOpenAPIReadsInLinearTime(t *testing.T) {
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
		if len(doc) > MaxOpenAPISize {
			t.Fatalf("%s is %d bytes, over the cap", name, len(doc))
		}
		start := time.Now()
		_, _ = ParseOpenAPI([]byte(doc))
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("%s took %v", name, elapsed)
		}
	}
}

// A refusal lists the first problems, cut short, and counts the rest.
func TestParseOpenAPIListsABoundedRefusal(t *testing.T) {
	var keys strings.Builder
	keys.WriteString(servedThings + "x-pad:\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&keys, "  !!str k%d%s: x\n", i, strings.Repeat("k", 200))
	}
	_, err := ParseOpenAPI([]byte(keys.String()))
	if err == nil || strings.Count(err.Error(), "\n") != maxProblems || !strings.HasSuffix(err.Error(), "and 90 more") || len(err.Error()) > 3000 {
		t.Errorf("got %d bytes:\n%v", len(fmt.Sprint(err)), err)
	}
	if _, err := ParseOpenAPI([]byte("- openapi: 3.1.0\n- info: {}\n")); err == nil || !strings.Contains(err.Error(), "not a YAML mapping") {
		t.Errorf("a list: %v", err)
	}
	long := strings.Repeat("k", 200)
	_, err = ParseOpenAPI([]byte(servedThings + "x-pad:\n  " + long + ": 1\n  " + long + ": 2\n"))
	if err == nil || !strings.Contains(err.Error(), "is written twice") || len(err.Error()) > 300 {
		t.Errorf("a long key written twice: %.300v", err)
	}
}

func TestParseOpenAPIRefusesDepthAndMoreDocuments(t *testing.T) {
	deep := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n",
		"        size: {type: integer, minimum: 1}\n        nest: "+strings.Repeat("{type: array, items: ", 100)+"{type: string}"+strings.Repeat("}", 100)+"\n", 1)
	if _, err := ParseOpenAPI([]byte(deep)); err == nil || !strings.Contains(err.Error(), "a schema nests more than 64 deep") {
		t.Errorf("deep: %.300v", err)
	}
	if _, err := ParseOpenAPI([]byte(servedThings + "---\nopenapi: 3.1.0\n")); err == nil || !strings.Contains(err.Error(), "a served document is one YAML document") {
		t.Errorf("two documents: %v", err)
	}
}

// Each use of a shared 4xx costs its error lines, however short they are.
func TestParseOpenAPIChargesEachUseOfASharedErrorsLines(t *testing.T) {
	var codes strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&codes, "        `e%04d`: x\n", i)
	}
	doc := strings.Replace(servedThings, "      description: \"`thing_not_found`: There is no thing with that ID.\"\n", "      description: |-\n"+codes.String(), 1)
	var paths strings.Builder
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&paths, "  /v1/things%d:\n    get:\n      operationId: getThing%d\n      tags: [things]\n      responses:\n        \"200\": {description: Done.}\n        \"404\": {$ref: \"#/components/responses/NotFound\"}\n", i, i)
	}
	doc = strings.Replace(doc, "paths:\n", "paths:\n"+paths.String(), 1)
	start := time.Now()
	_, err := ParseOpenAPI([]byte(doc))
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("took %v", elapsed)
	}
	if err == nil || !strings.Contains(err.Error(), "the definition is too large") {
		t.Errorf("got %.200v", err)
	}
}

// A long key is refused before its length is repeated under every location
// below it.
func TestParseOpenAPIRefusesALongKeyCheaply(t *testing.T) {
	var b strings.Builder
	b.WriteString(servedThings)
	b.WriteString("    ? L" + strings.Repeat("a", 300_000) + "\n    : type: object\n      properties:\n")
	for i := 0; i < 14_000; i++ {
		fmt.Fprintf(&b, "        p%d: {type: string}\n", i)
	}
	doc := b.String()
	if len(doc) > MaxOpenAPISize {
		t.Fatalf("%d bytes, over the cap", len(doc))
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	_, err := ParseOpenAPI([]byte(doc))
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("a key is at most %d bytes", maxKeyLength)) {
		t.Errorf("got %.200v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; elapsed > 500*time.Millisecond || allocated > 200<<20 {
		t.Errorf("took %v and %d MB", elapsed, allocated>>20)
	}
}

// A float is read as encoding/json writes it, so a whole one stays whole.
func TestParseOpenAPIReadsFloatsAsJSONWritesThem(t *testing.T) {
	doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n        weight: {type: number, default: 1000000.0, maximum: 0.5e7}\n        ratio: {type: number, default: 0.5}\n", 1)
	api, err := ParseOpenAPI([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	thing := api.Models["Thing"]
	if weight := thing.Field("weight"); string(weight.Default) != "1000000" || *weight.Max != 5e6 {
		t.Errorf("weight %s, max %v", weight.Default, *weight.Max)
	}
	if ratio := thing.Field("ratio"); string(ratio.Default) != "0.5" {
		t.Errorf("ratio %s", ratio.Default)
	}
}

// A document opening with a byte order mark and a --- marker is read as any
// other; one with a YAML directive is refused as such.
func TestParseServedReadsADocumentsPreamble(t *testing.T) {
	served := "\uFEFF---\n" + servedThings
	if !IsOpenAPI([]byte(served)) {
		t.Fatal("not recognised")
	}
	if _, err := ParseServed([]byte(served)); err != nil {
		t.Fatal(err)
	}
	directed := "%YAML 1.2\n---\n" + servedThings
	if !IsOpenAPI([]byte(directed)) {
		t.Fatal("a directive: not recognised")
	}
	if _, err := ParseServed([]byte(directed)); err == nil || !strings.Contains(err.Error(), "a served document has no YAML directives") {
		t.Errorf("a directive: %v", err)
	}
	quoted := strings.Replace(servedThings, "  title: Things\n", "  title: \"Cat\n%dog\"\n", 1)
	if _, err := ParseServed([]byte(quoted)); err != nil {
		t.Errorf("a %% in a quoted string: %v", err)
	}
}

// A deep schema of long names costs its locations, so one built to repeat
// them is refused quickly.
func TestParseOpenAPIChargesLongLocations(t *testing.T) {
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
	doc := b.String()
	if len(doc) > MaxOpenAPISize {
		t.Fatalf("%d bytes, over the cap", len(doc))
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	_, err := ParseOpenAPI([]byte(doc))
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "the definition is too large") {
		t.Errorf("got %.200v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; elapsed > 500*time.Millisecond || allocated > 300<<20 {
		t.Errorf("took %v and %d MB", elapsed, allocated>>20)
	}
}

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

func TestParseOpenAPIReadsAPageAsItsItems(t *testing.T) {
	doc := strings.Replace(servedThings, "paths:\n", "paths:\n"+listThings, 1)
	api, err := ParseOpenAPI([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if page := api.Operations["listThings"].Responses["200"].Schema; page.Type != TypeArray || page.Items.Ref != "Thing" {
		t.Errorf("the page is stored as %+v", page)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"an answer's meta": {"meta: {$ref: \"#/components/schemas/PageMeta\"}}}}}", "meta: {$ref: \"#/components/schemas/Meta\"}}}}}", "this response's meta is {$ref: '#/components/schemas/PageMeta'}"},
		"one item":         {"data: {type: array, items: {$ref: \"#/components/schemas/Thing\"}}", "data: {$ref: \"#/components/schemas/Thing\"}", "schema/properties/data: a page's data is the array of its items"},
		"no content":       {"          content: {application/json: {schema: {type: object, required: [data, meta], properties: {data: {type: array, items: {$ref: \"#/components/schemas/Thing\"}}, meta: {$ref: \"#/components/schemas/PageMeta\"}}}}}\n", "", "a paginated operation returns a page"},
	} {
		if !strings.Contains(doc, c.old) {
			t.Fatalf("%s: no %q", name, c.old)
		}
		if _, err := ParseOpenAPI([]byte(strings.Replace(doc, c.old, c.new, 1))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// An app serving OpenAPI writes the platform envelope itself; one serving the
// JSON layouts does not.
func TestParseServedMarksAnOpenAPIAppEnveloped(t *testing.T) {
	for raw, want := range map[string]bool{servedThings: true, offersAPI: false} {
		served, err := ParseServed([]byte(raw))
		if err != nil || served.Enveloped != want {
			t.Errorf("%.20q: %v, enveloped %v", raw, err, served != nil && served.Enveloped)
		}
	}
}
