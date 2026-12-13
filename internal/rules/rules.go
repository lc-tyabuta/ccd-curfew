package rules

import "github.com/lc-tyabuta/ccd-curfew/internal/model"

type Rule interface {
	ID() string
	Evaluate(model.ProcessSnapshot) []model.Finding
}

type SnapshotEnricher interface {
	EnrichSnapshot(*model.ProcessSnapshot)
}

// DescendantSignalPolicy is fail-closed by default. A rule must explicitly
// authorize the automatic parent-only SIGTERM exception.
type DescendantSignalPolicy uint8

const (
	RequireNoDescendants DescendantSignalPolicy = iota
	AllowDescendantsForAutomaticSIGTERM
)

type AutomaticDeliveryPolicy struct {
	Descendants DescendantSignalPolicy
}

type Engine struct {
	Rules []Rule
}

func (e Engine) Evaluate(snapshot model.ProcessSnapshot) []model.Finding {
	var findings []model.Finding
	for _, rule := range e.Rules {
		findings = append(findings, rule.Evaluate(snapshot)...)
	}
	return findings
}

func (e Engine) Enrich(snapshot *model.ProcessSnapshot) {
	for _, rule := range e.Rules {
		if enricher, ok := rule.(SnapshotEnricher); ok {
			enricher.EnrichSnapshot(snapshot)
		}
	}
}
