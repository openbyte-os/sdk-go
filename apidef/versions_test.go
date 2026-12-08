package apidef

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/openbyte-os/sdk-go/semver"
)

// versionedAPI is an API of appVersion whose getOffer takes the id param
// declared by idParam and answers an Offer of the given fields. It is left
// unvalidated, so a field may leave since out, as a /1 document's may.
func versionedAPI(t *testing.T, appVersion, idParam, fields string) *Document {
	t.Helper()
	api := &API{}
	if err := json.Unmarshal(fmt.Appendf(nil, `{
  "format": "openbyte.api/2", "appVersion": %q,
  "operations": {"getOffer": {
    "method": "GET", "path": "/v1/offers/{id}",
    "params": [{"name": "id", "in": "path", "type": "id", "required": true %s}],
    "responses": {"200": {"schema": {"type": "ref", "ref": "Offer"}}}
  }},
  "models": {"Offer": {"type": "object", "fields": [%s]}}
}`, appVersion, idParam, fields), api); err != nil {
		t.Fatal(err)
	}
	src := api.Source()
	doc := &Document{Format: src.Format, AppVersion: src.AppVersion, Operations: map[string]*Operation{}}
	for id := range src.Operations {
		rev, err := src.revision(id)
		if err != nil {
			t.Fatal(err)
		}
		doc.Operations[id] = &Operation{Revisions: []*Revision{rev}}
	}
	return doc
}

// sinces lists each since of the document's latest revisions by key.
func sinces(doc *Document) map[string]string {
	out := map[string]string{}
	for id, op := range doc.Operations {
		op.Latest().eachSince(id, func(key string, since *string) { out[key] = *since })
	}
	return out
}

// markedAt is the Offer API as a mark of 2.0.0 stored it: id introduced in
// 2.0.0, and name in 1.4.0, before the app's API had a history here.
func markedAt(t *testing.T) *Document {
	t.Helper()
	stored := versionedAPI(t, "2.0.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string", "since": "1.4.0"}`)
	if problems := FieldVersions(nil, stored, "2.0.0"); problems != nil {
		t.Fatal(problems)
	}
	return stored
}

func TestANewHistoryMayDateItsFieldsUpToItsVersion(t *testing.T) {
	stored := markedAt(t)
	want := map[string]string{"getOffer path.id": "2.0.0", "model Offer.id": "2.0.0", "model Offer.name": "1.4.0"}
	if got := sinces(stored); !maps.Equal(got, want) {
		t.Errorf("filled %v, want %v", got, want)
	}
}

func TestEveryNestedFieldIsVersioned(t *testing.T) {
	doc := versionedAPI(t, "2.0.0", "", `{"name": "prices", "type": "array", "items": {"type": "object", "fields": [{"name": "amount", "type": "integer"}]}},
    {"name": "labels", "type": "map", "items": {"type": "object", "fields": [{"name": "text", "type": "string"}]}},
    {"name": "detail", "type": "oneOf", "discriminator": "kind", "variants": {"card": {"type": "object", "fields": [{"name": "kind", "type": "string"}]}}}`)
	if problems := FieldVersions(nil, doc, "2.0.0"); problems != nil {
		t.Fatal(problems)
	}
	want := map[string]string{"getOffer path.id": "2.0.0", "model Offer.prices": "2.0.0", "model Offer.prices[].amount": "2.0.0",
		"model Offer.labels": "2.0.0", "model Offer.labels{}.text": "2.0.0", "model Offer.detail": "2.0.0", "model Offer.detail<card>.kind": "2.0.0"}
	if got := sinces(doc); !maps.Equal(got, want) {
		t.Errorf("sinces %v, want %v", got, want)
	}
}

func TestAFieldVersionIsFixedOnceStored(t *testing.T) {
	tests := []struct {
		name, version, idParam, fields string
		want                           map[string]string
		problem                        string
	}{
		{name: "left out, it keeps the stored version", version: "2.1.0",
			fields: `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string"}`,
			want:   map[string]string{"getOffer path.id": "2.0.0", "model Offer.id": "2.0.0", "model Offer.name": "1.4.0"}},
		{name: "declared again, it is kept", version: "2.1.0", idParam: `, "since": "2.0.0"`,
			fields: `{"name": "id", "type": "id", "required": true, "since": "2.0.0"}, {"name": "name", "type": "string", "since": "1.4.0"}`,
			want:   map[string]string{"getOffer path.id": "2.0.0", "model Offer.id": "2.0.0", "model Offer.name": "1.4.0"}},
		{name: "a new field is given the version pulled, without its build", version: "2.1.0+b7",
			fields: `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string"}, {"name": "region", "type": "string"}`,
			want:   map[string]string{"getOffer path.id": "2.0.0", "model Offer.id": "2.0.0", "model Offer.name": "1.4.0", "model Offer.region": "2.1.0"}},
		{name: "named with build metadata, it is kept without", version: "2.1.0+b7", idParam: `, "since": "2.0.0+b1"`,
			fields: `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string"}, {"name": "region", "type": "string", "since": "2.1.0+b7"}`,
			want:   map[string]string{"getOffer path.id": "2.0.0", "model Offer.id": "2.0.0", "model Offer.name": "1.4.0", "model Offer.region": "2.1.0"}},
		{name: "a new field may name the version pulled", version: "2.1.0",
			fields: `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string"}, {"name": "region", "type": "string", "since": "2.1.0"}`,
			want:   map[string]string{"getOffer path.id": "2.0.0", "model Offer.id": "2.0.0", "model Offer.name": "1.4.0", "model Offer.region": "2.1.0"}},
		{name: "a new field backdated is refused", version: "2.1.0",
			fields:  `{"name": "id", "type": "id", "required": true}, {"name": "region", "type": "string", "since": "2.0.0"}`,
			problem: "model Offer.region: since 2.0.0, but it is new in 2.1.0"},
		{name: "a stored version moved back is refused", version: "2.1.0",
			fields:  `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string", "since": "1.3.0"}`,
			problem: "model Offer.name: since 1.3.0, but it was introduced in 1.4.0"},
		{name: "a stored version moved on is refused", version: "2.1.0", idParam: `, "since": "2.1.0"`,
			fields:  `{"name": "id", "type": "id", "required": true}`,
			problem: "getOffer path.id: since 2.1.0, but it was introduced in 2.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			served := versionedAPI(t, tt.version, tt.idParam, tt.fields)
			problems := FieldVersions(markedAt(t), served, tt.version)
			if tt.problem != "" {
				if len(problems) != 1 || !strings.Contains(problems[0], tt.problem) {
					t.Fatalf("problems %q, want %q", problems, tt.problem)
				}
				return
			}
			if problems != nil {
				t.Fatal(problems)
			}
			if got := sinces(served); !maps.Equal(got, tt.want) {
				t.Errorf("sinces %v, want %v", got, tt.want)
			}
		})
	}
}

