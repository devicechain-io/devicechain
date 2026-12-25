// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"encoding/json"
	"strings"
)

type releaseSample struct {
	UID, Declared, Status string
	Revision              int
}

// pendingRefusal is what the first rerun of the interrupted command did. From v1.18 dcctl refuses a Helm
// revision an earlier run left pending, on purpose, and prints the step that clears it: the drill has to see
// that refusal, change nothing when it is refused, and follow the printed step.
type pendingRefusal struct {
	Exit  *int
	Named bool
	State releaseSample
}

type interruptedUpgrade struct {
	Target                      string
	Before, Cut, Stepped, After releaseSample
	Refusal                     pendingRefusal
	Killed, StepExit, Retried   *int
	Ready                       bool
}

func checkInterruptedUpgrade(e interruptedUpgrade) string {
	if e.Target == "" || e.Before.UID == "" || e.Before.Declared == "" || e.Before.Declared == e.Target ||
		e.Before.Status != "deployed" || e.Before.Revision <= 0 || e.Cut.UID != e.Before.UID ||
		e.Cut.Declared != e.Target || e.Cut.Status != "pending-upgrade" || e.Cut.Revision <= e.Before.Revision || !count(e.Killed, 137) {
		return "INTERRUPTION_NOT_OBSERVED"
	}
	// The unchanged rerun must be refused, and the refusal must have changed nothing and named the step.
	if e.Refusal.Exit == nil || *e.Refusal.Exit == 0 || !e.Refusal.Named || e.Refusal.State != e.Cut {
		return "PENDING_REFUSAL_NOT_OBSERVED"
	}
	// The printed step clears the stuck record and leaves the last deployed revision in place.
	if !count(e.StepExit, 0) || e.Stepped.UID != e.Before.UID || e.Stepped.Declared != e.Target ||
		e.Stepped.Status != "deployed" || e.Stepped.Revision != e.Before.Revision {
		return "PENDING_RECORD_NOT_CLEARED"
	}
	if !count(e.Retried, 0) || e.After.UID != e.Before.UID || e.After.Declared != e.Target ||
		e.After.Status != "deployed" || e.After.Revision < e.Cut.Revision || !e.Ready {
		return "INTERRUPTED_UPGRADE_NOT_RECOVERED"
	}
	return ""
}

type commandSample struct {
	Token, Status string
	SentTime      json.RawMessage
}

type heldReplay struct {
	LiveBefore, LiveAtRecovery, ExpiredBefore, ExpiredAfter commandSample
	Probe                                                   string
	Received                                                *[]string
	WindowSeconds                                           int
}

func checkHeldReplay(e heldReplay) string {
	live, expired := e.LiveBefore.Token, e.ExpiredBefore.Token
	if live == "" || expired == "" || live == expired || e.Probe == "" || e.Probe == live || e.Probe == expired ||
		e.LiveBefore.Status != "HELD" || e.ExpiredBefore.Status != "HELD" ||
		string(e.LiveBefore.SentTime) != "null" || string(e.ExpiredBefore.SentTime) != "null" {
		return "COMMANDS_NOT_HELD"
	}
	if e.ExpiredAfter.Token != expired || e.ExpiredAfter.Status != "EXPIRED" || string(e.ExpiredAfter.SentTime) != "null" {
		return "COMMAND_EXPIRY_NOT_REPORTED"
	}
	if e.LiveAtRecovery.Token != live || e.LiveAtRecovery.Status != "HELD" || string(e.LiveAtRecovery.SentTime) != "null" {
		return "COMMAND_NOT_HELD_THROUGH_ROLL"
	}
	if e.Received == nil || e.WindowSeconds < 30 {
		return "COMMAND_CAPTURE_INCOMPLETE"
	}
	var delivered, probe int
	for _, token := range *e.Received {
		switch token {
		case live:
			delivered++
		case expired:
			return "EXPIRED_COMMAND_DELIVERED"
		case e.Probe:
			probe++
		default:
			return "COMMAND_CAPTURE_UNEXPECTED_TOKEN"
		}
	}
	if probe != 1 {
		return "COMMAND_CAPTURE_INCOMPLETE"
	}
	if delivered != 1 {
		return "HELD_COMMAND_DELIVERY_COUNT"
	}
	return ""
}

type signedCarry struct {
	BeforeHash, AfterHash, BeforeIssuer, AfterIssuer string
	BeforeVerify, AfterVerify                        *int
}

func checkSignedCarry(e signedCarry) string {
	if len(e.BeforeHash) != 64 || e.BeforeHash != e.AfterHash {
		return "PRE_ROLL_EVIDENCE_BYTES_CHANGED"
	}
	if _, err := hex.DecodeString(e.BeforeHash); err != nil {
		return "PRE_ROLL_EVIDENCE_BYTES_CHANGED"
	}
	if e.BeforeIssuer == "" || e.BeforeIssuer != e.AfterIssuer || !count(e.BeforeVerify, 0) || !count(e.AfterVerify, 0) {
		return "PRE_ROLL_EVIDENCE_UNVERIFIED"
	}
	return ""
}

type automationDeployment struct {
	UID, Image string
	Enabled    bool
	Ready      []automationPod
}

type automationPod struct {
	Image, ImageID string
}

func readyImage(d automationDeployment, tag string) string {
	for _, p := range d.Ready {
		if strings.HasSuffix(p.Image, ":"+tag) && p.ImageID != "" {
			return p.ImageID
		}
	}
	return ""
}

type automationEndpoint struct {
	Login, DBLogin   bool
	Token, Lifecycle string
	Version          int
}

type automationCarry struct {
	Token, Baseline, Target string
	Before, After           automationEndpoint
	Deployments             []automationDeployment
}

func checkAutomationCarry(e automationCarry) string {
	if e.Baseline == "" || e.Target == "" || e.Baseline == e.Target || len(e.Deployments) < 3 {
		return "AUTOMATION_ROLL_NOT_OBSERVED"
	}
	first, last := e.Deployments[0], e.Deployments[len(e.Deployments)-1]
	oldID, newID := readyImage(first, e.Baseline), readyImage(last, e.Target)
	if !strings.HasSuffix(first.Image, ":"+e.Baseline) || !strings.HasSuffix(last.Image, ":"+e.Target) ||
		oldID == "" || newID == "" || oldID == newID {
		return "AUTOMATION_ROLL_NOT_OBSERVED"
	}
	// The planned pause stops the area once. It may be down between its last old pod and its first
	// new one, and at no other time, and both releases never serve together.
	stopped, moved := false, false
	for _, d := range e.Deployments {
		if !d.Enabled || d.UID == "" || d.UID != first.UID || (d.Image != first.Image && d.Image != last.Image) {
			return "AUTOMATION_NOT_CONTINUOUSLY_READY"
		}
		before, after := readyImage(d, e.Baseline) != "", readyImage(d, e.Target) != ""
		if (before && (after || stopped)) || (!before && !after && moved) {
			return "AUTOMATION_NOT_CONTINUOUSLY_READY"
		}
		stopped, moved = stopped || !before, moved || after
	}
	if !e.Before.Login || !e.Before.DBLogin || !e.After.Login || !e.After.DBLogin {
		return "AUTOMATION_LOGIN_LOST"
	}
	if e.Token == "" || e.Before.Token != e.Token || e.Before.Lifecycle != "SHADOW" || e.Before.Version != 1 || e.Before != e.After {
		return "AUTOMATION_INTENT_NOT_CARRIED"
	}
	return ""
}
