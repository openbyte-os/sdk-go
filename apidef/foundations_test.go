package apidef

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestErrorsSayWhatToDoAndWhichValueIsAtFault(t *testing.T) {
	rev := &Revision{Contract: Contract{Method: "POST", Path: "/people",
		Body: &Body{Required: true, Schema: Schema{Type: TypeObject, Fields: []*Field{
			{Name: "email", Required: true, Schema: Schema{Type: TypeString, Format: "email"}},
			{Name: "age", Schema: Schema{Type: TypeInteger}},
		}}},
		Responses: map[string]*Response{"201": {}},
	}}
	_, err := rev.Contract.read(&Request{Body: []byte(`{"age": "old", "nickname": "x"}`)})
	result := ErrorResult(err, "trace-1")
	var body struct {
		Error struct {
			Type, Code, Param, TraceID string
			Errors                     []FieldError
		}
	}
	if json.Unmarshal(result.Body, &body) != nil || body.Error.Type != ErrorInvalidRequest || body.Error.Code != CodeValidationFailed || body.Error.TraceID != "trace-1" {
		t.Fatalf("envelope %s", result.Body)
	}
	got := map[string]string{}
	for _, field := range body.Error.Errors {
		got[field.Param] = field.Code
	}
	if got["body.age"] != FieldInvalid || got["body.email"] != FieldRequired || got["body.nickname"] != FieldUnknown || body.Error.Param != "body.age" {
		t.Fatalf("field errors %+v", body.Error.Errors)
	}
	if result.Headers.Get(HeaderShouldRetry) != "false" {
		t.Errorf("a request to correct is not retried: %q", result.Headers.Get(HeaderShouldRetry))
	}

	for code, want := range map[string]string{CodeRateLimited: "true", CodeUnavailable: "true", CodeRequestInProgress: "true", CodeUpstreamError: "", "offer_expired": "false"} {
		res := ErrorResult(&Error{Status: http.StatusConflict, Code: code, Message: "m", DocURL: "https://docs.example/errors#" + code}, "t")
		if res.Headers.Get(HeaderShouldRetry) != want || !strings.Contains(string(res.Body), `"docUrl":"https://docs.example/errors#`+code+`"`) {
			t.Errorf("%s: should retry %q, body %s", code, res.Headers.Get(HeaderShouldRetry), res.Body)
		}
	}
	if (&Error{Code: "offer_expired"}).Type() != ErrorOperation || (&Error{Code: CodeBlocked}).Type() != ErrorPermission {
		t.Error("error types")
	}
	if public := PublicError(errors.New("dial tcp: refused")); public.Code != CodeUpstreamError || public.Status != http.StatusBadGateway || strings.Contains(public.Message, "dial") {
		t.Errorf("a plain error: %+v", public)
	}
}

func TestOpenEnumsGainValuesWithoutANewVersion(t *testing.T) {
	status := func(open bool, values ...string) *Contract {
		s := Schema{Type: TypeEnum, Open: open}
		for _, v := range values {
			s.Enum = append(s.Enum, &EnumValue{Value: v})
		}
		return &Contract{Method: "GET", Path: "/offers/{id}", Responses: map[string]*Response{"200": {Schema: &Schema{Type: TypeObject, Fields: []*Field{{Name: "status", Schema: s}}}}}}
	}
	if level := Compare(status(false, "active"), status(false, "active", "paused")).Level; level != Breaking {
		t.Errorf("a closed enum gained a value: %v", level)
	}
	if level := Compare(status(true, "active"), status(true, "active", "paused")).Level; level != Additive {
		t.Errorf("an open enum gained a value: %v", level)
	}
	if level := Compare(status(false, "active"), status(true, "active")).Level; level != Breaking {
		t.Errorf("an enum became open: %v", level)
	}
	// The value reaches the caller of an open enum, and is refused from a
	// closed one.
	for open, ok := range map[bool]bool{true: true, false: false} {
		rev := &Revision{Contract: *status(open, "active")}
		rev.Mapping = &Mapping{Calls: []*Call{{Name: "app", Method: "GET", Path: "/x"}}, Response: map[string][]*Rule{"200": {{To: "body.status", From: "app.body.status"}}}}
		backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"status": "paused"}`) }}
		res, err := Execute(context.Background(), nil, rev, &Request{Path: map[string]string{"id": "1"}}, backend, nil)
		if (err == nil && strings.Contains(string(res.Body), "paused")) != ok {
			t.Errorf("open %v: %v %v", open, err, res)
		}
	}
	doc, _ := OpenAPI("t", "1", map[string]*Revision{"getOffer": {Contract: *status(true, "active")}})
	if !strings.Contains(string(doc), `"x-extensible-enum":["active"]`) || strings.Contains(string(doc), `"enum":["active"]`) {
		t.Errorf("open enum in OpenAPI: %s", doc)
	}
}

func TestMetadataIsCheckedAtTheEdge(t *testing.T) {
	rev := &Revision{Contract: Contract{Method: "POST", Path: "/offers",
		Body:      &Body{Schema: Schema{Type: TypeObject, Fields: []*Field{{Name: "metadata", Schema: Schema{Type: TypeMetadata}}}}},
		Responses: map[string]*Response{"201": {}},
	}}
	if err := rev.Validate(); err != nil {
		t.Fatal(err)
	}
	many := map[string]string{}
	for i := range MetadataKeys + 1 {
		many[strings.Repeat("k", i%30+1)+string(rune('a'+i%26))+string(rune('a'+i/26))] = "v"
	}
	tooMany, _ := json.Marshal(map[string]any{"metadata": many})
	for body, ok := range map[string]bool{
		`{"metadata": {"order_id": "6735"}}`:                         true,
		`{"metadata": {"order_id": 6735}}`:                           false,
		`{"metadata": {"a[b]": "x"}}`:                                false,
		`{"metadata": {"` + strings.Repeat("k", 41) + `": "x"}}`:     false,
		`{"metadata": {"note": "` + strings.Repeat("v", 501) + `"}}`: false,
		string(tooMany): false,
	} {
		if _, err := rev.Contract.read(&Request{Body: []byte(body)}); (err == nil) != ok {
			t.Errorf("%.60s: accepted %v", body, err == nil)
		}
	}
	mirrored := Mirror(&Contract{Method: "PATCH", Path: "/api/offers/{id}", Params: []*Param{{Name: "id", In: InPath, Required: true, Schema: Schema{Type: TypeID}}},
		Body:      &Body{Schema: Schema{Type: TypeObject, Fields: []*Field{{Name: "metadata", Schema: Schema{Type: TypeMap, Items: &Schema{Type: TypeString}}}}}},
		Responses: map[string]*Response{"200": {}}})
	if mirrored.Body.Fields[0].Type != TypeMetadata {
		t.Errorf("an app's metadata map was mirrored as %s", mirrored.Body.Fields[0].Type)
	}
}