// The version a field was introduced in is its first stored revision's, even
// once a later revision lost it.
func TestTheFirstStoredVersionHolds(t *testing.T) {
	stored := markedAt(t)
	op := stored.Operations["getOffer"]
	lost := op.Latest().Clone()
	lost.Models["Offer"].Fields[1].Since = ""
	op.Revisions = append(op.Revisions, lost)
	served := versionedAPI(t, "2.1.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "name", "type": "string"}`)
	if problems := FieldVersions(stored, served, "2.1.0"); problems != nil || sinces(served)["model Offer.name"] != "1.4.0" {
		t.Errorf("%q: name since %s", problems, sinces(served)["model Offer.name"])
	}
}

// An app that names no version leaves its fields' versions unchecked.
func TestAnUnversionedPullLeavesSinceUnchecked(t *testing.T) {
	served := versionedAPI(t, "2.1.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "region", "type": "string", "since": "1.0.0"}`)
	if problems := FieldVersions(markedAt(t), served, ""); problems != nil || sinces(served)["model Offer.region"] != "1.0.0" {
		t.Errorf("%q: %v", problems, sinces(served))
	}
}

// A field stored before any version named it may be dated by the app, up to
// the version pulled, and is otherwise given that version.
func TestAFieldStoredWithoutAVersionMayBeDated(t *testing.T) {
	stored := versionedAPI(t, "2.0.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "legacy", "type": "string"}`)
	served := versionedAPI(t, "2.1.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "legacy", "type": "string", "since": "1.0.0"}`)
	if problems := FieldVersions(stored, served, "2.1.0"); problems != nil {
		t.Fatal(problems)
	}
	want := map[string]string{"getOffer path.id": "2.1.0", "model Offer.id": "2.1.0", "model Offer.legacy": "1.0.0"}
	if got := sinces(served); !maps.Equal(got, want) {
		t.Errorf("sinces %v, want %v", got, want)
	}
}

func TestAFieldVersionIsASemverVersionUpToTheApps(t *testing.T) {
	for since, want := range map[string]string{
		"2.1.0": "since 2.1.0 is later than the app's version, 2.0.0",
		"v2":    `since "v2" is not a semver version`,
	} {
		_, err := ParseServed(fmt.Appendf(nil, `{
  "format": "openbyte.api/2", "appVersion": "2.0.0",
  "operations": {"getOffer": {"method": "GET", "path": "/v1/offers", "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "id", "type": "id", "since": %q}]}}}}}
}`, since))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("since %s: %v, want %s", since, err, want)
		}
	}
}

func TestAFieldVersionNeedsTheAppsVersion(t *testing.T) {
	doc := versionedAPI(t, "2.0.0", `, "since": "2.0.0"`, `{"name": "id", "type": "id", "since": "1.0.0+b1"}`)
	doc.AppVersion = ""
	if err := doc.ValidateLatest(); err == nil || !strings.Contains(err.Error(), "needs its appVersion") {
		t.Errorf("a since without the app's version: %v", err)
	}
}

func TestAFieldVersionDocumentsWithoutANewRevision(t *testing.T) {
	doc := &Document{Format: FormatAPI}
	first := versionedAPI(t, "2.0.0", "", `{"name": "id", "type": "id", "required": true}`).Operations["getOffer"].Latest()
	if _, err := doc.Apply("getOffer", first, "2026-01-05"); err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(); err != nil {
		t.Errorf("a stored revision from before since was required: %v", err)
	}
	dated := first.Clone()
	dated.Params[0].Since, dated.Models["Offer"].Fields[0].Since = "2.0.0", "2.0.0"
	diff, err := doc.Apply("getOffer", dated, "2026-06-01")
	if err != nil {
		t.Fatal(err)
	}
	op := doc.Operations["getOffer"]
	if diff.Level != Docs || len(op.Revisions) != 1 || op.Latest().Since != "2026-01-05" || op.Latest().Params[0].Since != "2.0.0" {
		t.Fatalf("%s: %d revisions, latest since %s", diff.Level, len(op.Revisions), op.Latest().Since)
	}
	// The stored document's appVersion is the one first pulled, so only the
	// latest form holds a since to it.
	if err := doc.Validate(); err != nil {
		t.Errorf("the stored document: %v", err)
	}
	for _, move := range []func(*Revision){
		func(r *Revision) { r.Models["Offer"].Fields[0].Since = "2.1.0" },
		func(r *Revision) { r.Params[0].Since = "2.1.0" },
	} {
		moved := dated.Clone()
		move(moved)
		if diff := Compare(&dated.Contract, &moved.Contract); diff.Level != Breaking {
			t.Errorf("a moved since is %s", diff.Level)
		}
	}
}

func TestARequestBodyFieldIsVersioned(t *testing.T) {
	create := func(version, since string) *Document {
		served, err := ParseServed(fmt.Appendf(nil, `{
  "format": "openbyte.api/2", "appVersion": %q,
  "operations": {"createOffer": {"method": "POST", "path": "/v1/offers",
    "body": {"type": "object", "fields": [{"name": "name", "type": "string" %s}]}, "responses": {"204": {}}}}
}`, version, since))
		if err != nil {
			t.Fatal(err)
		}
		return served.Document
	}
	stored := create("2.0.0", `, "since": "2.0.0"`)
	if problems := FieldVersions(nil, stored, "2.0.0"); problems != nil {
		t.Fatal(problems)
	}
	problems := FieldVersions(stored, create("2.1.0", `, "since": "2.1.0"`), "2.1.0")
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "createOffer body.name: since 2.1.0, but it was introduced in 2.0.0") {
		t.Errorf("problems %q", problems)
	}
}

func TestCompileShowsWhenEachFieldWasAdded(t *testing.T) {
	doc := versionedAPI(t, "2.1.0", `, "since": "2.0.0", "description": "The offer."`,
		`{"name": "id", "type": "id", "since": "2.0.0"}, {"name": "region", "type": "string", "since": "2.1.0", "nullable": true}, {"name": "colour", "type": "string", "since": "2.1.0"}`)
	cut := &Release{Version: "2026-03", Operations: versionedAPI(t, "2.0.0", `, "since": "2.0.0"`, `{"name": "id", "type": "id", "since": "2.0.0"}`).LatestRevisions()}
	// A release takes in an additive change, so one field of 2.1.0 can reach
	// a release before another.
	later := &Release{Version: "2026-04", Operations: versionedAPI(t, "2.1.0", `, "since": "2.0.0"`,
		`{"name": "id", "type": "id", "since": "2.0.0"}, {"name": "region", "type": "string", "since": "2.1.0", "nullable": true}`).LatestRevisions()}
	raw, err := doc.Compile(CompileOptions{Title: "Catalog", Releases: []*Release{later, cut}})
	if err != nil {
		t.Fatal(err)
	}
	var compiled compiledDoc
	if err := json.Unmarshal(raw, &compiled); err != nil {
		t.Fatal(err)
	}
	offer := compiled.Comps.Schemas["Offer"]
	param := at(t, compiled.Paths["/v1/offers/{id}"]["get"], "parameters")
	switch {
	case at(t, offer, "properties", "id", "x-ob-since") != `{"release":"2026-03","version":"2.0.0"}`:
		t.Errorf("id: %s", at(t, offer, "properties", "id"))
	case at(t, offer, "properties", "region", "x-ob-since") != `{"release":"2026-04","version":"2.1.0"}`,
		at(t, offer, "properties", "region", "description") != `"Added in 2.1.0."`:
		t.Errorf("region: %s", at(t, offer, "properties", "region"))
	case at(t, offer, "properties", "colour", "x-ob-since") != `{"release":null,"version":"2.1.0"}`:
		t.Errorf("colour: %s", at(t, offer, "properties", "colour"))
	case !strings.Contains(param, `"description":"The offer. Added in 2.0.0.","in":"path","name":"id","required":true,"schema":{"description":"The offer.","type":"string","x-openbyte-type":"id"},"x-ob-since":{"release":"2026-03","version":"2.0.0"}`):
		t.Errorf("param: %s", param)
	}

	uncut, err := doc.Compile(CompileOptions{Title: "Catalog"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(uncut), `"x-ob-since":{"release":null,"version":"2.1.0"}`) {
		t.Errorf("before a release is cut: %s", uncut)
	}
	public, err := OpenAPI("Catalog", Latest, doc.LatestRevisions())
	if err != nil || strings.Contains(string(public), "x-ob-since") {
		t.Errorf("public operations show field versions: %s %v", public, err)
	}
}

// An older caller gets its own revision's shape, whatever version introduced
// the fields of a later one.
func TestAFieldVersionLeavesServingAlone(t *testing.T) {
	later := versionedAPI(t, "2.1.0", `, "since": "2.0.0"`,
		`{"name": "id", "type": "id", "since": "2.0.0"}, {"name": "region", "type": "string", "since": "2.1.0"}`).Operations["getOffer"].Latest()
	later.Since, later.AppVersion = "2026-12-01", "2.1.0"
	older := later.Clone()
	older.Since, older.AppVersion = "2026-10-01", "2.0.0"
	older.Models["Offer"].Fields = older.Models["Offer"].Fields[:1]
	older.Mapping = &Mapping{ConvertTo: later.Since, Migrate: parseStep(t, `{"downgradeResponse": [{"remove": "region"}]}`)}
	op := &Operation{Revisions: []*Revision{older, later}}
	reply := func(*BackendCall) *BackendReply { return jsonReply(200, `{"id": "of_1", "region": "eu"}`) }
	for rev, want := range map[*Revision]string{
		older: `{"data":{"id":"of_1"},"meta":{"trace_id":"tr_1"}}`,
		later: `{"data":{"id":"of_1","region":"eu"},"meta":{"trace_id":"tr_1"}}`,
	} {
		res, err := Execute(context.Background(), op, rev, &Request{Path: map[string]string{"id": "of_1"}, Context: Context{TraceID: "tr_1"}}, &backendFunc{reply: reply}, nil, Forward(""))
		if err != nil {
			t.Fatal(err)
		}
		if string(res.Body) != want {
			t.Errorf("%s: %s, want %s", rev.AppVersion, res.Body, want)
		}
	}
}

// A document pulled in the public-operations layout is not checked as a
// latest form first, so FieldVersions holds each since to the rules itself.
func TestFieldVersionsChecksEachSinceItself(t *testing.T) {
	for since, want := range map[string]string{
		"2.2.0": "model Offer.region: since 2.2.0 is later than the version pulled, 2.1.0",
		"x\ny":  `model Offer.region: since "x\ny" is not a semver version`,
	} {
		served := versionedAPI(t, "2.1.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "region", "type": "string"}`)
		served.Operations["getOffer"].Latest().Models["Offer"].Fields[1].Since = since
		if problems := FieldVersions(markedAt(t), served, "2.1.0"); len(problems) != 1 || !strings.HasPrefix(problems[0], want) {
			t.Errorf("since %q: %q", since, problems)
		}
	}
}

func TestFieldVersionsListsAFewProblems(t *testing.T) {
	var fields []string
	for i := range maxProblems + 1 {
		fields = append(fields, fmt.Sprintf(`{"name": "f%d", "type": "string", "since": "1.0.0"}`, i))
	}
	served := versionedAPI(t, "2.1.0", "", strings.Join(fields, ", "))
	problems := FieldVersions(markedAt(t), served, "2.1.0")
	if len(problems) != maxProblems+1 || problems[maxProblems] != "and 1 more" {
		t.Errorf("%d problems: %q", len(problems), problems)
	}
}

// Fields nested deeper than maxSchemaDepth carry no version.
func TestADeepFieldIsNotVersioned(t *testing.T) {
	field := `{"name": "leaf", "type": "string", "since": "2.0.0"}`
	for range maxSchemaDepth + 1 {
		field = `{"name": "nest", "type": "object", "fields": [` + field + `]}`
	}
	doc := versionedAPI(t, "2.0.0", "", field)
	if problems := FieldVersions(nil, doc, "2.0.0"); problems != nil {
		t.Fatal(problems)
	}
	for key := range sinces(doc) {
		if strings.HasSuffix(key, ".leaf") {
			t.Errorf("%s is versioned", key)
		}
	}
	raw, err := doc.Compile(CompileOptions{Title: "Catalog"})
	if err != nil || strings.Count(string(raw), "x-ob-since") != maxSchemaDepth+2 {
		t.Errorf("%d field versions shown: %v", strings.Count(string(raw), "x-ob-since"), err)
	}
}

func TestARefusalQuotesALongSinceCut(t *testing.T) {
	long := strings.Repeat("x", semver.MaxLength+50)
	served := versionedAPI(t, "2.1.0", "", `{"name": "id", "type": "id", "required": true}, {"name": "region", "type": "string"}`)
	served.Operations["getOffer"].Latest().Models["Offer"].Fields[1].Since = long
	problems := FieldVersions(markedAt(t), served, "2.1.0")
	want := `since "` + long[:semver.MaxLength] + `…" is not`
	if len(problems) != 1 || !strings.Contains(problems[0], want) {
		t.Errorf("%q", problems)
	}
	_, err := ParseServed(fmt.Appendf(nil, `{
  "format": "openbyte.api/2", "appVersion": "2.0.0",
  "operations": {"getOffer": {"method": "GET", "path": "/v1/offers", "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "id", "type": "id", "since": %q}]}}}}}
}`, long))
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), long) {
		t.Errorf("validation: %v", err)
	}
	dated := served.Operations["getOffer"].Latest()
	undated := dated.Clone()
	undated.Models["Offer"].Fields[1].Since = ""
	moved := dated.Clone()
	moved.Models["Offer"].Fields[1].Since = "1.0.0"
	for _, from := range []*Revision{undated, moved} {
		if diff := Compare(&from.Contract, &dated.Contract); len(diff.Changes) != 1 || strings.Contains(diff.Changes[0].Detail, long) {
			t.Errorf("compare: %+v", diff.Changes)
		}
	}
	if limit := strings.Repeat("x", semver.MaxLength); shownSince(limit) != limit {
		t.Error("a since as long as a version can be was cut")
	}
}

func TestAnAppsOwnAPINamesASinceOnEveryFieldAndParam(t *testing.T) {
	doc := versionedAPI(t, "2.0.0", "", `{"name": "id", "type": "id", "since": "1.0.0"}, {"name": "name", "type": "string"}`)
	// A second operation carries the same model.
	other := doc.Operations["getOffer"].Latest().Clone()
	other.Path, other.Params[0].Since = "/v1/offers/{id}/copy", "1.0.0"
	doc.Operations["copyOffer"] = &Operation{Revisions: []*Revision{other}}
	err := doc.ValidateLatest()
	for _, want := range []string{"getOffer path.id: needs since", "model Offer.name: needs since"} {
		if err == nil || strings.Count(err.Error(), want) != 1 {
			t.Errorf("%v, want %s once", err, want)
		}
	}
	if err == nil || strings.Contains(err.Error(), "model Offer.id") {
		t.Errorf("a field with a since: %v", err)
	}
	doc.Format = Format
	if err := doc.ValidateLatest(); err != nil && strings.Contains(err.Error(), "needs since") {
		t.Errorf("public operations need no since: %v", err)
	}
}
