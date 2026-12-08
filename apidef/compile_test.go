package apidef

import (
	"encoding/json"
	"strings"
	"testing"
)

// compiledAPI is offersAPI with a write, a write without deduplication, a
// bodyless delete, a CSV export and an app model named like a platform one.
const compiledAPI = `{
  "format": "openbyte.api/2", "appVersion": "2.0.0", "title": "Catalog", "basePath": "/api",
  "operations": {
    "listOffers": {
      "method": "GET", "path": "/v1/offers", "resource": "offers", "paginated": true,
      "permissions": ["api.offers.read"],
      "params": [
        {"since": "1.0.0", "name": "limit", "in": "query", "type": "integer"},
        {"since": "1.0.0", "name": "cursor", "in": "query", "type": "string"}
      ],
      "responses": {"200": {"schema": {"type": "array", "items": {"type": "ref", "ref": "OfferRecord"}}}},
      "errors": [{"status": 400, "code": "invalid_cursor"}]
    },
    "createOffer": {
      "method": "POST", "path": "/v1/offers", "resource": "offers", "summary": "Create an offer",
      "permissions": ["api.offers.write"],
      "body": {"required": true, "type": "ref", "ref": "OfferRecord"},
      "responses": {"201": {"schema": {"type": "ref", "ref": "OfferRecord"}}},
      "errors": [{"status": 422, "code": "offer_invalid"}]
    },
    "deleteOffer": {
      "method": "DELETE", "path": "/v1/offers/{id}", "resource": "offers",
      "params": [{"since": "1.0.0", "name": "id", "in": "path", "required": true, "type": "id"}],
      "responses": {"204": {}}
    },
    "searchOffers": {
      "method": "POST", "path": "/v1/offers/search", "resource": "offers", "noDedupe": true,
      "responses": {"200": {"schema": {"type": "ref", "ref": "Meta"}}}
    },
    "exportOffers": {
      "method": "GET", "path": "/v1/offers/export", "resource": "offers",
      "responses": {"200": {"contentType": "text/csv", "schema": {"type": "binary"}}}
    }
  },
  "models": {
    "OfferRecord": {"type": "object", "fields": [
      {"since": "1.0.0", "name": "id", "type": "id", "required": true},
      {"since": "1.0.0", "name": "display_name", "type": "string", "nullable": true},
      {"since": "1.0.0", "name": "parent", "type": "ref", "ref": "OfferRecord", "nullable": true}
    ]},
    "Meta": {"type": "object", "fields": [{"since": "1.0.0", "name": "total", "type": "integer", "required": true}]}
  }
}`

type compiledDoc struct {
	OpenAPI  string `json:"openapi"`
	Info     struct{ Title, Version string }
	Servers  []map[string]string
	Security []map[string][]string
	Paths    map[string]map[string]map[string]any
	Comps    struct {
		Schemas         map[string]map[string]any
		Parameters      map[string]map[string]any
		SecuritySchemes map[string]map[string]any `json:"securitySchemes"`
	} `json:"components"`
}

func compile(t *testing.T) (compiledDoc, string) {
	t.Helper()
	served, err := ParseServed([]byte(compiledAPI))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := served.Compile(CompileOptions{Title: "Catalog", Server: "https://api.example/chargehive/catalog"})
	if err != nil {
		t.Fatal(err)
	}
	var doc compiledDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, string(raw)
}

// at follows keys through nested objects and returns the JSON found there.
func at(t *testing.T, v any, keys ...string) string {
	t.Helper()
	for _, key := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("no %s in %v", key, v)
		}
		v = m[key]
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestCompileIsOpenAPI31ForTheApp(t *testing.T) {
	doc, _ := compile(t)
	switch {
	case doc.OpenAPI != "3.1.0" || doc.Info.Title != "Catalog" || doc.Info.Version != Latest:
		t.Errorf("header: %s %+v", doc.OpenAPI, doc.Info)
	case len(doc.Servers) != 1 || doc.Servers[0]["url"] != "https://api.example/chargehive/catalog":
		t.Errorf("servers: %v", doc.Servers)
	case len(doc.Security) != 1 || doc.Security[0]["workspaceKey"] == nil:
		t.Errorf("security: %v", doc.Security)
	case doc.Comps.SecuritySchemes["workspaceKey"]["type"] != "http" || doc.Comps.SecuritySchemes["workspaceKey"]["scheme"] != "bearer":
		t.Errorf("security scheme: %v", doc.Comps.SecuritySchemes)
	case doc.Comps.Parameters["ApiVersion"]["name"] != HeaderVersion || doc.Comps.Parameters["IdempotencyKey"]["name"] != HeaderIdempotencyKey:
		t.Errorf("parameters: %v", doc.Comps.Parameters)
	}
}

