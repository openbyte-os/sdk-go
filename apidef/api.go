package apidef

import (
	"encoding/json"
	"fmt"
)

// API is what an app serves in the FormatAPI layout: its own endpoints,
// called as declared, with the models they share.
type API struct {
	Format     string `json:"format"`
	AppVersion string `json:"appVersion,omitempty"`
	// Built is the day the app was built, shown to its owners.
	Built Date   `json:"built,omitempty"`
	Title string `json:"title,omitempty"`
	// BasePath is where the app mounts its endpoints.
	BasePath   string               `json:"basePath,omitempty"`
	Operations map[string]*Endpoint `json:"operations"`
	Models     map[string]*Schema   `json:"models,omitempty"`
}

// Endpoint is one of an app's endpoints as the app declares it.
type Endpoint struct {
	Contract
	// Resource groups endpoints, as the tag of each in the compiled spec.
	Resource    string     `json:"resource,omitempty"`
	Permissions []string   `json:"permissions,omitempty"`
	NoDedupe    bool       `json:"noDedupe,omitempty"`
	RateLimit   *RateLimit `json:"rateLimit,omitempty"`
	// Migrations are the steps that serve older releases, keyed by the
	// release each migrates from.
	Migrations map[string]*Migration `json:"migrations,omitempty"`
}

// Source is the API as an authoring Source, which LatestOf turns into the
// Document the platform folds.
func (a *API) Source() *Source {
	src := &Source{
		Format: FormatAPI, AppVersion: a.AppVersion, BasePath: a.BasePath, Models: a.Models,
		Operations: map[string]*Revision{}, Migrations: map[string]map[string]*Migration{},
	}
	for id, e := range a.Operations {
		if e == nil {
			src.Operations[id] = nil
			continue
		}
		rev := &Revision{Contract: e.Contract, Permissions: e.Permissions, NoDedupe: e.NoDedupe, RateLimit: e.RateLimit}
		if e.Resource != "" {
			rev.Tags = []string{e.Resource}
		}
		src.Operations[id] = rev
		if len(e.Migrations) > 0 {
			src.Migrations[id] = e.Migrations
		}
	}
	return src
}

// ParseServed decodes what an app serves at app.PathAPI, an OpenAPI
// document or either JSON layout, as the latest form the platform folds.
func ParseServed(raw []byte) (*Served, error) {
	if IsOpenAPI(raw) {
		api, doc, err := parseOpenAPI(raw)
		if err != nil {
			return nil, err
		}
		return &Served{Built: api.Built, Enveloped: true, Document: doc}, nil
	}
	format, err := formatOf(raw)
	if err != nil {
		return nil, err
	}
	if format != FormatAPI {
		served := &Served{}
		if err := json.Unmarshal(raw, served); err != nil {
			return nil, fmt.Errorf("api definition: %w", err)
		}
		if served.Document == nil {
			return nil, fmt.Errorf("api definition: no document")
		}
		return served, nil
	}
	api, doc, err := parseAPI(raw)
	if err != nil {
		return nil, err
	}
	return &Served{Built: api.Built, Document: doc}, nil
}

// formatOf reads the layout a served document names.
func formatOf(raw []byte) (string, error) {
	var head struct {
		Format string `json:"format"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return "", fmt.Errorf("api definition: %w", err)
	}
	return head.Format, nil
}

// parseAPI decodes a FormatAPI document and its latest form, validated.
func parseAPI(raw []byte) (*API, *Document, error) {
	api := &API{}
	if err := json.Unmarshal(raw, api); err != nil {
		return nil, nil, fmt.Errorf("api definition: %w", err)
	}
	doc, err := LatestOf(api.Source())
	if err != nil {
		return nil, nil, fmt.Errorf("api definition: %w", err)
	}
	return api, doc, nil
}
