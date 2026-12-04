package apidef

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// TestResult is the outcome of one saved Test. It passed when Problems is empty.
type TestResult struct {
	Name     string
	Problems []string
}

func (r TestResult) Passed() bool { return len(r.Problems) == 0 }

// RunTests runs the revision's saved tests. Each test's Calls stand in for the
// app: a call the mapping makes receives the reply saved under its name, and a
// saved request, where given, must match what the mapping sent. runner runs a
// WASM transformer; without one, the tests of a revision served by WASM fail.
func (r *Revision) RunTests(ctx context.Context, op *Operation, runner Runner) []TestResult {
	results := make([]TestResult, 0, len(r.Tests))
	for i := range r.Tests {
		test := &r.Tests[i]
		result := TestResult{Name: test.Name}
		fail := func(format string, args ...any) {
			result.Problems = append(result.Problems, fmt.Sprintf(format, args...))
		}

		in := &Request{Path: test.Request.Path, Query: url.Values(test.Request.Query), Headers: http.Header{}, Body: test.Request.Body}
		for name, value := range test.Request.Headers {
			in.Headers.Set(name, value)
		}
		in.Context = Context{Workspace: "workspace_test", ServiceAccount: "account_test", TraceID: "trace_test", IdempotencyKey: in.Headers.Get(HeaderIdempotencyKey)}

		backend := &canned{exchanges: test.Calls, used: make([]bool, len(test.Calls)), fail: fail}
		response, err := Execute(ctx, op, r, in, backend, runner)
		if err != nil {
			var public *Error
			if errors.As(err, &public) && public.Detail != "" && test.Expect.Status != public.Status {
				fail("%s", public.Detail)
			}
			response = ErrorResult(err, in.Context.TraceID)
		}
		for i, exchange := range test.Calls {
			if !backend.used[i] {
				fail("call %s was not made", exchange.Call)
			}
		}
		if test.Expect.Status != 0 && test.Expect.Status != response.Status {
			fail("status is %d, expected %d", response.Status, test.Expect.Status)
		}
		for name, value := range test.Expect.Headers {
			if got := response.Headers.Get(name); got != value {
				fail("header %s is %q, expected %q", name, got, value)
			}
		}
		if len(test.Expect.Body) > 0 {
			// A failure is matched on the fields the test names, so a test
			// can expect an error code without repeating its message.
			if problem := sameBody(test.Expect.Body, response.Body, response.Status >= 400); problem != "" {
				fail("body %s", problem)
			}
		}
		results = append(results, result)
	}
	return results
}

// canned answers calls from a test's saved exchanges.
type canned struct {
	exchanges []TestExchange
	used      []bool
	fail      func(string, ...any)
}

func (c *canned) Call(_ context.Context, call *BackendCall) (*BackendReply, error) {
	for i, exchange := range c.exchanges {
		if c.used[i] || exchange.Call != call.Name {
			continue
		}
		c.used[i] = true
		want := exchange.Request
		for name, value := range want.Path {
			if got := call.PathParams[name]; got != value {
				c.fail("call %s: path %s is %q, expected %q", call.Name, name, got, value)
			}
		}
		if want.Query != nil && url.Values(want.Query).Encode() != call.Query.Encode() {
			c.fail("call %s: query is %q, expected %q", call.Name, call.Query.Encode(), url.Values(want.Query).Encode())
		}
		for name, value := range want.Headers {
			if got := call.Headers.Get(name); got != value {
				c.fail("call %s: header %s is %q, expected %q", call.Name, name, got, value)
			}
		}
		if len(want.Body) > 0 {
			if problem := sameBody(want.Body, call.Body, false); problem != "" {
				c.fail("call %s: body %s", call.Name, problem)
			}
		}
		reply := &BackendReply{Status: exchange.Reply.Status, Headers: http.Header{}, Body: exchange.Reply.Body}
		if reply.Status == 0 {
			reply.Status = http.StatusOK
		}
		for name, value := range exchange.Reply.Headers {
			reply.Headers.Set(name, value)
		}
		return reply, nil
	}
	c.fail("call %s has no saved reply", call.Name)
	return nil, errors.New("no saved reply")
}

// sameBody compares two JSON bodies and describes the difference. With subset
// set, got may hold object fields that want does not name.
func sameBody(want, got []byte, subset bool) string {
	expected, err := decodeJSON(want)
	if err != nil {
		if string(want) == string(got) {
			return ""
		}
		return fmt.Sprintf("is %q, expected %q", got, want)
	}
	actual, err := decodeJSON(got)
	if err != nil {
		return fmt.Sprintf("is %q, expected %s", got, strings.TrimSpace(string(want)))
	}
	// hasMore was added to every list after test cases were written without
	// it, so a case that does not name it is not held to it.
	if page, isPage := actual.(map[string]any); isPage {
		if wanted, isObject := expected.(map[string]any); isObject && wanted["hasMore"] == nil && wanted["items"] != nil {
			delete(page, "hasMore")
		}
	}
	if equalJSON(expected, actual) || (subset && contains(actual, expected)) {
		return ""
	}
	return fmt.Sprintf("is %s, expected %s", strings.TrimSpace(string(got)), strings.TrimSpace(string(want)))
}

