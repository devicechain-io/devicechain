// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package consoleread

import "context"

// The rule reads select what a person needs to recognise and read a rule. The canvas document,
// the metadata and the save history stay out: they say nothing about what the rule does.
const (
	draftRuleFields = `token name description definition enabled updatedAt entityGroupToken entityGroupVersion deviceProfile { token activeVersion }`

	draftRulesByToken = `query AssistantRulesByToken($tokens: [String!]!) {
  detectionRulesByToken(tokens: $tokens) { ` + draftRuleFields + ` }
}`
	draftRulesOfProfile = `query AssistantRules($criteria: DetectionRuleSearchCriteria!) {
  detectionRules(criteria: $criteria) {
    results { ` + draftRuleFields + ` }
    pagination { totalRecords }
  }
}`
)

// Publication is what a draft rule's profile says about publishing. No value says that the rule
// runs: a published version holds its own copy of the rules, which this read does not see.
type Publication string

const (
	// NeverPublished: the profile has no active version, so none of its rules can run.
	NeverPublished Publication = "NEVER_PUBLISHED"
	// PublishedVersionMayDiffer: devices use the profile's active version, and its rules may
	// differ from this draft or lack this rule.
	PublishedVersionMayDiffer Publication = "PUBLISHED_VERSION_MAY_DIFFER"
)

// DraftRuleCard is a detection rule as it stands in its profile's draft.
type DraftRuleCard struct {
	Token, Profile, UpdatedAt string
	Name, Description         Text
	// Definition is the rule's JSON, for reading. A longer one is cut and ends in "…".
	Definition Text
	// EnabledInDraft is the draft's own switch, not whether anything runs.
	EnabledInDraft bool
	Publication    Publication
	// ActiveVersion is the profile's active version, nil when it was never published.
	ActiveVersion *int
	// Group limits the rule to a published version of an entity group; empty means every device
	// of the profile.
	Group        string
	GroupVersion *int
}

// maxDefinitionRunes bounds the definition of one rule on a card.
const maxDefinitionRunes = 8 << 10

type draftRule struct {
	Token              string `json:"token"`
	Name               string `json:"name"`
	Description        string `json:"description"`
	Definition         string `json:"definition"`
	Enabled            bool   `json:"enabled"`
	UpdatedAt          string `json:"updatedAt"`
	EntityGroupToken   string `json:"entityGroupToken"`
	EntityGroupVersion *int   `json:"entityGroupVersion"`
	DeviceProfile      struct {
		Token         string `json:"token"`
		ActiveVersion *int   `json:"activeVersion"`
	} `json:"deviceProfile"`
}

func draftRuleCards(rules []draftRule) []DraftRuleCard {
	cards := make([]DraftRuleCard, 0, len(rules))
	for _, r := range rules {
		publication := PublishedVersionMayDiffer
		if r.DeviceProfile.ActiveVersion == nil {
			publication = NeverPublished
		}
		cards = append(cards, DraftRuleCard{Token: r.Token, Profile: r.DeviceProfile.Token, UpdatedAt: r.UpdatedAt,
			Name: textFrom(SourceOperator, r.Name), Description: textFrom(SourceOperator, r.Description),
			Definition: boundedText(SourceOperator, r.Definition, maxDefinitionRunes), EnabledInDraft: r.Enabled,
			Publication: publication, ActiveVersion: r.DeviceProfile.ActiveVersion,
			Group: r.EntityGroupToken, GroupVersion: r.EntityGroupVersion})
	}
	return cards
}

// DraftRules reads detection rules by token. Device-management refuses a member limited to part
// of the tenant, and that refusal is returned, never an empty list.
func (r *Reader) DraftRules(ctx context.Context, tokens []string) (Section[DraftRuleCard], error) {
	if err := checkTokens(tokens); err != nil {
		return Section[DraftRuleCard]{}, err
	}
	var data struct {
		Rules []draftRule `json:"detectionRulesByToken"`
	}
	if err := r.post(ctx, "device-management", draftRulesByToken, map[string]any{"tokens": tokens}, &data); err != nil {
		return Section[DraftRuleCard]{}, err
	}
	return known(draftRuleCards(data.Rules), len(data.Rules)), nil
}

// DraftRulesOfProfile reads one page of the detection rules of one device profile, or of every
// profile when profile is empty.
func (r *Reader) DraftRulesOfProfile(ctx context.Context, profile string, page int) (Section[DraftRuleCard], error) {
	criteria := map[string]any{"pageNumber": max(page, 1), "pageSize": MaxRows}
	if profile != "" {
		criteria["deviceProfile"] = profile
	}
	var data struct {
		DetectionRules struct {
			Results    []draftRule `json:"results"`
			Pagination struct {
				TotalRecords int `json:"totalRecords"`
			} `json:"pagination"`
		} `json:"detectionRules"`
	}
	if err := r.post(ctx, "device-management", draftRulesOfProfile, map[string]any{"criteria": criteria}, &data); err != nil {
		return Section[DraftRuleCard]{}, err
	}
	return known(draftRuleCards(data.DetectionRules.Results), data.DetectionRules.Pagination.TotalRecords), nil
}
