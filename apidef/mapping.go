package apidef

import "encoding/json"

// Mapping says how one revision is served: it converts to a later revision of
// the same operation, it makes its own calls to the app from rules, or a WASM
// file serves it. Every call made from rules is a new request built from
// them; a value the rules do not name is never sent.
//
// Field paths use dots, with [] for every element of an array:
//
//	query.status   path.productId   header.X-Thing   body.billing.type
//	body.products[].id
//
// A rule's From reads the public request (the paths above), the gateway
// context (context.workspace, context.serviceAccount, context.idempotencyKey,
// context.sandbox)
// or an earlier call's reply (<call>.status, <call>.header.X, <call>.body.x).
// A source can also walk a map with {}, reading each entry's key and value:
// list.body.names{}.key. A converting mapping's Response rules read the later
// revision's response as response.status, response.header.X, response.body.x
// and response.nextCursor.
//
// Request rules and a call's Send rules write query.x, path.x, header.X and
// body. Response rules write body, header.X and, for a paginated operation,
// nextCursor; body is then the array of items.
type Mapping struct {
	// ConvertTo is the Since date of the later revision this shape is
	// translated into. Request rules then build that revision's request, and
	// Response rules read its response.
	ConvertTo Date `json:"convertTo,omitempty"`
	// Generated marks a conversion the platform worked out. It is worked out
	// again whenever the later revision changes, until a developer edits it.
	Generated bool `json:"generated,omitempty"`

	// Wasm is the SHA-256, in lowercase hex, of the WASM transformer that
	// serves this shape in place of rules, making its own calls to the app.
	// See package transformer.
	Wasm string `json:"wasm,omitempty"`
	// Hooks is the SHA-256 of a WASM file that changes the request before
	// the rules run and the response after them, while the rules make the
	// calls. See transformer.RunHooks.
	Hooks string `json:"hooks,omitempty"`

	// Migrate is the step that serves this shape through the ConvertTo
	// revision, in place of Request and Response rules.
	Migrate *Migration `json:"migrate,omitempty"`
	// Request builds the later revision's request when ConvertTo is set.
	Request []*Rule `json:"request,omitempty"`
	// Calls run in order.
	Calls []*Call `json:"calls,omitempty"`
	// Response builds each public response body, keyed by status code.
	Response map[string][]*Rule `json:"response,omitempty"`
	// Errors translate failed calls into the operation's public error codes.
	// A failure no rule matches becomes the platform's upstream error.
	Errors []*ErrorRule `json:"errors,omitempty"`
}

// Call is one request to the app.
type Call struct {
	Name   string  `json:"name"`
	Type   string  `json:"type,omitempty"` // "http" when empty
	Method string  `json:"method"`
	Path   string  `json:"path"` // app-relative; {name} is filled by a rule to path.name
	Send   []*Rule `json:"send,omitempty"`
}

// Rule writes one destination value.
type Rule struct {
	To   string `json:"to"`
	From string `json:"from,omitempty"`
	// Value is a constant, used instead of From.
	Value json.RawMessage `json:"value,omitempty"`
	// Default is written when From is absent.
	Default json.RawMessage `json:"default,omitempty"`
	// Convert names a single-value conversion such as "epochSeconds:timestamp".
	Convert string `json:"convert,omitempty"`
	// Enum translates values, keyed by the source value.
	Enum map[string]string `json:"enum,omitempty"`
	// Fallback is written for a source value Enum does not list. Without one,
	// an unlisted value fails the call.
	Fallback *string `json:"fallback,omitempty"`
	// Steps change the value further, in order. See Step.
	Steps []*Step `json:"steps,omitempty"`
}

// ErrorRule turns a failed call into a public error.
type ErrorRule struct {
	Call   string `json:"call,omitempty"` // any call when empty
	Status int    `json:"status"`         // the app's status code
	Code   string `json:"code"`           // one of the contract's error codes
}

// Test is one saved case a mapping must pass: a public request, the reply each
// call receives, and the public response that must result.
type Test struct {
	Name    string         `json:"name"`
	Request TestMessage    `json:"request"`
	Calls   []TestExchange `json:"calls,omitempty"`
	Expect  TestMessage    `json:"expect"`
}

type TestMessage struct {
	Status  int                 `json:"status,omitempty"`
	Path    map[string]string   `json:"path,omitempty"`
	Query   map[string][]string `json:"query,omitempty"`
	Headers map[string]string   `json:"headers,omitempty"`
	Body    json.RawMessage     `json:"body,omitempty"`
}

// TestExchange is the request a call is expected to make and the reply it gets.
type TestExchange struct {
	Call    string      `json:"call"`
	Request TestMessage `json:"request"`
	Reply   TestMessage `json:"reply"`
}
