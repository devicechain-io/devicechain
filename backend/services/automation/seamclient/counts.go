// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/intent"
)

const countsQuery = `query IntentSeamConfigurationCounts($spec: String!, $intentVersion: Int!, $observationBound: Int!) {
  configurationKeyStateCounts(spec: $spec, intentVersion: $intentVersion, observationBound: $observationBound) {
    rejected code groupToken groupVersion intentVersion
    snapshot {
      observedAt profileUnavailable
      group { ...IntentSeamCountCohort }
      profiles { token counts { ...IntentSeamCountCohort } }
    }
  }
}
fragment IntentSeamCountCohort on ConfigurationKeyStateCohort {
  memberCount quiet
  desiredRecord { inSync drifted keyUndeclared declaredTypeMismatch }
  reported { neverReported confirmed rejected pending unverified }
}`

var countsDocument = Document{Op: OpCounts, Field: "configurationKeyStateCounts", Text: countsQuery}

var _ model.ConfigurationCountObserver = (*Client)(nil)

type cohortWire struct {
	MemberCount   *int32
	Quiet         *int32
	DesiredRecord map[string]*int32
	Reported      map[string]*int32
}

type countSnapshotWire struct {
	ObservedAt         time.Time
	ProfileUnavailable *bool
	Group              *cohortWire
	Profiles           *[]struct {
		Token  string
		Counts *cohortWire
	}
}

type countsWire struct {
	Rejected      *bool
	Code          *string
	GroupToken    string
	GroupVersion  int64
	IntentVersion int32
	Snapshot      *countSnapshotWire
}

func (c *Client) ConfigurationCounts(ctx context.Context, doc string, version int32, bound int) (*model.ConfigurationCountObservation, error) {
	spec, err := intent.Parse([]byte(doc))
	if err != nil {
		return nil, err
	}
	if version < 1 || bound < 1 || bound > intent.MaxCompatibleDevicesPerIntent {
		return nil, errors.New("configuration counts need a published version and a valid observation bound")
	}
	var wire countsWire
	var observation *model.ConfigurationCountObservation
	vars := map[string]any{"spec": doc, "intentVersion": version, "observationBound": bound}
	err = c.query(ctx, countsDocument, vars, &wire, func(present bool) (bool, error) {
		if !present || wire.Rejected == nil || wire.GroupToken != spec.Target.GroupToken ||
			wire.GroupVersion != spec.Target.GroupVersion || wire.IntentVersion != version {
			return false, malformed(countsDocument, "missing answer or wrong scope")
		}
		if *wire.Rejected {
			if wire.Snapshot != nil || wire.Code == nil || !validCode(*wire.Code) {
				return false, malformed(countsDocument, "invalid target refusal")
			}
			return true, nil
		}
		observation = readCountObservation(wire.Snapshot)
		if wire.Code != nil || !observation.Valid(bound) {
			return false, malformed(countsDocument, "invalid count snapshot")
		}
		return false, nil
	})
	if errors.Is(err, errMalformed) {
		return nil, fmt.Errorf("%w: %w", model.ErrConfigurationCountMalformed, err)
	}
	if err != nil {
		return nil, err
	}
	if *wire.Rejected {
		return nil, model.ErrConfigurationCountRefused
	}
	return observation, nil
}

func readCountObservation(w *countSnapshotWire) *model.ConfigurationCountObservation {
	if w == nil || w.ProfileUnavailable == nil || w.Profiles == nil || len(*w.Profiles) > 128 {
		return nil
	}
	group, ok := readCohort(w.Group)
	if !ok {
		return nil
	}
	out := &model.ConfigurationCountObservation{ObservedAt: w.ObservedAt, Group: group, ProfileUnavailable: *w.ProfileUnavailable}
	if out.ProfileUnavailable {
		if len(*w.Profiles) != 0 {
			return nil
		}
		return out
	}
	out.Profiles = make(map[string]model.ConfigurationCohort, len(*w.Profiles))
	for _, profile := range *w.Profiles {
		cohort, ok := readCohort(profile.Counts)
		if _, duplicate := out.Profiles[profile.Token]; duplicate || !ok {
			return nil
		}
		out.Profiles[profile.Token] = cohort
	}
	return out
}

func readCohort(w *cohortWire) (model.ConfigurationCohort, bool) {
	if w == nil || w.MemberCount == nil || w.Quiet == nil {
		return model.ConfigurationCohort{}, false
	}
	d := w.DesiredRecord
	r := w.Reported
	if d["inSync"] == nil || d["drifted"] == nil || d["keyUndeclared"] == nil || d["declaredTypeMismatch"] == nil ||
		r["neverReported"] == nil || r["confirmed"] == nil || r["rejected"] == nil || r["pending"] == nil || r["unverified"] == nil {
		return model.ConfigurationCohort{}, false
	}
	return model.ConfigurationCohort{
		MemberCount: *w.MemberCount,
		Quiet:       *w.Quiet,
		DesiredRecord: model.DesiredConfigurationCounts{
			InSync: *d["inSync"], Drifted: *d["drifted"], KeyUndeclared: *d["keyUndeclared"], DeclaredTypeMismatch: *d["declaredTypeMismatch"],
		},
		Reported: model.ReportedConfigurationCounts{
			NeverReported: *r["neverReported"], Confirmed: *r["confirmed"], Rejected: *r["rejected"], Pending: *r["pending"], Unverified: *r["unverified"],
		},
	}, true
}
