package apidef

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// backendFunc answers calls for a test and records them.
type backendFunc struct {
	calls []*BackendCall
	reply func(*BackendCall) *BackendReply
}

func (b *backendFunc) Call(_ context.Context, call *BackendCall) (*BackendReply, error) {
	b.calls = append(b.calls, call)
	if reply := b.reply(call); reply != nil {
		return reply, nil
	}
	return nil, errors.New("connection refused")
}

func jsonReply(status int, body string) *BackendReply {
	return &BackendReply{Status: status, Headers: http.Header{"Content-Type": {"application/json"}}, Body: []byte(body)}
}

func parseRevision(t *testing.T, raw string) *Revision {
	t.Helper()
	rev := &Revision{}
	if err := json.Unmarshal([]byte(raw), rev); err != nil {
		t.Fatal(err)
	}
	if err := rev.Validate(); err != nil {
		t.Fatal(err)
	}
	return rev
}

func publicError(t *testing.T, err error) *Error {
	t.Helper()
	var public *Error
	if !errors.As(err, &public) {
		t.Fatalf("expected a public error, got %v", err)
	}
	return public
}

const listProductsJSON = `{
  "since": "2026-11-01", "method": "GET", "path": "/products", "paginated": true,
  "params": [
    {"name": "name", "in": "query", "type": "string", "min": 1},
    {"name": "ids", "in": "query", "type": "array", "max": 2, "items": {"type": "id"}}
  ],
  "responses": {"200": {"schema": {"type": "array", "items": {"type": "ref", "ref": "Product"}}}},
  "errors": [{"code": "invalid_filter", "status": 400, "description": "A filter value was not accepted."}],
  "models": {"Product": {"type": "object", "fields": [
    {"name": "id", "type": "id", "required": true},
    {"name": "name", "type": "string", "required": true}
  ]}},
  "mapping": {
    "calls": [{"name": "list", "method": "GET", "path": "/api/products", "send": [
      {"to": "query.filter", "from": "query.name"},
      {"to": "query.id", "from": "query.ids"},
      {"to": "query.size", "from": "query.limit"},
      {"to": "query.after", "from": "query.cursor"},
      {"to": "header.X-Workspace", "from": "context.workspace"}
    ]}],
    "response": {"200": [
      {"to": "body[].id", "from": "list.body.products{}.key"},
      {"to": "body[].name", "from": "list.body.products{}.value"},
      {"to": "nextCursor", "from": "list.body.next"}
    ]},
    "errors": [{"call": "list", "status": 422, "code": "invalid_filter"}]
  }
}`

func TestExecuteBuildsANewCallFromMappedValuesOnly(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"products": {"p_2": "Second", "p_1": "First"}, "next": "c2", "internal": true}`)
	}}
	in := &Request{
		Query:   url.Values{"name": {"plan"}, "ids": {"p_1", "p_2"}},
		Headers: http.Header{"X-Secret": {"caller-supplied"}, "Authorization": {"Bearer token"}},
		Context: Context{Workspace: "ws_1"},
	}
	res, err := Execute(context.Background(), nil, rev, in, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := backend.calls[0]
	if call.Method != "GET" || call.Path != "/api/products" || call.Query.Encode() != "filter=plan&id=p_1&id=p_2&size=100" {
		t.Fatalf("call was %s %s?%s", call.Method, call.Path, call.Query.Encode())
	}
	if len(call.Headers) != 1 || call.Headers.Get("X-Workspace") != "ws_1" {
		t.Fatalf("call carried headers the mapping did not write: %v", call.Headers)
	}
	want := `{"hasMore":true,"items":[{"id":"p_1","name":"First"},{"id":"p_2","name":"Second"}],"nextCursor":"c2"}`
	if res.Status != 200 || string(res.Body) != want {
		t.Fatalf("response was %d %s", res.Status, res.Body)
	}
}

func TestExecuteExposesSandboxToRules(t *testing.T) {
	raw := strings.Replace(listProductsJSON, `{"to": "header.X-Workspace", "from": "context.workspace"}`, `{"to": "query.test", "from": "context.sandbox"}`, 1)
	rev := parseRevision(t, raw)
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"products": {}}`) }}
	for _, sandbox := range []bool{true, false} {
		if _, err := Execute(context.Background(), nil, rev, &Request{Context: Context{Sandbox: sandbox}}, backend, nil); err != nil {
			t.Fatal(err)
		}
	}
	if live, test := backend.calls[1].Query.Get("test"), backend.calls[0].Query.Get("test"); test != "true" || live != "false" {
		t.Fatalf("context.sandbox was %q on a sandbox call and %q on a live one", test, live)
	}
}