// contains reports whether got holds everything want names.
func contains(got, want any) bool {
	fields, ok := want.(map[string]any)
	if !ok {
		return equalJSON(got, want)
	}
	object, ok := got.(map[string]any)
	if !ok {
		return false
	}
	for name, value := range fields {
		if actual, present := object[name]; !present || !contains(actual, value) {
			return false
		}
	}
	return true
}

// MappingProblems lists what is wrong with the revision's mapping that can be
// seen without running it: paths that do not parse, sources that name no
// request field or earlier call, unknown conversions and unfilled placeholders.
func (r *Revision) MappingProblems() []string {
	m := r.Mapping
	if m == nil {
		return []string{"no mapping"}
	}
	if m.Wasm != "" {
		return nil
	}
	var out []string
	check := func(where string, rules []*Rule, sources, destinations []string) {
		for _, rule := range rules {
			at := where + " → " + rule.To
			if steps, err := parsePath(rule.To); err != nil {
				out = append(out, at+": "+err.Error())
			} else if !slices.Contains(destinations, steps[0].name) {
				out = append(out, at+": writes go to "+strings.Join(destinations, ", "))
			}
			if rule.From != "" {
				if steps, err := parsePath(rule.From); err != nil {
					out = append(out, at+": "+err.Error())
				} else if !slices.Contains(sources, steps[0].name) {
					out = append(out, at+": "+steps[0].name+" is not the request, the context or an earlier call")
				}
			}
			if rule.Convert != "" && !slices.Contains(Conversions, rule.Convert) {
				out = append(out, at+": unknown conversion "+rule.Convert)
			}
			for _, problem := range stepProblems(rule.Steps) {
				out = append(out, at+": "+problem)
			}
		}
	}
	sources := []string{"query", "path", "header", "body", "context"}
	if m.ConvertTo != "" {
		check("request", m.Request, sources, requestRoots)
		sources = append(sources, "response")
	}
	for _, call := range m.Calls {
		where := "call " + call.Name
		check(where, call.Send, sources, requestRoots)
		for _, match := range placeholder.FindAllStringSubmatch(call.Path, -1) {
			if !slices.ContainsFunc(call.Send, func(rule *Rule) bool { return rule.To == "path."+match[1] }) {
				out = append(out, where+": no rule fills {"+match[1]+"}")
			}
		}
		sources = append(sources, call.Name)
	}
	for _, status := range keys(m.Response, nil) {
		check("response "+status, m.Response[status], sources, responseRoots)
	}
	return out
}

// RunTests runs the step's saved tests. With both shapes given, the upgraded
// request is checked against next and the downgraded response against older,
// as when the step serves callers. Without them, only the ops run: an app
// checks its steps this way, as it keeps no older shapes.
func (m *Migration) RunTests(older, next *Revision) []TestResult {
	results := make([]TestResult, 0, len(m.Tests))
	for i := range m.Tests {
		test := &m.Tests[i]
		result := TestResult{Name: test.Name}
		fail := func(format string, args ...any) {
			result.Problems = append(result.Problems, fmt.Sprintf(format, args...))
		}
		m.testRequest(test, older, next, fail)
		m.testResponse(test, older, fail)
		results = append(results, result)
	}
	return results
}

// testRequest upgrades the test's request and compares it with Upgraded.
func (m *Migration) testRequest(test *MigrationTest, older, next *Revision, fail func(string, ...any)) {
	roots, err := testRoots(test.Request, older)
	if err != nil {
		fail("request: %v", err)
		return
	}
	given, err := m.upgrade(&opRun{}, roots)
	if err != nil {
		fail("upgrading the request: %v", err)
		return
	}
	got := map[string]any{"path": given.path, "query": given.query, "header": given.header}
	if given.hasBody {
		got["body"] = given.body
	}
	if next != nil {
		k := &checker{models: next.Models, strip: true}
		got = next.inputs(given, k)
		if len(k.problems) > 0 {
			fail("upgraded request does not match the next shape: %s", k.summary())
			return
		}
	}
	if test.Upgraded != nil {
		compareRequest(*test.Upgraded, got, fail)
	}
}

