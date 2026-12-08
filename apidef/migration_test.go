package apidef

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func parseStep(t *testing.T, raw string) *Migration {
	t.Helper()
	m, err := ParseMigration([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func runOps(t *testing.T, ops string, msg message) message {
	t.Helper()
	var list []*Op
	if err := json.Unmarshal([]byte(ops), &list); err != nil {
		t.Fatal(err)
	}
	if err := run(list, msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOpsChangeOnlyWhatTheyName(t *testing.T) {
	body := map[string]any{"user": map[string]any{"fullName": "Ann", "legacyId": "u1"}, "items": []any{map[string]any{"qty": 2}}, "keep": true}
	msg := runOps(t, `[
	  {"rename": {"from": "user.fullName", "to": "user.name"}},
	  {"copy": {"from": "user.name", "to": "display"}},
	  {"default": {"path": "settings.theme", "value": "light"}},
	  {"default": {"path": "keep", "value": false}},
	  {"set": {"path": "version", "value": 2}},
	  {"remove": "user.legacyId"},
	  {"each": {"path": "items", "ops": [{"rename": {"from": "qty", "to": "quantity"}}]}},
	  {"rename": {"from": "$query.mode", "to": "$query.view"}},
	  {"copy": {"from": "$header.X-Plan", "to": "plan"}}
	]`, message{"body": body, "$query": map[string]any{"mode": "full"}, "$header": map[string]any{"x-plan": "pro"}})
	want := `{"$header":{"x-plan":"pro"},"$query":{"view":"full"},"body":{"display":"Ann","items":[{"quantity":2}],"keep":true,"plan":"pro","settings":{"theme":"light"},"user":{"name":"Ann"},"version":2}}`
	if got := jsonOf(t, msg); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestOpsOnAListBodyRunOnEachItem(t *testing.T) {
	msg := runOps(t, `[{"rename": {"from": "qty", "to": "quantity"}}, {"set": {"path": "$nextCursor", "value": "c2"}}]`,
		message{"body": []any{map[string]any{"qty": 1}, map[string]any{"qty": 2}}, "$nextCursor": "c1"})
	if got := jsonOf(t, msg); got != `{"$nextCursor":"c2","body":[{"quantity":1},{"quantity":2}]}` {
		t.Fatalf("got %s", got)
	}
}

func TestOpsOnAbsentValuesDoNothing(t *testing.T) {
	msg := runOps(t, `[{"rename": {"from": "a", "to": "b"}}, {"copy": {"from": "c", "to": "d"}}, {"remove": "e.f"}, {"each": {"path": "g", "ops": [{"remove": "h"}]}}]`, message{"body": map[string]any{"x": 1}})
	if got := jsonOf(t, msg); got != `{"body":{"x":1}}` {
		t.Fatalf("got %s", got)
	}
}

func TestOpsRefuseToWriteThroughAValue(t *testing.T) {
	var list []*Op
	_ = json.Unmarshal([]byte(`[{"set": {"path": "a.b", "value": 1}}]`), &list)
	if err := run(list, message{"body": map[string]any{"a": "text"}}); err == nil || !strings.Contains(err.Error(), "a is not an object") {
		t.Fatalf("got %v", err)
	}
}

func TestParseMigrationIsStrict(t *testing.T) {
	for name, raw := range map[string]string{
		"step key":     `{"upgradeRequest": [], "to": "2026-01"}`,
		"op key":       `{"upgradeRequest": [{"move": {"from": "a", "to": "b"}}]}`,
		"op arg":       `{"upgradeRequest": [{"rename": {"from": "a", "to": "b", "when": "x"}}]}`,
		"response arg": `{"downgradeResponse": [{"set": {"path": "a", "value": 1, "cel": "x"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseMigration([]byte(raw)); err == nil {
				t.Fatal("parsed")
			}
		})
	}
}

func TestDowngradeResponseIsAListOrKeyedByStatus(t *testing.T) {
	list := parseStep(t, `{"downgradeResponse": [{"remove": "a"}]}`)
	if len(list.DowngradeResponse.For("201")) != 1 || jsonOf(t, list) != `{"downgradeResponse":[{"remove":"a"}]}` {
		t.Fatalf("a bare list: %s", jsonOf(t, list))
	}
	keyed := parseStep(t, `{"downgradeResponse": {"200": [{"remove": "a"}]}}`)
	if len(keyed.DowngradeResponse.For("200")) != 1 || keyed.DowngradeResponse.For("201") != nil {
		t.Fatalf("keyed: %s", jsonOf(t, keyed))
	}
}

func TestMigrationProblems(t *testing.T) {
	for want, raw := range map[string]string{
		"exactly one of":              `{"upgradeRequest": [{"remove": "a", "rename": {"from": "b", "to": "c"}}]}`,
		"no op at all":                `{"upgradeRequest": [{}]}`,
		"reads a.x, which an earlier": `{"upgradeRequest": [{"rename": {"from": "a", "to": "b"}}, {"copy": {"from": "a.x", "to": "c"}}]}`,
		"reads d, which an earlier":   `{"downgradeResponse": [{"remove": "d"}, {"each": {"path": "d", "ops": [{"remove": "x"}]}}]}`,
		"relative to the item":        `{"upgradeRequest": [{"each": {"path": "a", "ops": [{"remove": "$query.x"}]}}]}`,
		"reads and writes $header":    `{"downgradeResponse": [{"remove": "$query.x"}]}`,
		"is not a path":               `{"upgradeRequest": [{"remove": "a[].b"}]}`,
		"keyed by a success status":   `{"downgradeResponse": {"404": [{"remove": "a"}]}}`,
		"value must be JSON":          `{"upgradeRequest": [{"set": {"path": "a", "value": {}}}]}`,
		"each needs ops":              `{"upgradeRequest": [{"each": {"path": "a", "ops": []}}]}`,
		"each test has its own name":  `{"tests": [{"name": "a"}, {"name": "a"}]}`,
	} {
		t.Run(want, func(t *testing.T) {
			m := parseStep(t, raw)
			if want == "value must be JSON" {
				m.UpgradeRequest[0].Set.Value = json.RawMessage(`{`)
			}
			if want == "no op at all" {
				want = "exactly one of"
			}
			if problems := strings.Join(m.Problems(), "; "); !strings.Contains(problems, want) {
				t.Fatalf("got %q, want %q", problems, want)
			}
		})
	}
	written := parseStep(t, `{"upgradeRequest": [{"remove": "a"}, {"set": {"path": "a", "value": 1}}, {"copy": {"from": "a", "to": "b"}}]}`)
	if problems := written.Problems(); len(problems) != 0 {
		t.Fatalf("a path written again may be read: %v", problems)
	}
}

const (
	getOfferNext = `{
	  "since": "2026-12-01", "method": "GET", "path": "/offers/{offerId}",
	  "params": [{"name": "offerId", "in": "path", "required": true, "type": "string"}, {"name": "view", "in": "query", "type": "string"}],
	  "responses": {"200": {"schema": {"type": "object", "fields": [
	    {"name": "name", "type": "string", "required": true},
	    {"name": "discount", "type": "object", "required": true, "fields": [{"name": "amount", "type": "number", "required": true}, {"name": "type", "type": "string", "required": true}]}
	  ]}}},
	  "errors": [{"code": "offer_expired", "status": 410}, {"code": "offer_not_found", "status": 404}],
	  "mapping": {
	    "calls": [{"name": "app", "method": "GET", "path": "/items/{id}", "send": [{"to": "path.id", "from": "path.offerId"}, {"to": "query.view", "from": "query.view"}]}],
	    "response": {"200": [{"to": "body.name", "from": "app.body.name"}, {"to": "body.discount", "from": "app.body.discount"}]},
	    "errors": [{"status": 410, "code": "offer_expired"}, {"status": 404, "code": "offer_not_found"}]
	  }
	}`
	getOfferOlder = `{
	  "since": "2026-10-01", "method": "GET", "path": "/offers/{offerId}",
	  "params": [{"name": "offerId", "in": "path", "required": true, "type": "string"}, {"name": "mode", "in": "query", "type": "string"}],
	  "responses": {"200": {"schema": {"type": "object", "fields": [
	    {"name": "name", "type": "string", "required": true},
	    {"name": "discount", "type": "number", "required": true}
	  ]}}},
	  "errors": [{"code": "offer_invalid", "status": 422, "description": "The offer cannot be used."}, {"code": "offer_not_found", "status": 404}]
	}`
	getOfferStep = `{
	  "upgradeRequest": [{"rename": {"from": "$query.mode", "to": "$query.view"}}],
	  "downgradeResponse": [{"rename": {"from": "discount.amount", "to": "discount"}}],
	  "errors": {"offer_expired": "offer_invalid"},
	  "tests": [{
	    "name": "Old discount shape",
	    "request": {"path": {"offerId": "of_1"}, "query": {"mode": ["full"]}},
	    "upgraded": {"path": {"offerId": "of_1"}, "query": {"view": ["full"]}},
	    "next": {"status": 200, "body": {"name": "Spring", "discount": {"amount": 10, "type": "percent"}}},
	    "expect": {"status": 200, "body": {"name": "Spring", "discount": 10}}
	  }, {
	    "name": "Expired",
	    "request": {"path": {"offerId": "of_1"}},
	    "next": {"status": 410, "body": {"error": {"code": "offer_expired"}}},
	    "expect": {"status": 422, "body": {"error": {"code": "offer_invalid"}}}
	  }]
	}`
)

// getOffer is an operation whose older shape migrates into the next.
func getOffer(t *testing.T) (*Operation, *Revision, *Revision) {
	t.Helper()
	next := parseRevision(t, getOfferNext)
	older := &Revision{}
	if err := json.Unmarshal([]byte(getOfferOlder), older); err != nil {
		t.Fatal(err)
	}
	older.Mapping = &Mapping{ConvertTo: next.Since, Migrate: parseStep(t, getOfferStep)}
	op := &Operation{Revisions: []*Revision{older, next}}
	doc := &Document{Format: Format, Operations: map[string]*Operation{"getOffer": op}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	return op, older, next
}

func TestExecuteServesAnOlderShapeThroughItsMigration(t *testing.T) {
	op, older, _ := getOffer(t)
	status, reply := 200, `{"name": "Spring", "discount": {"amount": 10, "type": "percent"}}`
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(status, reply) }}
	in := &Request{Path: map[string]string{"offerId": "of_1"}, Query: url.Values{"mode": {"full"}}}
	res, err := Execute(context.Background(), op, older, in, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := backend.calls[0].Query.Encode(); got != "view=full" {
		t.Fatalf("the app was asked %s", got)
	}
	if res.Status != 200 || string(res.Body) != `{"discount":10,"name":"Spring"}` {
		t.Fatalf("response was %d %s", res.Status, res.Body)
	}

	status = 410
	_, err = Execute(context.Background(), op, older, in, backend, nil)
	if e := publicError(t, err); e.Code != "offer_invalid" || e.Status != 422 || e.Message != "The offer cannot be used." {
		t.Fatalf("a renamed error became %+v", e)
	}
	status = 404
	_, err = Execute(context.Background(), op, older, in, backend, nil)
	if e := publicError(t, err); e.Code != "offer_not_found" {
		t.Fatalf("a shared error became %+v", e)
	}

	status, reply = 200, `{"name": "Spring", "discount": {"type": "percent"}}`
	_, err = Execute(context.Background(), op, older, in, backend, nil)
	if e := publicError(t, err); e.Code != CodeUpstreamError {
		t.Fatalf("a response the older shape does not promise became %+v", e)
	}
}

func TestExecuteChecksTheUpgradedRequestAgainstTheNextShape(t *testing.T) {
	op, older, _ := getOffer(t)
	older.Mapping.Migrate.UpgradeRequest = []*Op{{Remove: "$path.offerId"}}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{}`) }}
	_, err := Execute(context.Background(), op, older, &Request{Path: map[string]string{"offerId": "of_1"}}, backend, nil)
	if e := publicError(t, err); e.Code != CodeUpstreamError || !strings.Contains(e.Detail, "path.offerId: is required") || len(backend.calls) != 0 {
		t.Fatalf("got %+v after %d calls", e, len(backend.calls))
	}
}

func TestExecuteMigratesEachItemOfAPage(t *testing.T) {
	next := parseRevision(t, `{
	  "since": "2026-12-01", "method": "GET", "path": "/lines", "paginated": true,
	  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "quantity", "type": "integer", "required": true}]}}}},
	  "mapping": {
	    "calls": [{"name": "app", "method": "GET", "path": "/lines"}],
	    "response": {"200": [{"to": "body[].quantity", "from": "app.body.items[].qty"}, {"to": "nextCursor", "from": "app.body.next"}]}
	  }
	}`)
	older := parseRevision(t, `{
	  "since": "2026-10-01", "method": "GET", "path": "/lines", "paginated": true,
	  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "qty", "type": "integer", "required": true}]}}}},
	  "mapping": {"convertTo": "2026-12-01", "migrate": {"downgradeResponse": [{"rename": {"from": "quantity", "to": "qty"}}]}}
	}`)
	op := &Operation{Revisions: []*Revision{older, next}}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"items": [{"qty": 1}, {"qty": 2}], "next": "c2"}`)
	}}
	res, err := Execute(context.Background(), op, older, &Request{}, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Body) != `{"hasMore":true,"items":[{"qty":1},{"qty":2}],"nextCursor":"c2"}` {
		t.Fatalf("got %s", res.Body)
	}
	if problems := CheckMigration(older, next, older.Mapping.Migrate); len(problems) != 0 {
		t.Fatalf("a page's items are checked as items: %v", problems)
	}
}

func TestCheckMigrationAgainstBothShapes(t *testing.T) {
	_, older, next := getOffer(t)
	if problems := CheckMigration(older, next, older.Mapping.Migrate); len(problems) != 0 {
		t.Fatalf("the step is sound: %v", problems)
	}
	for want, raw := range map[string]string{
		"$query.missing is not in the shape it reads from": `{"upgradeRequest": [{"rename": {"from": "$query.missing", "to": "$query.view"}}]}`,
		"$query.mode is not in the shape it writes to":     `{"upgradeRequest": [{"copy": {"from": "$query.mode", "to": "$query.mode"}}]}`,
		"discount.kind is not in the shape it reads from":  `{"downgradeResponse": [{"remove": "discount.kind"}]}`,
		"the value does not fit":                           `{"downgradeResponse": [{"set": {"path": "discount", "value": "ten"}}]}`,
		"each needs a list at name":                        `{"downgradeResponse": [{"each": {"path": "name", "ops": [{"remove": "x"}]}}]}`,
		"201: not a response of the older shape":           `{"downgradeResponse": {"201": [{"remove": "name"}]}}`,
		"gone is not an error code of the next shape":      `{"errors": {"gone": "offer_invalid"}}`,
		"nope is not an error code of the older shape":     `{"errors": {"offer_expired": "nope"}}`,
	} {
		t.Run(want, func(t *testing.T) {
			if problems := strings.Join(CheckMigration(older, next, parseStep(t, raw)), "; "); !strings.Contains(problems, want) {
				t.Fatalf("got %q, want %q", problems, want)
			}
		})
	}
	setQuery := parseStep(t, `{"upgradeRequest": [{"set": {"path": "$query.view", "value": "full"}}], "downgradeResponse": [{"set": {"path": "discount", "value": 5}}]}`)
	if problems := CheckMigration(older, next, setQuery); len(problems) != 0 {
		t.Fatalf("values that fit: %v", problems)
	}
}

func TestMigrationTestsRunWithAndWithoutTheShapes(t *testing.T) {
	_, older, next := getOffer(t)
	step := older.Mapping.Migrate
	for name, results := range map[string][]TestResult{"with shapes": step.RunTests(older, next), "ops only": step.RunTests(nil, nil)} {
		for _, result := range results {
			if !result.Passed() {
				t.Errorf("%s: %s: %v", name, result.Name, result.Problems)
			}
		}
	}

	step.Tests[0].Expect.Body = json.RawMessage(`{"name": "Spring", "discount": 11}`)
	step.Tests[0].Upgraded.Query = map[string][]string{"view": {"summary"}}
	step.Tests[1].Next.Body = json.RawMessage(`{"error": {"code": "offer_gone"}}`)
	results := step.RunTests(older, next)
	if got := strings.Join(results[0].Problems, "; "); !strings.Contains(got, "body ") || !strings.Contains(got, "upgraded query view") {
		t.Fatalf("a failing case passed: %q", got)
	}
	if got := strings.Join(results[1].Problems, "; "); !strings.Contains(got, "offer_gone is not one the older shape declares") {
		t.Fatalf("an undeclared error passed: %q", got)
	}

	step.Tests = []MigrationTest{{Name: "Bad shape", Request: TestMessage{Path: map[string]string{"offerId": "of_1"}}, Next: TestMessage{Body: json.RawMessage(`{"name": "Spring", "discount": {"type": "percent"}}`)}}}
	if got := strings.Join(step.RunTests(older, next)[0].Problems, "; "); !strings.Contains(got, "does not match the older shape") {
		t.Fatalf("a response outside the older shape passed: %q", got)
	}
	if got := step.RunTests(nil, nil)[0]; !got.Passed() {
		t.Fatalf("without shapes only the ops run: %v", got.Problems)
	}
}

func TestOlderRevisionTestsRunThroughItsMigration(t *testing.T) {
	op, older, _ := getOffer(t)
	older.Tests = []Test{{
		Name:    "Old discount shape",
		Request: TestMessage{Path: map[string]string{"offerId": "of_1"}},
		Calls:   []TestExchange{{Call: "app", Reply: TestMessage{Status: 200, Body: json.RawMessage(`{"name": "Spring", "discount": {"amount": 10, "type": "percent"}}`)}}},
		Expect:  TestMessage{Status: http.StatusOK, Body: json.RawMessage(`{"name": "Spring", "discount": 10}`)},
	}}
	for _, result := range older.RunTests(context.Background(), op, nil) {
		if !result.Passed() {
			t.Fatalf("%s: %v", result.Name, result.Problems)
		}
	}
}

func TestMigrationsAreServedWithTheLatestFormOnly(t *testing.T) {
	step := parseStep(t, `{"downgradeResponse": [{"remove": "a"}]}`)
	latest := documentOf(pingRevision(""))
	latest.Operations["ping"].Migrations = map[string]*Migration{"2026-11": step}
	if err := latest.ValidateLatest(); err != nil {
		t.Fatal(err)
	}
	latest.Operations["ping"].Migrations["2026-13"] = step
	if err := latest.ValidateLatest(); err == nil || !strings.Contains(err.Error(), `migration from "2026-13"`) {
		t.Fatalf("got %v", err)
	}
	dated := documentOf(pingRevision("2026-11-02"))
	dated.Operations["ping"].Migrations = map[string]*Migration{"2026-11": step}
	if err := dated.Validate(); err == nil || !strings.Contains(err.Error(), "migrations are served with the latest form") {
		t.Fatalf("got %v", err)
	}
}

func TestValidateRefusesAMigrateBesideRules(t *testing.T) {
	_, older, _ := getOffer(t)
	older.Mapping.Response = map[string][]*Rule{"200": {{To: "body.name", From: "response.body.name"}}}
	older.Mapping.Migrate.Errors = map[string]string{"offer_expired": "nope"}
	problems := strings.Join(older.problems(), "; ")
	for _, want := range []string{"in place of request and response rules", `to "nope", which is not a declared error code`} {
		if !strings.Contains(problems, want) {
			t.Errorf("got %q, want %q", problems, want)
		}
	}
}

func TestLatestOfCarriesMigrations(t *testing.T) {
	ping := pingRevision("")
	step := parseStep(t, `{"downgradeResponse": [{"remove": "a"}]}`)
	doc, err := LatestOf(&Source{AppVersion: "1.0.0", Operations: map[string]*Revision{"ping": ping}, Migrations: map[string]map[string]*Migration{"ping": {"2026-11": step}}})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Operations["ping"].Migrations["2026-11"] == nil {
		t.Fatal("the migration is not served")
	}
	_, err = LatestOf(&Source{AppVersion: "1.0.0", Operations: map[string]*Revision{"ping": ping}, Migrations: map[string]map[string]*Migration{"pong": {"2026-11": step}}})
	if err == nil || !strings.Contains(err.Error(), "pong, which is not a live operation") {
		t.Fatalf("got %v", err)
	}
}

func TestAServedNullStepOrOpIsAProblem(t *testing.T) {
	for name, migrations := range map[string]string{
		"null step":       `{"2026-11": null}`,
		"null op":         `{"2026-11": {"upgradeRequest": [null]}}`,
		"null op in each": `{"2026-11": {"downgradeResponse": [{"each": {"path": "x", "ops": [null]}}]}}`,
		"null status ops": `{"2026-11": {"downgradeResponse": {"200": [null]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			raw := `{"format": "openbyte.api/1", "operations": {"ping": {"revisions": [{"method": "GET", "path": "/api/ping", "responses": {"204": {}}}], "migrations": ` + migrations + `}}}`
			if _, err := Parse([]byte(raw)); err == nil {
				t.Fatal("parsed")
			}
		})
	}
	_, older, next := getOffer(t)
	if problems := CheckMigration(older, next, &Migration{UpgradeRequest: []*Op{nil}}); len(problems) == 0 {
		t.Fatal("a null op passed")
	}
	if err := checkStep(older, next, nil); err == nil {
		t.Fatal("a null step passed")
	}
}

func TestAStepsWorkIsBounded(t *testing.T) {
	ops := make([]*Op, maxStepOps)
	for i := range ops {
		ops[i] = &Op{Remove: "a"}
	}
	ops = append(ops, &Op{Each: &EachOp{Path: "b", Ops: []*Op{{Remove: "c"}}}})
	if problems := strings.Join((&Migration{UpgradeRequest: ops[1:]}).Problems(), "; "); !strings.Contains(problems, "at most 64 ops") {
		t.Fatalf("got %q", problems)
	}

	var doubling []*Op
	for range 40 {
		doubling = append(doubling, &Op{Copy: &Move{From: "a", To: "a.b"}}, &Op{Copy: &Move{From: "a", To: "a.c"}})
	}
	err := run(doubling, message{"body": map[string]any{"a": map[string]any{"b": 1, "c": 2}}})
	if err == nil || !strings.Contains(err.Error(), "copies or writes more than") {
		t.Fatalf("got %v", err)
	}
}

func TestDowngradeOpsAreKeyedByTheOlderStatus(t *testing.T) {
	next := parseRevision(t, `{
	  "since": "2026-12-01", "method": "POST", "path": "/notes",
	  "responses": {"201": {"schema": {"type": "object", "fields": [{"name": "title", "type": "string", "required": true}]}}},
	  "mapping": {"calls": [{"name": "app", "method": "POST", "path": "/notes"}], "response": {"201": [{"to": "body.title", "from": "app.body.title"}]}}
	}`)
	older := parseRevision(t, `{
	  "since": "2026-10-01", "method": "POST", "path": "/notes",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "name", "type": "string", "required": true}]}}},
	  "mapping": {"convertTo": "2026-12-01", "migrate": {
	    "downgradeResponse": {"200": [{"rename": {"from": "title", "to": "name"}}]},
	    "tests": [{"name": "Renamed", "next": {"status": 201, "body": {"title": "Hi"}}, "expect": {"status": 200, "body": {"name": "Hi"}}}]
	  }}
	}`)
	if problems := CheckMigration(older, next, older.Mapping.Migrate); len(problems) != 0 {
		t.Fatal(problems)
	}
	misspelt := parseStep(t, `{"downgradeResponse": {"200": [{"rename": {"from": "titel", "to": "name"}}]}}`)
	if problems := strings.Join(CheckMigration(older, next, misspelt), "; "); !strings.Contains(problems, "downgradeResponse 200 (from 201) op 1: titel is not in the shape it reads from") {
		t.Fatalf("got %q", problems)
	}
	for _, result := range older.Mapping.Migrate.RunTests(older, next) {
		if !result.Passed() {
			t.Fatalf("%s: %v", result.Name, result.Problems)
		}
	}
	op := &Operation{Revisions: []*Revision{older, next}}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(201, `{"title": "Hi"}`) }}
	res, err := Execute(context.Background(), op, older, &Request{}, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 200 || string(res.Body) != `{"name":"Hi"}` {
		t.Fatalf("response was %d %s", res.Status, res.Body)
	}
}

func TestSetValuesCountAgainstOneBudgetPerRequest(t *testing.T) {
	big := json.RawMessage(`[` + strings.Repeat(`0,`, 1999) + `0]`)
	items := make([]any, 60)
	for i := range items {
		items[i] = map[string]any{}
	}
	err := run([]*Op{{Set: &Write{Path: "tags", Value: big}}}, message{"body": items})
	if err == nil || !strings.Contains(err.Error(), "copies or writes more than") {
		t.Fatalf("a value set on every item of a long list: %v", err)
	}

	shared := &opRun{}
	step := &Migration{UpgradeRequest: []*Op{{Set: &Write{Path: "tags", Value: big}}}}
	for i := 0; i < 49; i++ {
		if _, err := step.upgrade(shared, map[string]any{}); err != nil {
			t.Fatalf("hop %d: %v", i, err)
		}
	}
	if _, err := step.upgrade(shared, map[string]any{}); err == nil {
		t.Fatal("one budget serves every step of a request")
	}

	limits := &Migration{UpgradeRequest: []*Op{{Set: &Write{Path: "a", Value: json.RawMessage(`"` + strings.Repeat("x", 4<<10) + `"`)}}}, Tests: make([]MigrationTest, 51)}
	for i := range limits.Tests {
		limits.Tests[i].Name = strconv.Itoa(i)
	}
	problems := strings.Join(limits.Problems(), "; ")
	for _, want := range []string{"a value is at most 4096 bytes", "at most 50 tests"} {
		if !strings.Contains(problems, want) {
			t.Errorf("got %q, want %q", problems, want)
		}
	}
}

func TestARenamedOrSharedErrorTakesTheOlderDeclaration(t *testing.T) {
	_, older, _ := getOffer(t)
	older.Errors[1].Status, older.Errors[1].Description = 410, "Gone."
	got := older.Mapping.Migrate.renamed(older, &Error{Status: 404, Code: "offer_not_found", Message: "next's"})
	if got.Status != 410 || got.Message != "Gone." {
		t.Fatalf("got %+v", got)
	}
}

func TestAnIncompleteStepIsAProblem(t *testing.T) {
	_, older, next := getOffer(t)
	for want, raw := range map[string]string{
		"downgradeResponse 200 (from 200): body.discount is required":                                     `{}`,
		"(from 200): body.discount is required and the step neither carries it over nor writes it":        `{"upgradeRequest": [{"rename": {"from": "$query.mode", "to": "$query.view"}}]}`,
		"downgradeResponse 200 (from 200): body.discount is carried over with a different type or values": `{"downgradeResponse": [{"rename": {"from": "discount.type", "to": "discount"}}]}`,
		"body.name is required and the step neither carries it over nor writes it":                        `{"downgradeResponse": [{"rename": {"from": "discount.amount", "to": "discount"}}, {"remove": "name"}]}`,
		"upgradeRequest: path.offerId is required and the step neither":                                   `{"upgradeRequest": [{"remove": "$path.offerId"}], "downgradeResponse": [{"rename": {"from": "discount.amount", "to": "discount"}}]}`,
	} {
		t.Run(want, func(t *testing.T) {
			if problems := strings.Join(CheckMigration(older, next, parseStep(t, raw)), "; "); !strings.Contains(problems, want) {
				t.Fatalf("got %q, want %q", problems, want)
			}
		})
	}

	next.Params[1].Required = true
	optional := parseStep(t, `{"upgradeRequest": [{"rename": {"from": "$query.mode", "to": "$query.view"}}], "downgradeResponse": [{"rename": {"from": "discount.amount", "to": "discount"}}]}`)
	if problems := strings.Join(CheckMigration(older, next, optional), "; "); !strings.Contains(problems, "query.view is required but carried over from a value that may be absent") {
		t.Fatalf("got %q", problems)
	}
	defaulted := parseStep(t, `{"upgradeRequest": [{"rename": {"from": "$query.mode", "to": "$query.view"}}, {"default": {"path": "$query.view", "value": "full"}}], "downgradeResponse": [{"rename": {"from": "discount.amount", "to": "discount"}}]}`)
	if problems := CheckMigration(older, next, defaulted); len(problems) != 0 {
		t.Fatalf("a default completes it: %v", problems)
	}
}

func TestAnOpsOnlyRunReturnsTheExpectedStatus(t *testing.T) {
	step := parseStep(t, `{"downgradeResponse": {"200": [{"rename": {"from": "title", "to": "name"}}]},
	  "tests": [{"name": "Renamed", "next": {"status": 201, "body": {"title": "Hi"}}, "expect": {"status": 200, "body": {"name": "Hi"}}}]}`)
	if result := step.RunTests(nil, nil)[0]; !result.Passed() {
		t.Fatal(result.Problems)
	}
}

func TestOneBudgetCoversARequestAndItsResponse(t *testing.T) {
	big := json.RawMessage(`[` + strings.Repeat(`0,`, 1999) + `0]`)
	var upgrade []*Op
	for range 30 {
		upgrade = append(upgrade, &Op{Set: &Write{Path: "$query.tags", Value: big}})
	}
	next := parseRevision(t, `{
	  "since": "2026-12-01", "method": "GET", "path": "/lines", "paginated": true,
	  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "quantity", "type": "integer", "required": true}]}}}},
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/lines"}], "response": {"200": [{"to": "body[].quantity", "from": "app.body.items[].qty"}]}}
	}`)
	older := parseRevision(t, `{
	  "since": "2026-10-01", "method": "GET", "path": "/lines", "paginated": true,
	  "responses": {"200": {"schema": {"type": "array", "items": {"type": "object", "fields": [{"name": "quantity", "type": "integer", "required": true}]}}}},
	  "mapping": {"convertTo": "2026-12-01", "migrate": {}}
	}`)
	older.Mapping.Migrate = &Migration{UpgradeRequest: upgrade, DowngradeResponse: StatusOps{AnyStatus: {{Set: &Write{Path: "tags", Value: big}}}}}
	op := &Operation{Revisions: []*Revision{older, next}}
	reply := `{"items": [` + strings.TrimSuffix(strings.Repeat(`{"qty": 1},`, 30), ",") + `]}`
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, reply) }}
	_, err := Execute(context.Background(), op, older, &Request{}, backend, nil)
	if e := publicError(t, err); e.Code != CodeUpstreamError || !strings.Contains(e.Detail, "copies or writes more than") {
		t.Fatalf("got %+v", e)
	}
}

