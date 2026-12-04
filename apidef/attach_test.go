package apidef

import (
	"strings"
	"testing"
	"time"
)

// releasedGetOffer is a Document whose release 2026-11 holds the older shape
// of getOffer, as does 2026-12, cut for pong's removal; 2027-01 holds the next.
func releasedGetOffer(t *testing.T) (*Document, *Revision, *Revision) {
	t.Helper()
	op, older, next := getOffer(t)
	older.Mapping = nil
	doc := &Document{Format: Format, Operations: map[string]*Operation{
		"getOffer": op,
		"pong":     {Revisions: []*Revision{pingRevision("2026-10-01"), {Since: "2026-11-01", Removed: true}}},
	}}
	return doc, older, next
}

var (
	attachNow  = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	attachAsOf = Date("2027-01-01")
)

func TestAttachMigrationsToTheRevisionAReleaseHolds(t *testing.T) {
	doc, older, next := releasedGetOffer(t)
	step := parseStep(t, getOfferStep)
	if err := doc.AttachMigrations(map[string]map[string]*Migration{"getOffer": {"2026-11": step}}, attachNow, attachAsOf); err != nil {
		t.Fatal(err)
	}
	if older.Mapping == nil || older.Mapping.ConvertTo != next.Since || older.Mapping.Migrate == nil || older.Mapping.Generated {
		t.Fatalf("mapping %+v", older.Mapping)
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAttachMigrationsRefuses(t *testing.T) {
	sound := getOfferStep
	for want, steps := range map[string]map[string]map[string]string{
		"getOffer migration from 2026-10: not a release; the releases are 2026-11, 2026-12, 2027-01": {"getOffer": {"2026-10": sound}},
		"from 2027-01: that release serves the current shape":                                        {"getOffer": {"2027-01": sound}},
		`migration from "2026-11" of "listOffers": name a release`:                                   {"listOffers": {"2026-11": sound}},
		"releases 2026-11 and 2026-12 hold the same shape":                                           {"getOffer": {"2026-11": sound, "2026-12": sound}},
		"from 2026-11: the operation was removed after that release":                                 {"pong": {"2026-11": `{}`}},
		"discount.kind is not in the shape it reads from":                                            {"getOffer": {"2026-11": `{"downgradeResponse": [{"remove": "discount.kind"}]}`}},
		"from 2026-11: downgradeResponse 200 (from 200): body.discount is required":                  {"getOffer": {"2026-11": `{}`}},
		"from 2026-12: downgradeResponse 200 (from 200): body.discount is required":                  {"getOffer": {"2026-12": `{"upgradeRequest": [{"rename": {"from": "$query.mode", "to": "$query.view"}}]}`}},
		`migration from "2026-11\nforged" of "getOffer": name a release`:                             {"getOffer": {"2026-11\nforged": sound}},
		"test Old discount shape: body":                                                              {"getOffer": {"2026-11": strings.Replace(sound, `"discount": 10}`, `"discount": 12}`, 1)}},
	} {
		t.Run(want, func(t *testing.T) {
			doc, _, _ := releasedGetOffer(t)
			parsed := map[string]map[string]*Migration{}
			for id, byMonth := range steps {
				parsed[id] = map[string]*Migration{}
				for from, raw := range byMonth {
					parsed[id][from] = parseStep(t, raw)
				}
			}
			if err := doc.AttachMigrations(parsed, attachNow, attachAsOf); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
}

func TestAttachMigrationsTakesOffAStepNoLongerServed(t *testing.T) {
	doc, older, next := releasedGetOffer(t)
	older.Mapping = &Mapping{ConvertTo: next.Since, Migrate: parseStep(t, getOfferStep)}
	if err := doc.AttachMigrations(nil, attachNow, attachAsOf); err != nil {
		t.Fatal(err)
	}
	if older.Mapping != nil {
		t.Fatalf("a breaking change that cannot be generated is left unconverted, got %+v", older.Mapping)
	}

	older.Responses["200"].Schema.Fields[1].Schema = next.Responses["200"].Schema.Fields[1].Schema
	older.Mapping = &Mapping{ConvertTo: next.Since, Migrate: parseStep(t, `{"upgradeRequest": [{"rename": {"from": "$query.mode", "to": "$query.view"}}]}`)}
	if err := doc.AttachMigrations(nil, attachNow, attachAsOf); err != nil {
		t.Fatal(err)
	}
	if older.Mapping == nil || !older.Mapping.Generated || older.Mapping.Migrate != nil {
		t.Fatalf("a conversion that can be generated replaces it, got %+v", older.Mapping)
	}
}
