package apidef

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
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
		`"type": "integer", "min": 1, "default": 0`:                    "default 0 does not meet its own schema",
		`"type": "string", "default": 5`:                               "default 5 does not meet its own schema",
	} {
		_, err := ParseServed(keywordAPI(schema))
		if err == nil || !strings.Contains(err.Error(), "body.value: "+want) {
			t.Errorf("%s: %v, want %s", schema, err, want)
		}
	}
	for _, schema := range []string{
		`"type": "integer", "min": 5, "max": 5`,
		`"type": "integer", "exclusiveMin": 0, "max": 10, "multipleOf": 5, "default": 5`,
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

func TestTheGatewayHoldsAValueToItsKeywords(t *testing.T) {
	for _, tt := range []struct {
		schema, body, want string
	}{
		{`"type": "integer", "exclusiveMin": 0`, `0`, "must be greater than 0"},
		{`"type": "integer", "exclusiveMin": 0`, `1`, ""},
		{`"type": "number", "exclusiveMax": 1.5`, `1.5`, "must be less than 1.5"},
		{`"type": "number", "exclusiveMax": 1.5`, `1.49`, ""},
		{`"type": "number", "multipleOf": 0.01`, `0.3`, ""},
		{`"type": "number", "multipleOf": 0.01`, `0.305`, "must be a multiple of 0.01"},
		{`"type": "integer", "multipleOf": 5`, `10`, ""},
		{`"type": "integer", "multipleOf": 5`, `12`, "must be a multiple of 5"},
		{`"type": "array", "unique": true, "items": {"type": "number"}`, `[1, 2, 1.0]`, "body.value[2]: repeats an earlier item"},
		{`"type": "array", "unique": true, "items": {"type": "string"}`, `["a", "b"]`, ""},
		{`"type": "array", "items": {"type": "string"}`, `["a", "a"]`, ""},
		{`"type": "string", "pattern": "^[a-z]+$"`, `"Abc"`, "does not match the expected format"},
	} {
		served, err := ParseServed(keywordAPI(tt.schema))
		if err != nil {
			t.Fatal(err)
		}
		rev := served.Operations["createThing"].Latest()
		_, err = rev.read(&Request{Body: []byte(`{"value": ` + tt.body + `}`)})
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

func TestADefaultFillsAnAbsentField(t *testing.T) {
	served, err := ParseServed(keywordAPI(`"type": "integer", "default": 5`))
	if err != nil {
		t.Fatal(err)
	}
	roots, err := served.Operations["createThing"].Latest().read(&Request{Body: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := json.Marshal(roots["body"]); string(body) != `{"value":5}` {
		t.Errorf("body %s", body)
	}
}

func TestTighteningAKeywordBreaksARequestAndLooseningAResponse(t *testing.T) {
	number := func(keywords string) *Contract {
		var s Schema
		if err := json.Unmarshal([]byte(`{"type": "number"`+keywords+`}`), &s); err != nil {
			t.Fatal(err)
		}
		return &Contract{Method: "POST", Path: "/x", Body: &Body{Schema: s}, Responses: map[string]*Response{"200": {Schema: &s}}}
	}
	for _, tt := range []struct {
		from, to          string
		request, response Level
	}{
		{``, `, "exclusiveMin": 0`, Breaking, Additive},
		{`, "exclusiveMin": 0`, `, "exclusiveMin": 1`, Breaking, Additive},
		{`, "exclusiveMin": 1`, `, "exclusiveMin": 0`, Additive, Breaking},
		{`, "exclusiveMax": 9`, `, "exclusiveMax": 8`, Breaking, Additive},
		{`, "exclusiveMax": 8`, ``, Additive, Breaking},
		{``, `, "multipleOf": 5`, Breaking, Additive},
		{`, "multipleOf": 5`, `, "multipleOf": 10`, Breaking, Additive},
		{`, "multipleOf": 10`, `, "multipleOf": 5`, Additive, Breaking},
		{`, "multipleOf": 2`, `, "multipleOf": 3`, Breaking, Breaking},
	} {
		a, b := number(tt.from), number(tt.to)
		request := Compare(&Contract{Method: "POST", Path: "/x", Body: a.Body}, &Contract{Method: "POST", Path: "/x", Body: b.Body})
		response := Compare(&Contract{Method: "POST", Path: "/x", Responses: a.Responses}, &Contract{Method: "POST", Path: "/x", Responses: b.Responses})
		if request.Level != tt.request || response.Level != tt.response {
			t.Errorf("%q to %q: request %s, response %s; want %s, %s", tt.from, tt.to, request.Level, response.Level, tt.request, tt.response)
		}
	}
	list := func(unique bool) *Schema {
		return &Schema{Type: TypeArray, Unique: unique, Items: &Schema{Type: TypeString}}
	}
	if d := Compare(&Contract{Body: &Body{Schema: *list(false)}}, &Contract{Body: &Body{Schema: *list(true)}}); d.Level != Breaking {
		t.Errorf("a request made unique: %s", d.Level)
	}
	if d := Compare(&Contract{Responses: map[string]*Response{"200": {Schema: list(true)}}}, &Contract{Responses: map[string]*Response{"200": {Schema: list(false)}}}); d.Level != Breaking {
		t.Errorf("a response no longer unique: %s", d.Level)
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