func TestExecuteRejectsInputTheContractDoesNotDeclare(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"products": {}}`) }}
	for name, query := range map[string]url.Values{
		"unknown parameter": {"colour": {"red"}},
		"too many items":    {"ids": {"a", "b", "c"}},
		"too short":         {"name": {""}},
		"limit too large":   {"limit": {"5000"}},
		"limit not a count": {"limit": {"many"}},
		"repeated scalar":   {"name": {"a", "b"}},
	} {
		_, err := Execute(context.Background(), nil, rev, &Request{Query: query}, backend, nil)
		if e := publicError(t, err); e.Status != 400 || e.Code != CodeValidationFailed {
			t.Errorf("%s: got %d %s", name, e.Status, e.Code)
		}
	}
	if len(backend.calls) != 0 {
		t.Fatal("an invalid request reached the app")
	}
	res, err := Execute(context.Background(), nil, rev, &Request{}, backend, nil)
	if err != nil || string(res.Body) != `{"hasMore":false,"items":[],"nextCursor":null}` {
		t.Fatalf("empty list was %v %s", err, res.Body)
	}
}

func TestExecuteMapsAppFailuresOntoDeclaredErrors(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	status := 422
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		if status == 0 {
			return nil
		}
		return jsonReply(status, `{"message": "internal detail"}`)
	}}
	_, err := Execute(context.Background(), nil, rev, &Request{}, backend, nil)
	if e := publicError(t, err); e.Status != 400 || e.Code != "invalid_filter" || e.Message != "A filter value was not accepted." {
		t.Fatalf("declared error was %+v", e)
	}
	for _, status = range []int{500, 404, 0} {
		_, err = Execute(context.Background(), nil, rev, &Request{}, backend, nil)
		e := publicError(t, err)
		if e.Status != 502 || e.Code != CodeUpstreamError || strings.Contains(e.Message, "internal") {
			t.Fatalf("app status %d became %+v", status, e)
		}
		envelope := ErrorResult(err, "trace_1")
		if !strings.Contains(string(envelope.Body), `"traceId":"trace_1"`) || !strings.Contains(string(envelope.Body), `"code":"upstream_error"`) {
			t.Fatalf("envelope was %s", envelope.Body)
		}
	}
}

const createProductJSON = `{
  "since": "2026-11-01", "method": "POST", "path": "/catalogs/{catalogId}/products",
  "params": [{"name": "catalogId", "in": "path", "type": "id", "required": true}],
  "body": {"required": true, "type": "object", "fields": [
    {"name": "name", "type": "string", "required": true, "max": 50},
    {"name": "status", "type": "enum", "default": "draft", "enum": [{"value": "draft"}, {"value": "live"}]},
    {"name": "price", "type": "money"},
    {"name": "billing", "type": "object", "keyed": "type", "fields": [
      {"name": "type", "type": "enum", "required": true, "enum": [{"value": "once"}, {"value": "recurring"}]},
      {"name": "once", "type": "object"},
      {"name": "recurring", "type": "object", "fields": [{"name": "interval", "type": "duration", "required": true}]}
    ]}
  ]},
  "responses": {"201": {"schema": {"type": "object", "fields": [
    {"name": "id", "type": "id", "required": true},
    {"name": "status", "type": "enum", "required": true, "enum": [{"value": "draft"}, {"value": "live"}]},
    {"name": "createdAt", "type": "timestamp", "required": true},
    {"name": "note", "type": "string"}
  ]}}},
  "mapping": {
    "calls": [
      {"name": "create", "method": "POST", "path": "/internal/catalogs/{catalog}/items", "send": [
        {"to": "path.catalog", "from": "path.catalogId"},
        {"to": "body.title", "from": "body.name"},
        {"to": "body.state", "from": "body.status", "enum": {"draft": "D", "live": "L"}},
        {"to": "body.amount", "from": "body.price.amount"},
        {"to": "body.kind", "value": "product"},
        {"to": "body.source", "from": "body.channel", "default": "api"}
      ]},
      {"name": "load", "method": "GET", "path": "/internal/items/{id}", "send": [
        {"to": "path.id", "from": "create.body.id"}
      ]}
    ],
    "response": {"201": [
      {"to": "body.id", "from": "load.body.id"},
      {"to": "body.status", "from": "load.body.state", "enum": {"D": "draft", "L": "live"}},
      {"to": "body.createdAt", "from": "load.body.created", "convert": "epochSeconds:timestamp"},
      {"to": "body.note", "from": "load.body.note"},
      {"to": "body.secret", "from": "load.body.secret"}
    ]}
  }
}`

func TestExecuteChainsCallsAndTranslatesValues(t *testing.T) {
	rev := parseRevision(t, createProductJSON)
	state := "L"
	backend := &backendFunc{reply: func(call *BackendCall) *BackendReply {
		if call.Name == "create" {
			return jsonReply(201, `{"id": "item 9"}`)
		}
		return jsonReply(200, `{"id": "item 9", "state": "`+state+`", "created": 1798761600, "note": null, "secret": "s3cr3t"}`)
	}}
	in := &Request{
		Path:    map[string]string{"catalogId": "cat_1"},
		Body:    []byte(`{"name": "Starter", "price": {"amount": 500, "currency": "GBP"}, "billing": {"type": "recurring", "recurring": {"interval": "P1M"}}}`),
		Context: Context{IdempotencyKey: "key-1"},
	}
	res, err := Execute(context.Background(), nil, rev, in, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	create, load := backend.calls[0], backend.calls[1]
	if create.Path != "/internal/catalogs/cat_1/items" || string(create.Body) != `{"amount":500,"kind":"product","source":"api","state":"D","title":"Starter"}` {
		t.Fatalf("create was %s %s", create.Path, create.Body)
	}
	if load.Path != "/internal/items/item%209" || load.Body != nil {
		t.Fatalf("load was %s %s", load.Path, load.Body)
	}
	if create.IdempotencyKey == "" || create.IdempotencyKey == load.IdempotencyKey || create.IdempotencyKey != CallKey("key-1", "create") {
		t.Fatalf("call keys were %q and %q", create.IdempotencyKey, load.IdempotencyKey)
	}
	if res.Status != 201 || string(res.Body) != `{"createdAt":"2027-01-01T00:00:00Z","id":"item 9","status":"live"}` {
		t.Fatalf("response was %d %s", res.Status, res.Body)
	}

	state = "ARCHIVED"
	_, err = Execute(context.Background(), nil, rev, in, backend, nil)
	if e := publicError(t, err); e.Code != CodeUpstreamError || !strings.Contains(e.Detail, "ARCHIVED") {
		t.Fatalf("an untranslated value became %+v", e)
	}
	fallback := "draft"
	rev.Mapping.Response["201"][1].Fallback = &fallback
	res, err = Execute(context.Background(), nil, rev, in, backend, nil)
	if err != nil || !strings.Contains(string(res.Body), `"status":"draft"`) {
		t.Fatalf("fallback gave %v %s", err, res.Body)
	}
}

func TestExecuteValidatesTheBody(t *testing.T) {
	rev := parseRevision(t, createProductJSON)
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(500, ``) }}
	for name, body := range map[string]string{
		"unknown field":      `{"name": "a", "colour": "red"}`,
		"missing required":   `{}`,
		"wrong type":         `{"name": 4}`,
		"too long":           `{"name": "` + strings.Repeat("x", 51) + `"}`,
		"unlisted enum":      `{"name": "a", "status": "archived"}`,
		"bad money":          `{"name": "a", "price": {"amount": 1.5, "currency": "GBP"}}`,
		"bad currency":       `{"name": "a", "price": {"amount": 1, "currency": "pounds"}}`,
		"wrong keyed field":  `{"name": "a", "billing": {"type": "once", "recurring": {"interval": "P1M"}}}`,
		"keyed field absent": `{"name": "a", "billing": {"type": "recurring"}}`,
		"bad duration":       `{"name": "a", "billing": {"type": "recurring", "recurring": {"interval": "monthly"}}}`,
		"null":               `{"name": null}`,
		"not JSON":           `{"name": `,
		"no body":            ``,
	} {
		_, err := Execute(context.Background(), nil, rev, &Request{Path: map[string]string{"catalogId": "c"}, Body: []byte(body)}, backend, nil)
		if e := publicError(t, err); e.Status != 400 || e.Code != CodeValidationFailed {
			t.Errorf("%s: got %d %s (%s)", name, e.Status, e.Code, e.Detail)
		}
	}
	if len(backend.calls) != 0 {
		t.Fatal("an invalid request reached the app")
	}
}

func TestExecuteConvertsAnOlderShapeToALaterOne(t *testing.T) {
	later := parseRevision(t, `{
	  "since": "2027-01-10", "method": "POST", "path": "/products",
	  "body": {"required": true, "type": "object", "fields": [
	    {"name": "name", "type": "string", "required": true},
	    {"name": "visibility", "type": "enum", "required": true, "enum": [{"value": "public"}, {"value": "private"}]}
	  ]},
	  "responses": {"201": {"schema": {"type": "object", "fields": [
	    {"name": "id", "type": "id", "required": true},
	    {"name": "visibility", "type": "enum", "required": true, "enum": [{"value": "public"}, {"value": "private"}]}
	  ]}}},
	  "errors": [{"code": "name_taken", "status": 409}, {"code": "quota_reached", "status": 409}],
	  "mapping": {
	    "calls": [{"name": "create", "method": "POST", "path": "/items", "send": [
	      {"to": "body.title", "from": "body.name"},
	      {"to": "body.private", "from": "body.visibility", "enum": {"public": "0", "private": "1"}}
	    ]}],
	    "response": {"201": [
	      {"to": "body.id", "from": "create.body.id"},
	      {"to": "body.visibility", "from": "create.body.private", "enum": {"false": "public", "true": "private"}}
	    ]},
	    "errors": [{"status": 409, "code": "name_taken"}, {"status": 429, "code": "quota_reached"}]
	  }
	}`)
	older := parseRevision(t, `{
	  "since": "2026-11-01", "method": "POST", "path": "/products",
	  "body": {"required": true, "type": "object", "fields": [
	    {"name": "title", "type": "string", "required": true},
	    {"name": "hidden", "type": "boolean"}
	  ]},
	  "responses": {"201": {"schema": {"type": "object", "fields": [
	    {"name": "id", "type": "id", "required": true},
	    {"name": "hidden", "type": "boolean", "required": true}
	  ]}}},
	  "errors": [{"code": "name_taken", "status": 409}],
	  "mapping": {
	    "convertTo": "2027-01-10",
	    "request": [
	      {"to": "body.name", "from": "body.title"},
	      {"to": "body.visibility", "from": "body.hidden", "default": false, "enum": {"false": "public", "true": "private"}}
	    ],
	    "response": {"201": [
	      {"to": "body.id", "from": "response.body.id"},
	      {"to": "body.hidden", "from": "response.body.visibility", "enum": {"public": "false", "private": "true"}, "convert": "string:boolean"}
	    ]}
	  }
	}`)
	older.AppVersion, later.AppVersion = "1.0.0", "1.4.0"
	op := &Operation{Revisions: []*Revision{older, later}}
	doc := &Document{Format: Format, Operations: map[string]*Operation{"createProduct": op}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	status := 201
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(status, `{"id": "p_1", "private": true}`) }}
	in := &Request{Body: []byte(`{"title": "Starter", "hidden": true}`)}
	res, err := Execute(context.Background(), op, older, in, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(backend.calls[0].Body) != `{"private":"1","title":"Starter"}` {
		t.Fatalf("the app received %s", backend.calls[0].Body)
	}
	if backend.calls[0].AppVersion != "1.4.0" {
		t.Fatalf("the call came from the later revision's mapping, marked under 1.4.0, but carries %q", backend.calls[0].AppVersion)
	}
	if res.Status != 201 || string(res.Body) != `{"hidden":true,"id":"p_1"}` {
		t.Fatalf("response was %d %s", res.Status, res.Body)
	}

	status = 409
	_, err = Execute(context.Background(), op, older, in, backend, nil)
	if e := publicError(t, err); e.Code != "name_taken" || e.Status != 409 {
		t.Fatalf("a shared error code became %+v", e)
	}
	status = 429
	_, err = Execute(context.Background(), op, older, in, backend, nil)
	if e := publicError(t, err); e.Code != CodeUpstreamError {
		t.Fatalf("an error the older shape does not declare became %+v", e)
	}
}

func TestExecuteRefusesAResponseThatBreaksTheContract(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"products": {"p_1": 7}}`) }}
	_, err := Execute(context.Background(), nil, rev, &Request{}, backend, nil)
	if e := publicError(t, err); e.Code != CodeUpstreamError || !strings.Contains(e.Detail, "body[0].name") {
		t.Fatalf("got %+v", e)
	}
}

