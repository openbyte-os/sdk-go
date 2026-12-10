package apidef

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// catalogAPI is offersAPI folded, with getOffer and createOffer beside
// listOffers, as the platform holds it.
func catalogAPI(t *testing.T) *Document {
	t.Helper()
	raw := strings.Replace(offersAPI, `"operations": {`, `"operations": {
    "getOffer": {
      "method": "GET", "path": "/v1/offers/{id}",
      "params": [{"since": "1.0.0", "name": "id", "in": "path", "type": "id", "required": true}],
      "responses": {"200": {"schema": {"type": "ref", "ref": "OfferRecord"}}},
      "errors": [{"status": 404, "code": "offer_not_found"}, {"status": 409, "code": "offer_locked"}, {"status": 409, "code": "offer_expired"}]
    },
    "createOffer": {
      "method": "POST", "path": "/v1/offers",
      "body": {"required": true, "type": "object", "fields": [{"since": "1.0.0", "name": "display_name", "type": "string", "required": true}]},
      "responses": {"201": {"schema": {"type": "ref", "ref": "OfferRecord"}}, "204": {}}
    },`, 1)
	served, err := ParseServed([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range served.Operations {
		op.Latest().AppVersion = "2.0.0"
	}
	return served.Document
}

func forward(t *testing.T, doc *Document, id string, in *Request, reply func(*BackendCall) *BackendReply) (*Result, []*BackendCall, error) {
	t.Helper()
	backend := &backendFunc{reply: reply}
	op := doc.Operations[id]
	in.Context.TraceID = "tr_1"
	res, err := Execute(context.Background(), op, op.Latest(), in, backend, nil, Forward(doc.BasePath))
	return res, backend.calls, err
}

func TestAForwardedListIsWrappedInThePlatformEnvelope(t *testing.T) {
	doc := catalogAPI(t)
	for cursor, want := range map[string]string{
		`"c2"`: `{"data":[{"display_name":"Spring","id":"of_1"}],"meta":{"has_more":true,"next_cursor":"c2","trace_id":"tr_1"}}`,
		`""`:   `{"data":[{"display_name":"Spring","id":"of_1"}],"meta":{"has_more":false,"next_cursor":null,"trace_id":"tr_1"}}`,
	} {
		res, calls, err := forward(t, doc, "listOffers", &Request{Query: url.Values{"status": {"live"}, "limit": {"2"}}}, func(*BackendCall) *BackendReply {
			return jsonReply(200, `{"items": [{"id": "of_1", "display_name": "Spring", "internal": true}], "next_cursor": `+cursor+`}`)
		})
		if err != nil {
			t.Fatal(err)
		}
		call := calls[0]
		if call.Method != "GET" || call.Path != "/api/v1/offers" || call.Query.Get("status") != "live" || call.Query.Get("limit") != "2" || call.AppVersion != "2.0.0" {
			t.Fatalf("the app was called with %s %s?%s for %q", call.Method, call.Path, call.Query.Encode(), call.AppVersion)
		}
		if string(res.Body) != want {
			t.Errorf("cursor %s: %s", cursor, res.Body)
		}
	}
}

func TestAForwardedCallSendsTheCheckedRequest(t *testing.T) {
	doc := catalogAPI(t)
	res, calls, err := forward(t, doc, "getOffer", &Request{Path: map[string]string{"id": "of_1"}}, func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"id": "of_1", "display_name": "Spring"}`)
	})
	if err != nil || calls[0].Path != "/api/v1/offers/of_1" || string(res.Body) != `{"data":{"display_name":"Spring","id":"of_1"},"meta":{"trace_id":"tr_1"}}` {
		t.Fatalf("%v %v: %s", err, calls, res.Body)
	}
	if res.Headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("a forwarded response can be sniffed: %v", res.Headers)
	}
	_, _, err = forward(t, doc, "createOffer", &Request{Body: []byte(`{"display_name": "Spring", "extra": 1}`)}, func(*BackendCall) *BackendReply { return &BackendReply{Status: 204} })
	if err == nil {
		t.Fatal("an undeclared field reached the app")
	}
	res, calls, err = forward(t, doc, "createOffer", &Request{Body: []byte(`{"display_name": "Spring"}`)}, func(*BackendCall) *BackendReply { return &BackendReply{Status: 204} })
	if err != nil || calls[0].Method != "POST" || string(calls[0].Body) != `{"display_name":"Spring"}` || calls[0].Headers.Get("Content-Type") != "application/json" || res.Status != 204 || len(res.Body) != 0 {
		t.Fatalf("create: %v %+v %d %s", err, calls, res.Status, res.Body)
	}
}

func TestAnAppsFailureIsTheErrorItDeclares(t *testing.T) {
	doc := catalogAPI(t)
	for _, c := range []struct {
		reply *BackendReply
		code  string
	}{
		{&BackendReply{Status: 404}, "offer_not_found"},
		{jsonReply(409, `{"error": {"code": "offer_expired"}}`), "offer_expired"},
		{jsonReply(409, `{"error": {"code": "offer_gone"}}`), CodeUpstreamError},
		{&BackendReply{Status: 500}, CodeUpstreamError},
		{jsonReply(202, `{}`), CodeUpstreamError},
	} {
		_, _, err := forward(t, doc, "getOffer", &Request{Path: map[string]string{"id": "of_1"}}, func(*BackendCall) *BackendReply { return c.reply })
		if got := PublicError(err).Code; err == nil || got != c.code {
			t.Errorf("app %d %s: %s, want %s", c.reply.Status, c.reply.Body, got, c.code)
		}
	}
}

func TestAnOlderReleaseReachesTheAppThroughItsMigration(t *testing.T) {
	doc := catalogAPI(t)
	later := doc.Operations["getOffer"].Latest()
	later.Since = "2026-12-01"
	older := later.Clone()
	older.Since, older.AppVersion = "2026-10-01", "1.0.0"
	older.Models["OfferRecord"].Fields[1].Name = "name"
	older.Mapping = &Mapping{ConvertTo: later.Since, Migrate: parseStep(t, `{"downgradeResponse": [{"rename": {"from": "display_name", "to": "name"}}]}`)}
	op := &Operation{Revisions: []*Revision{older, later}}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"id": "of_1", "display_name": "Spring"}`) }}
	res, err := Execute(context.Background(), op, older, &Request{Path: map[string]string{"id": "of_1"}, Context: Context{TraceID: "tr_1"}}, backend, nil, Forward("/api"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backend.calls) != 1 || backend.calls[0].AppVersion != "2.0.0" || string(res.Body) != `{"data":{"id":"of_1","name":"Spring"},"meta":{"trace_id":"tr_1"}}` {
		t.Fatalf("calls %d for %q: %s", len(backend.calls), backend.calls[0].AppVersion, res.Body)
	}
}

