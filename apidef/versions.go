package apidef

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/openbyte-os/sdk-go/semver"
)

// FieldVersions makes the since of each field and parameter of served, the
// latest form of an app version being pulled, agree with stored, the
// document held, and lists each disagreement.
//
// A since that stored holds is fixed: served may leave it out, which keeps
// it, but not change it. A field new in served is introduced by version, so
// it may name only that. Fields of a new history (stored has no operations),
// and fields stored with no since, which predate versioned pulls, may name
// any version up to version, which the latest form's validation holds them
// to. Every field still without a since is given version.
func FieldVersions(stored, served *Document, version string) []string {
	held, known := storedVersions(stored)
	newHistory := stored == nil || len(stored.Operations) == 0
	// Build metadata does not order versions, so it names none.
	version, _, _ = strings.Cut(version, "+")
	var problems []string
	for _, id := range served.OperationIDs() {
		rev := served.Operations[id].Latest()
		if rev == nil || rev.Removed {
			continue
		}
		rev.eachSince(id, func(key string, since *string) {
			was := held[key]
			switch {
			case *since == "":
				*since = cmp.Or(was, version)
			case was != "" && !sameVersion(*since, was):
				problems = append(problems, fmt.Sprintf("%s: since %s, but it was introduced in %s, which is fixed once marked", key, *since, was))
			case was != "" || known[key] || newHistory || version == "":
			case !sameVersion(*since, version):
				problems = append(problems, fmt.Sprintf("%s: since %s, but it is new in %s: declare since=%s or leave it out", key, *since, version, version))
			}
		})
	}
	return problems
}

func sameVersion(a, b string) bool { return semver.Parse(a).Compare(semver.Parse(b)) == 0 }

// storedVersions are the since of each field stored with one, and every field
// stored at all, by eachSince's key.
func storedVersions(stored *Document) (map[string]string, map[string]bool) {
	held, known := map[string]string{}, map[string]bool{}
	if stored == nil {
		return held, known
	}
	for id, op := range stored.Operations {
		if op == nil {
			continue
		}
		for _, rev := range op.Revisions {
			rev.eachSince(id, func(key string, since *string) {
				known[key] = true
				if held[key] == "" {
					held[key] = *since
				}
			})
		}
	}
	return held, known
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
