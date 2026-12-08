package apidef

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/openbyte-os/sdk-go/apidef/transformer"
)

// Platform error codes for a call that reaches no operation.
const (
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
)

// Request is one call to an operation, as the platform received it.
type Request struct {
	// Path holds the values of the route's {name} placeholders.
	Path    map[string]string
	Query   url.Values
	Headers http.Header
	Body    []byte
	Context Context
}

// Context is what the platform knows about a call. Mapping rules read it as
// context.workspace, context.serviceAccount, context.idempotencyKey,
// context.traceId and context.sandbox.
type Context struct {
	Workspace      string
	ServiceAccount string
	IdempotencyKey string
	TraceID        string
	// Sandbox is true for a call made with a sandbox credential.
	Sandbox bool
}

// Result is the response the caller receives.
type Result struct {
	Status  int
	Headers http.Header
	Body    []byte
}

// Error is a failure returned to the caller in the platform's error envelope.
type Error struct {
	Status  int
	Code    string
	Message string
	// Detail explains the failure to the API's owner. Callers never see it.
	Detail string
	// RetryAfter is how many seconds the caller should wait before trying
	// again, when the platform knows.
	RetryAfter int
	// Fields are the request values at fault, for validation_failed.
	Fields []FieldError
	// DocURL documents the code, when the platform has documentation.
	DocURL string
}

// FieldError is one request value at fault.
type FieldError struct {
	// Param is where the value is, such as body.email or query.limit.
	Param   string `json:"param"`
	Code    string `json:"code"` // one of FieldRequired, FieldUnknown, FieldInvalid
	Message string `json:"message"`
}

// Field error codes.
const (
	FieldRequired = "required" // the value is missing
	FieldUnknown  = "unknown"  // the operation takes no such value
	FieldInvalid  = "invalid"  // the value does not meet the contract
)

// Type is the error's type: one of the Error constants. A code the platform
// does not own is one the operation declares.
func (e *Error) Type() string {
	if t, ok := errorTypes[e.Code]; ok {
		return t
	}
	return ErrorOperation
}

// Retry reports whether repeating the request may succeed, and whether that
// is known from the error alone. An upstream_error is safe to repeat only
// when the request is idempotent, which the caller of Retry knows.
func (e *Error) Retry() (retry, known bool) {
	switch e.Code {
	case CodeRateLimited, CodeRequestInProgress, CodeUnavailable:
		return true, true
	case CodeUpstreamError:
		return false, false
	}
	return false, true
}

// HeaderShouldRetry says on an error response whether repeating the request,
// with the same idempotency key, may succeed: true or false.
const HeaderShouldRetry = "ob-should-retry"

// Unavailable is the failure returned while the platform is not sending calls
// to an app that has stopped answering.
func Unavailable(retryAfter int, detail string) *Error {
	return &Error{Status: http.StatusServiceUnavailable, Code: CodeUnavailable, Message: "This API is temporarily unavailable. Try again shortly.", Detail: detail, RetryAfter: retryAfter}
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code + ": " + e.Message
}

const upstreamMessage = "The request could not be completed. Quote the trace ID when contacting the API owner."

func upstream(format string, args ...any) *Error {
	return &Error{Status: http.StatusBadGateway, Code: CodeUpstreamError, Message: upstreamMessage, Detail: fmt.Sprintf(format, args...)}
}

// PublicError is err as the caller receives it: the *Error it holds, or else
// the platform's upstream error.
func PublicError(err error) *Error {
	var public *Error
	if !errors.As(err, &public) {
		public = upstream("%v", err)
	}
	return public
}

