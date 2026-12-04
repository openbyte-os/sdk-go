package apidef

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func field(name, kind string, required bool) *Field {
	return &Field{Name: name, Required: required, Schema: Schema{Type: kind}}
}

// listProducts returns a paginated list whose items carry the given fields.
func listProducts(fields ...*Field) *Revision {
	return &Revision{Contract: Contract{
		Method: "GET", Path: "/api/products", Paginated: true,
		Params:    []*Param{{Name: "status", In: InQuery, Schema: Schema{Type: TypeEnum, Enum: []*EnumValue{{Value: "active"}, {Value: "closed"}}}}},
		Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeArray, Items: &Schema{Type: TypeRef, Ref: "Product"}}}},
		Models:    map[string]*Schema{"Product": {Type: TypeObject, Fields: fields}},
	}}
}

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func apply(t *testing.T, doc *Document, id string, draft *Revision, today Date) Diff {
	t.Helper()
	diff, err := doc.Apply(id, draft, today)
	if err != nil {
		t.Fatal(err)
	}
	return diff
}

func TestCompareLevels(t *testing.T) {
	base := listProducts(field("id", TypeID, true), field("name", TypeString, true))
	cases := []struct {
		name string
		edit func(*Revision)
		want Level
	}{
		{"unchanged", func(*Revision) {}, Identical},
		{"description", func(r *Revision) { r.Models["Product"].Fields[1].Description = "Internal name" }, Docs},
		{"deprecate a param", func(r *Revision) { r.Params[0].Deprecated = &Deprecation{Note: "use state"} }, Docs},
		{"deprecate an enum value", func(r *Revision) { r.Params[0].Enum[1].Deprecated = &Deprecation{} }, Docs},
		{"new response field", func(r *Revision) {
			r.Models["Product"].Fields = append(r.Models["Product"].Fields, field("createdAt", TypeTimestamp, true))
		}, Additive},
		{"new optional param", func(r *Revision) {
			r.Params = append(r.Params, &Param{Name: "name", In: InQuery, Schema: Schema{Type: TypeString}})
		}, Additive},
		{"new required param", func(r *Revision) {
			r.Params = append(r.Params, &Param{Name: "name", In: InQuery, Required: true, Schema: Schema{Type: TypeString}})
		}, Breaking},
		{"removed response field", func(r *Revision) { r.Models["Product"].Fields = r.Models["Product"].Fields[:1] }, Breaking},
		{"retyped field", func(r *Revision) { r.Models["Product"].Fields[1].Type = TypeInteger }, Breaking},
		{"new enum value a request sends", func(r *Revision) { r.Params[0].Enum = append(r.Params[0].Enum, &EnumValue{Value: "paused"}) }, Additive},
		{"moved route", func(r *Revision) { r.Path = "/api/items" }, Breaking},
		{"new error code", func(r *Revision) { r.Errors = []*ErrorCode{{Code: "invalid_filter", Status: 400}} }, Breaking},
	}
	for _, tc := range cases {
		next := base.Clone()
		tc.edit(next)
		if got := Compare(&base.Contract, &next.Contract); got.Level != tc.want {
			t.Errorf("%s: got %s %v, want %s", tc.name, got.Level, got.Changes, tc.want)
		}
	}
}

func TestCompareRequestBodyFieldDirection(t *testing.T) {
	body := func(fields ...*Field) *Contract {
		return &Contract{Method: "POST", Path: "/api/products", Body: &Body{Schema: Schema{Type: TypeObject, Fields: fields}},
			Responses: map[string]*Response{"201": {}}}
	}
	base := body(field("name", TypeString, true))
	if got := Compare(base, body(field("name", TypeString, true), field("note", TypeString, false))).Level; got != Additive {
		t.Errorf("optional request field: got %s", got)
	}
	if got := Compare(base, body(field("name", TypeString, true), field("note", TypeString, true))).Level; got != Breaking {
		t.Errorf("required request field: got %s", got)
	}
}

