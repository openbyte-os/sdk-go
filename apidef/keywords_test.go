package apidef

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// keywordAPI is an API whose createThing takes a body field of schema.
func keywordAPI(schema string) []byte {
	return fmt.Appendf(nil, `{"format": "openbyte.api/2", "appVersion": "1.0.0", "operations": {"createThing": {
  "method": "POST", "path": "/v1/things", "responses": {"204": {}},
  "body": {"required": true, "type": "object", "fields": [{"name": "value", "since": "1.0.0", %s}]}}}}`, schema)
}

func TestAKeywordNoValueCanMeetIsRefused(t *testing.T) {
	for schema, want := range map[string]string{
		`"type": "string", "pattern": "a(b"`:                           `pattern "a(b" is not a regular expression`,
		`"type": "string", "exclusiveMin": 1`:                          "exclusiveMin, exclusiveMax and multipleOf bound a number, not a string",
		`"type": "integer", "min": 1, "exclusiveMin": 0`:               "takes min or exclusiveMin",
		`"type": "integer", "max": 1, "exclusiveMax": 2`:               "takes min or exclusiveMin",
		`"type": "integer", "exclusiveMin": 5, "exclusiveMax": 5`:      "no value is within its bounds",
		`"type": "integer", "min": 5, "exclusiveMax": 5`:               "no value is within its bounds",
		`"type": "integer", "min": 6, "max": 5`:                        "no value is within its bounds",
		`"type": "number", "multipleOf": 0`:                            "multipleOf must be greater than 0",
		`"type": "string", "unique": true`:                             "unique holds an array of scalars",
		`"type": "array", "unique": true, "items": {"type": "object"}`: "unique holds an array of scalars",
		`"type": "array", "unique": true, "items": {"type": "oneOf", "discriminator": "kind", "variants": {"a": {"type": "object", "fields": [{"name": "kind", "since": "1.0.0", "type": "string"}]}}}`: "unique holds an array of scalars",
		`"type": "integer", "min": 1, "default": 0`:                                         "default 0 does not meet its own schema",
		`"type": "string", "default": 5`:                                                    "default 5 does not meet its own schema",
		`"type": "integer", "exclusiveMin": 1, "default": 1`:                                "default 1 is not greater than 1",
		`"type": "number", "exclusiveMax": 1.5, "default": 1.5`:                             "default 1.5 is not less than 1.5",
		`"type": "number", "multipleOf": 0.01, "default": 0.305`:                            "default 0.305 is not a multiple of 0.01",
		`"type": "array", "unique": true, "items": {"type": "number"}, "default": [1, 1.0]`: "default [1,1.0] repeats an item",
	} {
		_, err := ParseServed(keywordAPI(schema))
		if err == nil || !strings.Contains(err.Error(), "body.value: "+want) {
			t.Errorf("%s: %v, want %s", schema, err, want)
		}
	}
	for _, schema := range []string{
		`"type": "integer", "min": 5, "max": 5`,
		`"type": "integer", "exclusiveMin": 0, "max": 10, "multipleOf": 5, "default": 5`,
		`"type": "number", "multipleOf": 0.01, "default": 0.3`,
		`"type": "array", "unique": true, "items": {"type": "string"}, "default": ["a", "b"]`,
		`"type": "array", "unique": true, "items": {"type": "string"}`,
	} {
		if _, err := ParseServed(keywordAPI(schema)); err != nil {
			t.Errorf("%s: %v", schema, err)
		}
	}
}

// Stored revisions are held to the pattern rule too.
func TestAStoredPatternMustCompile(t *testing.T) {
	rev := &Revision{}
	if err := json.Unmarshal([]byte(`{"since": "2026-10-01", "method": "GET", "path": "/things", "responses": {"200": {"schema": {"type": "string", "pattern": "a(b"}}}}`), rev); err != nil {
		t.Fatal(err)
	}
	if err := rev.Validate(); err == nil || !strings.Contains(err.Error(), "is not a regular expression") {
		t.Errorf("%v", err)
	}
}

// The new keywords are declared, not enforced; a pattern always was.
func TestTheGatewayLeavesDeclaredKeywordsUnchecked(t *testing.T) {
	for _, tt := range []struct {
		schema, body, want string
	}{
		{`"type": "integer", "exclusiveMin": 0`, `0`, ""},
		{`"type": "number", "exclusiveMax": 1.5`, `2`, ""},
		{`"type": "integer", "multipleOf": 5`, `12`, ""},
		{`"type": "array", "unique": true, "items": {"type": "number"}`, `[1, 1]`, ""},
		{`"type": "string", "pattern": "^[a-z]+$"`, `"Abc"`, "does not match the expected format"},
	} {
		served, err := ParseServed(keywordAPI(tt.schema))
		if err != nil {
			t.Fatal(err)
		}
		_, err = served.Operations["createThing"].Latest().read(&Request{Body: []byte(`{"value": ` + tt.body + `}`)})
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("%s with %s: %v", tt.schema, tt.body, err)
		case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("%s with %s: %v, want %s", tt.schema, tt.body, err, tt.want)
		}
	}
}