// ErrorResult renders err in the platform's error envelope. An error that is
// not an *Error becomes the platform's upstream error.
func ErrorResult(err error, traceID string, opts ...Option) *Result {
	public := PublicError(err)
	envelope := object{"type": public.Type(), "code": public.Code, "message": public.Message, "traceId": traceID}
	if len(public.Fields) > 0 {
		envelope["param"], envelope["errors"] = public.Fields[0].Param, public.Fields
	}
	if public.DocURL != "" {
		envelope["docUrl"] = public.DocURL
	}
	wrapped := object{"error": envelope}
	if optionsOf(opts).forward != nil {
		wrapped = errorEnvelope(public, traceID)
	}
	body, _ := json.Marshal(wrapped)
	headers := http.Header{"Content-Type": {"application/json"}}
	if retry, known := public.Retry(); known {
		headers.Set(HeaderShouldRetry, strconv.FormatBool(retry))
	}
	if public.RetryAfter > 0 {
		headers.Set("Retry-After", strconv.Itoa(public.RetryAfter))
	}
	return &Result{Status: public.Status, Headers: headers, Body: body}
}

// Backend makes the calls a mapping describes. Each BackendCall is a complete
// new request: it carries only the values the mapping's rules wrote.
type Backend interface {
	Call(ctx context.Context, call *BackendCall) (*BackendReply, error)
}

// BackendCall is one request to the app.
type BackendCall struct {
	Name   string // the Call's name in the mapping
	Type   string // "http"
	Method string
	Path   string // app-relative, with placeholders filled
	// PathParams are the values the placeholders were filled with.
	PathParams map[string]string
	Query      url.Values
	Headers    http.Header
	Body       []byte
	// IdempotencyKey identifies this call of this request across retries. It
	// is empty when the caller sent no Idempotency-Key.
	IdempotencyKey string
	// AppVersion is the app version of the revision whose mapping makes the
	// call, so the app can answer in that version's shape.
	AppVersion string
}

// BackendReply is the app's answer to one call.
type BackendReply struct {
	Status  int
	Headers http.Header
	Body    []byte
}

// CallKey derives the key that identifies one named call made on behalf of a
// caller's Idempotency-Key.
func CallKey(idempotencyKey, call string) string {
	sum := sha256.Sum256([]byte(idempotencyKey + "\n" + call))
	return hex.EncodeToString(sum[:20])
}

var (
	requestRoots  = []string{"query", "path", "header", "body"}
	responseRoots = []string{"body", "header", "nextCursor"}
)

// Accepts reports whether a call is one the revision's contract accepts,
// as the *Error the caller receives when it is not.
func (r *Revision) Accepts(in *Request) error {
	_, err := r.Contract.read(in)
	return err
}

// Runner runs the WASM transformers that serve revisions in place of rules.
type Runner interface {
	// Run executes the file named by its SHA-256 on one call. The file
	// reaches the app only through call.
	Run(ctx context.Context, file string, in *transformer.Input, call func(*transformer.Call) *transformer.Reply) (*transformer.Output, error)
}

// Execute serves one call to rev: it validates the request, runs the mapping
// against backend and returns the public response. op supplies the later
// revisions a converting mapping refers to, and runner runs a WASM
// transformer. A failure the caller should see is returned as an *Error.
func Execute(ctx context.Context, op *Operation, rev *Revision, in *Request, backend Backend, runner Runner, opts ...Option) (*Result, error) {
	if rev == nil || rev.Removed {
		return nil, &Error{Status: http.StatusNotFound, Code: CodeNotFound, Message: "This operation is not part of the API."}
	}
	roots, err := rev.Contract.read(in)
	if err != nil {
		return nil, err
	}
	facts := map[string]any{"sandbox": in.Context.Sandbox}
	for name, value := range map[string]string{"workspace": in.Context.Workspace, "serviceAccount": in.Context.ServiceAccount, "idempotencyKey": in.Context.IdempotencyKey, "traceId": in.Context.TraceID} {
		if value != "" {
			facts[name] = value
		}
	}
	roots["context"] = facts
	x := &execution{ctx: ctx, op: op, key: in.Context.IdempotencyKey, backend: backend, runner: runner, options: optionsOf(opts), traceID: in.Context.TraceID}
	out, err := x.serve(rev, roots, 0)
	if err != nil {
		return nil, err
	}
	return x.respond(out, rev)
}

