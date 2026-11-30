package apidef

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func draftRevision(t *testing.T, raw string) *Revision {
	t.Helper()
	rev := &Revision{}
	if err := json.Unmarshal([]byte(raw), rev); err != nil {
		t.Fatal(err)
	}
	return rev
}

const draftedList = `{
  "method": "GET", "path": "/products",
  "params": [PARAMS],
  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [
    {"name": "id", "required": true, "type": "id"}, {"name": "name", "required": true, "type": "string"}EXTRA]}}}},
  "mapping": {
    "calls": [{"name": "list", "method": "GET", "path": "/api/products", "send": [SEND]}],
    "response": {"200": [{"to": "body[].id", "from": "list.body{}.key"}, {"to": "body[].name", "from": "list.body{}.value"}MORE]}
  },
  "tests": [{"name": "lists", "request": {}, "calls": [{"call": "list", "reply": {"status": 200, "body": {"p1": "Tea"}}}],
    "expect": {"status": 200, "body": [{"id": "p1", "name": "Tea"EXPECT}]}}]
}`

func drafted(params, send, extra, more, expect string) string {
	return strings.NewReplacer("PARAMS", params, "SEND", send, "EXTRA", extra, "MORE", more, "EXPECT", expect).Replace(draftedList)
}

type recordingBackend struct{ calls []*BackendCall }

func (b *recordingBackend) Call(_ context.Context, call *BackendCall) (*BackendReply, error) {
	b.calls = append(b.calls, call)
	return &BackendReply{Status: 200, Headers: map[string][]string{"Content-Type": {"application/json"}}, Body: []byte(`{"p1": "Tea"}`)}, nil
}

func TestDraftStaysHiddenUntilItIsMadeLive(t *testing.T) {
	ctx := context.Background()
	doc := &Document{Format: Format}
	incomplete := draftRevision(t, `{"method": "GET", "path": "/products", "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "id", "required": true, "type": "id"}]}}}}}`)
	doc.SaveDraft("listProducts", incomplete)
	if err := doc.Validate(); err != nil {
		t.Fatalf("an unfinished draft makes the document invalid: %v", err)
	}
	now := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	if len(doc.LatestRevisions()) != 0 || len(Resolve(doc, now, DateOf(now)).Releases) != 0 {
		t.Fatal("a draft is visible in latest or a release")
	}
	checks := doc.Operations["listProducts"].Checklist(ctx, nil)
	if len(checks) != 3 || !checks[0].Done || checks[1].Done || !checks[1].Blocking {
		t.Fatalf("checklist for a draft without a transformer: %+v", checks)
	}
	if _, err := doc.MakeLive(ctx, "listProducts", "2026-11-26", nil); err == nil || !strings.Contains(err.Error(), "transformer") {
		t.Fatalf("made live without a transformer: %v", err)
	}

	doc.SaveDraft("listProducts", draftRevision(t, drafted("", "", "", "", "")))
	for _, check := range doc.Operations["listProducts"].Checklist(ctx, nil) {
		if !check.Done {
			t.Fatalf("%s is not done: %v", check.Name, check.Problems)
		}
	}
	live, err := doc.MakeLive(ctx, "listProducts", "2026-11-26", nil)
	if err != nil {
		t.Fatal(err)
	}
	op := doc.Operations["listProducts"]
	if live.Since != "2026-11-26" || op.Draft != nil || len(op.Revisions) != 1 || op.Revisions[0].Draft || doc.LatestRevisions()["listProducts"] == nil {
		t.Fatalf("after making live: %+v, %d revisions", live, len(op.Revisions))
	}

	// A change to a live operation is a draft too: latest keeps the live shape.
	doc.SaveDraft("listProducts", draftRevision(t, drafted(`{"name": "search", "in": "query", "type": "string"}`, "", "", "", "")))
	if len(doc.LatestRevisions()["listProducts"].Params) != 0 {
		t.Fatal("a draft change reached latest")
	}
	doc.DiscardDraft("listProducts")
	if doc.Operations["listProducts"] == nil || doc.Operations["listProducts"].Draft != nil {
		t.Fatal("discarding a draft change dropped the live operation or kept the draft")
	}
	doc.SaveDraft("neverLive", incomplete)
	doc.DiscardDraft("neverLive")
	if doc.Operations["neverLive"] != nil {
		t.Fatal("an operation that was only ever a draft outlived it")
	}
}

