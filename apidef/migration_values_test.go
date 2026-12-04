package apidef

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatAndConvertChangeAValueInPlace(t *testing.T) {
	msg := runOps(t, `[
	  {"format": {"path": "name", "steps": ["trim", "upper", {"op": "prefix", "arg": "N-"}]}},
	  {"format": {"path": "price", "steps": [{"op": "multiply", "arg": "100"}]}},
	  {"convert": {"path": "$query.limit", "as": "string:integer"}},
	  {"convert": {"path": "status", "enum": {"live": "active"}, "fallback": "draft"}},
	  {"convert": {"path": "states", "enum": {"live": "active", "paused": "held"}}},
	  {"format": {"path": "missing", "steps": ["trim"]}}
	]`, message{
		"body":   map[string]any{"name": "  ann ", "price": json.Number("2"), "status": "paused", "states": []any{"live", "paused"}},
		"$query": map[string]any{"limit": "10"},
	})
	want := `{"$query":{"limit":10},"body":{"name":"N-ANN","price":200,"states":["active","held"],"status":"draft"}}`
	if got := jsonOf(t, msg); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestFlagsAndLabelsTurnAListIntoBooleansAndBack(t *testing.T) {
	msg := runOps(t, `[{"flags": {"from": "tags", "to": {"vip": "isVip", "new": "isNew"}}}]`, message{"body": map[string]any{"tags": []any{"vip", "other"}}})
	if got := jsonOf(t, msg); got != `{"body":{"isNew":false,"isVip":true,"tags":["vip","other"]}}` {
		t.Fatalf("flags: %s", got)
	}
	msg = runOps(t, `[{"labels": {"to": "tags", "from": {"aFlag": "zeta", "bFlag": "alpha", "cFlag": "old"}}}]`, message{"body": map[string]any{"aFlag": true, "bFlag": true, "cFlag": false}})
	if got := jsonOf(t, msg); !strings.Contains(got, `"tags":["alpha","zeta"]`) {
		t.Fatalf("labels are written in label order: %s", got)
	}
	msg = runOps(t, `[{"labels": {"to": "tags", "from": {"isVip": "vip"}}}]`, message{"body": map[string]any{"isVip": false}})
	if got := jsonOf(t, msg); !strings.Contains(got, `"tags":[]`) {
		t.Fatalf("no label set: %s", got)
	}
	msg = runOps(t, `[{"flags": {"from": "tags", "to": {"vip": "isVip"}}}, {"labels": {"to": "list", "from": {"absent": "x"}}}]`, message{"body": map[string]any{}})
	if got := jsonOf(t, msg); got != `{"body":{}}` {
		t.Fatalf("nothing to read writes nothing: %s", got)
	}
	for ops, body := range map[string]map[string]any{
		`[{"flags": {"from": "tags", "to": {"vip": "isVip"}}}]`:  {"tags": "vip"},
		`[{"labels": {"to": "tags", "from": {"isVip": "vip"}}}]`: {"isVip": "yes"},
	} {
		var list []*Op
		if err := jsonUnmarshal(ops, &list); err != nil {
			t.Fatal(err)
		}
		if err := run(list, message{"body": body}); err == nil {
			t.Errorf("%s ran on %v", ops, body)
		}
	}
}

func TestValueOpsRunOnEachItem(t *testing.T) {
	msg := runOps(t, `[{"flags": {"from": "tags", "to": {"vip": "isVip"}}}, {"each": {"path": "lines", "ops": [{"convert": {"path": "qty", "as": "string:integer"}}]}}]`,
		message{"body": []any{map[string]any{"tags": []any{"vip"}, "lines": []any{map[string]any{"qty": "2"}}}, map[string]any{"tags": []any{}}}})
	if got := jsonOf(t, msg); got != `{"body":[{"isVip":true,"lines":[{"qty":2}],"tags":["vip"]},{"isVip":false,"tags":[]}]}` {
		t.Fatalf("got %s", got)
	}
}

func TestValueOpProblems(t *testing.T) {
	for want, raw := range map[string]string{
		"format step 1: one of":                      `{"upgradeRequest": [{"format": {"path": "a", "steps": ["sha256"]}}]}`,
		"format runs 1 to 16 steps":                  `{"upgradeRequest": [{"format": {"path": "a", "steps": []}}]}`,
		"settings are at most 64 entries of 256":     `{"upgradeRequest": [{"format": {"path": "a", "steps": [{"op": "prefix", "arg": "` + strings.Repeat("x", 300) + `"}]}}]}`,
		"needs a setting":                            `{"upgradeRequest": [{"format": {"path": "a", "steps": ["prefix"]}}]}`,
		"convert takes either as or enum":            `{"upgradeRequest": [{"convert": {"path": "a"}}]}`,
		"convert as: one of":                         `{"upgradeRequest": [{"convert": {"path": "a", "as": "string:money"}}]}`,
		"convert as takes no fallback":               `{"upgradeRequest": [{"convert": {"path": "a", "as": "string:integer", "fallback": "x"}}]}`,
		"flags to holds 1 to 64 entries":             `{"upgradeRequest": [{"flags": {"from": "a", "to": {}}}]}`,
		"labels from: a label is 1 to 256 bytes":     `{"upgradeRequest": [{"labels": {"to": "a", "from": {"b": ""}}}]}`,
		"reads tags, which an earlier op renamed":    `{"upgradeRequest": [{"remove": "tags"}, {"flags": {"from": "tags", "to": {"vip": "isVip"}}}]}`,
		"is not a path":                              `{"upgradeRequest": [{"convert": {"path": "a[]", "as": "string:integer"}}]}`,
		"exactly one of rename, copy, set, default,": `{"upgradeRequest": [{"remove": "a", "format": {"path": "a", "steps": ["trim"]}}]}`,
	} {
		t.Run(want, func(t *testing.T) {
			if problems := strings.Join(parseStep(t, raw).Problems(), "; "); !strings.Contains(problems, want) {
				t.Fatalf("got %q", problems)
			}
		})
	}
	if _, err := ParseMigration([]byte(`{"upgradeRequest": [{"format": {"path": "a", "steps": [{"op": "trim", "when": "x"}]}}]}`)); err == nil {
		t.Fatal("a step with an unknown key parsed")
	}
}

// valueShapes is an older and next GET /thing whose 200 bodies have the
// given fields, as shapesOf, with the step that serves one through the other.
func checkValueStep(t *testing.T, olderFields, nextFields, step string) string {
	t.Helper()
	older, next := shapesOf(t, olderFields, nextFields)
	return strings.Join(CheckMigration(older, next, parseStep(t, step)), "; ")
}

func TestValueOpsMustFitTheShapes(t *testing.T) {
	for want, c := range map[string][3]string{
		"format upper needs text, not integer": {`[{"name": "n", "type": "integer"}]`, `[{"name": "n", "type": "integer"}]`, `{"downgradeResponse": [{"format": {"path": "n", "steps": ["upper"]}}]}`},
		"format round needs a number":          {`[{"name": "n", "type": "string"}]`, `[{"name": "n", "type": "string"}]`, `{"downgradeResponse": [{"format": {"path": "n", "steps": [{"op": "round", "arg": "1"}]}}]}`},
		"convert string:integer cannot read":   {`[{"name": "n", "type": "integer"}]`, `[{"name": "n", "type": "integer"}]`, `{"downgradeResponse": [{"convert": {"path": "n", "as": "string:integer"}}]}`},
		"flags reads a list of labels at tags": {`[{"name": "isVip", "type": "boolean"}]`, `[{"name": "tags", "type": "string"}]`, `{"downgradeResponse": [{"flags": {"from": "tags", "to": {"vip": "isVip"}}}]}`},
		"flags writes true or false":           {`[{"name": "isVip", "type": "string"}]`, `[{"name": "tags", "type": "array", "items": {"type": "string"}}]`, `{"downgradeResponse": [{"flags": {"from": "tags", "to": {"vip": "isVip"}}}]}`},
		"labels reads true or false":           {`[{"name": "tags", "type": "array", "items": {"type": "string"}}]`, `[{"name": "isVip", "type": "string"}]`, `{"downgradeResponse": [{"labels": {"to": "tags", "from": {"isVip": "vip"}}}]}`},
		"labels writes a list":                 {`[{"name": "tags", "type": "string"}]`, `[{"name": "isVip", "type": "boolean"}]`, `{"downgradeResponse": [{"labels": {"to": "tags", "from": {"isVip": "vip"}}}]}`},
	} {
		t.Run(want, func(t *testing.T) {
			if got := checkValueStep(t, c[0], c[1], c[2]); !strings.Contains(got, want) {
				t.Fatalf("got %q", got)
			}
		})
	}
}

func TestValueOpsCompleteAStep(t *testing.T) {
	for name, c := range map[string][3]string{
		"convert a type change": {
			`[{"name": "amount", "type": "string", "required": true}]`,
			`[{"name": "amount", "type": "number", "required": true}]`,
			`{"downgradeResponse": [{"convert": {"path": "amount", "as": "number:string"}}]}`},
		"flags for a list of labels": {
			`[{"name": "isVip", "type": "boolean", "required": true}, {"name": "isNew", "type": "boolean", "required": true}]`,
			`[{"name": "tags", "type": "array", "required": true, "items": {"type": "string"}}]`,
			`{"downgradeResponse": [{"flags": {"from": "tags", "to": {"vip": "isVip", "new": "isNew"}}}]}`},
		"labels for booleans": {
			`[{"name": "tags", "type": "array", "required": true, "items": {"type": "string"}}]`,
			`[{"name": "isVip", "type": "boolean", "required": true}]`,
			`{"downgradeResponse": [{"labels": {"to": "tags", "from": {"isVip": "vip"}}}]}`},
		"convert enum for changed values": {
			`[{"name": "status", "type": "enum", "required": true, "enum": [{"value": "active"}, {"value": "draft"}]}]`,
			`[{"name": "status", "type": "enum", "required": true, "enum": [{"value": "live"}, {"value": "paused"}]}]`,
			`{"downgradeResponse": [{"convert": {"path": "status", "enum": {"live": "active"}, "fallback": "draft"}}]}`},
		"format date for a timestamp made a date": {
			`[{"name": "on", "type": "date", "required": true}]`,
			`[{"name": "on", "type": "timestamp", "required": true}]`,
			`{"downgradeResponse": [{"format": {"path": "on", "steps": [{"op": "date", "arg": "rfc3339>date"}]}}]}`},
		"convert csv:array for a list": {
			`[{"name": "ids", "type": "array", "required": true, "items": {"type": "string"}}]`,
			`[{"name": "ids", "type": "string", "required": true}]`,
			`{"downgradeResponse": [{"convert": {"path": "ids", "as": "csv:array"}}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := checkValueStep(t, c[0], c[1], c[2]); got != "" {
				t.Fatalf("the step is complete: %s", got)
			}
			if got := checkValueStep(t, c[0], c[1], `{}`); got == "" {
				t.Fatal("an empty step passed")
			}
		})
	}
	wrong := `{"downgradeResponse": [{"convert": {"path": "status", "enum": {"live": "gone"}}}]}`
	if got := checkValueStep(t, `[{"name": "status", "type": "enum", "required": true, "enum": [{"value": "active"}]}]`, `[{"name": "status", "type": "enum", "required": true, "enum": [{"value": "live"}]}]`, wrong); !strings.Contains(got, "body.status is carried over with a different type or values") {
		t.Fatalf("a value the older enum lacks: %q", got)
	}
	optionalTags := checkValueStep(t,
		`[{"name": "isVip", "type": "boolean", "required": true}]`,
		`[{"name": "tags", "type": "array", "items": {"type": "string"}}]`,
		`{"downgradeResponse": [{"flags": {"from": "tags", "to": {"vip": "isVip"}}}]}`)
	if !strings.Contains(optionalTags, "body.isVip is required but carried over from a value that may be absent") {
		t.Fatalf("flags from a list that may be absent: %q", optionalTags)
	}
}

func TestExecuteRunsValueOpsOnAPage(t *testing.T) {
	next := parseRevision(t, `{
	  "since": "2026-12-01", "method": "GET", "path": "/members", "paginated": true,
	  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "tags", "type": "array", "required": true, "items": {"type": "string"}}]}}}},
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/members"}], "response": {"200": [{"to": "body", "from": "app.body.items"}]}}
	}`)
	older := parseRevision(t, `{
	  "since": "2026-10-01", "method": "GET", "path": "/members", "paginated": true,
	  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "isVip", "type": "boolean", "required": true}]}}}},
	  "mapping": {"convertTo": "2026-12-01", "migrate": {"downgradeResponse": [{"flags": {"from": "tags", "to": {"vip": "isVip"}}}]}}
	}`)
	if problems := CheckMigration(older, next, older.Mapping.Migrate); len(problems) != 0 {
		t.Fatal(problems)
	}
	op := &Operation{Revisions: []*Revision{older, next}}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"items": [{"tags": ["vip"]}, {"tags": []}]}`)
	}}
	res, err := Execute(context.Background(), op, older, &Request{}, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Body) != `{"hasMore":false,"items":[{"isVip":true},{"isVip":false}],"nextCursor":null}` {
		t.Fatalf("got %s", res.Body)
	}
}