type execution struct {
	ctx     context.Context
	op      *Operation
	key     string
	backend Backend
	runner  Runner
	// steps budgets the migration steps the request runs through.
	steps opRun
	options
	traceID string
}

// outcome is a public response before it is encoded.
type outcome struct {
	status int
	header map[string]any
	body   any
	next   any // the nextCursor of a paginated list
}

func (x *execution) serve(rev *Revision, roots map[string]any, depth int) (*outcome, error) {
	m := rev.Mapping
	if m == nil && x.forward != nil {
		return x.forwardCall(rev, roots)
	}
	if m == nil {
		return nil, upstream("%s %s has no mapping", rev.Method, rev.Path)
	}
	if m.Hooks == "" || m.Wasm != "" {
		return x.serveRules(rev, roots, depth)
	}
	roots, err := x.hookRequest(rev, roots)
	if err != nil {
		return nil, err
	}
	out, err := x.serveRules(rev, roots, depth)
	if err != nil {
		return nil, err
	}
	return x.hookResponse(rev, roots, out)
}

// serveRules serves rev by its rules, or its full-control WASM file.
func (x *execution) serveRules(rev *Revision, roots map[string]any, depth int) (*outcome, error) {
	m := rev.Mapping
	if depth > 16 {
		return nil, upstream("revisions convert to each other without reaching the app")
	}
	if m.Wasm != "" {
		return x.transform(rev, roots)
	}
	sources := maps.Clone(roots)
	status := 0
	if m.ConvertTo != "" {
		var later *Revision
		if x.op != nil {
			for _, candidate := range x.op.Revisions {
				if candidate.Since == m.ConvertTo && !candidate.Removed {
					later = candidate
				}
			}
		}
		if later == nil {
			return nil, upstream("mapping converts to revision %s, which does not exist", m.ConvertTo)
		}
		if m.Migrate != nil {
			return x.migrate(rev, later, roots, depth)
		}
		built := map[string]any{}
		if err := applyRules(m.Request, sources, built, requestRoots); err != nil {
			return nil, upstream("request conversion: %v", err)
		}
		given := unchecked{}
		given.path, _ = built["path"].(map[string]any)
		given.query, _ = built["query"].(map[string]any)
		given.header, _ = built["header"].(map[string]any)
		given.body, given.hasBody = built["body"]
		k := &checker{models: later.Models, strip: true}
		next := later.Contract.inputs(given, k)
		if len(k.problems) > 0 {
			return nil, upstream("converted request does not match revision %s: %s", later.Since, k.summary())
		}
		next["context"] = roots["context"]
		out, err := x.serve(later, next, depth+1)
		if err != nil {
			var public *Error
			if errors.As(err, &public) && (public.Code == CodeUpstreamError || public.Code == CodeUnavailable || rev.errorCode(public.Code) != nil) {
				return nil, err
			}
			return nil, upstream("revision %s failed with an error this revision does not declare: %v", later.Since, err)
		}
		status = out.status
		sources["response"] = map[string]any{"status": json.Number(strconv.Itoa(out.status)), "header": out.header, "body": out.body, "nextCursor": out.next}
	}
	for _, call := range m.Calls {
		reply, err := x.call(rev, call, sources)
		if err != nil {
			return nil, err
		}
		root := map[string]any{"status": json.Number(strconv.Itoa(reply.Status))}
		header := map[string]any{}
		for name, values := range reply.Headers {
			if len(values) > 0 {
				header[strings.ToLower(name)] = values[0]
			}
		}
		root["header"] = header
		if len(reply.Body) > 0 {
			root["body"] = rawBody(reply.Body)
			if isJSON(reply.Headers.Get("Content-Type")) {
				if body, err := decodeJSON(reply.Body); err == nil {
					root["body"] = body
				}
			}
		}
		sources[call.Name] = root
		if reply.Status >= 400 {
			for _, rule := range m.Errors {
				declared := rev.errorCode(rule.Code)
				if declared != nil && rule.Status == reply.Status && (rule.Call == "" || rule.Call == call.Name) {
					return nil, declaredError(declared, fmt.Sprintf("call %s returned %d", call.Name, reply.Status))
				}
			}
			return nil, upstream("call %s returned %d, which no error rule covers", call.Name, reply.Status)
		}
		status = reply.Status
	}

	status = rev.statusFor(status)
	key := strconv.Itoa(status)
	if rev.Responses[key] == nil {
		return nil, upstream("the contract declares no successful response")
	}
	built := map[string]any{}
	if err := applyRules(m.Response[key], sources, built, responseRoots); err != nil {
		return nil, upstream("response %s: %v", key, err)
	}
	return rev.outcome(status, built)
}

