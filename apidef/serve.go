package apidef

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Parse decodes and validates a Document in either form: the latest form when
// no revision has a since (see ValidateLatest), and the dated form otherwise
// (see Validate).
// It is for what an app serves: a stored document is checked with Validate,
// since an undated one breaks freezing and release cut-offs.
func Parse(raw []byte) (*Document, error) {
	doc := &Document{}
	if err := json.Unmarshal(raw, doc); err != nil {
		return nil, fmt.Errorf("api definition: %w", err)
	}
	validate := doc.Validate
	if !doc.dated() {
		validate = doc.ValidateLatest
	}
	if err := validate(); err != nil {
		return nil, fmt.Errorf("api definition: %w", err)
	}
	return doc, nil
}

func (d *Document) dated() bool {
	for _, op := range d.Operations {
		if op == nil {
			continue
		}
		for _, rev := range op.Revisions {
			if rev.Since != "" {
				return true
			}
		}
	}
	return false
}

// Served is what an app returns from app.PathAPI.
type Served struct {
	// Built is the day the app was built, shown to its owners. The app's
	// version is the Document's AppVersion.
	Built Date `json:"built"`
	// Enveloped is set for an app that writes the platform envelope itself,
	// as an app serving OpenAPI does; the gateway then serves it with the
	// Enveloped option.
	Enveloped bool `json:"enveloped,omitempty"`
	*Document
}

// FileQuery is the query parameter that asks Handler for a WASM transformer
// by its SHA-256, in place of the definition.
const FileQuery = "file"

// Handler serves a definition for the platform to pull. Mount it at
// app.PathAPI. built is the app's build time, and files are the WASM
// transformers the definition names.
func Handler(raw []byte, built time.Time, files ...[]byte) (http.Handler, error) {
	if IsOpenAPI(raw) {
		return openAPIHandler(raw, DateOf(built), files)
	}
	doc, body, err := servedBody(raw, DateOf(built))
	if err != nil {
		return nil, err
	}
	transformers := map[string][]byte{}
	for _, file := range files {
		sum := sha256.Sum256(file)
		transformers[hex.EncodeToString(sum[:])] = file
	}
	for _, name := range doc.WasmFiles() {
		if transformers[name] == nil {
			return nil, fmt.Errorf("api definition: WASM transformer %s is named and not provided", name)
		}
	}
	return getOnly(func(w http.ResponseWriter, r *http.Request) {
		if name := r.URL.Query().Get(FileQuery); name != "" {
			file, ok := transformers[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/wasm")
			_, _ = w.Write(file)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}), nil
}

// servedBody is what Handler serves for raw, built on the day built: a
// FormatAPI document as the app wrote it, or the latest form of an older one.
func servedBody(raw []byte, built Date) (*Document, []byte, error) {
	format, err := formatOf(raw)
	if err != nil {
		return nil, nil, err
	}
	if format != FormatAPI {
		doc, err := Parse(raw)
		if err != nil {
			return nil, nil, err
		}
		body, err := json.Marshal(Served{Built: built, Document: doc})
		return doc, body, err
	}
	api, doc, err := parseAPI(raw)
	if err != nil {
		return nil, nil, err
	}
	api.Built = built
	body, err := json.Marshal(api)
	return doc, body, err
}

// openAPIHandler serves an app's OpenAPI document as YAML, with the day it
// was built.
func openAPIHandler(raw []byte, built Date, files [][]byte) (http.Handler, error) {
	if len(files) > 0 {
		return nil, errors.New("api definition: an OpenAPI document names no transformer files")
	}
	body, err := withBuilt(raw, built)
	if err != nil {
		return nil, err
	}
	if _, err := ParseOpenAPI(body); err != nil {
		return nil, err
	}
	return getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(body)
	}), nil
}

// getOnly serves h to GET and HEAD, and refuses any other method.
func getOnly(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h(w, r)
	})
}
