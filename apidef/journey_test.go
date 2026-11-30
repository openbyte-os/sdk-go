package apidef

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/openbyte-os/sdk-go/apidef/transformer"
)

func TestStepsStackInOrder(t *testing.T) {
	for name, c := range map[string]struct {
		steps []*Step
		in    any
		want  any
	}{
		"trim, lower, hash": {[]*Step{{Op: "trim"}, {Op: "lower"}, {Op: "sha256"}}, "  Bob@Example.com ", "5ff860bf1190596c7188ab851db691f0f3169c453936e9e1eba2f9a47f7a0018"},
		"date layouts":      {[]*Step{{Op: "date", Arg: "02/01/2006>date"}}, "27/11/2026", "2026-11-27"},
		"epoch to time":     {[]*Step{{Op: "date", Arg: "epochSeconds>rfc3339"}}, json.Number("0"), "1970-01-01T00:00:00Z"},
		"money units":       {[]*Step{{Op: "multiply", Arg: "100"}, {Op: "round", Arg: "0"}}, json.Number("12.345"), json.Number("1235")},
		"enum with else":    {[]*Step{{Op: "enum", Map: map[string]string{"1": "ACTIVE"}, Arg: "INACTIVE"}}, json.Number("2"), "INACTIVE"},
		"default":           {[]*Step{{Op: "default", Arg: `"GB"`}, {Op: "lower"}}, absent, "gb"},
		"expression":        {[]*Step{{Op: "expr", Arg: `value == "1" ? "ACTIVE" : "GB-" + upper(substr(value, 0, 3))`}}, "abcdef", "GB-ABC"},
		"absent stays":      {[]*Step{{Op: "trim"}, {Op: "upper"}}, absent, absent},
	} {
		got, err := runSteps(c.steps, c.in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %#v, want %#v", name, got, c.want)
		}
	}
	if _, err := runSteps([]*Step{{Op: "enum", Map: map[string]string{"1": "A"}}}, "9"); err == nil {
		t.Error("an untranslated value needs a fallback")
	}
	if problems := stepProblems([]*Step{{Op: "explode"}, {Op: "multiply", Arg: "x"}, {Op: "expr", Arg: "os.Exit(1)"}}); len(problems) != 3 {
		t.Errorf("problems: %v", problems)
	}
}

func TestExpressionsCannotReachBeyondTheValue(t *testing.T) {
	for _, src := range []string{`exec("rm")`, `value.Field`, `[1,2]`, strings.Repeat("a", 600), `value ?`, `"open`} {
		if _, err := parseExpr(src); err == nil {
			t.Errorf("%q parsed", src)
		}
	}
	if got, err := evalExpr(`coalesce(value, "none") + "!"`, nil); err != nil || got != "none!" {
		t.Errorf("coalesce: %v %v", got, err)
	}
}

func TestFormatsAreCheckedAtTheEdge(t *testing.T) {
	rev := &Revision{Contract: Contract{Method: "POST", Path: "/people",
		Body: &Body{Required: true, Schema: Schema{Type: TypeObject, Fields: []*Field{
			{Name: "email", Required: true, Schema: Schema{Type: TypeString, Format: "email"}},
			{Name: "site", Schema: Schema{Type: TypeString, Format: "uri"}},
			{Name: "note", Schema: Schema{Type: TypeString, Format: "plain"}},
		}}},
		Responses: map[string]*Response{"201": {}},
	}}
	if err := rev.Validate(); err != nil {
		t.Fatal(err)
	}
	for body, ok := range map[string]bool{
		`{"email": "a@b.co"}`:                                  true,
		`{"email": "not-an-email"}`:                            false,
		`{"email": "a@b.co", "site": "javascript:alert(1)"}`:   false,
		`{"email": "a@b.co", "note": "<script>x</script>"}`:    false,
		`{"email": "a@b.co", "site": "https://example.com/x"}`: true,
	} {
		_, err := rev.Contract.read(&Request{Body: []byte(body)})
		if (err == nil) != ok {
			t.Errorf("%s: accepted %v", body, err == nil)
		}
	}
	bad := rev.Clone()
	bad.Body.Fields[0].Format = "credit-card"
	if err := bad.Validate(); err == nil {
		t.Error("an unknown format was accepted")
	}
}

