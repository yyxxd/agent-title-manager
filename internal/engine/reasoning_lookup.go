// Adapted from Magpie internal/catalog/catalog.go and internal/provider/models.go
// at 107d2dd3b3888f1d2e71255064a295152b77e1df (MIT, see LICENSE.magpie).
package engine

import (
	"maps"
	"slices"
	"strings"
)

type reasoningLookup struct {
	providers map[string]reasoningProviderLookup
	names     []string
	listed    map[string]bool
	canonical map[string]bool
	normal    map[string]string
	votes     map[string]map[string][]string
}

type reasoningProviderLookup struct {
	reasoningProvider
	bare map[string][]string
	same map[string][]string
	kin  map[string][]string
}

func newReasoningLookup(index reasoningIndex) reasoningLookup {
	c := reasoningLookup{
		providers: make(map[string]reasoningProviderLookup, len(index)),
		names:     slices.Sorted(maps.Keys(index)), listed: map[string]bool{},
		canonical: map[string]bool{}, normal: map[string]string{},
		votes: map[string]map[string][]string{},
	}
	spellings := map[string]int{}
	for _, pid := range c.names {
		p := index[pid]
		x := reasoningProviderLookup{p, map[string][]string{}, map[string][]string{}, map[string][]string{}}
		for _, id := range slices.Sorted(maps.Keys(p.Models)) {
			m := p.Models[id]
			bare := bareReasoningID(id)
			normal := sameModel(bare)
			x.bare[bare] = append(x.bare[bare], id)
			x.same[normal] = append(x.same[normal], id)
			if kin := reasoningFamilyID(bare); kin != "" && (m.Thinks || len(m.Efforts) > 0) && m.Mode != reasoningBudget {
				x.kin[kin] = append(x.kin[kin], id)
			}
			c.listed[bare] = true
			if m.Alias != "" {
				c.canonical[bareReasoningID(m.Alias)] = true
			}
			if !reasoningRouter(bare) {
				spellings[bare]++
				c.vote(pid, bare, m)
			}
		}
		c.providers[pid] = x
	}
	for _, pid := range c.names {
		for _, m := range index[pid].Models {
			alias := bareReasoningID(m.Alias)
			if alias != "" && !c.listed[alias] && !reasoningRouter(alias) {
				spellings[alias]++
				c.vote(pid, alias, m)
			}
		}
	}
	for id, count := range spellings {
		k := sameModel(id)
		old := c.normal[k]
		if count > spellings[old] || count == spellings[old] && id < old {
			c.normal[k] = id
		}
	}
	return c
}

func reasoningRouter(id string) bool { return id == "auto" || id == "default" || id == "free" }

func (c reasoningLookup) vote(pid, id string, m reasoningModel) {
	if len(m.Efforts) == 0 {
		return
	}
	list := strings.Join(m.Efforts, ",")
	if c.votes[id] == nil {
		c.votes[id] = map[string][]string{}
	}
	if ps := c.votes[id][list]; !slices.Contains(ps, pid) {
		c.votes[id][list] = append(ps, pid)
	}
}

// The fixed version selects makers by public presets with KindVendor and
// Hosts=false, in preset order. These are models.dev catalog IDs, not
// relay prefixes. Additional relay names work without updating this list.
var reasoningMakers = []string{
	"anthropic", "openai", "google", "deepseek", "xai", "moonshotai",
	"kimi-code-plan-global", "kimi-code-plan-cn", "zhipuai", "zai", "minimax",
	"stepfun-ai-step-plan", "stepfun-ai", "stepfun-step-plan", "stepfun",
	"xiaomi-token-plan-cn", "xiaomi", "longcat", "alibaba", "alibaba-token-plan-cn",
	"alibaba-token-plan", "mistral",
}

func (index reasoningIndex) resolve(protocol, base, model string) ReasoningCapability {
	return newReasoningLookup(index).resolve(protocol, base, model)
}