// migrate serves rev through later by its migration step: the request is
// upgraded and checked against later, and later's response is downgraded and
// checked against rev.
func (x *execution) migrate(rev, later *Revision, roots map[string]any, depth int) (*outcome, error) {
	step := rev.Mapping.Migrate
	given, err := step.upgrade(&x.steps, roots)
	if err != nil {
		return nil, upstream("upgrading the request to revision %s: %v", later.Since, err)
	}
	k := &checker{models: later.Models, strip: true}
	next := later.inputs(given, k)
	if len(k.problems) > 0 {
		return nil, upstream("upgraded request does not match revision %s: %s", later.Since, k.summary())
	}
	next["context"] = roots["context"]
	out, err := x.serve(later, next, depth+1)
	if err != nil {
		var public *Error
		if !errors.As(err, &public) || public.Code == CodeUpstreamError || public.Code == CodeUnavailable {
			return nil, err
		}
		if older := step.renamed(rev, public); older != nil {
			return nil, older
		}
		return nil, upstream("revision %s failed with an error this revision does not declare: %v", later.Since, err)
	}
	status := rev.statusFor(out.status)
	built, err := step.downgrade(&x.steps, out, status)
	if err != nil {
		return nil, upstream("downgrading the response of revision %s: %v", later.Since, err)
	}
	return rev.outcome(status, built)
}

// outcome checks what a transformer built for one declared response against
// the contract, dropping whatever the contract does not declare.
func (rev *Revision) outcome(status int, built map[string]any) (*outcome, error) {
	key := strconv.Itoa(status)
	declared := rev.Responses[key]
	out := &outcome{status: status}
	out.header, _ = built["header"].(map[string]any)
	if cursor, ok := text(built["nextCursor"]); ok && cursor != "" {
		out.next = cursor
	}
	if declared.Schema != nil {
		body, written := built["body"]
		if !written {
			return nil, upstream("response %s: no rule writes the body", key)
		}
		k := &checker{models: rev.Models, strip: true}
		out.body = k.value("body", declared.Schema, body)
		if len(k.problems) > 0 {
			return nil, upstream("response %s does not match the contract: %s", key, k.summary())
		}
	}
	return out, nil
}

// hookInput is the call as a hook receives it.
func hookInput(rev *Revision, roots map[string]any, phase string) *transformer.Input {
	in := &transformer.Input{Phase: phase, Method: rev.Method, Route: rev.Path}
	in.Path, _ = roots["path"].(map[string]any)
	in.Query, _ = roots["query"].(map[string]any)
	in.Header, _ = roots["header"].(map[string]any)
	in.Context, _ = roots["context"].(map[string]any)
	if raw, isRaw := roots["body"].(rawBody); isRaw {
		in.Raw = raw
	} else {
		in.Body = roots["body"]
	}
	return in
}

