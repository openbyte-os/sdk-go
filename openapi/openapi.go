// Package openapi is the format an app declares its own API in for the
// platform: one OpenAPI 3.1 document, as YAML, in the profile the platform's
// gateway reads. Check reads a served document within the platform's bounds
// and refuses what the profile has no place for, and Handler serves it at
// app.PathAPI with the day the app was built.
package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"go.yaml.in/yaml/v3"
)

// ContentType is how a served document is labelled.
const ContentType = "application/yaml"

// BuiltKey is the info key that holds the day the app was built,
// YYYY-MM-DD, which Handler adds.
const BuiltKey = "x-ob-built"

// Extensions are the x-ob- keys an operation may carry.
var Extensions = []string{"x-ob-permissions", "x-ob-paginated"}

// MaxSize bounds a served document, far past a bundled API.
const MaxSize = 1 << 20

// The query parameters a paginated operation declares, which the app reads.
const (
	ParamLimit  = "limit"
	ParamCursor = "cursor"
)

// methods are the HTTP methods an operation may have.
var methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// Spec is what Check reads from a served document.
type Spec struct {
	Title   string
	Version string
	// Built is info's BuiltKey, when it is set.
	Built string
	// BasePath is servers[0].url, where the app mounts the operations.
	BasePath   string
	Operations map[string]Operation
}

// Operation is where an operation is served, under BasePath.
type Operation struct {
	Method string
	Path   string
}

// IsOpenAPI reports whether raw is an OpenAPI document: JSON with an openapi
// key, or YAML whose first line, past a byte order mark, blank lines,
// comments, directives and one --- marker, is its openapi key. A directive
// is then refused by Check, so it reads as a bad document, not as no
// document. It reads no more than that, so a reply that is something else,
// such as an app's catch-all page, costs no YAML parse.
func IsOpenAPI(raw []byte) bool {
	if json.Valid(raw) {
		var head struct {
			OpenAPI string `json:"openapi"`
		}
		return json.Unmarshal(raw, &head) == nil && head.OpenAPI != ""
	}
	line, _ := firstLine(raw)
	return bytes.HasPrefix(line, []byte("openapi:"))
}

// firstLine is a YAML document's first line of content, past a byte order
// mark, blank lines, comments, directives and one --- marker, and whether a
// directive (%YAML, %TAG) came before it.
func firstLine(raw []byte) (line []byte, directive bool) {
	started := false
	for line := range bytes.Lines(bytes.TrimPrefix(raw, []byte("\uFEFF"))) {
		trimmed := bytes.TrimSpace(line)
		switch {
		case len(trimmed) == 0 || trimmed[0] == '#':
		case trimmed[0] == '%' && !started:
			directive = true
		case bytes.Equal(trimmed, []byte("---")) && !started:
			started = true
		default:
			return line, directive
		}
	}
	return nil, directive
}

// Check reads the one OpenAPI 3.1 document an app serves, every $ref
// internal, and refuses what the platform's profile has no place for.
func Check(raw []byte) (*Spec, error) {
	doc, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	return checkDocument(doc)
}

// Decode reads a served document as JSON values, numbers as json.Number,
// within the bounds Check reads it in. It refuses what the document must not
// hold as YAML before decoding can read it otherwise, and checks nothing of
// the profile.
func Decode(raw []byte) (map[string]any, error) {
	if len(raw) > MaxSize {
		return nil, fmt.Errorf("api definition: an OpenAPI document is at most %d KiB", MaxSize>>10)
	}
	// yaml.v3 refuses any %YAML version but 1.1.
	if _, directive := firstLine(raw); directive {
		return nil, errors.New("api definition: a served document has no YAML directives, such as %YAML; drop them")
	}
	var root yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("api definition: %w", err)
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("api definition: a served document is one YAML document")
	}
	if err := checkYAML(&root); err != nil {
		return nil, err
	}
	doc, err := jsonValues(&root)
	if err != nil {
		return nil, fmt.Errorf("api definition:%w", err)
	}
	return doc, nil
}