func TestBreakingChangeConvertsTheOlderShape(t *testing.T) {
	ctx := context.Background()
	doc := &Document{Format: Format}
	doc.SaveDraft("listProducts", draftRevision(t, drafted("", "", "", "", "")))
	if _, err := doc.MakeLive(ctx, "listProducts", "2026-09-01", nil); err != nil {
		t.Fatal(err)
	}

	// The new shape requires a currency, which defaults to GBP.
	currency := `{"name": "currency", "in": "query", "required": true, "type": "currency", "default": "GBP"}`
	send := `{"to": "query.currency", "from": "query.currency"}`
	doc.SaveDraft("listProducts", draftRevision(t, drafted(currency, send, "", "", "")))
	live, err := doc.MakeLive(ctx, "listProducts", "2026-11-26", nil)
	if err != nil {
		t.Fatal(err)
	}
	op := doc.Operations["listProducts"]
	if live.Diff.Level != Breaking || !live.Converted || len(op.Revisions) != 2 {
		t.Fatalf("make live: %+v, %d revisions", live, len(op.Revisions))
	}
	older := op.Revisions[0]
	if older.Mapping.ConvertTo != "2026-11-26" || !older.Mapping.Generated || len(older.Mapping.Calls) != 0 {
		t.Fatalf("the older shape was not converted: %+v", older.Mapping)
	}
	if rule := older.Mapping.Request[0]; rule.To != "query.currency" || string(rule.Value) != `"GBP"` {
		t.Fatalf("the new property does not take its default: %+v", rule)
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}

	// A caller on the older shape reaches the app through the new shape's transformer.
	backend := &recordingBackend{}
	result, err := Execute(ctx, op, older, &Request{}, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Body) != `[{"id":"p1","name":"Tea"}]` || len(backend.calls) != 1 || backend.calls[0].Query.Get("currency") != "GBP" {
		t.Fatalf("served %s through %+v", result.Body, backend.calls)
	}
	if _, err := Execute(ctx, op, older, &Request{Query: map[string][]string{"currency": {"USD"}}}, backend, nil); err == nil {
		t.Fatal("the older shape accepted a parameter only the new shape has")
	}

	// Changing the new shape again, before it is frozen, keeps the older one pointed at it.
	usd := strings.Replace(currency, `"GBP"`, `"USD"`, 1)
	doc.SaveDraft("listProducts", draftRevision(t, drafted(usd, send, "", "", "")))
	if _, err := doc.MakeLive(ctx, "listProducts", "2026-11-28", nil); err != nil {
		t.Fatal(err)
	}
	if len(op.Revisions) != 2 || older.Mapping.ConvertTo != "2026-11-28" || string(older.Mapping.Request[0].Value) != `"USD"` {
		t.Fatalf("the conversion did not follow the new shape: %+v", older.Mapping)
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestOlderShapeKeepsItsTransformerWhenConversionIsIncomplete(t *testing.T) {
	ctx := context.Background()
	doc := &Document{Format: Format}
	doc.SaveDraft("listProducts", draftRevision(t, drafted("", "", `, {"name": "sku", "required": true, "type": "string"}`, `, {"to": "body[].sku", "from": "list.body{}.key"}`, `, "sku": "p1"`)))
	if _, err := doc.MakeLive(ctx, "listProducts", "2026-09-01", nil); err != nil {
		t.Fatal(err)
	}
	// The new shape no longer returns sku, which the older one promises.
	doc.SaveDraft("listProducts", draftRevision(t, drafted("", "", "", "", "")))
	live, err := doc.MakeLive(ctx, "listProducts", "2026-11-26", nil)
	if err != nil {
		t.Fatal(err)
	}
	older := doc.Operations["listProducts"].Revisions[0]
	if live.Converted || len(live.Unconverted) != 1 || !strings.Contains(live.Unconverted[0], "body[].sku") || older.Mapping.ConvertTo != "" || len(older.Mapping.Calls) != 1 {
		t.Fatalf("make live: %+v, older mapping %+v", live, older.Mapping)
	}
	// A developer's own conversion is left alone by later changes.
	older.Mapping = &Mapping{ConvertTo: "2026-11-26", Response: map[string][]*Rule{"200": {
		{To: "body[].id", From: "response.body[].id"}, {To: "body[].name", From: "response.body[].name"}, {To: "body[].sku", From: "response.body[].id"}}}}
	doc.SaveDraft("listProducts", draftRevision(t, drafted(`{"name": "search", "in": "query", "type": "string"}`, "", "", "", "")))
	if _, err := doc.MakeLive(ctx, "listProducts", "2026-11-27", nil); err != nil {
		t.Fatal(err)
	}
	if older.Mapping.Generated || older.Mapping.ConvertTo != "2026-11-27" || len(older.Mapping.Response["200"]) != 3 {
		t.Fatalf("a hand-written conversion was replaced: %+v", older.Mapping)
	}
}

func TestStampKeepsDraftOperationsOutOfLatest(t *testing.T) {
	src := &Source{Format: Format, Operations: map[string]*Revision{
		"listProducts": draftRevision(t, drafted("", "", "", "", "")),
		"getProduct":   draftRevision(t, `{"draft": true, "method": "GET", "path": "/products/{productId}"}`),
	}}
	doc := &Document{}
	if _, err := Stamp(src, doc, "2026-11-26"); err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if latest := doc.LatestRevisions(); len(latest) != 1 || latest["listProducts"] == nil || doc.Operations["getProduct"].Draft == nil {
		t.Fatalf("latest holds %d operations", len(latest))
	}
	// Clearing the flag makes it live on the next stamp; dropping a draft removes it.
	src.Operations["getProduct"] = draftRevision(t, `{"method": "GET", "path": "/products/{productId}", "params": [{"name": "productId", "in": "path", "required": true, "type": "id"}], "responses": {"204": {}}}`)
	src.Operations["soon"] = draftRevision(t, `{"draft": true, "method": "GET", "path": "/soon"}`)
	if _, err := Stamp(src, doc, "2026-11-27"); err != nil {
		t.Fatal(err)
	}
	if rev := doc.LatestRevisions()["getProduct"]; rev == nil || rev.Since != "2026-11-27" || doc.Operations["getProduct"].Draft != nil {
		t.Fatalf("getProduct after its flag was cleared: %+v", rev)
	}
	delete(src.Operations, "soon")
	if _, err := Stamp(src, doc, "2026-11-28"); err != nil || doc.Operations["soon"] != nil {
		t.Fatalf("a dropped draft stayed in the document: %v", err)
	}
}