// hookRequest runs the request hook of rev's hooks file: the request it
// returns is checked against the contract again, and the rules read it.
func (x *execution) hookRequest(rev *Revision, roots map[string]any) (map[string]any, error) {
	if x.runner == nil {
		return nil, upstream("nothing here runs WASM hooks")
	}
	answer, err := x.runner.Run(x.ctx, rev.Mapping.Hooks, hookInput(rev, roots, transformer.PhaseRequest), nil)
	if err != nil || answer == nil {
		return nil, upstream("request hook %s failed: %v", rev.Mapping.Hooks, err)
	}
	if answer.Error != "" {
		return nil, x.declaredError(rev, answer.Error)
	}
	if answer.Request == nil {
		return roots, nil
	}
	given := unchecked{path: answer.Request.Path, query: answer.Request.Query, header: answer.Request.Header}
	if answer.Request.Raw != nil {
		given.body, given.hasBody = rawBody(answer.Request.Raw), true
	} else if answer.Request.Body != nil {
		given.body, given.hasBody = plain(answer.Request.Body), true
	}
	k := &checker{models: rev.Models, strip: true}
	next := rev.Contract.inputs(given, k)
	if len(k.problems) > 0 {
		return nil, upstream("request hook %s returned a request the contract does not accept: %s", rev.Mapping.Hooks, k.summary())
	}
	next["context"] = roots["context"]
	return next, nil
}

// hookResponse runs the response hook of rev's hooks file on the response
// the rules built. What it returns is checked against the contract.
func (x *execution) hookResponse(rev *Revision, roots map[string]any, out *outcome) (*outcome, error) {
	in := hookInput(rev, roots, transformer.PhaseResponse)
	built := &transformer.Output{Status: out.status}
	if out.body != nil {
		if raw, isRaw := out.body.(rawBody); isRaw {
			built.Raw = raw
		} else if encoded, err := json.Marshal(out.body); err == nil {
			built.Body = encoded
		}
	}
	if cursor, ok := out.next.(string); ok {
		built.NextCursor = cursor
	}
	for name, value := range out.header {
		if s, ok := text(value); ok {
			if built.Header == nil {
				built.Header = map[string]string{}
			}
			built.Header[name] = s
		}
	}
	in.Response = built
	answer, err := x.runner.Run(x.ctx, rev.Mapping.Hooks, in, nil)
	if err != nil || answer == nil {
		return nil, upstream("response hook %s failed: %v", rev.Mapping.Hooks, err)
	}
	return x.answered(rev, answer)
}

// declaredError is the public error for a code a transformer returned.
func (x *execution) declaredError(rev *Revision, code string) error {
	declared := rev.errorCode(code)
	if declared == nil {
		return upstream("the transformer returned %q, which is not a declared error code", code)
	}
	message := declared.Description
	if message == "" {
		message = "The request could not be completed."
	}
	return &Error{Status: declared.Status, Code: declared.Code, Message: message}
}

// transform serves rev with its WASM transformer.
func (x *execution) transform(rev *Revision, roots map[string]any) (*outcome, error) {
	if x.runner == nil {
		return nil, upstream("nothing here runs WASM transformers")
	}
	in := &transformer.Input{Method: rev.Method, Route: rev.Path}
	in.Path, _ = roots["path"].(map[string]any)
	in.Query, _ = roots["query"].(map[string]any)
	in.Header, _ = roots["header"].(map[string]any)
	in.Context, _ = roots["context"].(map[string]any)
	if raw, isRaw := roots["body"].(rawBody); isRaw {
		in.Raw = raw
	} else {
		in.Body = roots["body"]
	}
	var refused *Error
	answer, err := x.runner.Run(x.ctx, rev.Mapping.Wasm, in, func(call *transformer.Call) *transformer.Reply {
		reply, err := x.send(&BackendCall{
			Name: call.Name, Type: "http", Method: call.Method, Path: call.Path,
			Query: url.Values(call.Query), Headers: http.Header(call.Headers), Body: call.Body,
			AppVersion: rev.AppVersion,
		})
		if err != nil {
			errors.As(err, &refused)
			return &transformer.Reply{Error: "the call could not be made"}
		}
		return &transformer.Reply{Status: reply.Status, Headers: reply.Headers, Body: reply.Body}
	})
	// The platform's own refusal to call the app is the caller's answer.
	if refused != nil && refused.Code == CodeUnavailable {
		return nil, refused
	}
	if err != nil || answer == nil {
		return nil, upstream("transformer %s failed: %v", rev.Mapping.Wasm, err)
	}
	return x.answered(rev, answer)
}