func jsonUnmarshal(raw string, into any) error { return strictJSON([]byte(raw), into) }

func TestFormatTypesItsResult(t *testing.T) {
	integer := `[{"name": "n", "type": "integer", "required": true}]`
	for step, want := range map[string]string{
		`{"op": "multiply", "arg": "100"}`: "",
		`{"op": "multiply", "arg": "1.5"}`: "body.n is carried over with a different type",
		`{"op": "divide", "arg": "2"}`:     "body.n is carried over with a different type",
		`{"op": "round", "arg": "0"}`:      "",
	} {
		got := checkValueStep(t, integer, integer, `{"downgradeResponse": [{"format": {"path": "n", "steps": [`+step+`]}}]}`)
		if want == "" && got != "" || want != "" && !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", step, got, want)
		}
	}
	status := `[{"name": "s", "type": "enum", "required": true, "enum": [{"value": "a"}]}]`
	if got := checkValueStep(t, status, status, `{"downgradeResponse": [{"format": {"path": "s", "steps": ["upper"]}}]}`); !strings.Contains(got, "body.s is carried over with a different type") {
		t.Fatalf("an enum formatted is text: %q", got)
	}
	text := `[{"name": "s", "type": "string", "required": true}]`
	if got := checkValueStep(t, text, status, `{"downgradeResponse": [{"format": {"path": "s", "steps": ["upper"]}}]}`); got != "" {
		t.Fatalf("an enum formatted where text is expected: %q", got)
	}
	if got := checkValueStep(t, `[{"name": "n", "type": "string", "required": true}]`, integer,
		`{"downgradeResponse": [{"set": {"path": "n", "value": "x"}}, {"format": {"path": "n", "steps": ["upper"]}}]}`); strings.Contains(got, "needs text") {
		t.Fatalf("a value an earlier op wrote is not judged by the shape it reads from: %q", got)
	}
}

func TestFormatAndConvertCountAgainstTheBudget(t *testing.T) {
	var list []*Op
	if err := jsonUnmarshal(`[{"convert": {"path": "ids", "as": "csv:array"}}]`, &list); err != nil {
		t.Fatal(err)
	}
	r := &opRun{copied: maxCopiedValues - 2}
	if err := r.run(list, message{"body": map[string]any{"ids": "a,b,c"}}); err == nil || !strings.Contains(err.Error(), "copies or writes more than") {
		t.Fatalf("got %v", err)
	}
}
