package apidef

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func pingRevision(since Date) *Revision {
	return &Revision{Since: since, Contract: Contract{Method: "GET", Path: "/api/ping", Responses: map[string]*Response{"204": {}}}}
}

func documentOf(revisions ...*Revision) *Document {
	return &Document{Format: Format, AppVersion: "1.0.0", Operations: map[string]*Operation{"ping": {Revisions: revisions}}}
}

func marshal(t *testing.T, doc *Document) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHandlerServesTheLatestFormUndated(t *testing.T) {
	handler, err := Handler(marshal(t, documentOf(pingRevision(""))), day("2026-12-04"))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/_kubex/api", nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"since"`) || !strings.Contains(w.Body.String(), `"built":"2026-12-04"`) {
		t.Fatalf("served %d: %s", w.Code, w.Body)
	}
}

func TestParseAcceptsTheDatedForm(t *testing.T) {
	doc, err := Parse(marshal(t, documentOf(pingRevision("2026-11-02"), pingRevision("2026-12-01"))))
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Operations["ping"].Latest().Since; got != "2026-12-01" {
		t.Fatalf("since %q", got)
	}
}

func TestParseRefusesAnythingOutsideBothForms(t *testing.T) {
	removed := pingRevision("")
	removed.Removed = true
	deprecated := pingRevision("")
	deprecated.Deprecated = &Deprecation{Since: "2026-11-02", Note: "use pong"}
	converts := pingRevision("")
	converts.Mapping = &Mapping{ConvertTo: "2026-12-01"}
	for name, c := range map[string]struct {
		doc  *Document
		want string
	}{
		"partly dated":                   {documentOf(pingRevision(""), pingRevision("2026-12-01")), "since must be a YYYY-MM-DD date"},
		"undated with two revisions":     {documentOf(pingRevision(""), pingRevision("")), "exactly one revision"},
		"undated and removed":            {documentOf(removed), "removed"},
		"undated with a deprecated date": {documentOf(deprecated), "deprecated.since"},
		"undated and converting":         {documentOf(converts), "not a later revision"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(marshal(t, c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

func TestValidateLatestRefusesADeprecationDatedAnywhere(t *testing.T) {
	dated := func() *Deprecation { return &Deprecation{Since: "2026-11-02", Note: "use pong"} }
	for where, deprecate := range map[string]func(*Revision){
		"route": func(r *Revision) { r.Deprecated = dated() },
		"query.mode": func(r *Revision) {
			r.Params = []*Param{{Name: "mode", In: InQuery, Schema: Schema{Type: TypeString, Deprecated: dated()}}}
		},
		"body": func(r *Revision) {
			r.Method = "POST"
			r.Body = &Body{Schema: Schema{Type: TypeObject, Fields: []*Field{{Name: "note", Schema: Schema{Type: TypeString, Deprecated: dated()}}}}}
		},
		"response.200": func(r *Revision) {
			r.Responses = map[string]*Response{"200": {Schema: &Schema{Type: TypeArray, Items: &Schema{Type: TypeString, Deprecated: dated()}}}}
		},
		"model Pong": func(r *Revision) {
			r.Responses = map[string]*Response{"200": {Schema: &Schema{Type: TypeRef, Ref: "Pong"}}}
			r.Models = map[string]*Schema{"Pong": {Type: TypeObject, Fields: []*Field{{Name: "id", Schema: Schema{Type: TypeID, Deprecated: dated()}}}}}
		},
		"model Pong enum slow": func(r *Revision) {
			r.Responses = map[string]*Response{"200": {Schema: &Schema{Type: TypeRef, Ref: "Pong"}}}
			r.Models = map[string]*Schema{"Pong": {Type: TypeEnum, Enum: []*EnumValue{{Value: "fast"}, {Value: "slow", Deprecated: dated()}}}}
		},
	} {
		t.Run(where, func(t *testing.T) {
			rev := pingRevision("")
			deprecate(rev)
			want := "deprecated.since (" + where + ")"
			if err := documentOf(rev).ValidateLatest(); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
			undated := rev.Clone()
			if err := documentOf(undatedDeprecations(undated)).ValidateLatest(); err != nil {
				t.Fatalf("with the deprecation undated: %v", err)
			}
		})
	}
}

// undatedDeprecations clears the since of every deprecation in the revision.
func undatedDeprecations(rev *Revision) *Revision {
	undate := func(d *Deprecation) {
		if d != nil {
			d.Since = ""
		}
	}
	undate(rev.Deprecated)
	visit := func(_ string, s *Schema) {
		walk(s, func(n *Schema) {
			undate(n.Deprecated)
			for _, v := range n.Enum {
				undate(v.Deprecated)
			}
		})
	}
	rev.schemas(visit)
	for name, model := range rev.Models {
		visit(name, model)
	}
	return rev
}

func TestValidateRefusesTheLatestForm(t *testing.T) {
	if err := documentOf(pingRevision("")).Validate(); err == nil || !strings.Contains(err.Error(), "since must be a YYYY-MM-DD date") {
		t.Fatalf("got %v", err)
	}
}

func TestLatestOfIsUndated(t *testing.T) {
	ping := pingRevision("")
	ping.Deprecated = &Deprecation{Note: "use pong"}
	src := &Source{
		AppVersion: "1.4.0",
		Models:     map[string]*Schema{"Pong": {Type: TypeObject, Fields: []*Field{field("id", TypeID, true)}}},
		Operations: map[string]*Revision{
			"ping": ping,
			"pong": {Contract: Contract{Method: "GET", Path: "/api/pong", Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeRef, Ref: "Pong"}}}}},
		},
	}
	doc, err := LatestOf(src)
	if err != nil {
		t.Fatal(err)
	}
	raw := marshal(t, doc)
	if strings.Contains(string(raw), `"since"`) || !strings.Contains(string(raw), `"note":"use pong"`) {
		t.Fatalf("want the deprecation note with no since: %s", raw)
	}
	if doc.Operations["pong"].Latest().Models["Pong"] == nil {
		t.Fatal("the shared model is not copied in")
	}
	if _, err := Handler(raw, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestTheLatestFormNamesTheAppVersion(t *testing.T) {
	for version, want := range map[string]string{"": "names the app's version", "v1.4.0": "not a semver version", "1.4": "not a semver version"} {
		doc := documentOf(pingRevision(""))
		doc.AppVersion = version
		if err := doc.ValidateLatest(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("appVersion %q: got %v, want %q", version, err, want)
		}
	}
	appOnly := &Document{Format: Format, App: map[string]*Contract{"ping": {Method: "GET", Path: "/api/ping", Responses: map[string]*Response{"204": {}}}}}
	if err := appOnly.ValidateLatest(); err != nil {
		t.Errorf("an app serving only its own endpoints needs no version: %v", err)
	}
	stored := documentOf(pingRevision("2026-11-02"))
	stored.AppVersion = ""
	if err := stored.Validate(); err != nil {
		t.Errorf("a stored document needs no version: %v", err)
	}
	tagged := documentOf(pingRevision(""))
	tagged.Operations["ping"].Revisions[0].AppVersion = "1.0.0"
	if err := tagged.ValidateLatest(); err == nil || !strings.Contains(err.Error(), "the platform sets each revision's") {
		t.Errorf("a revision's app version in the latest form: %v", err)
	}
	for _, version := range []string{"9.9.9\r\nX: y", "v1"} {
		stored := documentOf(pingRevision("2026-11-02"))
		stored.Operations["ping"].Revisions[0].AppVersion = version
		if err := stored.Validate(); err == nil || !strings.Contains(err.Error(), "is not a semver version") {
			t.Errorf("a stored revision's app version %q: %v", version, err)
		}
	}
	served, err := LatestOf(&Source{AppVersion: "1.4.0", Operations: map[string]*Revision{"ping": pingRevision("")}})
	if err != nil || served.AppVersion != "1.4.0" {
		t.Errorf("LatestOf: %v %v", served, err)
	}
}