func TestFrozenFollowsTheMonthlyCutoff(t *testing.T) {
	// The December release takes revisions introduced up to 17 November.
	for _, tc := range []struct {
		since, today Date
		want         bool
	}{
		{"2026-11-10", "2026-11-17", false},
		{"2026-11-10", "2026-11-18", true},
		{"2026-11-17", "2026-11-18", true},
		{"2026-11-18", "2026-12-18", false}, // waits for January, whose cut-off is 18 December
		{"2026-11-18", "2026-12-19", true},
	} {
		if got := Frozen(tc.since, tc.today); got != tc.want {
			t.Errorf("Frozen(%s, %s) = %v", tc.since, tc.today, got)
		}
	}
}

func TestApplyDatesShapeChanges(t *testing.T) {
	doc := &Document{Format: Format}
	original := listProducts(field("id", TypeID, true), field("name", TypeString, true))
	apply(t, doc, "listProducts", original, "2026-10-05")
	revisions := func() []*Revision { return doc.Operations["listProducts"].Revisions }

	described := original.Clone()
	described.Summary = "List or find products"
	if diff := apply(t, doc, "listProducts", described, "2026-11-10"); diff.Level != Docs || len(revisions()) != 1 || revisions()[0].Since != "2026-10-05" {
		t.Fatalf("a docs change edits the frozen revision in place: %s %+v", diff.Level, revisions())
	}

	renamed := described.Clone()
	renamed.Models["Product"].Fields[1].Name = "title"
	if diff := apply(t, doc, "listProducts", renamed, "2026-11-10"); diff.Level != Breaking || len(revisions()) != 2 || revisions()[1].Since != "2026-11-10" {
		t.Fatalf("a shape change to a frozen revision is appended: %s %+v", diff.Level, revisions())
	}

	again := described.Clone()
	again.Models["Product"].Fields[1].Name = "label"
	apply(t, doc, "listProducts", again, "2026-11-12")
	if len(revisions()) != 2 || revisions()[1].Since != "2026-11-12" {
		t.Fatalf("changing an unfrozen revision restarts its two weeks: %+v", revisions()[1])
	}

	apply(t, doc, "listProducts", described, "2026-11-13")
	if len(revisions()) != 1 || revisions()[0].Since != "2026-10-05" {
		t.Fatalf("undoing an unreleased change leaves the released revision alone: %d", len(revisions()))
	}

	apply(t, doc, "listProducts", again, "2026-11-10")
	apply(t, doc, "listProducts", renamed, "2026-11-18")
	if len(revisions()) != 3 {
		t.Fatalf("a revision past its cut-off is frozen: %d revisions", len(revisions()))
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
}

// history builds the document used by the release tests:
//
//	5 Oct   listProducts A
//	10 Nov  listProducts B: name renamed to title (breaking)
//	20 Nov  listProducts B': createdAt added (additive)
//	2 Dec   createProduct added
func history(t *testing.T) *Document {
	t.Helper()
	doc := &Document{Format: Format}
	a := listProducts(field("id", TypeID, true), field("name", TypeString, true))
	b := listProducts(field("id", TypeID, true), field("title", TypeString, true))
	b2 := listProducts(field("id", TypeID, true), field("title", TypeString, true), field("createdAt", TypeTimestamp, true))
	create := &Revision{Contract: Contract{Method: "POST", Path: "/api/products",
		Body:      &Body{Required: true, Schema: Schema{Type: TypeObject, Fields: []*Field{field("title", TypeString, true)}}},
		Responses: map[string]*Response{"201": {Schema: &Schema{Type: TypeRef, Ref: "Product"}}},
		Models:    b2.Models}}
	apply(t, doc, "listProducts", a, "2026-10-05")
	apply(t, doc, "listProducts", b, "2026-11-10")
	apply(t, doc, "listProducts", b2, "2026-11-20")
	apply(t, doc, "createProduct", create, "2026-12-02")
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	return doc
}

func fieldNames(r *Revision) string {
	var names []string
	for _, f := range r.Models["Product"].Fields {
		names = append(names, f.Name)
	}
	return strings.Join(names, ",")
}

func TestResolveMonthlyReleases(t *testing.T) {
	doc := history(t)
	versions := func(p Plan) string {
		var out []string
		for _, r := range p.Releases {
			out = append(out, r.Version)
		}
		return strings.Join(out, " ")
	}

	october := Resolve(doc, day("2026-10-31"), "2027-01-01")
	if len(october.Releases) != 0 {
		t.Fatalf("nothing is released before the first of the month: %s", versions(october))
	}

	november := Resolve(doc, day("2026-11-01"), "2027-01-01")
	if versions(november) != "2026-11" || fieldNames(november.Newest().Operations["listProducts"]) != "id,name" {
		t.Fatalf("november: %s", versions(november))
	}

	december := Resolve(doc, day("2026-12-01"), "2027-01-01")
	if versions(december) != "2026-11 2026-12" {
		t.Fatalf("a breaking change cuts a new version: %s", versions(december))
	}
	if got := fieldNames(december.Release("2026-12").Operations["listProducts"]); got != "id,title" {
		t.Fatalf("the additive revision dated 20 Nov has not had its two weeks: %s", got)
	}
	if got := fieldNames(december.Release("2026-11").Operations["listProducts"]); got != "id,name" {
		t.Fatalf("the older version keeps its shape: %s", got)
	}

	january := Resolve(doc, day("2027-01-15"), "2027-01-01")
	if versions(january) != "2026-11 2026-12" {
		t.Fatalf("additive changes do not cut a version: %s", versions(january))
	}
	if got := fieldNames(january.Release("2026-12").Operations["listProducts"]); got != "id,title,createdAt" {
		t.Fatalf("the newest version takes the additive revision in place: %s", got)
	}
	if january.Release("2026-12").Operations["createProduct"] == nil {
		t.Fatal("a new operation joins the newest version")
	}
	if old := january.Release("2026-11"); fieldNames(old.Operations["listProducts"]) != "id,name" || old.Operations["createProduct"] != nil {
		t.Fatal("the older version is unchanged")
	}
}

func TestResolveHoldsUntilTheBuildIsNewEnough(t *testing.T) {
	doc := history(t)
	plan := Resolve(doc, day("2026-12-05"), "2026-11-17")
	if plan.Held != "2026-12" || len(plan.Releases) != 1 {
		t.Fatalf("a build from the cut-off day cannot cut December: held %q, %d releases", plan.Held, len(plan.Releases))
	}
	if plan := Resolve(doc, day("2026-12-05"), "2026-11-18"); plan.Held != "" || len(plan.Releases) != 2 {
		t.Fatalf("a build from the day after can: held %q, %d releases", plan.Held, len(plan.Releases))
	}
}

func TestEnvironmentsOnDifferentBuildsAgree(t *testing.T) {
	older := &Document{Format: Format}
	a := listProducts(field("id", TypeID, true), field("name", TypeString, true))
	b := listProducts(field("id", TypeID, true), field("title", TypeString, true))
	apply(t, older, "listProducts", a, "2026-10-05")
	apply(t, older, "listProducts", b, "2026-11-10")

	// Production still runs the build from 18 November. Sandbox runs one from
	// 25 November, in which listProducts changed again.
	newer := older.Clone()
	c := listProducts(field("id", TypeID, true), field("label", TypeString, true))
	apply(t, newer, "listProducts", c, "2026-11-25")
	if problems := CheckFrozen(older, newer, "2026-11-25"); problems != nil {
		t.Fatal(problems)
	}

	production := Resolve(older, day("2026-12-01"), "2026-11-18")
	sandbox := Resolve(newer, day("2026-12-01"), "2026-11-25")
	if len(production.Releases) != 2 || len(sandbox.Releases) != 2 {
		t.Fatalf("releases: %d and %d", len(production.Releases), len(sandbox.Releases))
	}
	for i := range production.Releases {
		p, s := production.Releases[i].Operations["listProducts"], sandbox.Releases[i].Operations["listProducts"]
		if p.Digest() != s.Digest() {
			t.Errorf("%s differs between environments", production.Releases[i].Version)
		}
	}
	if fieldNames(newer.LatestRevisions()["listProducts"]) != "id,label" {
		t.Error("latest in sandbox is the newest shape")
	}
}

func TestCheckFrozenRejectsRewrittenHistory(t *testing.T) {
	doc := history(t)
	rewritten := doc.Clone()
	rewritten.Operations["listProducts"].Revisions[0].Models["Product"].Fields[1].Type = TypeInteger
	rewritten.Operations["listProducts"].Revisions[0].Summary = "Docs may change"
	problems := CheckFrozen(doc, rewritten, "2027-01-01")
	if len(problems) != 1 || !strings.Contains(problems[0], "2026-10-05 is frozen") {
		t.Fatalf("problems: %v", problems)
	}
	dropped := doc.Clone()
	dropped.Operations["listProducts"].Revisions = dropped.Operations["listProducts"].Revisions[1:]
	if problems := CheckFrozen(doc, dropped, "2027-01-01"); len(problems) != 1 {
		t.Fatalf("problems: %v", problems)
	}
}

func TestRemovedOperationStaysInEarlierReleases(t *testing.T) {
	doc := history(t)
	if err := doc.Remove("createProduct", "2027-02-03"); err != nil {
		t.Fatal(err)
	}
	plan := Resolve(doc, day("2027-03-01"), "2027-03-01")
	if plan.Newest().Version != "2027-03" || plan.Newest().Operations["createProduct"] != nil {
		t.Fatalf("removal cuts a version without the operation: %s", plan.Newest().Version)
	}
	if plan.Release("2026-12").Operations["createProduct"] == nil {
		t.Fatal("the earlier version still serves it")
	}
	if doc.LatestRevisions()["createProduct"] != nil {
		t.Fatal("latest no longer has it")
	}
}

func TestStampCopiesSharedModelsAndRemovesMissingOperations(t *testing.T) {
	product := &Schema{Type: TypeObject, Fields: []*Field{field("id", TypeID, true), {Name: "price", Schema: Schema{Type: TypeRef, Ref: "Price"}}}}
	src := &Source{
		Models: map[string]*Schema{"Product": product, "Price": {Type: TypeMoney}, "Unused": {Type: TypeString}},
		Operations: map[string]*Revision{
			"getProduct": {Contract: Contract{Method: "GET", Path: "/api/products/{productId}",
				Params:    []*Param{{Name: "productId", In: InPath, Required: true, Schema: Schema{Type: TypeID}}},
				Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeRef, Ref: "Product"}}}}},
			"ping": {Contract: Contract{Method: "GET", Path: "/api/ping", Responses: map[string]*Response{"204": {}}}},
		},
	}
	doc := &Document{}
	if _, err := Stamp(src, doc, "2026-10-05"); err != nil {
		t.Fatal(err)
	}
	models := doc.Operations["getProduct"].Latest().Models
	if models["Product"] == nil || models["Price"] == nil || models["Unused"] != nil {
		t.Fatalf("models copied: %v", models)
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}

	// Editing a shared model flows into every operation that uses it.
	product.Fields = append(product.Fields, field("name", TypeString, true))
	delete(src.Operations, "ping")
	changed, err := Stamp(src, doc, "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if changed["getProduct"].Level != Additive || changed["ping"].Level != Breaking {
		t.Fatalf("changes: %+v", changed)
	}
	if len(doc.Operations["getProduct"].Revisions) != 2 || !doc.Operations["ping"].Latest().Removed {
		t.Fatal("the model change is a new revision and ping is removed")
	}
	if again, _ := Stamp(src, doc, "2026-12-11"); len(again) != 0 {
		t.Fatalf("stamping twice changes nothing: %+v", again)
	}
}