func TestCompileWritesNullableAsATypeArray(t *testing.T) {
	doc, raw := compile(t)
	record := doc.Comps.Schemas["OfferRecord"]
	if got := at(t, record, "properties", "display_name", "type"); got != `["string","null"]` {
		t.Errorf("nullable string: %s", got)
	}
	if got := at(t, record, "properties", "parent", "anyOf"); got != `[{"$ref":"#/components/schemas/OfferRecord"},{"type":"null"}]` {
		t.Errorf("nullable ref: %s", got)
	}
	if strings.Contains(raw, `"nullable"`) {
		t.Errorf("3.0's nullable keyword: %s", raw)
	}
}

func TestCompileWrapsResponsesInTheEnvelope(t *testing.T) {
	doc, _ := compile(t)
	jsonBody := func(method, path, status string) string {
		return at(t, doc.Paths[path][method], "responses", status, "content", "application/json", "schema")
	}
	if got := jsonBody("post", "/v1/offers", "201"); got != `{"properties":{"data":{"$ref":"#/components/schemas/OfferRecord"},"meta":{"$ref":"#/components/schemas/Meta"}},"required":["data","meta"],"type":"object"}` {
		t.Errorf("plain response: %s", got)
	}
	if got := jsonBody("get", "/v1/offers", "200"); got != `{"properties":{"data":{"items":{"$ref":"#/components/schemas/OfferRecord"},"type":"array"},"meta":{"$ref":"#/components/schemas/PageMeta"}},"required":["data","meta"],"type":"object"}` {
		t.Errorf("paginated response: %s", got)
	}
	if got := at(t, doc.Paths["/v1/offers/{id}"]["delete"], "responses", "204"); got != `{"description":"Success"}` {
		t.Errorf("204 response: %s", got)
	}
	if got := at(t, doc.Paths["/v1/offers/export"]["get"], "responses", "200", "content"); got != `{"text/csv":{"schema":{"format":"binary","type":"string"}}}` {
		t.Errorf("non-JSON response: %s", got)
	}
}