func TestMirrorMakesAPublicOperationFromTheApp(t *testing.T) {
	endpoint := &Contract{
		Method: "PATCH", Path: "/api/v1/offers/{offer_id}",
		Params: []*Param{{Name: "offer_id", In: InPath, Required: true, Schema: Schema{Type: TypeString}}},
		Body: &Body{Schema: Schema{Type: TypeObject, Fields: []*Field{
			{Name: "display_name", Schema: Schema{Type: TypeString}},
			{Name: "status", Schema: Schema{Type: TypeRef, Ref: "offer_status"}},
		}}},
		Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeObject, Fields: []*Field{
			{Name: "id", Required: true, Schema: Schema{Type: TypeString}},
			{Name: "display_name", Schema: Schema{Type: TypeString}},
		}}}},
		Models: map[string]*Schema{"offer_status": {Type: TypeEnum, Enum: []*EnumValue{{Value: "1"}, {Value: "2"}}}},
	}
	rev := Mirror(endpoint)
	rev.Since = "2026-11-27"
	if err := (&Document{Format: Format, Operations: map[string]*Operation{"updateOffer": {Revisions: []*Revision{rev}}}, App: map[string]*Contract{"update": endpoint}}).Validate(); err != nil {
		t.Fatalf("the mirrored operation is not valid: %v", err)
	}
	if rev.Path != "/offers/{offerId}" || rev.Body.Fields[0].Name != "displayName" || rev.Body.Fields[1].Ref != "OfferStatus" || rev.Models["OfferStatus"] == nil {
		t.Fatalf("public shape: %s %+v", rev.Path, rev.Body.Fields)
	}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"id": "of_1", "display_name": "Spring", "internal": true}`)
	}}
	in := &Request{Path: map[string]string{"offerId": "of_1"}, Body: []byte(`{"displayName": "Spring"}`)}
	res, err := Execute(context.Background(), nil, rev, in, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if call := backend.calls[0]; call.Path != "/api/v1/offers/of_1" || string(call.Body) != `{"display_name":"Spring"}` {
		t.Fatalf("the app received %s %s", call.Path, call.Body)
	}
	if string(res.Body) != `{"displayName":"Spring","id":"of_1"}` {
		t.Fatalf("the caller received %s", res.Body)
	}
}

func TestHooksChangeTheRequestAndTheResponseAroundTheRules(t *testing.T) {
	rev := parseRevision(t, listProductsJSON)
	rev.Mapping.Hooks = wasmFile
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"products": {"p_1": "First"}}`)
	}}
	var phases []string
	runner := runnerFunc(func(in *transformer.Input, call func(*transformer.Call) *transformer.Reply) (*transformer.Output, error) {
		phases = append(phases, in.Phase)
		if call != nil {
			t.Error("a hook can call the app")
		}
		switch in.Phase {
		case transformer.PhaseRequest:
			in.Query["name"] = "hooked"
			return &transformer.Output{Request: in}, nil
		default:
			var items []map[string]any
			json.Unmarshal(in.Response.Body, &items)
			items[0]["name"] = strings.ToUpper(items[0]["name"].(string))
			body, _ := json.Marshal(items)
			in.Response.Body = body
			return in.Response, nil
		}
	})
	res, err := Execute(context.Background(), nil, rev, &Request{Query: url.Values{"name": {"plan"}}}, backend, runner)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(phases, ",") != "request,response" || backend.calls[0].Query.Get("filter") != "hooked" || !strings.Contains(string(res.Body), `"FIRST"`) {
		t.Fatalf("phases %v, app query %v, response %s", phases, backend.calls[0].Query, res.Body)
	}
	// A request a hook makes is held to the contract.
	bad := runnerFunc(func(in *transformer.Input, _ func(*transformer.Call) *transformer.Reply) (*transformer.Output, error) {
		in.Query["unknown"] = "x"
		return &transformer.Output{Request: in}, nil
	})
	if _, err := Execute(context.Background(), nil, rev, &Request{}, backend, bad); publicError(t, err).Code != CodeUpstreamError {
		t.Fatalf("a hook's request beyond the contract: %v", err)
	}
}

func TestPublicPathDropsTheAppsAPIPrefix(t *testing.T) {
	for app, want := range map[string]string{"/api/v1/offers": "/offers", "/api/products": "/products", "/v2/things/{id}": "/things/{id}", "/offers": "/offers", "/api": "/api", "/apiary": "/apiary"} {
		if got := PublicPath(app); got != want {
			t.Errorf("PublicPath(%q) = %q, want %q", app, got, want)
		}
	}
	if v, err := RunSteps([]*Step{{Op: "trim"}, {Op: "upper"}}, " a "); v != "A" || err != nil {
		t.Errorf("RunSteps: %v %v", v, err)
	}
	if v, err := RunSteps([]*Step{{Op: "trim"}}, nil); v != nil || err != nil {
		t.Errorf("RunSteps on no value: %v %v", v, err)
	}
}
