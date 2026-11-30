package apidef

import (
	"time"
)

// Release is one public, pinnable version of the API. It is named after the
// month it was cut in.
type Release struct {
	Version    string               `json:"version"` // YYYY-MM
	Cut        Date                 `json:"cut"`     // the first of that month
	Operations map[string]*Revision `json:"operations"`
}

// Plan is every release a Document resolves to.
type Plan struct {
	Releases []*Release `json:"releases"` // oldest first
	// Held names the month whose cut is waiting for a definition built after
	// that month's cut-off. Nothing from that month onward has been applied.
	Held string `json:"held,omitempty"`
}

// Release returns the release called version, or nil.
func (p Plan) Release(version string) *Release {
	for _, r := range p.Releases {
		if r.Version == version {
			return r
		}
	}
	return nil
}

// Newest returns the most recent release, or nil.
func (p Plan) Newest() *Release {
	if len(p.Releases) == 0 {
		return nil
	}
	return p.Releases[len(p.Releases)-1]
}

// Resolve works out the releases of a Document as of now.
//
// On the first of each month, revisions introduced at least SoakDays earlier
// take effect. If any of them breaks the newest release, a new release is cut
// holding the eligible shape of every operation. Additive revisions are taken
// in place by each release that holds their predecessor, and operations that
// are new join the newest release.
//
// asOf is the day the Document was built. A month is applied only when asOf is
// later than its cut-off, since only then is every eligible revision frozen;
// an environment running an older build holds that month until it is deployed.
// Given that, the result depends on the Document and the calendar alone.
func Resolve(doc *Document, now time.Time, asOf Date) Plan {
	var plan Plan
	var earliest Date
	for _, op := range doc.Operations {
		for _, rev := range op.Revisions {
			if earliest == "" || rev.Since < earliest {
				earliest = rev.Since
			}
		}
	}
	if !earliest.Valid() {
		return plan
	}

	ids := doc.OperationIDs()
	revisions := func(id string) []*Revision { return doc.Operations[id].Revisions }
	// breaks reports whether moving to revision i of an operation from the one
	// before it is a breaking change.
	breaks := func(id string, i int) bool {
		revs := revisions(id)
		return revs[i].Removed || revs[i-1].Removed || Compare(&revs[i-1].Contract, &revs[i].Contract).Level == Breaking
	}
	var selected []map[string]int // per release: the revision index held for each operation

	for month := firstCut(earliest); !month.After(now); month = month.AddDate(0, 1, 0) {
		limit := cutoff(month)
		if asOf <= limit {
			plan.Held = month.Format("2006-01")
			break
		}
		eligible := map[string]int{}
		for _, id := range ids {
			eligible[id] = -1
			for i, rev := range revisions(id) {
				if rev.Since <= limit {
					eligible[id] = i
				}
			}
		}
		present := func(id string) bool { return eligible[id] >= 0 && !revisions(id)[eligible[id]].Removed }

		cut := len(selected) == 0
		if !cut {
			for id, held := range selected[len(selected)-1] {
				for i := held + 1; i <= eligible[id]; i++ {
					cut = cut || breaks(id, i)
				}
			}
		}
		if cut {
			release := map[string]int{}
			for _, id := range ids {
				if present(id) {
					release[id] = eligible[id]
				}
			}
			if len(release) == 0 {
				continue
			}
			for _, older := range selected {
				advance(older, eligible, breaks)
			}
			selected = append(selected, release)
			plan.Releases = append(plan.Releases, &Release{Version: month.Format("2006-01"), Cut: DateOf(month)})
			continue
		}
		for _, release := range selected {
			advance(release, eligible, breaks)
		}
		newest := selected[len(selected)-1]
		for _, id := range ids {
			if _, held := newest[id]; !held && present(id) {
				newest[id] = eligible[id]
			}
		}
	}

	for i, release := range plan.Releases {
		release.Operations = map[string]*Revision{}
		for id, index := range selected[i] {
			release.Operations[id] = revisions(id)[index]
		}
	}
	return plan
}

// advance moves each operation a release holds forward through its additive
// revisions, stopping at the first breaking one.
func advance(release, eligible map[string]int, breaks func(string, int) bool) {
	for id, held := range release {
		for held+1 <= eligible[id] && !breaks(id, held+1) {
			held++
		}
		release[id] = held
	}
}