// testRoots reads a test request as the roots a step upgrades: checked
// against older when it is given, and taken as written otherwise.
func testRoots(msg TestMessage, older *Revision) (map[string]any, error) {
	in := &Request{Path: msg.Path, Query: url.Values(msg.Query), Headers: http.Header{}, Body: msg.Body}
	for name, value := range msg.Headers {
		in.Headers.Set(name, value)
	}
	if older != nil {
		return older.read(in)
	}
	roots := map[string]any{"path": map[string]any{}, "query": map[string]any{}, "header": map[string]any{}}
	for name, value := range in.Path {
		roots["path"].(map[string]any)[name] = value
	}
	for name, values := range in.Query {
		if len(values) > 0 {
			roots["query"].(map[string]any)[name] = values[0]
		}
	}
	for name := range in.Headers {
		roots["header"].(map[string]any)[strings.ToLower(name)] = in.Headers.Get(name)
	}
	if len(msg.Body) > 0 {
		body, err := decodeJSON(msg.Body)
		if err != nil {
			return nil, err
		}
		roots["body"] = body
	}
	return roots, nil
}

func compareRequest(want TestMessage, got map[string]any, fail func(string, ...any)) {
	field := func(root, name string) string {
		object, _ := got[root].(map[string]any)
		v, _ := text(object[name])
		return v
	}
	for name, value := range want.Path {
		if v := field("path", name); v != value {
			fail("upgraded path %s is %q, expected %q", name, v, value)
		}
	}
	for name, values := range want.Query {
		if v := field("query", name); len(values) != 1 || v != values[0] {
			fail("upgraded query %s is %q, expected %q", name, v, values)
		}
	}
	for name, value := range want.Headers {
		if v := field("header", strings.ToLower(name)); v != value {
			fail("upgraded header %s is %q, expected %q", name, v, value)
		}
	}
	if len(want.Body) > 0 {
		body, _ := json.Marshal(got["body"])
		if problem := sameBody(want.Body, body, false); problem != "" {
			fail("upgraded body %s", problem)
		}
	}
}

// testResponse downgrades the test's next response and compares it with
// Expect.
func (m *Migration) testResponse(test *MigrationTest, older *Revision, fail func(string, ...any)) {
	status := test.Next.Status
	if status == 0 {
		status = http.StatusOK
	}
	var body any
	if len(test.Next.Body) > 0 {
		decoded, err := decodeJSON(test.Next.Body)
		if err != nil {
			fail("next body: %v", err)
			return
		}
		body = decoded
	}
	if status >= 400 {
		m.testError(test, older, status, body, fail)
		return
	}
	header := map[string]any{}
	for name, value := range test.Next.Headers {
		header[strings.ToLower(name)] = value
	}
	switch {
	case older != nil:
		status = older.statusFor(status)
	case test.Expect.Status != 0:
		// Without the older shape, the expected status is the one it returns.
		status = test.Expect.Status
	}
	built, err := m.downgrade(&opRun{}, &outcome{status: status, header: header, body: body}, status)
	if err != nil {
		fail("downgrading the response: %v", err)
		return
	}
	got := &outcome{status: status, body: built["body"]}
	got.header, _ = built["header"].(map[string]any)
	if older != nil {
		if got, err = older.outcome(status, built); err != nil {
			fail("downgraded response does not match the older shape: %v", PublicError(err).Detail)
			return
		}
	}
	if test.Expect.Status != 0 && test.Expect.Status != got.status {
		fail("status is %d, expected %d", got.status, test.Expect.Status)
	}
	for name, value := range test.Expect.Headers {
		if v, _ := text(got.header[strings.ToLower(name)]); v != value {
			fail("header %s is %q, expected %q", name, v, value)
		}
	}
	if len(test.Expect.Body) > 0 {
		raw, _ := json.Marshal(got.body)
		if problem := sameBody(test.Expect.Body, raw, false); problem != "" {
			fail("body %s", problem)
		}
	}
}

// testError renames the next shape's error code and compares the result
// with Expect, field by field as for a mapping's tests.
func (m *Migration) testError(test *MigrationTest, older *Revision, status int, body any, fail func(string, ...any)) {
	code, _ := text(follow(body, []step{{name: "error"}, {name: "code"}}))
	err := &Error{Status: status, Code: code}
	if older != nil {
		if err = m.renamed(older, err); err == nil {
			fail("error %s is not one the older shape declares, and no rename makes it one", code)
			return
		}
	} else if to, ok := m.Errors[code]; ok {
		// The renamed code's status is the older shape's, which only the
		// platform holds.
		err.Code, err.Status = to, test.Expect.Status
	}
	if test.Expect.Status != 0 && test.Expect.Status != err.Status {
		fail("status is %d, expected %d", err.Status, test.Expect.Status)
	}
	if len(test.Expect.Body) > 0 {
		raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": err.Code}})
		if problem := sameBody(test.Expect.Body, raw, true); problem != "" {
			fail("body %s", problem)
		}
	}
}