// answered checks a transformer's answer against the contract.
func (x *execution) answered(rev *Revision, answer *transformer.Output) (*outcome, error) {
	if answer.Error != "" {
		return nil, x.declaredError(rev, answer.Error)
	}
	if rev.Responses[strconv.Itoa(answer.Status)] == nil {
		return nil, upstream("transformer returned status %d, which is not a declared response", answer.Status)
	}
	built := map[string]any{}
	switch {
	case answer.Raw != nil:
		built["body"] = rawBody(answer.Raw)
	case len(answer.Body) > 0:
		body, err := decodeJSON(answer.Body)
		if err != nil {
			return nil, upstream("transformer returned a body that is not JSON: %v", err)
		}
		built["body"] = body
	}
	if len(answer.Header) > 0 {
		header := map[string]any{}
		for name, value := range answer.Header {
			header[name] = value
		}
		built["header"] = header
	}
	if answer.NextCursor != "" {
		built["nextCursor"] = answer.NextCursor
	}
	return rev.outcome(answer.Status, built)
}

// declaredError is the public error for a declared code.
func declaredError(declared *ErrorCode, detail string) *Error {
	message := declared.Description
	if message == "" {
		message = "The request could not be completed."
	}
	return &Error{Status: declared.Status, Code: declared.Code, Message: message, Detail: detail}
}

// errorCode returns the contract's declaration of a public error code.
func (c *Contract) errorCode(code string) *ErrorCode {
	for _, e := range c.Errors {
		if e.Code == code {
			return e
		}
	}
	return nil
}

// statusFor picks the public status: the app's own when the contract declares
// it, otherwise the lowest 2xx the contract declares.
func (c *Contract) statusFor(status int) int {
	if c.Responses[strconv.Itoa(status)] != nil {
		return status
	}
	lowest := 0
	for key := range c.Responses {
		if code, err := strconv.Atoi(key); err == nil && code < 300 && (lowest == 0 || code < lowest) {
			lowest = code
		}
	}
	return lowest
}

// applyRules runs rules in order, reading sources and writing into.
func applyRules(rules []*Rule, sources, into map[string]any, allowed []string) error {
	for _, rule := range rules {
		var value any
		var err error
		if len(rule.Value) > 0 {
			value, err = decodeJSON(rule.Value)
		} else {
			value, err = lookup(sources, rule.From)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", rule.To, err)
		}
		value, err = leaves(value, func(v any) (any, error) {
			if (v == absent || v == nil) && len(rule.Default) > 0 {
				return decodeJSON(rule.Default)
			}
			if v == absent {
				return runSteps(rule.Steps, v)
			}
			if rule.Enum != nil || rule.Fallback != nil {
				translated, err := rule.translate(v)
				if err != nil {
					return nil, err
				}
				v = translated
			}
			if rule.Convert != "" {
				var err error
				if v, err = convert(rule.Convert, v); err != nil {
					return nil, err
				}
			}
			return runSteps(rule.Steps, v)
		})
		if err != nil {
			return fmt.Errorf("%s: %w", rule.To, err)
		}
		if value == absent {
			continue
		}
		if err := store(into, allowed, rule.To, value); err != nil {
			return err
		}
	}
	return nil
}

