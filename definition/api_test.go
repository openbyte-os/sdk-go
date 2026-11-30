package definition

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openbyte-os/sdk-go/apidef"
	"github.com/openbyte-os/sdk-go/app"
)

func TestWithAPIServesTheDefinitionWithItsBuildDay(t *testing.T) {
	raw := []byte(`{"format":"openbyte.api/1","operations":{"ping":{"revisions":[{"since":"2026-11-02","method":"GET","path":"/ping","responses":{"200":{"description":"OK"}}}]}}}`)
	built := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	handler, err := New(app.Definition{}).WithAPI(raw, built).Build()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, app.PathAPI, nil))
	var served apidef.Served
	if err := json.Unmarshal(w.Body.Bytes(), &served); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	if served.Built != "2026-11-20" || served.Operations["ping"].Latest().Since != "2026-11-02" {
		t.Fatalf("served %+v", served)
	}
	if _, err := New(app.Definition{}).WithAPI([]byte(`{"format":"openbyte.api/1","operations":{"Bad Name":{"revisions":[{"since":"2026-11-02","method":"GET","path":"/ping"}]}}}`), built).Build(); err == nil {
		t.Fatal("an invalid definition must fail the build")
	}
}