func TestRunTests(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	rev.Tests = []Test{
		{
			Name:    "lists by name",
			Request: TestMessage{Query: map[string][]string{"name": {"plan"}}},
			Calls: []TestExchange{{Call: "list",
				Request: TestMessage{Query: map[string][]string{"filter": {"plan"}, "size": {"100"}}},
				Reply:   TestMessage{Body: json.RawMessage(`{"products": {"p_1": "First"}}`)}}},
			Expect: TestMessage{Status: 200, Body: json.RawMessage(`{"items": [{"id": "p_1", "name": "First"}], "nextCursor": null}`)},
		},
		{
			Name:   "rejected filter",
			Calls:  []TestExchange{{Call: "list", Reply: TestMessage{Status: 422}}},
			Expect: TestMessage{Status: 400, Body: json.RawMessage(`{"error": {"code": "invalid_filter"}}`)},
		},
		{
			Name:    "wrong expectations",
			Request: TestMessage{Query: map[string][]string{"name": {"plan"}}},
			Calls: []TestExchange{
				{Call: "list", Request: TestMessage{Query: map[string][]string{"filter": {"other"}}}, Reply: TestMessage{Body: json.RawMessage(`{"products": {}}`)}},
				{Call: "audit"},
			},
			Expect: TestMessage{Status: 200, Body: json.RawMessage(`{"items": [{"id": "p_1"}]}`)},
		},
	}
	results := rev.RunTests(context.Background(), nil, nil)
	if !results[0].Passed() || !results[1].Passed() {
		t.Fatalf("passing tests failed: %v %v", results[0].Problems, results[1].Problems)
	}
	if len(results[2].Problems) != 3 {
		t.Fatalf("expected a query, a missing call and a body problem, got %q", results[2].Problems)
	}
}

func TestMatch(t *testing.T) {
	operations := map[string]*Revision{
		"getProduct":    {Contract: Contract{Method: "GET", Path: "/products/{productId}"}},
		"getFeatured":   {Contract: Contract{Method: "GET", Path: "/products/featured"}},
		"deleteProduct": {Contract: Contract{Method: "DELETE", Path: "/products/{productId}"}},
		"removed":       {Removed: true},
	}
	if route, _ := Match(operations, "GET", "/products/featured"); route == nil || route.ID != "getFeatured" {
		t.Fatalf("literal route gave %+v", route)
	}
	if route, _ := Match(operations, "GET", "/products/p_1"); route == nil || route.ID != "getProduct" || route.Params["productId"] != "p_1" {
		t.Fatalf("placeholder route gave %+v", route)
	}
	if route, allow := Match(operations, "PUT", "/products/p_1"); route != nil || strings.Join(allow, ",") != "DELETE,GET" {
		t.Fatalf("wrong method gave %+v %v", route, allow)
	}
	if route, allow := Match(operations, "GET", "/orders"); route != nil || allow != nil {
		t.Fatalf("unknown path gave %+v %v", route, allow)
	}
}