// A pattern that cannot compile refuses every value, should one reach the
// gateway.
func TestAPatternThatCannotCompileRefuses(t *testing.T) {
	k := &checker{}
	k.value("value", &Schema{Type: TypeString, Pattern: "a(b"}, "a(b")
	if len(k.problems) != 1 {
		t.Errorf("problems %v", k.problems)
	}
}

// The gateway does not enforce the new keywords, so changing one changes
// the documentation only, in a request or a response.
func TestAKeywordChangeIsDocumentation(t *testing.T) {
	number := func(keywords string) Schema {
		var s Schema
		if err := json.Unmarshal([]byte(`{"type": "number"`+keywords+`}`), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, change := range [][2]string{
		{``, `, "exclusiveMin": 0`},
		{`, "exclusiveMax": 9`, `, "exclusiveMax": 8`},
		{`, "multipleOf": 2`, `, "multipleOf": 3`},
		{``, `, "multipleOf": 5`},
	} {
		a, b := number(change[0]), number(change[1])
		request := Compare(&Contract{Body: &Body{Schema: a}}, &Contract{Body: &Body{Schema: b}})
		response := Compare(&Contract{Responses: map[string]*Response{"200": {Schema: &a}}}, &Contract{Responses: map[string]*Response{"200": {Schema: &b}}})
		if request.Level != Docs || response.Level != Docs {
			t.Errorf("%q to %q: request %s, response %s", change[0], change[1], request.Level, response.Level)
		}
	}
	list := func(unique bool) Schema {
		return Schema{Type: TypeArray, Unique: unique, Items: &Schema{Type: TypeString}}
	}
	if d := Compare(&Contract{Body: &Body{Schema: list(false)}}, &Contract{Body: &Body{Schema: list(true)}}); d.Level != Docs {
		t.Errorf("unique: %s", d.Level)
	}
}

// Moving an enum into a shared model changes nothing on the wire.
func TestAnInlineValueMovedIntoAModelIsTheSameShape(t *testing.T) {
	inline := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/things",
	  "params": [{"name": "status", "in": "query", "type": "enum", "enum": [{"value": "a"}, {"value": "b"}]}],
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "status", "type": "enum", "enum": [{"value": "a"}, {"value": "b"}]},
	    {"name": "previous", "type": "enum", "nullable": true, "enum": [{"value": "a"}, {"value": "b"}]}]}}}}`)
	shared := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/things",
	  "params": [{"name": "status", "in": "query", "type": "ref", "ref": "Status"}],
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "status", "type": "ref", "ref": "Status"},
	    {"name": "previous", "type": "ref", "ref": "Status", "nullable": true}]}}},
	  "models": {"Status": {"type": "enum", "description": "A state.", "enum": [{"value": "a"}, {"value": "b"}]}}}`)
	for _, pair := range [][2]*Revision{{inline, shared}, {shared, inline}} {
		if d := Compare(&pair[0].Contract, &pair[1].Contract); d.Level != Docs {
			t.Errorf("%s: %+v", d.Level, d.Changes)
		}
	}
	widened := shared.Clone()
	widened.Models["Status"].Enum = append(widened.Models["Status"].Enum, &EnumValue{Value: "c"})
	if d := Compare(&inline.Contract, &widened.Contract); d.Level != Breaking {
		t.Errorf("a value added through the model: %s", d.Level)
	}
}

