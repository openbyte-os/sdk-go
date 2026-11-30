package apidef

// EffectiveOn returns the day a revision introduced on since first takes
// effect in releases: the first of the month after its two weeks in latest.
func EffectiveOn(since Date) Date { return DateOf(firstCut(since)) }

// EditableUntil returns the last day a revision introduced on since can
// change shape. From the next day it is frozen.
func EditableUntil(since Date) Date { return cutoff(firstCut(since)) }

// UseModels sets the contract's models to the ones it refers to, directly or
// through other models. A model is taken from shared, or from the contract's
// current models when shared does not have it.
func (c *Contract) UseModels(shared map[string]*Schema) error {
	models, err := usedModels(c, shared)
	if err != nil {
		return err
	}
	c.Models = models
	return nil
}

// SharedModels returns every model the latest revisions carry, by name. Where
// operations carry differing copies of a name, the copy of the operation that
// sorts first is returned.
func (d *Document) SharedModels() map[string]*Schema {
	out := map[string]*Schema{}
	latest := d.LatestRevisions()
	for _, id := range d.OperationIDs() {
		rev := latest[id]
		if rev == nil {
			continue
		}
		for name, model := range rev.Models {
			if out[name] == nil {
				out[name] = model
			}
		}
	}
	return out
}
