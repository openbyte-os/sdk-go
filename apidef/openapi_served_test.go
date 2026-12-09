package apidef

import (
	"net/http"
	"net/http/httptest"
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
              schema: {$ref: "#/components/schemas/Thing"}
        "404": {$ref: "#/components/responses/NotFound"}
components:
  responses:
    NotFound:
      description: "` + "`thing_not_found`" + `: There is no thing with that ID."
      content:
        application/json:
          schema: {$ref: "#/components/schemas/Error"}
  schemas:
    Thing:
      type: object
      required: [id]
      properties:
        id: {type: string, format: id}
        size: {type: integer, minimum: 1}
    Error:
      type: object
      required: [error]
      properties:
        error: {type: object, required: [code], properties: {code: {type: string}}}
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
	if thing := api.Models["Thing"]; thing == nil || *thing.Field("size").Min != 1 || api.Models["Error"] != nil {
		t.Errorf("models %+v", api.Models)
	}
}

func TestParseOpenAPIRefuses(t *testing.T) {
	for name, c := range map[string]struct{ old, new, want string }{
		"an anchor":                   {"    Thing:\n", "    Thing: &t\n", "anchor &t: a served document has no YAML anchors"},
		"an alias":                    {"        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n    Base: &t {type: string}\n    Other: *t\n", "alias *t"},
		"a merge":                     {"        size: {type: integer, minimum: 1}\n", "        size: {<<: {type: integer}, minimum: 1}\n", "<<: a served document"},
		"a repeated key":              {"  title: Things\n", "  title: Things\n  title: Others\n", "title is written twice"},
		"a $ref elsewhere":            {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "things.yaml#/components/schemas/Thing"}`, `$ref "things.yaml#/components/schemas/Thing" is not the document's own`},
		"a nested $ref":               {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "#/components/schemas/Thing/properties/id"}`, "is not the document's own"},
		"an escaped $ref":             {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "#/components/schemas/Th%69ng"}`, "is not the document's own"},
		"a bad build day":             {"  version: 1.2.0\n", "  version: 1.2.0\n  x-ob-built: soon\n", "#/info/x-ob-built: is the day the app was built"},
		"a limit that isn't a number": {"size: {type: integer, minimum: 1}", `size: {type: integer, minimum: "1"}`, "#/components/schemas/Thing/properties/size/minimum: must be a number"},
		"a missing shared response":   {`"404": {$ref: "#/components/responses/NotFound"}`, `"404": {$ref: "#/components/responses/Gone"}`, "#/paths/~1v1~1things~1{id}/get/responses/404/$ref: names no shared response"},
		"a page that names no model":  {"paths:\n", "paths:\n  /v1/things:\n    get:\n      operationId: listThings\n      tags: [things]\n      x-ob-paginated: true\n      parameters:\n        - {name: limit, in: query, schema: {type: integer}}\n        - {name: cursor, in: query, schema: {type: string}}\n      responses:\n        \"200\":\n          description: A page.\n          content: {application/json: {schema: {$ref: \"#/components/schemas/ThingPage\"}}}\n", "#/components/schemas/ThingPage: names no model"},
		"a $ref to no model":          {`{$ref: "#/components/schemas/Thing"}`, `{$ref: "#/components/schemas/Gone"}`, "#/paths/~1v1~1things~1{id}/get/responses/200/content/application~1json/schema/$ref: names no model"},
		"an unknown keyword":          {"        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1, allOf: [{type: integer}]}\n", "allOf is not supported here"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(servedThings, c.old) {
				t.Fatalf("no %q", c.old)
			}
			_, err := ParseOpenAPI([]byte(strings.Replace(servedThings, c.old, c.new, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			if err != nil && strings.Count(err.Error(), "\n") > 0 && name == "a missing shared response" {
				t.Errorf("a missing response reports more than once: %v", err)
			}
		})
	}
}

func TestIsOpenAPI(t *testing.T) {
	for raw, want := range map[string]bool{
		servedThings:                      true,
		`{"openapi": "3.1.0"}`:            true,
		`{"format": "openbyte.api/2"}`:    false,
		"<!doctype html><title>x</title>": false,
		"":                                false,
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