func TestValidateReportsConventions(t *testing.T) {
	doc := &Document{Format: Format, Operations: map[string]*Operation{"list_products": {Revisions: []*Revision{{Since: "2026-10-05", Contract: Contract{
		Method: "GET", Path: "/api/products/{productId}", Paginated: true,
		Params: []*Param{
			{Name: "internal_name", In: InQuery, Schema: Schema{Type: TypeString}},
			{Name: "limit", In: InQuery, Schema: Schema{Type: TypeInteger}},
			{Name: "Authorization", In: InHeader, Schema: Schema{Type: TypeString}},
		},
		Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeObject, Fields: []*Field{field("created_at", TypeTimestamp, true)}}}, "404": {}},
		Errors:    []*ErrorCode{{Code: "NotFound", Status: 500}},
	}}}}}}
	err := doc.Validate()
	if err == nil {
		t.Fatal("expected problems")
	}
	for _, want := range []string{
		"operation IDs are camelCase", "query.internal_name: names are camelCase", "query.limit: provided by the platform",
		"header.Authorization: not a header", "placeholder {productId} needs a path parameter", "created_at: names are camelCase",
		"response.404: declare 2xx and 3xx", "paginated: needs a GET whose 200 response is the array", "error.NotFound: codes are unique snake_case",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestValidateKeyedObject(t *testing.T) {
	billing := Schema{Type: TypeObject, Keyed: "type", Fields: []*Field{
		{Name: "type", Required: true, Schema: Schema{Type: TypeEnum, Enum: []*EnumValue{{Value: "oneOff"}, {Value: "recurring"}}}},
		field("recurring", TypeObject, false),
	}}
	rev := &Revision{Contract: Contract{Method: "POST", Path: "/api/products", Body: &Body{Schema: billing}, Responses: map[string]*Response{"201": {}}}}
	if err := rev.Validate(); err == nil || !strings.Contains(err.Error(), `needs an optional field "oneOff"`) {
		t.Fatalf("got %v", err)
	}
	rev.Body.Fields = append(rev.Body.Fields, field("oneOff", TypeObject, false))
	if err := rev.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestMissingSources(t *testing.T) {
	rev := listProducts(field("id", TypeID, true), field("name", TypeString, true), field("note", TypeString, false))
	if got := strings.Join(rev.MissingSources(), "; "); got != "response.200 body[].id; response.200 body[].name" {
		t.Fatalf("unmapped: %s", got)
	}
	rev.Mapping = &Mapping{Response: map[string][]*Rule{"200": {{To: "body[].id", From: "list.body.items[].id"}, {To: "body[].name", From: "list.body.items[].internal_name"}}}}
	if got := rev.MissingSources(); got != nil {
		t.Fatalf("mapped: %v", got)
	}
}

func TestOpenAPI(t *testing.T) {
	plan := Resolve(history(t), day("2027-01-15"), "2027-01-15")
	raw, err := plan.Release("2026-12").OpenAPI("Catalog API")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Info  struct{ Version string }
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Parameters  []map[string]any
			Responses   map[string]struct {
				Content map[string]struct{ Schema map[string]any }
			}
		}
		Components struct{ Schemas map[string]map[string]any }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	list, create := doc.Paths["/api/products"]["get"], doc.Paths["/api/products"]["post"]
	if doc.Info.Version != "2026-12" || list.OperationID != "listProducts" || create.OperationID != "createProduct" {
		t.Fatalf("operations: %s", raw)
	}
	has := func(params []map[string]any, name string) bool {
		for _, p := range params {
			if p["name"] == name || p["$ref"] == "#/components/parameters/"+name {
				return true
			}
		}
		return false
	}
	if !has(list.Parameters, "cursor") || !has(list.Parameters, "limit") || has(list.Parameters, "IdempotencyKey") {
		t.Errorf("a paginated read gets limit and cursor, and no idempotency key: %v", list.Parameters)
	}
	if !has(create.Parameters, "IdempotencyKey") || !has(create.Parameters, "ApiVersion") {
		t.Errorf("a write gets the idempotency key: %v", create.Parameters)
	}
	if page, _ := list.Responses["200"].Content["application/json"].Schema["allOf"].([]any); len(page) != 2 {
		t.Errorf("the list is wrapped in the Page envelope: %v", list.Responses["200"])
	}
	if _, ok := create.Responses["409"]; !ok || list.Responses["502"].Content == nil {
		t.Error("standard errors are declared on every operation")
	}
	if doc.Components.Schemas["Product"] == nil || doc.Components.Schemas["Error"] == nil {
		t.Errorf("components: %v", doc.Components.Schemas)
	}
}

func TestOpenAPIKeepsDifferingModelsApart(t *testing.T) {
	a := listProducts(field("id", TypeID, true))
	b := &Revision{Contract: Contract{Method: "GET", Path: "/api/old-products",
		Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeRef, Ref: "Product"}}},
		Models:    map[string]*Schema{"Product": {Type: TypeObject, Fields: []*Field{field("name", TypeString, true)}}}}}
	raw, err := OpenAPI("Catalog API", Latest, map[string]*Revision{"listProducts": a, "oldProduct": b})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Product":`, `"Product.oldProduct":`, `#/components/schemas/Product.oldProduct`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
}