func TestCompileWritesTheNewKeywords(t *testing.T) {
	served, err := ParseServed(keywordAPI(`"type": "array", "unique": true, "items": {"type": "number", "exclusiveMin": 0, "exclusiveMax": 1, "multipleOf": 0.25}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := served.Compile(CompileOptions{Title: "Things"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `"items":{"exclusiveMaximum":1,"exclusiveMinimum":0,"multipleOf":0.25,"type":"number"},"type":"array","uniqueItems":true`; !strings.Contains(string(raw), want) {
		t.Errorf("3.1: %s", raw)
	}
	public, err := OpenAPI("Things", Latest, served.LatestRevisions())
	if err != nil {
		t.Fatal(err)
	}
	if want := `"exclusiveMaximum":true,"exclusiveMinimum":true,"maximum":1,"minimum":0,"multipleOf":0.25`; !strings.Contains(string(public), want) {
		t.Errorf("3.0: %s", public)
	}
}

// A default that leads back to its own field is refused, not filled in
// without end.
func TestADefaultThatLeadsBackToItselfIsRefused(t *testing.T) {
	for name, models := range map[string]string{
		"itself": `"Node": {"type": "object", "fields": [{"name": "child", "since": "1.0.0", "type": "ref", "ref": "Node", "default": {}}]}`,
		"a pair": `"Node": {"type": "object", "fields": [{"name": "child", "since": "1.0.0", "type": "ref", "ref": "Leaf", "default": {}}]},
		  "Leaf": {"type": "object", "fields": [{"name": "parent", "since": "1.0.0", "type": "ref", "ref": "Node", "default": {}}]}`,
	} {
		raw := []byte(`{"format": "openbyte.api/2", "appVersion": "1.0.0", "operations": {"createNode": {
		  "method": "POST", "path": "/v1/nodes", "responses": {"204": {}}, "body": {"required": true, "type": "ref", "ref": "Node"}}},
		  "models": {` + models + `}}`)
		if _, err := ParseServed(raw); err == nil || !strings.Contains(err.Error(), "has a default that leads back to itself") {
			t.Errorf("%s: %v", name, err)
		}
		api := &API{}
		if err := json.Unmarshal(raw, api); err != nil {
			t.Fatal(err)
		}
		rev, err := api.Source().revision("createNode")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rev.read(&Request{Body: []byte(`{}`)}); err == nil || !strings.Contains(err.Error(), "leads back to itself") {
			t.Errorf("%s at the gateway: %v", name, err)
		}
	}
}

// A shape moved out of a model is still compared field by field beneath the
// first level.
func TestAShapeMovedOutOfAModelIsComparedAllTheWayDown(t *testing.T) {
	modelled := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/nodes", "responses": {"200": {"schema": {"type": "ref", "ref": "Node"}}},
	  "models": {"Node": {"type": "object", "fields": [{"name": "id", "type": "string", "required": true}, {"name": "child", "type": "ref", "ref": "Node"}]}}}`)
	inline := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/nodes", "responses": {"200": {"schema": {"type": "object", "fields": [
	  {"name": "id", "type": "string", "required": true}, {"name": "child", "type": "object", "fields": [{"name": "name", "type": "integer"}]}]}}}}`)
	d := Compare(&modelled.Contract, &inline.Contract)
	if d.Level != Breaking || !slices.ContainsFunc(d.Changes, func(c Change) bool { return c.Path == "response.200.child.id" }) {
		t.Errorf("%s: %+v", d.Level, d.Changes)
	}
}

// A default a ref declares for itself counts when the shape moves inline.
func TestARefsOwnDefaultIsCompared(t *testing.T) {
	withDefault := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/things", "responses": {"204": {}},
	  "body": {"type": "object", "fields": [{"name": "kind", "type": "ref", "ref": "Kind", "default": "a"}]},
	  "models": {"Kind": {"type": "enum", "enum": [{"value": "a"}, {"value": "b"}]}}}`)
	without := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/things", "responses": {"204": {}},
	  "body": {"type": "object", "fields": [{"name": "kind", "type": "enum", "enum": [{"value": "a"}, {"value": "b"}]}]}}`)
	if d := Compare(&withDefault.Contract, &without.Contract); d.Level != Breaking {
		t.Errorf("%s: %+v", d.Level, d.Changes)
	}
}

// Each item of a list has its own defaults filled in.
func TestADefaultFillsEveryItem(t *testing.T) {
	served, err := ParseServed(keywordAPI(`"type": "array", "items": {"type": "object", "fields": [{"name": "kind", "since": "1.0.0", "type": "string", "default": "a"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	roots, err := served.Operations["createThing"].Latest().read(&Request{Body: []byte(`{"value": [{}, {}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := json.Marshal(roots["body"]); string(body) != `{"value":[{"kind":"a"},{"kind":"a"}]}` {
		t.Errorf("body %s", body)
	}
}

// Renaming a model that holds itself is compared to an end: each model pair
// is compared once.
func TestARecursiveModelRenamedIsComparedToAnEnd(t *testing.T) {
	node := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/nodes", "responses": {"200": {"schema": {"type": "ref", "ref": "Node"}}},
	  "models": {"Node": {"type": "object", "fields": [{"name": "children", "type": "array", "items": {"type": "ref", "ref": "Node"}}]}}}`)
	tree := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/nodes", "responses": {"200": {"schema": {"type": "ref", "ref": "Tree"}}},
	  "models": {"Tree": {"type": "object", "fields": [{"name": "children", "type": "array", "items": {"type": "ref", "ref": "Tree"}}]}}}`)
	done := make(chan Diff, 1)
	go func() { done <- Compare(&node.Contract, &tree.Contract) }()
	select {
	case d := <-done:
		if d.Level != Docs {
			t.Errorf("%s: %+v", d.Level, d.Changes)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("comparing a renamed recursive model did not finish")
	}
}

// A ref's own description stands when the shape it refers to is compared
// inline, so one moved into a model with the same description is unchanged.
func TestARefsOwnDescriptionIsCompared(t *testing.T) {
	inline := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/things", "responses": {"200": {"schema": {"type": "object", "fields": [
	  {"name": "kind", "type": "enum", "description": "What the thing is.", "enum": [{"value": "a"}]}]}}}}`)
	shared := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/things", "responses": {"200": {"schema": {"type": "object", "fields": [
	  {"name": "kind", "type": "ref", "ref": "Kind", "description": "What the thing is."}]}}},
	  "models": {"Kind": {"type": "enum", "description": "A kind.", "enum": [{"value": "a"}]}}}`)
	d := Compare(&inline.Contract, &shared.Contract)
	if slices.ContainsFunc(d.Changes, func(c Change) bool { return strings.Contains(c.Detail, "description") }) {
		t.Errorf("the ref's own description was not compared: %+v", d.Changes)
	}
}
