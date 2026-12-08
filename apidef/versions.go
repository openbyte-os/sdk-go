package apidef

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/openbyte-os/sdk-go/semver"
)

// FieldVersions fills in the since of each field and parameter of served,
// the latest form of app version being pulled, from stored, the document
// held, and lists each since that breaks these rules:
//   - a since stored is fixed; leaving it out keeps it;
//   - a field new in served names version, or nothing, which gives it version;
//   - a field of a new history (stored has no operations), or one stored
//     without a since, may name any version up to version, which the latest
//     form's validation holds it to.
//
// Build metadata plays no part in version precedence, so a since is kept
// without it.
func FieldVersions(stored, served *Document, version string) []string {
	first := firstSinces(stored)
	newHistory := stored == nil || len(stored.Operations) == 0
	version = withoutBuild(version)
	var problems []string
	for _, id := range served.OperationIDs() {
		rev := served.Operations[id].Latest()
		if rev == nil || rev.Removed {
			continue
		}
		rev.eachSince(id, func(key string, since *string) {
			*since = withoutBuild(*since)
			was, held := first[key]
			mayBackdate := held || newHistory || version == ""
			switch {
			case *since == "":
				*since = cmp.Or(was, version)
			case was != "" && compareVersions(*since, was) != 0:
				problems = append(problems, fmt.Sprintf("%s: since %s, but it was introduced in %s, which is fixed once marked", key, *since, was))
			case !mayBackdate && compareVersions(*since, version) != 0:
				problems = append(problems, fmt.Sprintf("%s: since %s, but it is new in %s: declare since=%s or leave it out", key, *since, version, version))
			}
		})
	}
	return problems
}

func withoutBuild(version string) string {
	version, _, _ = strings.Cut(version, "+")
	return version
}

func compareVersions(a, b string) int { return semver.Parse(a).Compare(semver.Parse(b)) }

// firstSinces is the since of each field's first stored revision, by
// eachSince's key: "" for a field stored without one.
func firstSinces(stored *Document) map[string]string {
	first := map[string]string{}
	if stored == nil {
		return first
	}
	for id, op := range stored.Operations {
		if op == nil {
			continue
		}
		for _, rev := range op.Revisions {
			rev.eachSince(id, func(key string, since *string) {
				if first[key] == "" {
					first[key] = *since
				}
			})
		}
	}
	return first
}

// eachSince calls visit with the since of every parameter and field of the
// revision, keyed by where it is declared: operation id's parameters, body
// and responses, and the models shared between operations by model name.
func (r *Revision) eachSince(id string, visit func(key string, since *string)) {
	for _, p := range r.Params {
		visit(id+" "+p.In+"."+p.Name, &p.Since)
	}
	if r.Body != nil {
		eachFieldSince(id+" body", &r.Body.Schema, visit)
	}
	for _, status := range slices.Sorted(maps.Keys(r.Responses)) {
		if s := r.Responses[status].Schema; s != nil {
			eachFieldSince(id+" response."+status, s, visit)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Models)) {
		eachFieldSince("model "+name, r.Models[name], visit)
	}
}

func eachFieldSince(path string, s *Schema, visit func(key string, since *string)) {
	if s == nil {
		return
	}
	for _, f := range s.Fields {
		key := path + "." + f.Name
		visit(key, &f.Since)
		eachFieldSince(key, &f.Schema, visit)
	}
	suffix := "[]"
	if s.Type == TypeMap {
		suffix = "{}"
	}
	eachFieldSince(path+suffix, s.Items, visit)
	for _, name := range slices.Sorted(maps.Keys(s.Variants)) {
		eachFieldSince(path+"<"+name+">", s.Variants[name], visit)
	}
}