func TestOpenAPIWrapsListsInThePageComponent(t *testing.T) {
	raw, err := OpenAPI("Catalog API", Latest, map[string]*Revision{"listProducts": listProducts(field("id", TypeID, true))})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths      map[string]map[string]struct{ Responses map[string]any }
		Components struct{ Schemas map[string]any }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	wantPage := map[string]any{
		"type": "object", "required": []any{"hasMore", "nextCursor"},
		"properties": map[string]any{
			"hasMore":    map[string]any{"type": "boolean", "description": "Whether a further page follows."},
			"nextCursor": map[string]any{"type": "string", "nullable": true, "description": "Pass as cursor to fetch the next page. Null on the last page."},
		},
	}
	if got, _ := json.Marshal(doc.Components.Schemas["Page"]); string(got) != mustJSON(t, wantPage) {
		t.Errorf("Page component: %s", got)
	}
	wantList := map[string]any{"allOf": []any{
		map[string]any{"$ref": "#/components/schemas/Page"},
		map[string]any{"type": "object", "required": []any{"items"}, "properties": map[string]any{
			"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Product"}},
		}},
	}}
	response := doc.Paths["/api/products"]["get"].Responses["200"]
	schema := response.(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"]
	if got, _ := json.Marshal(schema); string(got) != mustJSON(t, wantList) {
		t.Errorf("list response: %s", got)
	}
}