func TestAWriteBeneathAValueThatIsNotAnObjectIsAProblem(t *testing.T) {
	older := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/notes",
	  "body": {"required": true, "type": "object", "fields": [{"name": "a", "type": "string", "required": true}]},
	  "responses": {"204": {}}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "POST", "path": "/notes",
	  "body": {"required": true, "type": "object", "fields": [{"name": "a", "type": "object", "required": true, "fields": [{"name": "b", "type": "string", "required": true}]}]},
	  "responses": {"204": {}}}`)
	for raw, want := range map[string]string{
		`{"upgradeRequest": [{"set": {"path": "a.b", "value": "x"}}]}`:                                       "body.a.b is written beneath a value that is not an object",
		`{"upgradeRequest": [{"rename": {"from": "a", "to": "b"}}, {"set": {"path": "a.b", "value": "x"}}]}`: "",
		`{"upgradeRequest": [{"copy": {"from": "a", "to": "a.b"}}]}`:                                         "body.a.b is written beneath a value that is not an object",
	} {
		problems := strings.Join(CheckMigration(older, next, parseStep(t, raw)), "; ")
		if want == "" && strings.Contains(problems, "not an object") || want != "" && !strings.Contains(problems, want) {
			t.Errorf("%s: got %q, want %q", raw, problems, want)
		}
	}
}

func TestASetObjectCoversTheFieldsBeneathIt(t *testing.T) {
	older := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/notes", "responses": {"204": {}}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "POST", "path": "/notes",
	  "body": {"required": true, "type": "object", "fields": [{"name": "a", "type": "object", "required": true, "fields": [{"name": "b", "type": "string", "required": true}]}]},
	  "responses": {"204": {}}}`)
	if problems := CheckMigration(older, next, parseStep(t, `{"upgradeRequest": [{"set": {"path": "a", "value": {"b": "x"}}}]}`)); len(problems) != 0 {
		t.Fatal(problems)
	}
}

