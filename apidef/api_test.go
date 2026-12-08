package apidef

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

const offersAPI = `{
  "format": "openbyte.api/2", "appVersion": "2.0.0", "title": "Catalog", "basePath": "/api",
  "operations": {
    "listOffers": {
      "method": "GET", "path": "/v1/offers", "resource": "offers", "paginated": true,
      "permissions": ["api.offers.read"], "rateLimit": {"requests": 10, "per": "second"},
      "params": [
        {"since": "1.0.0", "name": "limit", "in": "query", "type": "integer"},
        {"since": "1.0.0", "name": "cursor", "in": "query", "type": "string"},
        {"since": "1.0.0", "name": "status", "in": "query", "type": "string"}
      ],
      "responses": {"200": {"schema": {"type": "array", "items": {"type": "ref", "ref": "OfferRecord"}}}},
      "errors": [{"status": 400, "code": "invalid_cursor"}],
      "migrations": {"2026-10": {"downgradeResponse": [{"remove": "display_name"}]}}
    }
  },
  "models": {"OfferRecord": {"type": "object", "fields": [
    {"since": "1.0.0", "name": "id", "type": "id", "required": true},
    {"since": "1.0.0", "name": "display_name", "type": "string"}
  ]}}
}`

// apiWith is offersAPI with old replaced by new.
func apiWith(t *testing.T, old, new string) []byte {
	t.Helper()
	if !strings.Contains(offersAPI, old) {
		t.Fatalf("offersAPI has no %s", old)
	}
	return []byte(strings.Replace(offersAPI, old, new, 1))
}

func TestAnAPIIsFoldedAsItsLatestForm(t *testing.T) {
	served, err := ParseServed([]byte(offersAPI))
	if err != nil {
		t.Fatal(err)
	}
	doc := served.Document
	rev := doc.Operations["listOffers"].Latest()
	switch {
	case doc.Format != FormatAPI || doc.AppVersion != "2.0.0" || doc.BasePath != "/api":
		t.Errorf("document: %s %s %s", doc.Format, doc.AppVersion, doc.BasePath)
	case rev.Permissions[0] != "api.offers.read" || rev.RateLimit.Requests != 10 || rev.Tags[0] != "offers" || rev.Mapping != nil:
		t.Errorf("revision settings: %+v", rev)
	case rev.Models["OfferRecord"] == nil:
		t.Error("the shared model is not copied into the revision")
	case doc.Operations["listOffers"].Migrations["2026-10"] == nil:
		t.Error("the migration is not carried")
	}
}

func TestAnAPIIsSnakeCaseAndForwardedAsDeclared(t *testing.T) {
	for name, c := range map[string]struct {
		raw  []byte
		want string
	}{
		"camelCase field":     {apiWith(t, `{"since": "1.0.0", "name": "display_name"`, `{"since": "1.0.0", "name": "displayName"`), "names are snake_case"},
		"camelCase param":     {apiWith(t, `"name": "status"`, `"name": "offerStatus"`), "names are snake_case"},
		"doubled underscore":  {apiWith(t, `"invalid_cursor"`, `"invalid__cursor"`), "codes are unique snake_case words"},
		"trailing underscore": {apiWith(t, `"invalid_cursor"`, `"invalid_cursor_"`), "codes are unique snake_case words"},
		"no cursor":           {apiWith(t, `{"since": "1.0.0", "name": "cursor", "in": "query", "type": "string"},`, ``), "declares the query parameter cursor"},
		"a mapping":           {apiWith(t, `"resource": "offers",`, `"resource": "offers", "mapping": {"calls": [{"since": "1.0.0", "name": "list", "method": "GET", "path": "/x"}]},`), "calls nothing"},
	} {
		if name == "a mapping" {
			// Endpoint has no mapping field: the platform can never be handed one.
			var api API
			if err := json.Unmarshal(c.raw, &api); err != nil {
				t.Fatal(err)
			}
			doc, err := LatestOf(api.Source())
			if err != nil {
				t.Fatal(err)
			}
			doc.Operations["listOffers"].Revisions[0].Mapping = &Mapping{Calls: []*Call{{Name: "list", Method: "GET", Path: "/x"}}}
			if err := doc.ValidateLatest(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if _, err := ParseServed(c.raw); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

func TestHandlerServesAnAPIAsDeclared(t *testing.T) {
	handler, err := Handler([]byte(offersAPI), day("2026-12-08"))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/_kubex/api", nil))
	served := &API{}
	if err := json.Unmarshal(w.Body.Bytes(), served); err != nil || served.Format != FormatAPI || served.Built != "2026-12-08" || served.Operations["listOffers"].Resource != "offers" {
		t.Fatalf("served %s: %v", w.Body, err)
	}
	if _, err := Handler(apiWith(t, `{"since": "1.0.0", "name": "display_name"`, `{"since": "1.0.0", "name": "displayName"`), day("2026-12-08")); err == nil {
		t.Fatal("served an API with a camelCase field")
	}
}

func TestABasePathIsAPlainAbsolutePath(t *testing.T) {
	for base, ok := range map[string]bool{
		"/api": true, "/api/v2": true, "": true,
		"api": false, "//evil": false, "/api/": false, "/a/../b": false, "/a/./b": false, "/a?x=1": false, "/a#b": false,
		"/a%2fb": false, "/a b": false, "/{tenant}": false, "/a\\b": false, "http://evil": false,
	} {
		_, err := ParseServed(apiWith(t, `"basePath": "/api"`, `"basePath": `+strconv.Quote(base)))
		if (err == nil) != ok {
			t.Errorf("basePath %q: %v", base, err)
		}
	}
}
