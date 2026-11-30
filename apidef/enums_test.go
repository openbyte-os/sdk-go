package apidef

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
)

// enumsJSON is one operation whose request and response carry the shared
// enum Status, and an inline enum on the request.
const enumsJSON = `{
  "format": "openbyte.api/1",
  "operations": {
    "listDevices": {
      "revisions": [{
        "since": "2025-01-06",
        "method": "GET",
        "path": "/devices",
        "params": [
          {"name": "state", "in": "query", "type": "ref", "ref": "Status"},
          {"name": "sort", "in": "query", "type": "enum", "enum": [{"value": "newest"}, {"value": "oldest"}]}
        ],
        "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [
          {"name": "id", "type": "string", "required": true},
          {"name": "status", "type": "ref", "ref": "Status", "required": true}
        ]}}}},
        "models": {"Status": {"type": "enum", "enum": [{"value": "online"}, {"value": "offline"}, {"value": "retired"}]}},
        "mapping": {
          "calls": [{"name": "app", "method": "GET", "path": "/api/devices", "send": [
            {"to": "query.state", "from": "query.state"},
            {"to": "query.order", "from": "query.sort"}
          ]}],
          "response": {"200": [
            {"to": "body[].id", "from": "app.body[].id"},
            {"to": "body[].status", "from": "app.body[].state", "steps": [{"op": "trim"}]}
          ]}
        }
      }]
    }
  }
}`

func TestEnumLeavesNameSharedAndInlineEnums(t *testing.T) {
	var doc Document
	if err := json.Unmarshal([]byte(enumsJSON), &doc); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, leaf := range doc.Operations["listDevices"].Latest().EnumLeaves("listDevices") {
		got = append(got, leaf.Key+" | "+leaf.Status+" | "+leaf.Path)
	}
	want := []string{"Status |  | query.state", "listDevices query.sort |  | query.sort", "Status | 200 | body[].status"}
	if len(got) != len(want) {
		t.Fatalf("leaves were %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("leaves were %q, want %q", got, want)
		}
	}
}

func TestApplyEnumsMergesValuesInBothDirections(t *testing.T) {
	var doc Document
	if err := json.Unmarshal([]byte(enumsJSON), &doc); err != nil {
		t.Fatal(err)
	}
	doc.Enums = map[string]*EnumMap{
		// Two public values are sent as one app value, and three app values
		// are read as one public value.
		"Status": {
			In:        map[string]string{"online": "1", "offline": "0", "retired": "0"},
			Out:       map[string]string{"1": "online", "active": "online", "ready": "online", "0": "offline"},
			Otherwise: "retired",
		},
	}
	doc.ApplyEnums()
	rev := doc.Operations["listDevices"].Latest()
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if steps := rev.Mapping.Calls[0].Send[1].Steps; steps != nil {
		t.Fatalf("an enum Enums does not name was given steps: %+v", steps)
	}
	status := rev.Mapping.Response["200"][1].Steps
	if len(status) != 2 || status[0].Op != "enum" || status[1].Op != "trim" {
		t.Fatalf("the translation is not the first step: %+v", status)
	}

	backend := &backendFunc{reply: func(call *BackendCall) *BackendReply {
		if call.Query.Get("state") != "0" {
			t.Errorf("retired was sent as %q", call.Query.Get("state"))
		}
		return jsonReply(200, `[{"id": "a", "state": "active"}, {"id": "b", "state": "ready"}, {"id": "c", "state": "0"}, {"id": "d", "state": "9"}]`)
	}}
	res, err := Execute(context.Background(), nil, rev, &Request{Query: url.Values{"state": {"retired"}}}, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"a","status":"online"},{"id":"b","status":"online"},{"id":"c","status":"offline"},{"id":"d","status":"retired"}]`
	if string(res.Body) != want {
		t.Fatalf("response was %s, want %s", res.Body, want)
	}

	// Clearing a translation takes its step back out.
	doc.Enums["Status"] = &EnumMap{}
	doc.ApplyEnums()
	if steps := rev.Mapping.Response["200"][1].Steps; len(steps) != 1 || steps[0].Op != "trim" {
		t.Fatalf("steps after clearing were %+v", steps)
	}
	if steps := rev.Mapping.Calls[0].Send[0].Steps; steps != nil {
		t.Fatalf("an unchanged request translation left steps: %+v", steps)
	}
}