func TestAModelThatRefersToItselfIsRefusedQuickly(t *testing.T) {
	tree := `{"200": {"schema": {"type": "ref", "ref": "Node"}}}`
	models := `{"Node": {"type": "object", "fields": [
	  {"name": "left", "type": "ref", "ref": "Node", "required": true},
	  {"name": "right", "type": "ref", "ref": "Node", "required": true},
	  {"name": "id", "type": "string", "required": true}]}}`
	next := parseRevision(t, `{"since": "2026-12-01", "method": "GET", "path": "/tree", "responses": `+tree+`, "models": `+models+`,
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/tree"}], "response": {"200": [{"to": "body", "from": "app.body"}]}}}`)
	older := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/tree", "responses": `+tree+`, "models": `+models+`}`)
	done := make(chan []string, 1)
	go func() { done <- CheckMigration(older, next, &Migration{}) }()
	select {
	case problems := <-done:
		if got := strings.Join(problems, "; "); !strings.Contains(got, "downgradeResponse 200 (from 200): the contract has more than 10000 values to compare") {
			t.Fatalf("got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("checking a self-referring model did not finish")
	}
	if _, unresolved := Conversion(older, next); !strings.Contains(strings.Join(unresolved, "; "), "response 200: the contract has more than 10000 values") {
		t.Fatalf("got %v", unresolved)
	}
}

func TestAContractWithALongPathIsRefused(t *testing.T) {
	long := strings.Repeat("a", 600)
	s := &Schema{Type: TypeObject, Fields: []*Field{{Name: long, Schema: Schema{Type: TypeObject, Fields: []*Field{{Name: long, Schema: Schema{Type: TypeString}}}}}}}
	if _, err := contractLeaves("body", s, nil, true); err == nil {
		t.Fatal("a path over 1 KB was walked")
	}
	s.Fields[0].Name = "a"
	if leaves, err := contractLeaves("body", s, nil, true); err != nil || len(leaves) != 1 {
		t.Fatalf("got %v, %v", leaves, err)
	}
}

func TestSameComparesTheItemsOfMapsAndLists(t *testing.T) {
	ints := &Schema{Type: TypeMap, Items: &Schema{Type: TypeInteger}}
	texts := &Schema{Type: TypeMap, Items: &Schema{Type: TypeRef, Ref: "Text"}}
	models := map[string]*Schema{"Text": {Type: TypeString}}
	if same(ints, nil, texts, models, newCompareBudget()) || !same(texts, models, &Schema{Type: TypeMap, Items: &Schema{Type: TypeString}}, nil, newCompareBudget()) {
		t.Fatal("map items are not compared")
	}
	if same(&Schema{Type: TypeArray, Items: &Schema{Type: TypeInteger}}, nil, &Schema{Type: TypeArray, Items: &Schema{Type: TypeString}}, nil, newCompareBudget()) {
		t.Fatal("list items are not compared")
	}

	older := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/tags",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "counts", "type": "map", "required": true, "items": {"type": "string"}}]}}}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "GET", "path": "/tags",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "counts", "type": "map", "required": true, "items": {"type": "integer"}}]}}},
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/tags"}], "response": {"200": [{"to": "body.counts", "from": "app.body.counts"}]}}}`)
	if got := strings.Join(CheckMigration(older, next, &Migration{}), "; "); !strings.Contains(got, "body.counts is carried over with a different type or values") {
		t.Fatalf("got %q", got)
	}
}

func TestARenamedListWhoseItemsChangeIsMigrated(t *testing.T) {
	next := parseRevision(t, `{"since": "2026-12-01", "method": "GET", "path": "/order",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "items", "type": "array", "required": true, "items": {"type": "object", "fields": [{"name": "qty", "type": "integer", "required": true}]}}]}}},
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/order"}], "response": {"200": [{"to": "body.items", "from": "app.body.items"}]}}}`)
	older := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/order",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "lines", "type": "array", "required": true, "items": {"type": "object", "fields": [{"name": "count", "type": "integer", "required": true}]}}]}}}}`)
	op := &Operation{Revisions: []*Revision{older, next}}
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return jsonReply(200, `{"items": [{"qty": 2}, {"qty": 3}]}`) }}
	for order, raw := range map[string]string{
		"rename first": `{"downgradeResponse": [{"rename": {"from": "items", "to": "lines"}}, {"each": {"path": "lines", "ops": [{"rename": {"from": "qty", "to": "count"}}]}}]}`,
		"each first":   `{"downgradeResponse": [{"each": {"path": "items", "ops": [{"rename": {"from": "qty", "to": "count"}}]}}, {"rename": {"from": "items", "to": "lines"}}]}`,
	} {
		t.Run(order, func(t *testing.T) {
			step := parseStep(t, raw)
			if problems := CheckMigration(older, next, step); len(problems) != 0 {
				t.Fatal(problems)
			}
			older.Mapping = &Mapping{ConvertTo: next.Since, Migrate: step}
			res, err := Execute(context.Background(), op, older, &Request{}, backend, nil)
			if err != nil {
				t.Fatal(err)
			}
			if string(res.Body) != `{"lines":[{"count":2},{"count":3}]}` {
				t.Fatalf("got %s", res.Body)
			}
		})
	}
	unchanged := parseStep(t, `{"downgradeResponse": [{"rename": {"from": "items", "to": "lines"}}]}`)
	if got := strings.Join(CheckMigration(older, next, unchanged), "; "); !strings.Contains(got, "body.lines[].count is required") {
		t.Fatalf("items left as they are: %q", got)
	}
}

