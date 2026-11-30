// Package transformer is what a WASM transformer and the platform exchange.
//
// A transformer is a WASI program that serves one operation shape in place of
// mapping rules. The platform checks the caller's request against the
// contract and passes it in as an Input on standard input. The program makes
// whatever calls it needs to its own app with Do, and writes one Output to
// standard output, which the platform checks against the contract before the
// caller sees it. It is built with GOOS=wasip1 GOARCH=wasm, and the
// definition names the built file by its SHA-256.
package transformer

import "encoding/json"

// Phases of a hooks file. A file that serves an operation by itself runs
// with no phase.
const (
	// PhaseRequest runs before the rules: the hook may return a changed
	// request in Output.Request.
	PhaseRequest = "request"
	// PhaseResponse runs after the rules have built the response, which is
	// in Input.Response: the hook returns the response to send.
	PhaseResponse = "response"
)

// Input is one call, after it has been checked against the contract.
type Input struct {
	// Phase says which hook runs, for a hooks file.
	Phase  string `json:"phase,omitempty"`
	Method string `json:"method"`
	// Route is the contract's path, with its {name} placeholders unfilled.
	Route  string         `json:"route"`
	Path   map[string]any `json:"path,omitempty"`
	Query  map[string]any `json:"query,omitempty"`
	Header map[string]any `json:"header,omitempty"`
	// Body is the decoded JSON body. A body that is not JSON arrives in Raw.
	Body any    `json:"body,omitempty"`
	Raw  []byte `json:"raw,omitempty"`
	// Context holds what the platform knows about the call: workspace,
	// serviceAccount, traceId, sandbox (true for a call made with a sandbox
	// credential) and, when the caller sent one, idempotencyKey.
	Context map[string]any `json:"context,omitempty"`
	// Response is the response the rules built, in the response phase.
	Response *Output `json:"response,omitempty"`
}

// Output is the transformer's answer: one of the contract's responses, or one
// of its error codes.
type Output struct {
	Status int               `json:"status,omitempty"`
	Header map[string]string `json:"header,omitempty"`
	// Body is the JSON body. On a paginated operation it is the array of
	// items, and NextCursor is where the next page starts.
	Body       json.RawMessage `json:"body,omitempty"`
	Raw        []byte          `json:"raw,omitempty"`
	NextCursor string          `json:"nextCursor,omitempty"`
	// Error is one of the operation's declared error codes, returned in
	// place of a response.
	Error string `json:"error,omitempty"`
	// Request is the request to continue with, from a request hook. Without
	// one the request carries on unchanged.
	Request *Input `json:"request,omitempty"`
}

// Call is one request to the transformer's own app.
type Call struct {
	// Name identifies this call within the operation. The platform derives
	// the call's idempotency key from it, so a retried request repeats the
	// same key for the same call.
	Name    string              `json:"name"`
	Method  string              `json:"method"`
	Path    string              `json:"path"` // app-relative
	Query   map[string][]string `json:"query,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

// Reply is the app's answer to a Call. Error is set, and nothing else, when
// the call could not be made.
type Reply struct {
	Status  int                 `json:"status,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
	Error   string              `json:"error,omitempty"`
}