// call builds one request from the call's rules and sends it.
func (x *execution) call(rev *Revision, call *Call, sources map[string]any) (*BackendReply, error) {
	if call.Type != "" && call.Type != "http" {
		return nil, upstream("call %s: %s calls are not supported", call.Name, call.Type)
	}
	built := map[string]any{}
	if err := applyRules(call.Send, sources, built, requestRoots); err != nil {
		return nil, upstream("call %s: %v", call.Name, err)
	}
	out := &BackendCall{Name: call.Name, Type: "http", Method: call.Method, PathParams: map[string]string{}, Query: url.Values{}, Headers: http.Header{}, AppVersion: rev.AppVersion}
	params, _ := built["path"].(map[string]any)
	unfilled := ""
	out.Path = placeholder.ReplaceAllStringFunc(call.Path, func(match string) string {
		name := match[1 : len(match)-1]
		value, ok := text(params[name])
		if !ok || value == "" {
			unfilled = name
			return match
		}
		out.PathParams[name] = value
		return url.PathEscape(value)
	})
	if unfilled != "" {
		return nil, upstream("call %s: no rule fills {%s}", call.Name, unfilled)
	}
	flat := func(v any) string {
		if s, ok := text(v); ok {
			return s
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	if query, _ := built["query"].(map[string]any); query != nil {
		for name, value := range query {
			if list, many := value.([]any); many {
				for _, item := range list {
					out.Query.Add(name, flat(item))
				}
			} else if value != nil {
				out.Query.Set(name, flat(value))
			}
		}
	}
	if header, _ := built["header"].(map[string]any); header != nil {
		for name, value := range header {
			if value != nil {
				out.Headers.Set(name, flat(value))
			}
		}
	}
	if body, written := built["body"]; written {
		if raw, isRaw := body.(rawBody); isRaw {
			out.Body = raw
		} else {
			encoded, err := json.Marshal(body)
			if err != nil {
				return nil, upstream("call %s: %v", call.Name, err)
			}
			out.Body = encoded
			if out.Headers.Get("Content-Type") == "" {
				out.Headers.Set("Content-Type", "application/json")
			}
		}
	}
	return x.send(out)
}

// send makes one call to the app.
func (x *execution) send(call *BackendCall) (*BackendReply, error) {
	if !camelCase.MatchString(call.Name) {
		return nil, upstream("call %q: a call needs a camelCase name", call.Name)
	}
	if x.key != "" {
		call.IdempotencyKey = CallKey(x.key, call.Name)
	}
	if x.backend == nil {
		return nil, upstream("call %s: no backend", call.Name)
	}
	reply, err := x.backend.Call(x.ctx, call)
	if err != nil || reply == nil {
		// The platform's own refusal to call the app is the caller's answer.
		var public *Error
		if errors.As(err, &public) && public.Code == CodeUnavailable {
			return nil, public
		}
		return nil, upstream("call %s failed: %v", call.Name, err)
	}
	return reply, nil
}

// respond encodes the outcome for the caller.
func (x *execution) respond(out *outcome, rev *Revision) (*Result, error) {
	res := &Result{Status: out.status, Headers: http.Header{}}
	if x.forward != nil {
		// The app writes a forwarded body, which the caller's browser must not
		// read as another type than the contract declares.
		res.Headers.Set("X-Content-Type-Options", "nosniff")
	}
	for name, value := range out.header {
		if s, ok := text(value); ok && !reservedHeader(name) {
			res.Headers.Set(name, s)
		}
	}
	declared := rev.Responses[strconv.Itoa(out.status)]
	if declared == nil || declared.Schema == nil {
		return res, nil
	}
	res.Headers.Set("Content-Type", contentType(declared.ContentType))
	body := out.body
	if raw, isRaw := body.(rawBody); isRaw {
		res.Body = raw
		return res, nil
	}
	if s, isText := body.(string); isText && !isJSON(declared.ContentType) {
		res.Body = []byte(s)
		return res, nil
	}
	switch {
	case x.forward != nil:
		var page *string
		if rev.Paginated && out.status == http.StatusOK {
			cursor, _ := out.next.(string)
			page = &cursor
		}
		body = envelope(body, x.traceID, page)
	case rev.Paginated && out.status == http.StatusOK:
		cursor, _ := out.next.(string)
		body = object{"items": body, "hasMore": cursor != "", "nextCursor": out.next}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, upstream("response could not be encoded: %v", err)
	}
	res.Body = raw
	return res, nil
}
