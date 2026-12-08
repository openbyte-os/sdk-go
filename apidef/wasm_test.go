package apidef

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/openbyte-os/sdk-go/apidef/transformer"
)

const wasmFile = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"

const wasmProductJSON = `{
  "method": "POST", "path": "/products/{productId}",
  "params": [{"name": "productId", "in": "path", "type": "id", "required": true}],
  "body": {"required": true, "type": "object", "fields": [{"name": "name", "type": "string", "required": true}]},
  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "id", "type": "id", "required": true}]}}},
  "errors": [{"code": "name_taken", "status": 409, "description": "Another product has this name."}],
  "mapping": {"wasm": "` + wasmFile + `"}
}`

// runnerFunc stands in for the platform's WASM runtime.
type runnerFunc func(in *transformer.Input, call func(*transformer.Call) *transformer.Reply) (*transformer.Output, error)

func (f runnerFunc) Run(_ context.Context, file string, in *transformer.Input, call func(*transformer.Call) *transformer.Reply) (*transformer.Output, error) {
	if file != wasmFile {
		return nil, errors.New("unknown file")
	}
	return f(in, call)
}

func TestWasmTransformerServesACheckedRequestAndItsReplyIsChecked(t *testing.T) {
	rev := parseRevision(t, wasmProductJSON)
	rev.AppVersion = "2.1.0"
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"ref": "p_1"}`) }}
	runner := runnerFunc(func(in *transformer.Input, call func(*transformer.Call) *transformer.Reply) (*transformer.Output, error) {
		if in.Path["productId"] != "p_1" || in.Body.(map[string]any)["name"] != "Plan" || in.Context["workspace"] != "ws_1" {
			t.Fatalf("input: %+v", in)
		}
		reply := call(&transformer.Call{Name: "rename", Method: "PUT", Path: "/api/products/p_1", Headers: map[string][]string{"X-Step": {"1"}}, Body: []byte(`{"title": "Plan"}`)})
		if reply.Error != "" || reply.Status != 200 {
			t.Fatalf("reply: %+v", reply)
		}
		return &transformer.Output{Status: 200, Body: json.RawMessage(`{"id": "p_1", "cost": 4}`)}, nil
	})
	in := &Request{
		Path: map[string]string{"productId": "p_1"}, Body: []byte(`{"name": "Plan"}`),
		Context: Context{Workspace: "ws_1", IdempotencyKey: "key-1"},
	}
	res, err := Execute(context.Background(), nil, rev, in, backend, runner)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Body) != `{"id":"p_1"}` {
		t.Fatalf("the undeclared field reached the caller: %s", res.Body)
	}
	sent := backend.calls[0]
	if sent.Method != "PUT" || sent.Path != "/api/products/p_1" || sent.IdempotencyKey != CallKey("key-1", "rename") || sent.AppVersion != "2.1.0" {
		t.Fatalf("call: %+v", sent)
	}

	_, err = Execute(context.Background(), nil, rev, &Request{Path: map[string]string{"productId": "p_1"}, Body: []byte(`{}`)}, backend, runner)
	if publicError(t, err).Code != CodeValidationFailed {
		t.Fatalf("an invalid request reached the transformer: %v", err)
	}
}

func TestWasmTransformerAnswersOnlyWhatTheContractDeclares(t *testing.T) {
	rev := parseRevision(t, wasmProductJSON)
	in := &Request{Path: map[string]string{"productId": "p_1"}, Body: []byte(`{"name": "Plan"}`)}
	answer := func(out *transformer.Output) error {
		_, err := Execute(context.Background(), nil, rev, in, nil, runnerFunc(func(*transformer.Input, func(*transformer.Call) *transformer.Reply) (*transformer.Output, error) {
			return out, nil
		}))
		return err
	}
	if public := publicError(t, answer(&transformer.Output{Error: "name_taken"})); public.Status != 409 || public.Message != "Another product has this name." {
		t.Fatalf("declared error: %+v", public)
	}
	for name, out := range map[string]*transformer.Output{
		"undeclared error":  {Error: "out_of_stock"},
		"undeclared status": {Status: 201, Body: json.RawMessage(`{"id": "p_1"}`)},
		"missing field":     {Status: 200, Body: json.RawMessage(`{}`)},
	} {
		if public := publicError(t, answer(out)); public.Code != CodeUpstreamError {
			t.Fatalf("%s reached the caller: %+v", name, public)
		}
	}
	if _, err := Execute(context.Background(), nil, rev, in, nil, nil); publicError(t, err).Code != CodeUpstreamError {
		t.Fatalf("no runner: %v", err)
	}
}

func TestWasmMappingCarriesNoRules(t *testing.T) {
	rev := parseRevision(t, wasmProductJSON)
	rev.Mapping.Calls = []*Call{{Name: "get", Method: "GET", Path: "/x"}}
	if err := rev.Validate(); err == nil || !strings.Contains(err.Error(), "no rules of its own") {
		t.Fatalf("rules beside a WASM file: %v", err)
	}
	rev = parseRevision(t, wasmProductJSON)
	rev.Mapping.Wasm = "not-a-digest"
	if err := rev.Validate(); err == nil {
		t.Fatal("a file must be named by its SHA-256")
	}
}

func TestHandlerServesTheTransformersTheDefinitionNames(t *testing.T) {
	file := []byte("test")
	rev := parseRevision(t, wasmProductJSON)
	rev.Since = "2026-11-01"
	raw, err := json.Marshal(&Document{Format: Format, Operations: map[string]*Operation{"renameProduct": {Revisions: []*Revision{rev}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Handler(raw, time.Now()); err == nil {
		t.Fatal("a named file that is not provided must be refused")
	}
	handler, err := Handler(raw, time.Now(), file)
	if err != nil {
		t.Fatal(err)
	}
	get := func(query url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/_kubex/api?"+query.Encode(), nil))
		return w
	}
	if w := get(url.Values{FileQuery: {wasmFile}}); w.Code != 200 || w.Body.String() != "test" || w.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("file: %d %q", w.Code, w.Body)
	}
	if w := get(url.Values{FileQuery: {strings.Repeat("0", 64)}}); w.Code != 404 {
		t.Fatalf("unknown file: %d", w.Code)
	}
	if w := get(nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"format"`) {
		t.Fatalf("definition: %d", w.Code)
	}
}

func TestApplyDatesAnOperationsDeprecationOnce(t *testing.T) {
	doc := &Document{Format: Format}
	rev := parseRevision(t, wasmProductJSON)
	if _, err := doc.Apply("renameProduct", rev, "2026-10-05"); err != nil {
		t.Fatal(err)
	}
	rev.Deprecated = &Deprecation{Note: "Use updateProduct."}
	if _, err := doc.Apply("renameProduct", rev, "2026-11-20"); err != nil {
		t.Fatal(err)
	}
	rev.Deprecated = &Deprecation{Note: "Use updateProduct instead."}
	if _, err := doc.Apply("renameProduct", rev, "2026-12-02"); err != nil {
		t.Fatal(err)
	}
	if got := doc.Operations["renameProduct"].Latest().Deprecated; got.Since != "2026-11-20" || got.Note != "Use updateProduct instead." {
		t.Fatalf("deprecation: %+v", got)
	}
}
