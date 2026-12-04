package apidef

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// AttachMigrations makes steps the Document's migrations, for a Document built
// on asOf, as of now. steps are keyed by operation and then by the release
// each migrates from. Each becomes the Migrate of the revision that release
// holds, converting into the revision after it, once it passes CheckMigration
// and its tests against both.
//
// A step attached earlier that steps no longer names is taken off: its
// revision gets the conversion generated from the next shape when one can
// be, and no mapping otherwise.
func (d *Document) AttachMigrations(steps map[string]map[string]*Migration, now time.Time, asOf Date) error {
	d.detachMigrations()
	plan := Resolve(d, now, asOf)
	var errs []error
	attached := map[*Revision]string{}
	for _, id := range slices.Sorted(maps.Keys(steps)) {
		for _, from := range slices.Sorted(maps.Keys(steps[id])) {
			if !ValidReleaseMonth(from) || d.Operations[id] == nil {
				errs = append(errs, fmt.Errorf("migration from %q of %q: name a release, YYYY-MM, of an operation", from, id))
				continue
			}
			older, next, err := d.migrationEnds(plan, id, from)
			if err == nil && attached[older] != "" {
				err = fmt.Errorf("releases %s and %s hold the same shape, so one step serves both", attached[older], from)
			}
			if err == nil {
				err = checkStep(older, next, steps[id][from])
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s migration from %s: %w", id, from, err))
				continue
			}
			attached[older] = from
			older.Mapping = &Mapping{ConvertTo: next.Since, Migrate: clone(steps[id][from])}
		}
	}
	return errors.Join(errs...)
}

// detachMigrations takes every migration step off the Document.
func (d *Document) detachMigrations() {
	for _, op := range d.Operations {
		for i, rev := range op.Revisions {
			if rev.Mapping == nil || rev.Mapping.Migrate == nil {
				continue
			}
			rev.Mapping = nil
			if i+1 < len(op.Revisions) && !op.Revisions[i+1].Removed {
				if conversion, unresolved := Conversion(rev, op.Revisions[i+1]); len(unresolved) == 0 {
					rev.Mapping = conversion
				}
			}
		}
	}
}

// migrationEnds returns the revision release from holds of operation id, and
// the revision after it.
func (d *Document) migrationEnds(plan Plan, id, from string) (older, next *Revision, err error) {
	op := d.Operations[id]
	release := plan.Release(from)
	if release == nil {
		var names []string
		for _, r := range plan.Releases {
			names = append(names, r.Version)
		}
		return nil, nil, fmt.Errorf("not a release; the releases are %s", strings.Join(names, ", "))
	}
	older = release.Operations[id]
	at := slices.Index(op.Revisions, older)
	switch {
	case older == nil:
		return nil, nil, errors.New("the operation is not in that release")
	case at == len(op.Revisions)-1:
		return nil, nil, errors.New("that release serves the current shape, so there is no next shape to migrate into")
	case op.Revisions[at+1].Removed:
		return nil, nil, errors.New("the operation was removed after that release")
	}
	return older, op.Revisions[at+1], nil
}

func checkStep(older, next *Revision, step *Migration) error {
	if step == nil {
		return errors.New("the step is empty")
	}
	if problems := CheckMigration(older, next, step); len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	var problems []string
	for _, result := range step.RunTests(older, next) {
		if !result.Passed() {
			problems = append(problems, "test "+result.Name+": "+strings.Join(result.Problems, "; "))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}