func TestSameComparesTheFieldsOfObjectItems(t *testing.T) {
	amounts := func(of string) *Schema {
		return &Schema{Type: TypeMap, Items: &Schema{Type: TypeObject, Fields: []*Field{{Name: "amount", Required: true, Schema: Schema{Type: of}}}}}
	}
	if same(amounts(TypeString), nil, amounts(TypeInteger), nil, newCompareBudget()) || !same(amounts(TypeInteger), nil, amounts(TypeInteger), nil, newCompareBudget()) {
		t.Fatal("object items are not compared by field")
	}
	optional := amounts(TypeInteger)
	optional.Items.Fields[0].Required = false
	if same(optional, nil, amounts(TypeInteger), nil, newCompareBudget()) || !same(amounts(TypeInteger), nil, optional, nil, newCompareBudget()) {
		t.Fatal("a required field must be required where it comes from")
	}
	older := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/prices",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "byCode", "type": "map", "required": true, "items": {"type": "object", "fields": [{"name": "amount", "type": "integer", "required": true}]}}]}}}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "GET", "path": "/prices",
	  "responses": {"200": {"schema": {"type": "object", "fields": [{"name": "byCode", "type": "map", "required": true, "items": {"type": "object", "fields": [{"name": "amount", "type": "string", "required": true}]}}]}}},
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/prices"}], "response": {"200": [{"to": "body.byCode", "from": "app.body.byCode"}]}}}`)
	if got := strings.Join(CheckMigration(older, next, &Migration{}), "; "); !strings.Contains(got, "body.byCode is carried over with a different type") {
		t.Fatalf("got %q", got)
	}
	if _, unresolved := Conversion(older, next); len(unresolved) == 0 {
		t.Fatal("a conversion was generated across a changed item type")
	}
}

