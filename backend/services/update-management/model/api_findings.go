// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Finding struct {
	Advisory, Package, Affected, Severity, Match string
	Fix                                          *string
}

type Findings struct {
	SBOMFindingPage
	Status, Source, LastRejection string
	FeedTime                      *time.Time
	Current                       SBOMRevision
	History                       []string
	MoreHistory                   bool
}

// Both canonical inputs retain the subpath. Only qualifiers may differ.
func withoutQualifiers(url string) string {
	path, fragment, _ := strings.Cut(url, "#")
	base, _, _ := strings.Cut(path, "?")
	return base + "#" + fragment
}

// The parser gives aliases one primary ID. Keep one witness per advisory,
// preferring exact evidence. Index each component twice to avoid a Cartesian
// product when every package has the same version and different qualifiers.
func comparePackages(parts []string, pairs []SBOMAdvisoryPair) ([]Finding, int32) {
	exact, possible := map[string]bool{}, map[string]string{}
	for _, url := range parts {
		exact[url] = true
		possible[withoutQualifiers(url)] = url
	}
	seen := make(map[string]Finding)
	for _, a := range pairs {
		pkg, ok := possible[withoutQualifiers(a.PackageURL)]
		if !ok || seen[a.AdvisoryID].Match == "EXACT" {
			continue
		}
		match := "POSSIBLE"
		if exact[a.PackageURL] {
			pkg, match = a.PackageURL, "EXACT"
		}
		seen[a.AdvisoryID] = Finding{a.AdvisoryID, pkg, a.PackageURL, a.Severity, match, a.Fix}
	}
	var confirmed int32
	items := make([]Finding, 0, len(seen))
	for _, f := range seen {
		if f.Match == "EXACT" {
			confirmed++
		}
		items = append(items, f)
	}
	slices.SortFunc(items, func(a, b Finding) int { return strings.Compare(a.Advisory, b.Advisory) })
	return items, confirmed
}

// feedTx fences tenant purge. Lock the parts pointer before the feed switch,
// through publication, so another pod can only reuse a complete comparison.
// An absent head needs no lock: there is no result to publish in that case.
func (api *Api) ArtifactFindings(ctx context.Context, token string, number int32, expected string) (*Findings, error) {
	out := &Findings{}
	err := api.feedTx(ctx, SBOMRead, func(tx *gorm.DB, _ time.Time) error {
		var a Artifact
		if err := tx.Select("id").Where("token = ?", token).First(&a).Error; err != nil {
			return err
		}
		var parts SBOMHead
		var feed SBOMFeedHead
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
			Where("artifact_id = ?", a.ID).Limit(1).Find(&parts).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Limit(1).Find(&feed).Error; err != nil {
			return err
		}
		out.Snapshot = fmt.Sprintf("%s:%d", parts.Revision, feed.Generation)
		if (number > 1 || expected != "") && expected != out.Snapshot {
			return refuse("SBOM_INPUT_CHANGED", "Parts list or advisory snapshot changed. Start again on page one.")
		}
		var last SBOMImportAttempt
		if err := tx.Where("kind = ? AND rejection_code <> ''", "feed").Order("finished_at DESC, request_id").Limit(1).Find(&last).Error; err != nil {
			return err
		}
		out.LastRejection = last.RejectionCode
		if feed.Generation != 0 {
			var g SBOMFeedGeneration
			if err := tx.Where("generation = ?", feed.Generation).First(&g).Error; err != nil {
				return err
			}
			out.Source, out.FeedTime = g.Source, &feed.ActivatedAt
		}
		if parts.Revision == "" {
			out.Status = "MISSING_PARTS"
			return nil
		}
		if err := tx.Where("revision = ? AND artifact_id = ?", parts.Revision, a.ID).First(&out.Current).Error; err != nil {
			return err
		}
		pag := rdb.Pagination{PageNumber: number}
		history := tx.Model(&SBOMRevision{}).Where("artifact_id = ?", a.ID).Order("uploaded_at DESC, revision")
		if err := rdb.Paginate(pag)(history).Limit(int(pag.EffectivePageSize())+1).Pluck("revision", &out.History).Error; err != nil {
			return err
		}
		if len(out.History) > rdb.DefaultPageSize {
			out.History = out.History[:rdb.DefaultPageSize]
			out.MoreHistory = true
		}
		if feed.Generation == 0 {
			var busy SBOMImportAttempt
			if err := tx.Where("kind = ? AND lease_until IS NOT NULL", "feed").Limit(1).Find(&busy).Error; err != nil {
				return err
			}
			out.Status = "MISSING_FEED"
			if busy.RequestID != "" {
				out.Status = "PENDING"
			}
			return nil
		}
		out.ArtifactID = a.ID
		if err := out.loadPage(tx, max(1, number), feed.Generation); err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, api.now)
		if err != nil {
			return err
		}
		out.Status = "COMPLETE"
		if now.Sub(feed.ActivatedAt) > 7*24*time.Hour {
			out.Status = "STALE"
		}
		return nil
	})
	if rdb.IsLockNotAvailable(err) {
		return &Findings{Status: "PENDING"}, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) && out.Snapshot == "" {
		return nil, nil
	}
	return out, err
}

func (out *Findings) loadPage(tx *gorm.DB, number int32, generation int64) error {
	var pages []SBOMFindingPage
	if err := tx.Where("artifact_id = ? AND snapshot = ? AND number IN ?", out.ArtifactID, out.Snapshot, []int32{1, number}).
		Order("number").Find(&pages).Error; err != nil {
		return err
	}
	if len(pages) == 0 {
		var parts []string
		if err := tx.Model(&SBOMComponent{}).Where("revision = ? AND package_url IS NOT NULL", out.Current.Revision).
			Order("package_url").Pluck("package_url", &parts).Error; err != nil {
			return err
		}
		var pairs []SBOMAdvisoryPair
		if err := tx.Where("generation = ?", generation).Select("package_url, advisory_id, severity, fix").
			Order("package_url, advisory_id").Find(&pairs).Error; err != nil {
			return err
		}
		items, exact := comparePackages(parts, pairs)
		out.Exact, out.Possible = exact, int32(len(items))-exact
		for chunk := range slices.Chunk(items, rdb.DefaultPageSize) {
			page := out.SBOMFindingPage
			page.Number, page.Items = int32(len(pages)+1), chunk
			pages = append(pages, page)
		}
		if len(pages) == 0 {
			out.Number, out.Items = 1, []Finding{}
			pages = append(pages, out.SBOMFindingPage)
		}
		if err := tx.Where("artifact_id = ?", out.ArtifactID).Delete(&SBOMFindingPage{}).Error; err != nil {
			return err
		}
		if err := rdb.CreateChunked(tx, &pages).Error; err != nil {
			return err
		}
	}
	out.Exact, out.Possible = pages[0].Exact, pages[0].Possible
	for _, page := range pages {
		if page.Number == number {
			out.Items = page.Items
			return nil
		}
	}
	if int64(number-1)*rdb.DefaultPageSize < int64(out.Exact+out.Possible) {
		return errors.New("incomplete comparison")
	}
	return nil
}
