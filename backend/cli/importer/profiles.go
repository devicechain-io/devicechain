// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dcctl/product"
	"github.com/google/uuid"
)

var (
	changedApproval = errors.New("destination approval changed")
	uncertainModel  = errors.New("cannot verify model ownership or approved fields")
	invalidModel    = errors.New("declare reviewed metrics for each mapped profile")
)

type declarationMetric struct {
	Key, DataType, Unit string
}

// A run ID is durable before dispatch and echoed by every created object.
// This distinguishes our unanswered operation from even an equal foreign draft.
type Journal struct {
	Approval, Run string
	Steps         []Receipt
	Devices       []DeviceReceipt `json:",omitempty"`
	Entities      []string        `json:",omitempty"`
	Attributes    []string        `json:",omitempty"`
	Relations     []string        `json:",omitempty"`
}

// ValidRun distinguishes a persisted run from a bare approval or lost intent.
func (j Journal) ValidRun() bool {
	return uuid.Validate(j.Run) == nil && (len(j.Steps) > 0 || len(j.Entities) > 0)
}

type Receipt struct {
	Fingerprint string
	product.ModelStamp
	Version     int
	PublishedAt string
}

type model struct {
	bundle  product.Bundle
	live    *product.Live
	plan    *product.Plan
	client  product.Client
	ep      product.Endpoints
	options product.Options
	journal *Journal
}

func validStamp(stamp product.ModelStamp) bool {
	_, idErr := deviceidentity.ParseID(stamp.ID)
	_, createdErr := time.Parse(time.RFC3339Nano, stamp.CreatedAt)
	_, updatedErr := time.Parse(time.RFC3339Nano, stamp.UpdatedAt)
	return idErr == nil && createdErr == nil && updatedErr == nil
}

func runMetadata(run string) product.Doc {
	return product.Doc(`{"importRun":"` + run + `"}`)
}

func (m manifest) model(items []Item, run string) (product.Bundle, error) {
	b := product.Bundle{Product: product.Product{APIVersion: product.APIVersion, Kind: "Product"}}
	md := runMetadata(run)
	mapped := 0
	for _, item := range items {
		if (item.Kind == "ASSET_PROFILE" || item.Kind == "CUSTOMER") && m.Mapping[item.ID] != "" {
			mapped++
		}
		if item.Kind != "DEVICE_PROFILE" {
			continue
		}
		entity := obj(item.Doc["entity"])
		name, _ := entity["name"].(string)
		desc, _ := entity["description"].(string)
		p := product.Profile{Kind: string(product.KindProfile), Token: m.token(item), Name: name, Description: desc, Metadata: md}
		if m.Metrics[item.ID] == nil || strings.TrimSpace(name) == "" || len([]rune(name)) > 128 || len([]rune(desc)) > 1024 {
			return b, invalidModel
		}
		for _, metric := range m.Metrics[item.ID] {
			if !slices.Contains([]string{"DOUBLE", "INT", "BOOLEAN", "STRING"}, metric.DataType) ||
				strings.TrimSpace(metric.Key) == "" || len([]rune(metric.Key)) > 128 {
				return b, invalidModel
			}
			token := fmt.Sprintf("vc-%x", sha256.Sum256([]byte(p.Token+"/"+metric.Key)))
			p.Metrics = append(p.Metrics, product.Metric{Token: token, Key: metric.Key, DataType: metric.DataType, Unit: metric.Unit, Metadata: md})
		}
		b.Profiles = append(b.Profiles, p)
		b.DeviceTypes = append(b.DeviceTypes, product.DeviceType{Kind: string(product.KindDeviceType), Token: m.Mapping[item.ID], Name: name, Profile: p.Token, Metadata: md})
	}
	if len(b.Profiles) == 0 || len(b.Profiles) != len(m.Metrics) || len(m.Mapping) != len(b.Profiles)+mapped ||
		b.Normalize() != nil || b.Validate() != nil || len(b.Scan()) != 0 {
		return b, invalidModel
	}
	return b, nil
}