func TestOpenAPIOmitsPageWithoutAPaginatedOperation(t *testing.T) {
	rev := listProducts(field("id", TypeID, true))
	rev.Paginated = false
	raw, err := OpenAPI("Catalog API", Latest, map[string]*Revision{"listProducts": rev})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"Page"`) || strings.Contains(string(raw), "#/components/schemas/Page") {
		t.Errorf("Page appears without a paginated operation: %s", raw)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOpenAPIRenamesAppModelsThatTakeAPlatformName(t *testing.T) {
	rev := listProducts(field("sku", TypeString, true))
	rev.Models = map[string]*Schema{"Page": rev.Models["Product"], "Error": {Type: TypeObject, Fields: []*Field{field("reason", TypeString, true)}}}
	rev.Responses["200"].Schema.Items.Ref = "Page"
	rev.Responses["404"] = &Response{Schema: &Schema{Type: TypeRef, Ref: "Error"}}
	raw, err := OpenAPI("Catalog API", Latest, map[string]*Revision{"listProducts": rev})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct{ Schemas map[string]map[string]any }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	schemas := doc.Components.Schemas
	if got, _ := json.Marshal(schemas["Page"]); string(got) != mustJSON(t, pageSchema) {
		t.Errorf("Page is the platform's: %s", got)
	}
	if got, _ := json.Marshal(schemas["Page.listProducts"]["properties"]); string(got) != `{"sku":{"type":"string"}}` {
		t.Errorf("the app's Page keeps its fields: %s", got)
	}
	if got, _ := json.Marshal(schemas["Error.listProducts"]["properties"]); string(got) != `{"reason":{"type":"string"}}` {
		t.Errorf("the app's Error keeps its fields: %s", got)
	}
	for _, want := range []string{`"items":{"items":{"$ref":"#/components/schemas/Page.listProducts"}`, `"$ref":"#/components/schemas/Error.listProducts"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
}