func (c reasoningLookup) resolve(protocol, base, model string) ReasoningCapability {
	base, model = catalogBase(base), strings.ToLower(strings.TrimSpace(model))
	knownBase := false
	for _, pid := range c.names {
		p := c.providers[pid]
		if base == "" || p.Base != base {
			continue
		}
		knownBase = true
		if len(p.Protocols) != 0 && !slices.Contains(p.Protocols, protocol) {
			continue
		}
		if m, ok := p.find(c, model, false); ok {
			return reasoningFromProvider(protocol, model, pid, m, confidenceExact)
		}
	}
	for _, pid := range slices.Sorted(maps.Keys(builtinReasoning)) {
		p := builtinReasoning[pid]
		if base != "" && p.Base == base && slices.Contains(p.Protocols, protocol) {
			if m, ok := p.Models[bareReasoningID(model)]; ok {
				return reasoningFromProvider(protocol, model, pid, m, confidenceBuiltin)
			}
		}
	}
	if knownBase {
		// A known endpoint configured with a different protocol supplies no
		// usable information for the requested protocol.
		if !slices.ContainsFunc(c.names, func(pid string) bool {
			p := c.providers[pid]
			return p.Base == base && (len(p.Protocols) == 0 || slices.Contains(p.Protocols, protocol))
		}) {
			return noReasoning()
		}
	}
	guessed := c.borrow(bareReasoningID(model))
	if guessed.Confidence != confidenceNone || knownBase {
		return guessed
	}
	// Retain the offline fallback for models the built-in directory knows.
	for _, pid := range slices.Sorted(maps.Keys(builtinReasoning)) {
		p := builtinReasoning[pid]
		if slices.Contains(p.Protocols, protocol) {
			if m, ok := p.Models[bareReasoningID(model)]; ok {
				return inferredReasoning(m, []string{pid})
			}
		}
	}
	return guessed
}

func reasoningFromProvider(protocol, id, provider string, m reasoningModel, confidence ReasoningConfidence) ReasoningCapability {
	if m.Toggle && len(m.Efforts) > 0 && !slices.Contains(m.Efforts, "none") {
		switch provider {
		case "deepseek", "kimi-code-plan-cn", "kimi-code-plan-global":
			m.Efforts = append([]string{"none"}, m.Efforts...)
		}
	}
	m = supportedReasoning(protocol, id, m)
	return ReasoningCapability{Mode: m.Mode, Efforts: m.Efforts, DefaultEffort: m.Default, Confidence: confidence, Sources: []string{provider}}
}

func noReasoning() ReasoningCapability {
	return ReasoningCapability{Mode: reasoningNone, Efforts: []string{}, Sources: []string{}, Confidence: confidenceNone}
}

func inferredReasoning(m reasoningModel, sources []string) ReasoningCapability {
	if m.Mode == reasoningToggle {
		m.Mode = reasoningNone
	}
	return ReasoningCapability{Mode: m.Mode, Efforts: m.Efforts, Confidence: confidenceInferred, Sources: sources}
}

func (c reasoningLookup) borrow(id string) ReasoningCapability {
	for _, pid := range reasoningMakers {
		if p, ok := c.providers[pid]; ok {
			if m, ok := p.find(c, id, true); ok {
				return inferredReasoning(m, []string{pid})
			}
		}
	}
	if m, ok := c.majority(id); ok {
		return m
	}
	if m, pid := c.kin(id); pid != "" {
		return inferredReasoning(m, []string{pid})
	}
	if base := reasoningVariant.ReplaceAllString(id, ""); base != "" && base != id {
		return c.borrow(base)
	}
	if base := reasoningDateSuffix.ReplaceAllString(id, ""); base != "" && base != id {
		return c.borrow(base)
	}
	return noReasoning()
}

func (c reasoningLookup) majority(id string) (ReasoningCapability, bool) {
	for _, form := range reasoningLookupForms(id) {
		if m, ok := majorityReasoning(c.votes[form]); ok {
			return m, true
		}
	}
	if renamed := c.renamedID(id); renamed != id {
		for _, form := range reasoningLookupForms(renamed) {
			if m, ok := majorityReasoning(c.votes[form]); ok {
				return m, true
			}
		}
	}
	if normal := c.normal[sameModel(id)]; normal != "" && normal != id {
		return majorityReasoning(c.votes[normal])
	}
	if tagless := withoutReasoningTag(id); tagless != id {
		return c.majority(tagless)
	}
	return ReasoningCapability{}, false
}

func majorityReasoning(votes map[string][]string) (ReasoningCapability, bool) {
	best := ""
	for list, providers := range votes {
		n, old := len(providers), len(votes[best])
		commas, oldCommas := strings.Count(list, ","), strings.Count(best, ",")
		if n > old || n == old && (commas < oldCommas || commas == oldCommas && list < best) {
			best = list
		}
	}
	if best == "" {
		return ReasoningCapability{}, false
	}
	sources := slices.Clone(votes[best])
	slices.Sort(sources)
	return inferredReasoning(reasoningModel{Mode: reasoningEffort, Efforts: strings.Split(best, ",")}, sources), true
}

func (c reasoningLookup) kin(id string) (reasoningModel, string) {
	var best reasoningModel
	var from, name string
	family := reasoningFamilyID(id)
	for _, pid := range reasoningMakers {
		p := c.providers[pid]
		for _, key := range p.kin[family] {
			m := p.Models[key]
			if from == "" || m.Release > best.Release || m.Release == best.Release && pid == from && key > name {
				best, from, name = m, pid, key
			}
		}
	}
	if from != "" {
		best = c.providers[from].levels(best, name)
	}
	return best, from
}
