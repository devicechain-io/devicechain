// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/rand"
	"net/url"
	"strings"
)

// What a proposal tool's answer adds so that a person can take the next step: after a dry run,
// the one request that would store the proposal; after that, the console page where people
// decide. Neither decides anything. No answer here can approve, reject or execute.

// submitNotice tells a model the same next step the review card offers a person.
const submitNotice = "A dry run that passes returns `submit`: to store that proposal, call submit.tool with the same arguments, requestId set to submit.requestId and dryRun false. It is one key, so a person pressing Submit in the card and you calling the tool store one proposal, not two. `reviewUrl`, when present, is the console page where people decide; give it to the person."

// ProposalSubmit is the request that stores a dry-run proposal. The key is issued here, so
// that every way of submitting one dry run (a double click, a reopened conversation, the
// model) sends the same one, and the area answers EXISTING after the first.
type ProposalSubmit struct {
	Tool      string `json:"tool" prov:"platform"`
	RequestID string `json:"requestId" prov:"platform" jsonschema:"requestId to submit this dry run with"`
}

// proposalHandOff is an output that carries a next step. registerAction calls it on every
// answer, and it sets its fields whatever the area returned in their place.
type proposalHandOff interface{ handOff(tool, console string) }

func newProposalSubmit(tool, status, verdict string) *ProposalSubmit {
	if status != "DRY_RUN" || verdict != "APPROVE" {
		return nil
	}
	return &ProposalSubmit{Tool: tool, RequestID: rand.Text()}
}

func (o *ProposalOutcome) handOff(tool, console string) {
	o.Submit = newProposalSubmit(tool, o.Status, o.Verdict)
	o.Proposal.handOff(tool, console)
}

func (o *CommandProposalOutcome) handOff(tool, console string) {
	o.Submit = newProposalSubmit(tool, o.Status, o.Verdict)
	o.Proposal.handOff(tool, console)
}

func (o *ListMyProposalsOutput) handOff(tool, console string) {
	for i := range o.Proposals {
		o.Proposals[i].handOff(tool, console)
	}
}

func (p *Proposal) handOff(_, console string) {
	if p == nil {
		return
	}
	p.ReviewURL = ""
	if console == "" {
		return
	}
	page := console + "/approvals/"
	if p.Owner != nil && p.Owner.Area != "device-management" {
		page += url.PathEscape(p.Owner.Area) + "/"
	}
	p.ReviewURL = page + url.PathEscape(p.Token)
}

// consoleOrigin is where the console of the instance serving resourceID is: the ingress
// serves this server at <origin>/api/mcp and the console at <origin>. An operator who gave
// the server another address gets no links, because a guess could name someone else's page.
func consoleOrigin(resourceID string) string {
	origin, ok := strings.CutSuffix(resourceID, "/api/mcp")
	u, err := url.Parse(origin)
	if !ok || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" {
		return ""
	}
	return origin
}
