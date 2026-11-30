package transformer

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
)

// Run serves the call this run of the transformer was started for. serve
// returns the answer, or an error, which ends the run: the caller then
// receives the platform's upstream error and the reason is kept for the
// API's owner.
func Run(serve func(in *Input) (*Output, error)) {
	in, err := Read()
	if err == nil {
		var out *Output
		if out, err = serve(in); err == nil {
			err = Write(out)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// RunHooks serves one phase of a hooks file: onRequest changes the caller's
// request before the operation's rules run, and onResponse changes the
// response they built. Either may be nil, which leaves that phase as it is.
func RunHooks(onRequest func(in *Input) (*Input, error), onResponse func(in *Input, out *Output) (*Output, error)) {
	Run(func(in *Input) (*Output, error) {
		switch {
		case in.Phase == PhaseRequest && onRequest != nil:
			next, err := onRequest(in)
			return &Output{Request: next}, err
		case in.Phase == PhaseResponse && onResponse != nil:
			return onResponse(in, in.Response)
		case in.Phase == PhaseResponse:
			return in.Response, nil
		}
		return &Output{}, nil
	})
}

// Get reads one value of the call by name: "path.offerId", "query.status",
// "header.x-thing", "context.workspace" or "body.customer.email". It is nil
// when the caller sent no such value.
func (in *Input) Get(name string) any {
	root, rest, _ := strings.Cut(name, ".")
	var at any
	switch root {
	case "path":
		at = in.Path
	case "query":
		at = in.Query
	case "header":
		at = in.Header
	case "context":
		at = in.Context
	case "body":
		at = in.Body
	}
	return dig(at, rest)
}

// Decode reads the call into v, a struct whose Path, Query, Header, Body and
// Context fields are tagged "path", "query", "header", "body" and "context".
func (in *Input) Decode(v any) error {
	raw, err := json.Marshal(map[string]any{"path": in.Path, "query": in.Query, "header": in.Header, "body": in.Body, "context": in.Context})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// Decode reads the JSON body of the app's reply into v.
func (r *Reply) Decode(v any) error {
	if err := json.Unmarshal(r.Body, v); err != nil {
		return fmt.Errorf("the app's reply is not the JSON expected: %w", err)
	}
	return nil
}

// Get reads one value of the app's reply by name: "status",
// "header.X-Thing" or "body.customer.email".
func (r *Reply) Get(name string) any {
	root, rest, _ := strings.Cut(name, ".")
	switch root {
	case "status":
		return r.Status
	case "header":
		for header, values := range r.Headers {
			if strings.EqualFold(header, rest) && len(values) > 0 {
				return values[0]
			}
		}
		return nil
	case "body":
		var body any
		if json.Unmarshal(r.Body, &body) != nil {
			return nil
		}
		return dig(body, rest)
	}
	return nil
}

// Failed is an error for a reply whose status is a failure, and nil
// otherwise.
func (r *Reply) Failed() error {
	if r.Status >= 400 {
		return fmt.Errorf("the app answered %d", r.Status)
	}
	return nil
}

// Request is a call to the app being built. Values that are nil are left
// out, so a value the caller did not send is not sent on.
type Request struct {
	call     Call
	template string
	path     map[string]string
	body     map[string]any
	whole    any
	hasWhole bool
}

// NewRequest starts a call to the app. path is app-relative, and each
// {name} in it is filled by Path.
func NewRequest(name, method, path string) *Request {
	return &Request{call: Call{Name: name, Method: method}, template: path, path: map[string]string{}, body: map[string]any{}}
}

// Path fills the {name} placeholder of the path.
func (r *Request) Path(name string, v any) *Request {
	if !absent(v) {
		r.path[name] = text(v)
	}
	return r
}

// Query adds a query parameter. A list adds one value per item.
func (r *Request) Query(name string, v any) *Request {
	if r.call.Query == nil {
		r.call.Query = map[string][]string{}
	}
	add(r.call.Query, name, v)
	return r
}

// Header adds a header.
func (r *Request) Header(name string, v any) *Request {
	if r.call.Headers == nil {
		r.call.Headers = map[string][]string{}
	}
	add(r.call.Headers, name, v)
	return r
}

// Set writes one field of the JSON body, under a dotted name such as
// "customer.email".
func (r *Request) Set(name string, v any) *Request {
	put(r.body, name, v)
	return r
}

// Body sends v as the whole JSON body, in place of the fields Set writes.
func (r *Request) Body(v any) *Request {
	r.whole, r.hasWhole = v, true
	return r
}

var placeholder = regexp.MustCompile(`\{([^/{}]+)\}`)

// Call is the call as it will be made.
func (r *Request) Call() (*Call, error) {
	call := r.call
	var unfilled string
	call.Path = placeholder.ReplaceAllStringFunc(r.template, func(match string) string {
		name := match[1 : len(match)-1]
		value, ok := r.path[name]
		if !ok {
			unfilled = name
		}
		return url.PathEscape(value)
	})
	if unfilled != "" {
		return nil, fmt.Errorf("call %s: nothing fills {%s}", call.Name, unfilled)
	}
	switch {
	case r.hasWhole:
		call.Body, _ = json.Marshal(r.whole)
	case len(r.body) > 0 || (call.Method != "GET" && call.Method != "HEAD"):
		call.Body, _ = json.Marshal(r.body)
	}
	return &call, nil
}

// Send makes the call and returns the app's reply. A reply with a failure
// status is returned without an error; Failed reports it.
func (r *Request) Send() (*Reply, error) {
	call, err := r.Call()
	if err != nil {
		return nil, err
	}
	return Do(call)
}

// Response is the answer being built.
type Response struct {
	out      Output
	body     map[string]any
	whole    any
	hasWhole bool
	raw      []byte
}

// Respond starts an answer with one of the contract's response statuses.
func Respond(status int) *Response {
	return &Response{out: Output{Status: status}, body: map[string]any{}}
}

// Error is the answer of one of the contract's declared error codes.
func Error(code string) *Output { return &Output{Error: code} }

// Set writes one field of the JSON body, under a dotted name. The platform
// drops any field the contract does not declare.
func (r *Response) Set(name string, v any) *Response {
	put(r.body, name, v)
	return r
}

// Body answers with v as the whole JSON body.
func (r *Response) Body(v any) *Response {
	r.whole, r.hasWhole = v, true
	return r
}

// From answers with the body of an app's reply, as the app sent it.
func (r *Response) From(reply *Reply) *Response {
	r.raw = reply.Body
	return r
}

// Header sets a response header.
func (r *Response) Header(name string, v any) *Response {
	if !absent(v) {
		if r.out.Header == nil {
			r.out.Header = map[string]string{}
		}
		r.out.Header[name] = text(v)
	}
	return r
}

// Cursor sets where the next page of a paginated list starts.
func (r *Response) Cursor(v any) *Response {
	if !absent(v) {
		r.out.NextCursor = text(v)
	}
	return r
}

// Output is the answer as the platform receives it.
func (r *Response) Output() *Output {
	out := r.out
	switch {
	case r.raw != nil:
		out.Body = r.raw
	case r.hasWhole:
		out.Body, _ = json.Marshal(r.whole)
	case len(r.body) > 0:
		out.Body, _ = json.Marshal(r.body)
	}
	return &out
}

// Ptr returns a pointer to v, for writing a value where a field is optional.
func Ptr[T any](v T) *T { return &v }

// Or returns *v, or fallback when v is nil.
func Or[T any](v *T, fallback T) T {
	if v == nil {
		return fallback
	}
	return *v
}

// Translate looks v up in table. A value the table does not list becomes the
// fallback, or is an error when there is none.
func Translate(v string, table map[string]string, fallback ...string) (string, error) {
	if translated, ok := table[v]; ok {
		return translated, nil
	}
	if len(fallback) > 0 {
		return fallback[0], nil
	}
	return "", fmt.Errorf("%q has no translation", v)
}

// absent reports whether v holds no value: nil, or a nil pointer, slice or
// map.
func absent(v any) bool {
	if v == nil {
		return true
	}
	switch value := reflect.ValueOf(v); value.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface:
		return value.IsNil()
	}
	return false
}

// plain returns the value a pointer points to, so a value written from an
// optional field reads as the value itself.
func plain(v any) any {
	if value := reflect.ValueOf(v); value.Kind() == reflect.Pointer && !value.IsNil() {
		return value.Elem().Interface()
	}
	return v
}

// dig follows dotted names into nested objects.
func dig(at any, name string) any {
	for name != "" && at != nil {
		var key string
		key, name, _ = strings.Cut(name, ".")
		object, _ := at.(map[string]any)
		at = object[key]
	}
	return at
}

// put writes a value under a dotted name, leaving out values that are nil.
func put(into map[string]any, name string, v any) {
	if absent(v) {
		return
	}
	v = plain(v)
	for {
		key, rest, more := strings.Cut(name, ".")
		if !more {
			into[key] = v
			return
		}
		next, _ := into[key].(map[string]any)
		if next == nil {
			next = map[string]any{}
			into[key] = next
		}
		into, name = next, rest
	}
}

func add(into map[string][]string, name string, v any) {
	if absent(v) {
		return
	}
	if list := reflect.ValueOf(v); list.Kind() == reflect.Slice {
		for i := range list.Len() {
			into[name] = append(into[name], text(list.Index(i).Interface()))
		}
		return
	}
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			into[name] = append(into[name], text(item))
		}
	default:
		into[name] = append(into[name], text(v))
	}
}

// text writes a value the way it appears in a path, query or header.
func text(v any) string {
	v = plain(v)
	if s, ok := v.(string); ok {
		return s
	}
	raw, _ := json.Marshal(v)
	return strings.Trim(string(raw), `"`)
}
