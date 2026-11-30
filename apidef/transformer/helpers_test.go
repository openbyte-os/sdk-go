package transformer

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestInputAndReplyAreReadByName(t *testing.T) {
	in := &Input{
		Path:    map[string]any{"offerId": "of_1"},
		Query:   map[string]any{"status": []any{"active"}},
		Context: map[string]any{"workspace": "ws"},
		Body:    map[string]any{"customer": map[string]any{"email": "a@b.c"}},
	}
	for name, want := range map[string]any{
		"path.offerId": "of_1", "context.workspace": "ws", "body.customer.email": "a@b.c",
		"body.customer.name": nil, "header.missing": nil,
	} {
		if got := in.Get(name); !reflect.DeepEqual(got, want) {
			t.Errorf("in.Get(%q) = %v, want %v", name, got, want)
		}
	}
	reply := &Reply{Status: 422, Headers: map[string][]string{"X-Next": {"c2"}}, Body: []byte(`{"offer": {"id": "of_1"}}`)}
	if reply.Get("body.offer.id") != "of_1" || reply.Get("header.x-next") != "c2" || reply.Get("status") != 422 || reply.Failed() == nil {
		t.Fatalf("reply: %v %v %v %v", reply.Get("body.offer.id"), reply.Get("header.x-next"), reply.Get("status"), reply.Failed())
	}
}

func TestRequestLeavesOutWhatTheCallerDidNotSend(t *testing.T) {
	call, err := NewRequest("save", "PATCH", "/api/offers/{id}").
		Path("id", "of 1/x").
		Query("expand", []any{"prices", "skus"}).
		Query("missing", nil).
		Header("X-Source", "api").
		Set("display_name", "Spring").
		Set("meta.source", "public").
		Set("description", nil).
		Call()
	if err != nil {
		t.Fatal(err)
	}
	if call.Path != "/api/offers/of%201%2Fx" || len(call.Query) != 1 || len(call.Query["expand"]) != 2 || call.Headers["X-Source"][0] != "api" {
		t.Fatalf("call: %+v", call)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || !reflect.DeepEqual(body, map[string]any{"display_name": "Spring", "meta": map[string]any{"source": "public"}}) {
		t.Fatalf("body: %s", call.Body)
	}
	if _, err := NewRequest("get", "GET", "/api/offers/{id}").Call(); err == nil {
		t.Fatal("an unfilled placeholder must stop the call")
	}
	if get, _ := NewRequest("list", "GET", "/api/offers").Call(); get.Body != nil {
		t.Fatalf("a GET with no fields has a body: %s", get.Body)
	}
}

func TestResponseIsBuiltFromFieldsOrAReply(t *testing.T) {
	out := Respond(200).Set("id", "of_1").Set("name", nil).Cursor("c2").Header("X-Total", 3).Output()
	if string(out.Body) != `{"id":"of_1"}` || out.NextCursor != "c2" || out.Header["X-Total"] != "3" || out.Status != 200 {
		t.Fatalf("output: %+v %s", out, out.Body)
	}
	if out := Respond(200).From(&Reply{Body: []byte(`[1,2]`)}).Output(); string(out.Body) != `[1,2]` {
		t.Fatalf("from a reply: %s", out.Body)
	}
	if out := Respond(204).Output(); out.Body != nil {
		t.Fatalf("an empty answer has a body: %s", out.Body)
	}
	if Error("offer_not_found").Error != "offer_not_found" {
		t.Fatal("error code")
	}
}

func TestTypedValuesAreWrittenAsTheirValues(t *testing.T) {
	var missing *string
	name := "Spring"
	call, err := NewRequest("save", "PATCH", "/api/offers/{id}").
		Path("id", Ptr("of_1")).
		Query("name", missing).
		Query("tags", []string{"a", "b"}).
		Set("display_name", &name).
		Set("description", missing).
		Call()
	if err != nil {
		t.Fatal(err)
	}
	if call.Path != "/api/offers/of_1" || call.Query["name"] != nil || len(call.Query["tags"]) != 2 || string(call.Body) != `{"display_name":"Spring"}` {
		t.Fatalf("call: %+v %s", call, call.Body)
	}
	if out := Respond(200).Cursor(missing).Output(); out.NextCursor != "" {
		t.Fatal("a nil cursor was written")
	}
	if Or(missing, "x") != "x" || Or(&name, "x") != "Spring" {
		t.Fatal("Or")
	}
	if v, err := Translate("ACTIVE", map[string]string{"ACTIVE": "active"}); v != "active" || err != nil {
		t.Fatal("Translate")
	}
	if v, err := Translate("GONE", map[string]string{}, "archived"); v != "archived" || err != nil {
		t.Fatal("Translate fallback")
	}
	if _, err := Translate("GONE", map[string]string{}); err == nil {
		t.Fatal("an untranslated value needs a fallback")
	}
}

func TestDecodeReadsTheCallAndTheReplyIntoStructs(t *testing.T) {
	in := &Input{Path: map[string]any{"offerId": "of_1"}, Query: map[string]any{"limit": 20}, Body: map[string]any{"name": "Spring"}}
	var req struct {
		Path struct {
			OfferID string `json:"offerId"`
		} `json:"path"`
		Query struct {
			Limit *int64 `json:"limit"`
		} `json:"query"`
		Body struct {
			Name        *string `json:"name"`
			Description *string `json:"description"`
		} `json:"body"`
	}
	if err := in.Decode(&req); err != nil || req.Path.OfferID != "of_1" || *req.Query.Limit != 20 || *req.Body.Name != "Spring" || req.Body.Description != nil {
		t.Fatalf("decoded %+v (%v)", req, err)
	}
	var reply struct {
		Offers []struct {
			ID string `json:"id"`
		} `json:"offers"`
	}
	if err := (&Reply{Body: []byte(`{"offers":[{"id":"of_1"}]}`)}).Decode(&reply); err != nil || reply.Offers[0].ID != "of_1" {
		t.Fatalf("reply %+v (%v)", reply, err)
	}
}
