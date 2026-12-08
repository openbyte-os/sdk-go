// Package apidef describes an app's public API: the operations callers can
// make, the mapping from each public shape to the app, and the dated history
// that decides which shapes belong to each monthly release.
//
// A Document is the canonical form. It lives in an app's repository or is
// edited in the Developer Centre, and it is what the platform pulls, exports
// and imports. Every environment that holds the same Document resolves the same
// releases, because the dates that decide a release are stored in the Document.
package apidef

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Format identifies the Document layout: public operations whose mappings
// call the app's own endpoints.
const Format = "openbyte.api/1"

// FormatAPI identifies a Document whose operations are the app's own
// endpoints, called as declared: there is no mapping, and names are
// snake_case.
const FormatAPI = "openbyte.api/2"

// Latest is the version name that selects the newest revision of every
// operation, released or not.
const Latest = "latest"

// SoakDays is how long a revision must have been in latest before a monthly
// release can include it.
const SoakDays = 14

// Date is a UTC calendar day written YYYY-MM-DD. Dates compare as strings.
type Date string

func DateOf(t time.Time) Date { return Date(t.UTC().Format(time.DateOnly)) }

func (d Date) Time() (time.Time, error) { return time.Parse(time.DateOnly, string(d)) }

func (d Date) Valid() bool { _, err := d.Time(); return err == nil }

// Document is the complete API definition of one app.
type Document struct {
	Format string `json:"format"`
	// AppVersion is the app's semver version of its API, which an app serves
	// beside its latest form. Each change to the public operations, or to the
	// app endpoints their mappings call, needs a higher one.
	AppVersion string `json:"appVersion,omitempty"`
	// BasePath is where an FormatAPI app mounts its endpoints: the platform
	// calls an operation at BasePath followed by its path.
	BasePath   string                `json:"basePath,omitempty"`
	Operations map[string]*Operation `json:"operations"`
	// App describes the app's own API: the endpoints transformers call,
	// keyed by name. It is the app's to change, so it has no history.
	App map[string]*Contract `json:"app,omitempty"`
	// Enums translate enum values between the public API and the app, keyed
	// by EnumLeaf.Key. See ApplyEnums.
	Enums map[string]*EnumMap `json:"enums,omitempty"`
	// Internal names the endpoints of App chosen to stay internal: they are
	// not suggested for the public API.
	Internal []string `json:"internal,omitempty"`
}

// Operation is one API call, identified by its key in Document.Operations.
// Revisions are ordered oldest first; the last is the shape served as latest.
type Operation struct {
	Revisions []*Revision `json:"revisions"`
	// Draft is the next shape while it is being prepared. Callers cannot see
	// or use it: it joins latest when it is made live.
	Draft *Revision `json:"draft,omitempty"`
	// Migrations are the steps that serve older releases through the next
	// shape, keyed by the release (YYYY-MM) each migrates from. An app serves
	// them with the latest form; the platform attaches each to the revision
	// that release holds, as its Mapping.Migrate.
	Migrations map[string]*Migration `json:"migrations,omitempty"`
}

// Latest returns the newest revision, or nil for an operation without one.
func (o *Operation) Latest() *Revision {
	if o == nil || len(o.Revisions) == 0 {
		return nil
	}
	return o.Revisions[len(o.Revisions)-1]
}

// Revision is one shape of an operation and everything needed to serve it.
// The embedded Contract is what callers see and what a release locks.
// Permissions, NoDedupe, RateLimit, Mapping and Tests stay editable after
// release.
type Revision struct {
	// Since is the day this shape entered latest.
	Since Date `json:"since,omitempty"`
	// AppVersion is the app version marked latest while this was the latest
	// revision: the version the app is told its mapping's calls come from.
	// The platform sets it.
	AppVersion string `json:"appVersion,omitempty"`
	// Removed marks the day the operation left latest. A removed revision
	// carries no contract.
	Removed bool `json:"removed,omitempty"`
	// Draft marks, in a Source, an operation that is not ready to be made
	// live. Stamp keeps it as the operation's draft.
	Draft bool `json:"draft,omitempty"`

	Contract

	// Permissions a caller needs, any one of which is sufficient.
	Permissions []string `json:"permissions,omitempty"`
	// NoDedupe turns off Idempotency-Key handling for a write operation.
	NoDedupe bool `json:"noDedupe,omitempty"`
	// RateLimit bounds how often one credential may call the operation, on
	// top of the platform's limit for every operation of the API.
	RateLimit *RateLimit `json:"rateLimit,omitempty"`
	Mapping   *Mapping   `json:"mapping,omitempty"`
	Tests     []Test     `json:"tests,omitempty"`
}

// RateLimit is a number of calls in a period: second, minute or hour.
type RateLimit struct {
	Requests int    `json:"requests"`
	Per      string `json:"per"`
}

// RatePeriods are the periods a RateLimit counts over.
var RatePeriods = map[string]time.Duration{"second": time.Second, "minute": time.Minute, "hour": time.Hour}

// Period is how long the limit counts over.
func (l *RateLimit) Period() time.Duration { return RatePeriods[l.Per] }

// String writes the limit as "100 per minute".
func (l *RateLimit) String() string { return fmt.Sprintf("%d per %s", l.Requests, l.Per) }

// Source is the authoring form kept in an app repository: the current shape of
// each operation with models shared between them. Stamp folds a Source into a
// Document, dating whatever changed.
type Source struct {
	Format string `json:"format"`
	// AppVersion and BasePath are served as the Document's.
	AppVersion string               `json:"appVersion,omitempty"`
	BasePath   string               `json:"basePath,omitempty"`
	Models     map[string]*Schema   `json:"models,omitempty"`
	Operations map[string]*Revision `json:"operations,omitempty"`
	// App describes the app's own API, which a public API can be made from.
	App map[string]*Contract `json:"app,omitempty"`
	// Migrations are each operation's steps to older releases, keyed by
	// operation and then by the release each migrates from.
	Migrations map[string]map[string]*Migration `json:"migrations,omitempty"`
}

// Clone returns a deep copy.
func (d *Document) Clone() *Document { return clone(d) }

// Clone returns a deep copy.
func (r *Revision) Clone() *Revision { return clone(r) }

func clone[T any](v *T) *T {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	out := new(T)
	if err := json.Unmarshal(raw, out); err != nil {
		panic(err)
	}
	return out
}

// OperationIDs returns the operation keys in sorted order.
func (d *Document) OperationIDs() []string {
	ids := make([]string, 0, len(d.Operations))
	for id := range d.Operations {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// WasmFiles returns the SHA-256 of every WASM transformer the Document names,
// in sorted order.
func (d *Document) WasmFiles() []string {
	var out []string
	add := func(rev *Revision) {
		if rev == nil || rev.Mapping == nil {
			return
		}
		for _, file := range []string{rev.Mapping.Wasm, rev.Mapping.Hooks} {
			if file != "" && !slices.Contains(out, file) {
				out = append(out, file)
			}
		}
	}
	for _, op := range d.Operations {
		for _, rev := range op.Revisions {
			add(rev)
		}
		add(op.Draft)
	}
	slices.Sort(out)
	return out
}

// LatestRevisions returns the newest revision of every operation that is still
// part of the API.
func (d *Document) LatestRevisions() map[string]*Revision {
	out := map[string]*Revision{}
	for id, op := range d.Operations {
		if rev := op.Latest(); rev != nil && !rev.Removed {
			out[id] = rev
		}
	}
	return out
}
