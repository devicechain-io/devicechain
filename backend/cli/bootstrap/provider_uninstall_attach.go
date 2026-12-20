// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

func (r *providerRollout) retained() bool {
	return r.fence.lifecycle.state.Origin != ""
}

func (img providerImages) browser() string {
	if img.session == 0 {
		return "fleet-browser"
	}
	return fmt.Sprintf("fleet-browser-%d", img.session)
}

// Earlier generations stay in the receipt even though the new console
// never accepts their cookies or login callbacks.
func (s providerReceipt) outputs() []string {
	names := slices.Clone(providerOutputs)
	for key := range s.Objects {
		if sessionBrowserKey(key) {
			names = append(names, strings.TrimPrefix(key, "Secret/"))
		}
	}
	if s.Session > 0 {
		current := (providerImages{session: s.Session}).browser()
		if !slices.Contains(names, current) {
			names = append(names, current)
		}
	}
	slices.Sort(names)
	return names
}

// sessionBrowserKey matches only a reattachment's browser Secret,
// fleet-browser-<revision>. A rotation generation of fleet-browser carries a
// 24-character hash instead and belongs to the rotation's own request.
func sessionBrowserKey(key string) bool {
	n, ok := strings.CutPrefix(key, "Secret/fleet-browser-")
	if !ok || n == "" || len(n) > 9 || n[0] == '0' {
		return false
	}
	for _, c := range n {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (r *providerRollout) checkSessionKey(ctx context.Context, s providerSecrets) error {
	if r.img.session == 0 {
		return nil
	}
	name := r.img.browser()
	key, err := s.derived(name, "cookie-key")
	if err != nil {
		return err
	}
	if r.phase == providerObserverPhase && !r.uninstalling() && r.fence.lifecycle.state.Objects["Secret/"+name] == "" {
		s.requireAll = false
	}
	_, err = s.ensure(ctx, name, map[string][]byte{"cookie-key": key})
	return err
}

func (r *providerRollout) checkRetained(ctx context.Context) error {
	s := r.fence.lifecycle.state
	if r.o.ReplacePendingTrust || r.o.TemporaryFile != "" || s.Session < 0 || s.Session == 0 && s.BackupPair == "" {
		return errReceipt
	}
	if err := r.checkRelease(ctx); err != nil {
		return err
	}
	if err := providerGone(ctx, r.c.typed, r.p.Namespace); err != nil {
		return err
	}
	if s.Session > 0 && s.Objects["PersistentVolumeClaim/"+brokerClaim] == "" {
		return errReceipt
	}
	return r.verify(ctx, false)
}

// No bootstrap, replacement of trust or migration on this path. A restored
// pair needs its first trust bundle. A retained claim needs a fresh key.
func (r *providerRollout) attach(ctx context.Context) error {
	if err := r.checkRetained(ctx); err != nil {
		return err
	}
	if err := r.boundary(ctx, 0); err != nil {
		return err
	}
	if err := r.start(ctx); err != nil {
		return err
	}
	run, _, _, err := r.custody(ctx)
	if err != nil {
		return err
	}
	run.s.inspect = false
	if r.img.session > 0 {
		return r.checkSessionKey(ctx, run.s)
	}
	run.s.requireAll = false
	_, err = run.s.ensure(ctx, consoleTrust, r.trust)
	return err
}