func TestSameStopsOnAModelThatRefersToItself(t *testing.T) {
	models := map[string]*Schema{
		"Tree": {Type: TypeMap, Items: &Schema{Type: TypeRef, Ref: "Tree"}},
		"Node": {Type: TypeObject, Fields: []*Field{{Name: "l", Schema: Schema{Type: TypeRef, Ref: "Node"}}, {Name: "r", Schema: Schema{Type: TypeRef, Ref: "Node"}}}},
	}
	for _, name := range []string{"Tree", "Node"} {
		done := make(chan bool, 1)
		go func() {
			done <- same(&Schema{Type: TypeRef, Ref: name}, models, &Schema{Type: TypeRef, Ref: name}, models, newCompareBudget())
		}()
		select {
		case got := <-done:
			if !got {
				t.Fatalf("%s is not the same as itself", name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("comparing %s did not finish", name)
		}
	}
	if same(&Schema{Type: TypeRef, Ref: "Tree"}, models, &Schema{Type: TypeRef, Ref: "Node"}, models, newCompareBudget()) {
		t.Fatal("Tree and Node are the same")
	}
}

func TestEachFollowsACopyAndOnlyWholeNames(t *testing.T) {
	if got := origin("lines", []*Op{{Copy: &Move{From: "items", To: "lines"}}}); got != "items" {
		t.Fatalf("a copy: %s", got)
	}
	if got := origin("linesX", []*Op{{Rename: &Move{From: "items", To: "lines"}}}); got != "linesX" {
		t.Fatalf("a longer name: %s", got)
	}
	if got := destination("itemsX.a", []*Op{{Rename: &Move{From: "items", To: "lines"}}}); got != "itemsX.a" {
		t.Fatalf("a longer name: %s", got)
	}
	if got := origin("lines.a", []*Op{{Rename: &Move{From: "items", To: "lines"}}}); got != "items.a" {
		t.Fatalf("beneath a rename: %s", got)
	}
}

// shapesOf is an older and next GET /thing whose 200 bodies have the given
// fields, the next one served from the app.
func shapesOf(t *testing.T, olderFields, nextFields string) (*Revision, *Revision) {
	t.Helper()
	older := parseRevision(t, `{"since": "2026-10-01", "method": "GET", "path": "/thing",
	  "responses": {"200": {"schema": {"type": "object", "fields": `+olderFields+`}}}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "GET", "path": "/thing",
	  "responses": {"200": {"schema": {"type": "object", "fields": `+nextFields+`}}},
	  "mapping": {"calls": [{"name": "app", "method": "GET", "path": "/thing"}], "response": {"200": [{"to": "body", "from": "app.body"}]}}}`)
	return older, next
}

func TestOptionalValuesAreCheckedToo(t *testing.T) {
	for want, fields := range map[string][2]string{
		"body.note is carried over with a different type": {
			`[{"name": "note", "type": "string"}]`,
			`[{"name": "note", "type": "integer"}]`},
		"body.status is carried over with a different type or values": {
			`[{"name": "status", "type": "enum", "enum": [{"value": "a"}, {"value": "b"}]}]`,
			`[{"name": "status", "type": "enum", "enum": [{"value": "a"}, {"value": "b"}, {"value": "c"}]}]`},
		"body.meta.id is required whenever body.meta is there and the step neither carries it over nor writes it": {
			`[{"name": "meta", "type": "object", "fields": [{"name": "id", "type": "string", "required": true}]}]`,
			`[{"name": "meta", "type": "object", "fields": [{"name": "ident", "type": "string", "required": true}]}]`},
	} {
		t.Run(want, func(t *testing.T) {
			older, next := shapesOf(t, fields[0], fields[1])
			if got := strings.Join(CheckMigration(older, next, &Migration{}), "; "); !strings.Contains(got, want) {
				t.Fatalf("got %q", got)
			}
			if _, unresolved := Conversion(older, next); len(unresolved) == 0 {
				t.Fatal("a conversion was generated")
			}
		})
	}
	older, next := shapesOf(t,
		`[{"name": "meta", "type": "object", "fields": [{"name": "id", "type": "string", "required": true}]}]`,
		`[{"name": "meta", "type": "object", "fields": [{"name": "ident", "type": "string", "required": true}]}]`)
	if problems := CheckMigration(older, next, parseStep(t, `{"downgradeResponse": [{"rename": {"from": "meta.ident", "to": "meta.id"}}]}`)); len(problems) != 0 {
		t.Fatalf("the rename completes it: %v", problems)
	}
}

func TestARequiredValueUnderAnOptionalObjectOfTheRequest(t *testing.T) {
	older := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/notes", "responses": {"204": {}},
	  "body": {"required": true, "type": "object", "fields": [{"name": "opts", "type": "object", "fields": [{"name": "a", "type": "string", "required": true}]}]}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "POST", "path": "/notes", "responses": {"204": {}},
	  "body": {"required": true, "type": "object", "fields": [{"name": "opts", "type": "object", "fields": [{"name": "b", "type": "string", "required": true}]}]},
	  "mapping": {"calls": [{"name": "app", "method": "POST", "path": "/notes"}]}}`)
	if got := strings.Join(CheckMigration(older, next, &Migration{}), "; "); !strings.Contains(got, "upgradeRequest: body.opts.b is required whenever body.opts is there") {
		t.Fatalf("got %q", got)
	}
	if _, unresolved := Conversion(older, next); !strings.Contains(strings.Join(unresolved, "; "), "request body.opts.b is required") {
		t.Fatalf("got %v", unresolved)
	}
	if problems := CheckMigration(older, next, parseStep(t, `{"upgradeRequest": [{"rename": {"from": "opts.a", "to": "opts.b"}}]}`)); len(problems) != 0 {
		t.Fatalf("the rename completes it: %v", problems)
	}
}

func TestAValueIsPresentOnlyUnderItsOwnGuard(t *testing.T) {
	older, next := shapesOf(t,
		`[{"name": "c", "type": "object", "fields": [{"name": "x", "type": "string", "required": true}, {"name": "z", "type": "string", "required": true}]}]`,
		`[{"name": "a", "type": "object", "fields": [{"name": "x", "type": "string", "required": true}]}, {"name": "s", "type": "string", "required": true}]`)
	moved := parseStep(t, `{"downgradeResponse": [{"rename": {"from": "a.x", "to": "c.x"}}, {"rename": {"from": "s", "to": "c.z"}}]}`)
	if got := strings.Join(CheckMigration(older, next, moved), "; "); !strings.Contains(got, "body.c.x is required whenever body.c is there but carried over from a value that may be absent") {
		t.Fatalf("got %q", got)
	}
	whole := parseStep(t, `{"downgradeResponse": [{"rename": {"from": "a", "to": "c"}}, {"copy": {"from": "s", "to": "c.z"}}]}`)
	if got := strings.Join(CheckMigration(older, next, whole), "; "); strings.Contains(got, "body.c.x") {
		t.Fatalf("a whole object moved keeps its guard: %q", got)
	}
}

func TestOneBudgetCoversEveryComparisonOfACheck(t *testing.T) {
	budget := &compareBudget{left: 3}
	text := &Schema{Type: TypeString}
	for range 3 {
		if !same(text, nil, text, nil, budget) {
			t.Fatal("ran out early")
		}
	}
	if same(text, nil, text, nil, budget) {
		t.Fatal("a spent budget still compares")
	}
	wide := &Schema{Type: TypeObject, Fields: make([]*Field, 10)}
	for i := range wide.Fields {
		wide.Fields[i] = &Field{Name: strconv.Itoa(i), Schema: Schema{Type: TypeString}}
	}
	if same(wide, nil, wide, nil, &compareBudget{left: 15}) {
		t.Fatal("fields are not counted")
	}
}

func TestAPromisedValueMadeOptionalIsNotConverted(t *testing.T) {
	for want, fields := range map[string][2]string{
		"response 200 body.n is promised by the older contract and may be absent from the new one": {
			`[{"name": "n", "type": "string", "required": true}]`,
			`[{"name": "n", "type": "string"}]`},
		"response 200 body.a.x is promised by the older contract and may be absent from the new one": {
			`[{"name": "a", "type": "object", "fields": [{"name": "x", "type": "string", "required": true}]}]`,
			`[{"name": "a", "type": "object", "fields": [{"name": "x", "type": "string"}]}]`},
		"response 200 body.tags[].k is promised by the older contract and may be absent from the new one": {
			`[{"name": "tags", "type": "array", "items": {"type": "object", "fields": [{"name": "k", "type": "string", "required": true}]}}]`,
			`[{"name": "tags", "type": "array", "items": {"type": "object", "fields": [{"name": "k", "type": "string"}]}}]`},
	} {
		t.Run(want, func(t *testing.T) {
			older, next := shapesOf(t, fields[0], fields[1])
			if _, unresolved := Conversion(older, next); !strings.Contains(strings.Join(unresolved, "; "), want) {
				t.Fatalf("got %v", unresolved)
			}
			if problems := CheckMigration(older, next, &Migration{}); len(problems) == 0 {
				t.Fatal("an empty step passed")
			}
		})
	}
	older, next := shapesOf(t, `[{"name": "n", "type": "string"}]`, `[{"name": "n", "type": "string", "required": true}]`)
	if _, unresolved := Conversion(older, next); len(unresolved) != 0 {
		t.Fatalf("a value made required converts: %v", unresolved)
	}
}

func TestAnOptionalListGuardsTheValuesOfItsItems(t *testing.T) {
	older, next := shapesOf(t,
		`[{"name": "tags", "type": "array", "items": {"type": "object", "fields": [{"name": "k", "type": "string", "required": true}]}}]`,
		`[{"name": "tags", "type": "array", "items": {"type": "object", "fields": [{"name": "key", "type": "string", "required": true}]}}]`)
	if got := strings.Join(CheckMigration(older, next, &Migration{}), "; "); !strings.Contains(got, "body.tags[].k is required whenever body.tags is there") {
		t.Fatalf("got %q", got)
	}
	if paths := ancestorPaths(slices.Values([]string{"body.tags[].key"})); !paths["body.tags"] || !paths["body.tags[]"] || !paths["body"] {
		t.Fatalf("got %v", paths)
	}
}

func TestSameRefusesAnObjectMissingARequiredField(t *testing.T) {
	has := &Schema{Type: TypeMap, Items: &Schema{Type: TypeObject, Fields: []*Field{{Name: "other", Schema: Schema{Type: TypeString}}}}}
	needs := &Schema{Type: TypeMap, Items: &Schema{Type: TypeObject, Fields: []*Field{{Name: "id", Required: true, Schema: Schema{Type: TypeString}}}}}
	if same(has, nil, needs, nil, newCompareBudget()) {
		t.Fatal("an item without a required field is the same")
	}
}

func TestARequestValueMadeRequiredIsNotConverted(t *testing.T) {
	older := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/notes", "responses": {"204": {}},
	  "body": {"required": true, "type": "object", "fields": [{"name": "n", "type": "string"}]}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "POST", "path": "/notes", "responses": {"204": {}},
	  "body": {"required": true, "type": "object", "fields": [{"name": "n", "type": "string", "required": true}]},
	  "mapping": {"calls": [{"name": "app", "method": "POST", "path": "/notes"}]}}`)
	if _, unresolved := Conversion(older, next); !strings.Contains(strings.Join(unresolved, "; "), "request body.n is required by the new contract and may be absent from the older one") {
		t.Fatalf("got %v", unresolved)
	}

	optionalBody := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/notes", "responses": {"204": {}},
	  "body": {"type": "object", "fields": [{"name": "n", "type": "string", "required": true}]}}`)
	if _, unresolved := Conversion(optionalBody, next); !strings.Contains(strings.Join(unresolved, "; "), "request body.n is required by the new contract and may be absent from the older one") {
		t.Fatalf("an optional body made required: %v", unresolved)
	}
}

// addresses is an older and next POST /orders whose optional addr holds a
// required line1, and in the next shape also country.
func addresses(t *testing.T, country string) (*Revision, *Revision) {
	t.Helper()
	older := parseRevision(t, `{"since": "2026-10-01", "method": "POST", "path": "/orders", "responses": {"204": {}},
	  "body": {"required": true, "type": "object", "fields": [{"name": "addr", "type": "object", "fields": [{"name": "line1", "type": "string", "required": true}]}]}}`)
	next := parseRevision(t, `{"since": "2026-12-01", "method": "POST", "path": "/orders", "responses": {"204": {}},
	  "body": {"required": true, "type": "object", "fields": [{"name": "addr", "type": "object", "fields": [{"name": "line1", "type": "string", "required": true}, `+country+`]}]},
	  "mapping": {"calls": [{"name": "app", "method": "POST", "path": "/orders"}]}}`)
	return older, next
}

func TestADefaultBeneathAnOptionalObjectIsNotWritten(t *testing.T) {
	older, next := addresses(t, `{"name": "country", "type": "string", "default": "GB"}`)
	m, unresolved := Conversion(older, next)
	if len(unresolved) != 0 || slices.ContainsFunc(m.Request, func(r *Rule) bool { return r.To == "body.addr.country" }) {
		t.Fatalf("an optional default beneath addr: %v, %v", unresolved, m.Request)
	}
	older, next = addresses(t, `{"name": "country", "type": "string", "required": true, "default": "GB"}`)
	if _, unresolved := Conversion(older, next); !strings.Contains(strings.Join(unresolved, "; "), "request body.addr.country is required whenever body.addr is there, and a conversion would write its default whether or not body.addr is") {
		t.Fatalf("got %v", unresolved)
	}
}

func TestAStepWritingBeneathAnOptionalObjectMakesIt(t *testing.T) {
	older, next := addresses(t, `{"name": "country", "type": "string", "required": true}`)
	step := parseStep(t, `{"upgradeRequest": [{"set": {"path": "addr.country", "value": "GB"}}]}`)
	if got := strings.Join(CheckMigration(older, next, step), "; "); !strings.Contains(got, "body.addr.line1 is required whenever body.addr is there but carried over from a value that may be absent") {
		t.Fatalf("got %q", got)
	}
}
