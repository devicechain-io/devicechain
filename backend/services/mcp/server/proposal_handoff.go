// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/rand"
	"encoding/json"
	"net/url"
	"strings"
)

// What a proposal tool's answer adds so that a person can take the next step: after a dry run,
// the one request that would store what was checked; after that, the console page where people
// decide. Neither decides anything. No answer here can approve, reject or execute.

// submitNotice tells a model the same next step the review card offers a person.
const submitNotice = "A dry run that passes returns `submit`: to store what was checked, call submit.tool with exactly the JSON object in submit.untrusted.arguments.value. Sent again, by you or by a person pressing Submit in the card, that object still stores one proposal; the offer of another dry run stores another, and each needs its own approval. Its expectedDigest makes the platform refuse, and store nothing, when the change is no longer the one that was checked: then run the dry run again. `reviewUrl`, when present, is the console page where people decide; give it to the person."

// ProposalSubmit is the request that stores a dry-run proposal, complete: a card shows it and
// sends it, so what a person sees is what is sent. It is written from the platform's checked
// form, never from the call that asked for the check.
type ProposalSubmit struct {
	Tool      string           `json:"tool" prov:"platform"`
	Untrusted *SubmitUntrusted `json:"untrusted"`
}
type SubmitUntrusted struct {
	Arguments *Marked `json:"arguments" prov:"agent" jsonschema:"a JSON object: the arguments to call the tool with, unchanged"`
}

// newProposalSubmit completes arguments with the digest that binds them to the check and with
// a new key, so that sending one offer twice stores one proposal.
func newProposalSubmit(tool, digest string, rationale *string, arguments map[string]any) *ProposalSubmit {
	arguments["requestId"], arguments["expectedDigest"], arguments["dryRun"] = rand.Text(), digest, false
	if rationale != nil {
		arguments["rationale"] = *rationale
	}
	raw, err := json.Marshal(arguments)
	if err != nil {
		return nil
	}
	return &ProposalSubmit{Tool: tool, Untrusted: &SubmitUntrusted{Arguments: &Marked{Value: string(raw), Source: SourceAgent}}}
}

// passedDryRun reports whether an answer may offer a submission.
func passedDryRun(status, verdict, digest string) bool {
	return status == "DRY_RUN" && verdict == "APPROVE" && digest != ""
}

func (o *ProposalOutcome) submission(in ProposeAlarmActionInput) *ProposalSubmit {
	if !passedDryRun(o.Status, o.Verdict, o.Digest) || len(o.Preview) == 0 || len(o.Preview) != o.TargetCount {
		return nil
	}
	tokens := make([]string, 0, len(o.Preview))
	for _, alarm := range o.Preview {
		tokens = append(tokens, alarm.AlarmToken)
	}
	return newProposalSubmit("propose_alarm_action", o.Digest, in.Rationale, map[string]any{"action": in.Action, "alarmTokens": tokens})
}

// The cutoff is sent as the platform fixed it: the digest covers it, and a default would move.
func (p *commandPreviewResponse) submission(o CommandProposalOutcome, in ProposeCommandInput) *ProposalSubmit {
	if p == nil || !passedDryRun(o.Status, o.Verdict, o.Digest) || p.PayloadPresent != (p.Payload != nil) {
		return nil
	}
	arguments := map[string]any{"deviceToken": p.DeviceToken, "name": p.Command, "expiresAt": p.Cutoff}
	if p.Payload != nil {
		arguments["payload"] = *p.Payload
	}
	return newProposalSubmit("propose_command", o.Digest, in.Rationale, arguments)
}

// The plan answers no change and no devices, so the offer repeats the call. The digest covers all of
// it: arguments that do not produce this very plan are refused. A caller without device:read is told
// no digest, and is offered nothing.
func (o *BulkChangeProposalOutcome) submission(in ProposeBulkChangeInput) *ProposalSubmit {
	if !passedDryRun(o.Status, o.Verdict, o.Digest) || o.Plan == nil || o.Plan.RefusedCount != 0 || o.Plan.AdmittedCount != o.TargetCount {
		return nil
	}
	return repeatedCall("propose_bulk_change", o.Digest, in.Rationale, in)
}

// The preview answers counts, so the offer repeats the call, bound the same way.
func (o *IntentProposalOutcome) submission(in ProposeIntentInput) *ProposalSubmit {
	if !passedDryRun(o.Status, o.Verdict, o.Digest) || o.Preview == nil {
		return nil
	}
	return repeatedCall("propose_intent", o.Digest, in.Rationale, in)
}

// repeatedCall offers the arguments of in itself.
func repeatedCall(tool, digest string, rationale *string, in any) *ProposalSubmit {
	raw, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var arguments map[string]any
	if json.Unmarshal(raw, &arguments) != nil {
		return nil
	}
	return newProposalSubmit(tool, digest, rationale, arguments)
}

// olderProposalService explains the one refusal a caller cannot understand: a service from
// before the digest check does not know the field and refuses the request that carries it.
func olderProposalService(err error) error {
	if refusesField(err, `Field "expectedDigest" is not defined`) {
		return invalidProposalInput("the platform is being upgraded and cannot check this submission yet; nothing was stored. Try again later")
	}
	return err
}

// proposalHandOff is an output that names proposals. registerAction calls it on every answer,
// and it sets the link whatever the area returned in its place.
type proposalHandOff interface{ handOff(console string) }

func (o *ProposalOutcome) handOff(console string) { o.Proposal.handOff(console) }

func (o *CommandProposalOutcome) handOff(console string) { o.Proposal.handOff(console) }

func (o *BulkChangeProposalOutcome) handOff(console string) { o.Proposal.handOff(console) }

func (o *IntentProposalOutcome) handOff(console string) { o.Proposal.handOff(console) }

func (o *ListMyProposalsOutput) handOff(console string) {
	for i := range o.Proposals {
		o.Proposals[i].handOff(console)
	}
}

func (p *Proposal) handOff(console string) {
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