func TestAMappedDefinitionKeepsItsWireShape(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	rev.Mapping = nil
	if _, err := Execute(context.Background(), nil, rev, &Request{}, &backendFunc{}, nil); PublicError(err).Code != CodeUpstreamError {
		t.Fatalf("a /1 revision with no mapping: %v", err)
	}
	var plain, wrapped map[string]any
	_ = json.Unmarshal(ErrorResult(&Error{Status: 404, Code: CodeNotFound, Message: "gone"}, "tr_1").Body, &plain)
	_ = json.Unmarshal(ErrorResult(&Error{Status: 404, Code: CodeNotFound, Message: "gone"}, "tr_1", Forward("/api")).Body, &wrapped)
	if plain["error"].(map[string]any)["traceId"] != "tr_1" || plain["meta"] != nil {
		t.Errorf("the /1 error envelope changed: %v", plain)
	}
	if wrapped["meta"].(map[string]any)["trace_id"] != "tr_1" || wrapped["error"].(map[string]any)["traceId"] != nil {
		t.Errorf("the forwarded error envelope: %v", wrapped)
	}
}

func TestAForwardedBodyKeepsItsDeclaredType(t *testing.T) {
	served, err := ParseServed([]byte(`{
  "format": "openbyte.api/2", "appVersion": "2.0.0", "basePath": "/api",
  "operations": {
    "submitForm": {"method": "POST", "path": "/v1/forms",
      "body": {"required": true, "contentType": "application/x-www-form-urlencoded", "type": "object", "fields": [
        {"since": "1.0.0", "name": "name", "type": "string", "required": true}, {"since": "1.0.0", "name": "count", "type": "integer"}]},
      "responses": {"204": {}}},
    "submitNote": {"method": "POST", "path": "/v1/notes",
      "body": {"required": true, "contentType": "text/plain", "type": "string"},
      "responses": {"204": {}}}
  }
}`))
	if err != nil {
		t.Fatal(err)
	}
	empty := func(*BackendCall) *BackendReply { return &BackendReply{Status: 204} }
	_, calls, err := forward(t, served.Document, "submitForm", &Request{Body: []byte(`name=Spring&count=2`)}, empty)
	if err != nil {
		t.Fatal(err)
	}
	form, _ := url.ParseQuery(string(calls[0].Body))
	if calls[0].Headers.Get("Content-Type") != "application/x-www-form-urlencoded" || form.Get("name") != "Spring" || form.Get("count") != "2" {
		t.Errorf("the form reached the app as %s %s", calls[0].Headers.Get("Content-Type"), calls[0].Body)
	}
	_, calls, err = forward(t, served.Document, "submitNote", &Request{Body: []byte("a note\n")}, empty)
	if err != nil || calls[0].Headers.Get("Content-Type") != "text/plain" || string(calls[0].Body) != "a note\n" {
		t.Errorf("the note reached the app as %s %q: %v", calls[0].Headers.Get("Content-Type"), calls[0].Body, err)
	}
}

