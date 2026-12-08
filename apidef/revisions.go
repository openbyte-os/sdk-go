package apidef

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// cutoff is the last Since date the release cut on the first of month includes.
func cutoff(month time.Time) Date { return DateOf(month.AddDate(0, 0, -SoakDays)) }

// firstCut returns the first month start whose release can include a revision
// introduced on since.
func firstCut(since Date) time.Time {
	t, _ := since.Time()
	month := monthStart(t.AddDate(0, 0, SoakDays))
	if cutoff(month) < since {
		month = month.AddDate(0, 1, 0)
	}
	return month
}

// Frozen reports whether a revision introduced on since can no longer change
// shape as of today. A revision freezes the day after the cut-off of the first
// release that can include it: from then on, every definition built carries
// it, so every environment resolves that release the same way.
func Frozen(since, today Date) bool { return today > cutoff(firstCut(since)) }

// Apply makes draft the latest shape of operation id as of today and reports
// how the contract changed.
//
// A documentation-only change, or any change to a revision that is not yet
// frozen, updates the latest revision in place; a shape change to an unfrozen
// revision restarts its two weeks in latest. A shape change to a frozen
// revision is appended as a new revision dated today.
func (d *Document) Apply(id string, draft *Revision, today Date) (Diff, error) {
	if !today.Valid() {
		return Diff{}, fmt.Errorf("invalid date %q", today)
	}
	if draft == nil || draft.Removed {
		return Diff{}, errors.New("a draft revision is required")
	}
	draft = draft.Clone()
	draft.Draft = false
	if d.Operations == nil {
		d.Operations = map[string]*Operation{}
	}
	op := d.Operations[id]
	if op == nil {
		op = &Operation{}
		d.Operations[id] = op
	}
	last := op.Latest()
	if draft.Deprecated != nil && draft.Deprecated.Since == "" {
		draft.Deprecated.Since = today
		if last != nil && last.Deprecated != nil && last.Deprecated.Since != "" {
			draft.Deprecated.Since = last.Deprecated.Since
		}
	}
	if last != nil {
		// A shape that converts to the latest follows it when its date moves.
		was := last.Since
		defer func() {
			now := op.Latest().Since
			for _, rev := range op.Revisions[:len(op.Revisions)-1] {
				if rev.Mapping != nil && rev.Mapping.ConvertTo == was {
					rev.Mapping.ConvertTo = now
				}
			}
		}()
	}
	added := Diff{Level: Additive, Changes: []Change{{Additive, "route", "operation added"}}}
	if last == nil {
		draft.Since = today
		op.Revisions = []*Revision{draft}
		return added, nil
	}
	if last.Removed {
		draft.Since = today
		if Frozen(last.Since, today) {
			op.Revisions = append(op.Revisions, draft)
			return added, nil
		}
		// The removal never reached a release, so the operation simply continues.
		op.Revisions = op.Revisions[:len(op.Revisions)-1]
		if last = op.Latest(); last == nil {
			op.Revisions = []*Revision{draft}
			return added, nil
		}
	}

	diff := Compare(&last.Contract, &draft.Contract)
	n := len(op.Revisions)
	switch {
	case diff.Level <= Docs:
		draft.Since = last.Since
		op.Revisions[n-1] = draft
	case !Frozen(last.Since, today):
		// Undoing an unreleased change leaves the earlier revision as it was.
		if n > 1 && !op.Revisions[n-2].Removed && Compare(&op.Revisions[n-2].Contract, &draft.Contract).Level <= Docs {
			draft.Since = op.Revisions[n-2].Since
			op.Revisions = append(op.Revisions[:n-2], draft)
			break
		}
		draft.Since = today
		op.Revisions[n-1] = draft
	default:
		draft.Since = today
		op.Revisions = append(op.Revisions, draft)
	}
	return diff, nil
}

// Remove takes operation id out of latest as of today. Releases that already
// include it keep serving it.
func (d *Document) Remove(id string, today Date) error {
	if !today.Valid() {
		return fmt.Errorf("invalid date %q", today)
	}
	op := d.Operations[id]
	if op == nil {
		return nil
	}
	op.Draft = nil
	last := op.Latest()
	if last == nil {
		delete(d.Operations, id)
		return nil
	}
	if last.Removed {
		return nil
	}
	if !Frozen(last.Since, today) {
		op.Revisions = op.Revisions[:len(op.Revisions)-1]
		if len(op.Revisions) == 0 {
			delete(d.Operations, id)
			return nil
		}
	}
	op.Revisions = append(op.Revisions, &Revision{Since: today, Removed: true})
	return nil
}