func (m *model) load(ctx context.Context) error {
	var err error
	m.live, err = product.LoadImportModel(ctx, m.client, m.ep)
	if err != nil || m.live.IncompleteModel || m.live.OutcomeUnserved {
		return destinationError(err, refusedCheck)
	}
	// Generate operations against an empty model only. A live plan is a read-only
	// comparison below and can never execute an update, move, delete or republish.
	m.plan = product.BuildPlan(&m.bundle, &product.Live{}, m.client, m.ep, m.options)
	if len(m.plan.Blockers) > 0 {
		return invalidModel
	}
	return m.verify()
}

func sameChange(a, b product.Change) bool {
	return a.Kind == b.Kind && a.Action == b.Action && a.Parent == b.Parent && a.Token == b.Token
}

// The tenant must match exactly the prefix backed by this journal, including
// the one possible in-flight effect. Missing evidence never means "retry".
func (m *model) verify() error {
	steps := m.journal.Steps
	rest := product.BuildPlan(&m.bundle, m.live, nil, m.ep, m.options)
	if len(steps) > len(m.plan.Changes) || len(rest.Blockers) > 0 || m.live.IncompleteModel ||
		!slices.EqualFunc(rest.Changes, m.plan.Changes[len(steps):], sameChange) {
		return uncertainModel
	}
	published := map[string]bool{}
	for _, c := range m.plan.Changes[:len(steps)] {
		if c.Action == product.ActionPublish {
			published[c.Token] = true
		}
	}
	for _, p := range m.bundle.Profiles {
		live := m.live.Profiles[p.Token]
		if live == nil {
			continue
		}
		if live.ImportExtras || len(live.Outcome) != 0 || len(live.Rules) != 0 || live.Location != nil {
			return uncertainModel
		}
		if published[p.Token] {
			if _, err := time.Parse(time.RFC3339Nano, live.PublishedAt); err != nil ||
				live.Version != 1 || live.Label != m.options.Label || !live.MatchesPublication(p) {
				return uncertainModel
			}
		} else if live.Published != nil {
			return uncertainModel
		}
	}
	for i, r := range steps {
		c := m.plan.Changes[i]
		stamp := m.live.Stamps[c.Kind][c.Token]
		if !validStamp(stamp) {
			return uncertainModel
		}
		got := Receipt{Fingerprint: m.journal.fingerprint(c), ModelStamp: stamp}
		if c.Action == product.ActionPublish {
			p := m.live.Profiles[c.Token]
			got.Version, got.PublishedAt = p.Version, p.PublishedAt
		} else if c.Kind == product.KindProfile && published[c.Token] {
			// Publication advances the profile's stamp. Its own receipt pins that revision.
			got.UpdatedAt = r.UpdatedAt
		}
		if i == len(steps)-1 && r == (Receipt{Fingerprint: got.Fingerprint}) {
			steps[i] = got
		} else if r != got {
			return uncertainModel
		}
	}
	return nil
}

func (j *Journal) fingerprint(fields any) string {
	raw, _ := json.Marshal([]any{j.Approval, j.Run, fields})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (m *model) create(ctx context.Context, save func(Journal) error, recheck func() error) error {
	j := m.journal
	if len(j.Steps) > 0 && save(*j) != nil {
		return uncertainModel
	}
	for i := len(j.Steps); i < len(m.plan.Changes); i++ {
		c := m.plan.Changes[i]
		if c.Action != product.ActionCreate && c.Action != product.ActionPublish {
			return uncertainModel
		}
		if err := recheck(); err != nil {
			return err
		}
		// Other profiles and metrics may have been created since the last draft read.
		if c.Action == product.ActionPublish {
			if m.live.RefreshModel(ctx, m.client, m.ep, c) != nil || m.verify() != nil {
				return uncertainModel
			}
		}
		j.Steps = append(j.Steps, Receipt{Fingerprint: m.journal.fingerprint(c)})
		if save(*j) != nil {
			return uncertainModel
		}
		// A missing response is ambiguous. Only the same exact readback that
		// confirms success can settle it, even after a process restart.
		err := m.plan.RunStep(ctx, i)
		if m.live.RefreshModel(ctx, m.client, m.ep, c) != nil || m.verify() != nil {
			return destinationError(err, uncertainModel)
		}
		if save(*j) != nil {
			return uncertainModel
		}
	}
	return nil
}
