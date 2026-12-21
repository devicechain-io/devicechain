// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"sync"

	"helm.sh/helm/v3/pkg/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kblabels "k8s.io/apimachinery/pkg/labels"
)

// releaseView picks the latest revision of the provider release the way Helm's Storage.Last does
// (the same List, the same selector, the same decoding, the same skipping of a body that does not
// decode, the highest decoded version), but decodes each distinct body once per rollout. Parity with
// Helm is claimed for that revision selection and for the six fields checkRelease compares (version,
// status, description, notes, manifest, config), not for the whole release: Helm also copies the
// Secret's labels onto the release, and nothing here reads them.
//
// checkRelease runs inside every guarded write, and Storage.Last gunzips and unmarshals every
// revision in the history to answer it: the largest single cost of a provider rollout. The cluster
// is still listed on every call, so the guarantee is the one the Helm read gave, no more and no
// less: the answer is fresh as of that LIST snapshot of the decodable, selector-matching release
// Secrets. A revision another writer created, rewrote or deleted before the LIST is seen; one
// written after it is not, exactly as before.
//
// Only the decoding is remembered, and it is keyed by the encoded body itself: a body that differs
// in any byte (a different gzip or base64 encoding of the same release included) is a different key
// and is decoded afresh, so no entry can describe content the cluster does not hold. Entries absent
// from the latest LIST are dropped, and an empty LIST clears the memo, so it never holds more than
// the history does. That also means its memory grows with the retained history and the size of each
// decoded revision: dcctl sets no history cap on the provider release, so a long-lived installation
// holds one decoded release per retained revision while a rollout runs.
//
// One view belongs to one rollout. Rotation's shallow copies of a rollout share it, so it is safe for
// concurrent use; an upgrade's source is constructed as a rollout of its own and has its own view.
// A nil view decodes every body, as Helm does.
//
// A decoded release is shared between calls and must never be handed to code that mutates it; only
// checkRelease reads it, and only to compare.
type releaseView struct {
	mu      sync.Mutex
	decoded map[string]*release.Release
}

// The selector Helm's Storage.History queries with.
var releaseHistorySelector = kblabels.Set{"name": FleetManagerReleaseName, "owner": "helm"}.AsSelector().String()

func (v *releaseView) last(ctx context.Context, api *revisionSecrets) (*release.Release, error) {
	if v == nil {
		v = &releaseView{}
	} else {
		v.mu.Lock()
		defer v.mu.Unlock()
	}
	list, err := api.List(ctx, metav1.ListOptions{LabelSelector: releaseHistorySelector})
	if err != nil {
		return nil, errRevision
	}
	if len(list.Items) == 0 {
		v.decoded = nil
		return nil, errRevision
	}
	next := make(map[string]*release.Release, len(list.Items))
	var latest *release.Release
	tied := false
	for _, item := range list.Items {
		raw := string(item.Data["release"])
		rel, ok := next[raw]
		if !ok {
			if rel, ok = v.decoded[raw]; !ok {
				if rel, err = decodeHelmRelease(raw); err != nil {
					// Helm's Query skips a body it cannot decode.
					continue
				}
			}
			next[raw] = rel
		}
		switch {
		case latest == nil || rel.Version > latest.Version:
			latest, tied = rel, false
		case rel.Version == latest.Version:
			// Helm's sort leaves the winner of a tie unspecified. Refuse to pick one.
			tied = true
		}
	}
	v.decoded = next
	if latest == nil || tied {
		return nil, errRevision
	}
	return latest, nil
}

// decodeHelmRelease is Helm's own driver decoding (helm.sh/helm/v3/pkg/storage/driver.decodeRelease,
// unexported there): base64, then gunzip when the gzip magic header is present, then JSON.
func decodeHelmRelease(data string) (*release.Release, error) {
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, err
	}
	if len(b) > 3 && bytes.Equal(b[0:3], []byte{0x1f, 0x8b, 0x08}) {
		r, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		if b, err = io.ReadAll(r); err != nil {
			return nil, err
		}
	}
	var rel release.Release
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, err
	}
	return &rel, nil
}
