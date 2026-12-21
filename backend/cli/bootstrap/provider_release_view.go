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

// releaseView answers "which revision of the provider release is the latest, and what does it hold"
// exactly as Helm's Storage.Last does (the same List, the same selector, the same decoding, the same
// skipping of a body that does not decode), but decodes each distinct body once per rollout.
//
// checkRelease runs inside every guarded write, and Storage.Last gunzips and unmarshals every
// revision in the history to answer it: most of the provider rollout's CPU. The cluster is still
// listed on every call, so a revision another writer created, rewrote or deleted is seen at once.
// Only the decoding is remembered, and it is keyed by the encoded body itself: a body that differs
// in any byte is a different key and is decoded afresh, so no entry can describe content the
// cluster does not hold. Entries absent from the latest list are dropped, so the memo never holds
// more than the history does.
//
// A rollout and the copies made of it (a rotation's trial, an upgrade's source) share one view, so
// it is safe for concurrent use. A nil view decodes every body, as Helm does.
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
	if err != nil || len(list.Items) == 0 {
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