func TestCompileDeclaresThePlatformComponents(t *testing.T) {
	doc, _ := compile(t)
	want := map[string]string{
		"Meta":          `{"properties":{"trace_id":{"description":"Quote it when asking the API's owner about this call.","type":"string"}},"required":["trace_id"],"type":"object"}`,
		"PageMeta":      `["trace_id","has_more","next_cursor"]`,
		"ErrorResponse": `{"properties":{"error":{"$ref":"#/components/schemas/Error"},"meta":{"$ref":"#/components/schemas/Meta"}},"required":["error","meta"],"type":"object"}`,
		"Error":         `["type","code","message"]`,
	}
	for name, schema := range want {
		got := at(t, doc.Comps.Schemas[name])
		if strings.HasPrefix(schema, "[") {
			got = at(t, doc.Comps.Schemas[name], "required")
		}
		if got != schema {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := at(t, doc.Comps.Schemas["PageMeta"], "properties", "next_cursor", "type"); got != `["string","null"]` {
		t.Errorf("next_cursor: %s", got)
	}
	properties := doc.Comps.Schemas["Error"]["properties"].(map[string]any)
	for _, name := range []string{"type", "code", "message", "param", "errors", "doc_url"} {
		if properties[name] == nil {
			t.Errorf("Error has no %s", name)
		}
	}
}

func TestCompileAddsIdempotencyKeyToDedupedWritesOnly(t *testing.T) {
	doc, _ := compile(t)
	for _, c := range []struct {
		path, method string
		want         bool
	}{
		{"/v1/offers", "get", false},
		{"/v1/offers", "post", true},
		{"/v1/offers/{id}", "delete", true},
		{"/v1/offers/search", "post", false},
	} {
		op := doc.Paths[c.path][c.method]
		params := at(t, op, "parameters")
		if got := strings.Contains(params, "#/components/parameters/IdempotencyKey"); got != c.want {
			t.Errorf("%s %s: idempotency key %v: %s", c.method, c.path, got, params)
		}
		if _, conflict := op["responses"].(map[string]any)["409"]; conflict != c.want {
			t.Errorf("%s %s: 409 %v", c.method, c.path, conflict)
		}
	}
}

func TestCompileKeepsTheDeclaredPaginationParameters(t *testing.T) {
	doc, _ := compile(t)
	if got := at(t, doc.Paths["/v1/offers"]["get"], "parameters"); strings.Count(got, `"name":"limit"`) != 1 || strings.Count(got, `"name":"cursor"`) != 1 {
		t.Errorf("limit and cursor once each: %s", got)
	}
}

func TestCompileErrorsReferenceErrorResponse(t *testing.T) {
	doc, _ := compile(t)
	responses := doc.Paths["/v1/offers"]["post"]["responses"].(map[string]any)
	for _, status := range []string{"400", "401", "403", "409", "422", "429", "502", "503"} {
		if got := at(t, responses, status, "content", "application/json", "schema"); got != `{"$ref":"#/components/schemas/ErrorResponse"}` {
			t.Errorf("%s: %s", status, got)
		}
	}
	if got := at(t, responses, "422", "x-error-codes"); got != `["offer_invalid"]` {
		t.Errorf("declared error codes: %s", got)
	}
}

func TestCompileCarriesOperationSettings(t *testing.T) {
	doc, _ := compile(t)
	create := doc.Paths["/v1/offers"]["post"]
	switch {
	case create["operationId"] != "createOffer" || create["summary"] != "Create an offer":
		t.Errorf("operation: %v", create)
	case at(t, create, "x-ob-permissions") != `["api.offers.write"]` || at(t, create, "tags") != `["offers"]`:
		t.Errorf("permissions and tags: %v", create)
	case at(t, create, "requestBody") != `{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/OfferRecord"}}},"required":true}`:
		t.Errorf("request body: %s", at(t, create, "requestBody"))
	}
}

func TestCompileRenamesAppModelsThatTakeAPlatformName(t *testing.T) {
	doc, _ := compile(t)
	if got := at(t, doc.Comps.Schemas["Meta"], "required"); got != `["trace_id"]` {
		t.Errorf("Meta is the platform's: %s", got)
	}
	if got := at(t, doc.Comps.Schemas["Meta.searchOffers"], "required"); got != `["total"]` {
		t.Errorf("the app's Meta keeps its fields: %s", got)
	}
	if got := at(t, doc.Paths["/v1/offers/search"]["post"], "responses", "200", "content", "application/json", "schema", "properties", "data"); got != `{"$ref":"#/components/schemas/Meta.searchOffers"}` {
		t.Errorf("data refers to the app's Meta: %s", got)
	}
}

func TestCompileOmitsPageMetaWithoutAPaginatedOperation(t *testing.T) {
	served, err := ParseServed([]byte(compiledAPI))
	if err != nil {
		t.Fatal(err)
	}
	ops := served.LatestRevisions()
	delete(ops, "listOffers")
	raw, err := Compile(ops, CompileOptions{Version: "2027-01"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "PageMeta") {
		t.Errorf("PageMeta without a paginated operation: %s", raw)
	}
}

func TestReleaseCompileIsNamedAfterTheRelease(t *testing.T) {
	served, err := ParseServed([]byte(compiledAPI))
	if err != nil {
		t.Fatal(err)
	}
	release := &Release{Version: "2026-12", Operations: served.LatestRevisions()}
	raw, err := release.Compile(CompileOptions{Title: "Catalog"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"info":{"title":"Catalog","version":"2026-12"}`) {
		t.Errorf("info: %s", raw)
	}
}

func TestCompileWritesEveryNullableSchemaAsOpenAPI31(t *testing.T) {
	b := &builder{typeArrays: true, names: map[string]string{"Thing": "Thing"}}
	for name, c := range map[string]struct {
		schema Schema
		want   string
	}{
		"closed enum": {Schema{Type: TypeEnum, Nullable: true, Enum: []*EnumValue{{Value: "a"}}}, `{"enum":["a",null],"type":["string","null"]}`},
		"described ref": {Schema{Type: TypeRef, Ref: "Thing", Nullable: true, Description: "d"},
			`{"anyOf":[{"$ref":"#/components/schemas/Thing"},{"type":"null"}],"description":"d"}`},
		"oneOf": {Schema{Type: TypeOneOf, Nullable: true, Discriminator: "kind", Variants: map[string]*Schema{"a": {Type: TypeObject}}},
			`{"anyOf":[{"discriminator":{"propertyName":"kind"},"oneOf":[{"type":"object"}]},{"type":"null"}]}`},
		"money": {Schema{Type: TypeMoney, Nullable: true}, `["object","null"]`},
	} {
		got := mustJSON(t, b.schema(&c.schema))
		if name == "money" {
			got = at(t, b.schema(&c.schema), "type")
		}
		if got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}