func TestAPathValueThatCannotBePlacedIsRefused(t *testing.T) {
	doc := catalogAPI(t)
	for _, id := range []string{"..", ".", "a/b", "a?b", "a#b", `a\b`} {
		_, calls, err := forward(t, doc, "getOffer", &Request{Path: map[string]string{"id": id}}, func(*BackendCall) *BackendReply { return jsonReply(200, `{}`) })
		if public := PublicError(err); public.Status != 400 || public.Code != CodeValidationFailed || len(calls) != 0 {
			t.Errorf("id %q: %d %s, %d calls", id, public.Status, public.Code, len(calls))
		}
	}
}

func TestAForwardedValidationErrorNamesTheField(t *testing.T) {
	doc := catalogAPI(t)
	_, _, err := forward(t, doc, "createOffer", &Request{Body: []byte(`{}`)}, func(*BackendCall) *BackendReply { return &BackendReply{Status: 204} })
	var body struct {
		Error struct {
			Param  string
			Errors []FieldError
		}
		Meta map[string]any
	}
	if err := json.Unmarshal(ErrorResult(err, "tr_1", Forward("/api")).Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Param != "body.display_name" || len(body.Error.Errors) != 1 || body.Meta["trace_id"] != "tr_1" {
		t.Fatalf("the envelope: %+v", body)
	}
}

func TestANonJSONAnswerIsPassedOnAsWritten(t *testing.T) {
	served, err := ParseServed([]byte(`{
  "format": "openbyte.api/2", "appVersion": "2.0.0", "basePath": "/api",
  "operations": {"getReceipt": {"method": "GET", "path": "/v1/receipt",
    "responses": {"200": {"contentType": "text/plain", "schema": {"type": "string"}}}}}
}`))
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := forward(t, served.Document, "getReceipt", &Request{}, func(*BackendCall) *BackendReply {
		return &BackendReply{Status: 200, Headers: http.Header{"Content-Type": {"text/plain"}}, Body: []byte("paid in full\n")}
	})
	if err != nil || string(res.Body) != "paid in full\n" || res.Headers.Get("Content-Type") != "text/plain" || res.Headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%v: %q %v", err, res.Body, res.Headers)
	}
}

func TestAForwardedFormKeepsEveryValueOfAField(t *testing.T) {
	served, err := ParseServed([]byte(`{
  "format": "openbyte.api/2", "appVersion": "2.0.0", "basePath": "/api",
  "operations": {"tagOffer": {"method": "POST", "path": "/v1/tags",
    "body": {"required": true, "contentType": "application/x-www-form-urlencoded", "type": "object", "fields": [
      {"since": "1.0.0", "name": "tags", "type": "array", "items": {"type": "string"}, "required": true}]},
    "responses": {"204": {}}}}
}`))
	if err != nil {
		t.Fatal(err)
	}
	_, calls, err := forward(t, served.Document, "tagOffer", &Request{Body: []byte(`tags=a&tags=b`)}, func(*BackendCall) *BackendReply { return &BackendReply{Status: 204} })
	if err != nil {
		t.Fatal(err)
	}
	if form, _ := url.ParseQuery(string(calls[0].Body)); !slices.Equal(form["tags"], []string{"a", "b"}) {
		t.Fatalf("the app received %s", calls[0].Body)
	}
}