// Stamp folds an authoring Source into the Document as of today: each
// operation in the source becomes the latest shape, with the models it uses
// copied in, and operations missing from the source are removed. It returns
// the change made to each operation that changed.
func Stamp(src *Source, doc *Document, today Date) (map[string]Diff, error) {
	if doc.Format == "" {
		doc.Format = cmp.Or(src.Format, Format)
	}
	out := map[string]Diff{}
	if err := doc.copyApp(src); err != nil {
		return nil, err
	}
	for _, id := range slices.Sorted(maps.Keys(src.Operations)) {
		draft, err := src.revision(id)
		if err != nil {
			return nil, err
		}
		if draft.Draft {
			doc.SaveDraft(id, draft)
			continue
		}
		if op := doc.Operations[id]; op != nil {
			op.Draft = nil
		}
		diff, err := doc.Apply(id, draft, today)
		if err == nil && diff.Level > Docs {
			doc.convertOlder(context.Background(), id, nil)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		if diff.Level > Identical {
			out[id] = diff
		}
	}
	for _, id := range doc.OperationIDs() {
		if src.Operations[id] != nil {
			continue
		}
		doc.DiscardDraft(id)
		if doc.Operations[id] == nil {
			continue
		}
		if last := doc.Operations[id].Latest(); last != nil && !last.Removed {
			if err := doc.Remove(id, today); err != nil {
				return nil, err
			}
			out[id] = Diff{Level: Breaking, Changes: []Change{{Breaking, "route", "operation removed"}}}
		}
	}
	return out, nil
}

// LatestOf builds the latest form of an authoring Source: each operation's
// shape as its one undated revision, with the models it uses copied in.
func LatestOf(src *Source) (*Document, error) {
	doc := &Document{Format: cmp.Or(src.Format, Format), AppVersion: src.AppVersion, BasePath: src.BasePath, Operations: map[string]*Operation{}}
	if err := doc.copyApp(src); err != nil {
		return nil, err
	}
	for _, id := range slices.Sorted(maps.Keys(src.Operations)) {
		rev, err := src.revision(id)
		if err != nil {
			return nil, err
		}
		if rev.Draft {
			doc.SaveDraft(id, rev)
			continue
		}
		doc.Operations[id] = &Operation{Revisions: []*Revision{rev}, Migrations: maps.Clone(src.Migrations[id])}
	}
	for _, id := range slices.Sorted(maps.Keys(src.Migrations)) {
		if doc.Operations[id] == nil {
			return nil, fmt.Errorf("migrations name %s, which is not a live operation", id)
		}
	}
	if err := doc.ValidateLatest(); err != nil {
		return nil, err
	}
	return doc, nil
}

// copyApp replaces the Document's app endpoints with the source's, each with
// the models it uses copied in.
func (d *Document) copyApp(src *Source) error {
	d.App = nil
	for name, endpoint := range src.App {
		endpoint = clone(endpoint)
		models, err := usedModels(endpoint, src.Models)
		if err != nil {
			return fmt.Errorf("app %s: %w", name, err)
		}
		endpoint.Models = models
		if d.App == nil {
			d.App = map[string]*Contract{}
		}
		d.App[name] = endpoint
	}
	return nil
}

// revision returns a copy of operation id with the models it uses copied in.
func (s *Source) revision(id string) (*Revision, error) {
	rev := s.Operations[id].Clone()
	models, err := usedModels(&rev.Contract, s.Models)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	rev.Models = models
	return rev, nil
}

// usedModels returns the models the contract refers to, directly or through
// other models, taken from the shared set.
func usedModels(c *Contract, shared map[string]*Schema) (map[string]*Schema, error) {
	out := map[string]*Schema{}
	var missing []string
	var collect func(*Schema)
	collect = func(s *Schema) {
		walk(s, func(s *Schema) {
			if s.Type != TypeRef || out[s.Ref] != nil {
				return
			}
			model := shared[s.Ref]
			if model == nil {
				model = c.Models[s.Ref]
			}
			if model == nil {
				missing = append(missing, s.Ref)
				return
			}
			out[s.Ref] = clone(model)
			collect(model)
		})
	}
	c.schemas(func(_ string, s *Schema) { collect(s) })
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("unknown model %v", slices.Compact(missing))
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// CheckFrozen lists every way next breaks a revision of prev that is frozen as
// of today. A frozen revision must still be present with the same date and a
// contract that differs in documentation at most. An app's tests can run this
// against the committed definition; the platform runs it on every pull.
func CheckFrozen(prev, next *Document, today Date) []string {
	var problems []string
	for _, id := range prev.OperationIDs() {
		current := map[Date]*Revision{}
		if op := next.Operations[id]; op != nil {
			for _, rev := range op.Revisions {
				current[rev.Since] = rev
			}
		}
		for _, old := range prev.Operations[id].Revisions {
			if !Frozen(old.Since, today) {
				continue
			}
			rev := current[old.Since]
			switch {
			case rev == nil:
				problems = append(problems, fmt.Sprintf("%s: the revision dated %s is frozen and has been dropped", id, old.Since))
			case rev.Removed != old.Removed:
				problems = append(problems, fmt.Sprintf("%s: the revision dated %s is frozen and changed between present and removed", id, old.Since))
			case !old.Removed:
				if diff := Compare(&old.Contract, &rev.Contract); diff.Level > Docs {
					for _, change := range diff.Changes {
						if change.Level > Docs {
							problems = append(problems, fmt.Sprintf("%s: the revision dated %s is frozen: %s %s", id, old.Since, change.Path, change.Detail))
						}
					}
				}
			}
		}
	}
	return problems
}
