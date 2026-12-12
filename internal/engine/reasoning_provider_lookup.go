// Adapted from Magpie internal/catalog/catalog.go at
// 107d2dd3b3888f1d2e71255064a295152b77e1df (MIT, see LICENSE.magpie).
package engine

func (p reasoningProviderLookup) find(c reasoningLookup, id string, borrowed bool) (reasoningModel, bool) {
	if m, ok := p.Models[id]; ok && (!borrowed || m.Mode != reasoningBudget) {
		return p.levels(m, id), true
	}
	bare := c.renamedID(bareReasoningID(id))
	for _, name := range reasoningLookupForms(bare) {
		if m, ok := p.findIn(p.bare[name], borrowed); ok {
			return m, true
		}
	}
	if k := sameModel(bare); c.normal[k] != "" {
		return p.findIn(p.same[k], borrowed)
	}
	return reasoningModel{}, false
}

func (p reasoningProviderLookup) findIn(keys []string, borrowed bool) (reasoningModel, bool) {
	for _, key := range keys {
		m := p.Models[key]
		if !borrowed || m.Mode != reasoningBudget {
			return p.levels(m, key), true
		}
	}
	return reasoningModel{}, false
}

func (p reasoningProviderLookup) levels(m reasoningModel, id string) reasoningModel {
	if len(m.Efforts) > 0 || !m.Thinks || m.Family == "" || m.Mode == reasoningBudget {
		return m
	}
	var best reasoningModel
	var bestID string
	for key, other := range p.Models {
		if key == id || !other.Thinks || other.Family != m.Family || len(other.Efforts) == 0 {
			continue
		}
		if m.Release != "" && other.Release > m.Release {
			continue
		}
		if bestID == "" || other.Release > best.Release || other.Release == best.Release && key > bestID {
			best, bestID = other, key
		}
	}
	if bestID != "" {
		m.Mode, m.Efforts = reasoningEffort, best.Efforts
	}
	return m
}
