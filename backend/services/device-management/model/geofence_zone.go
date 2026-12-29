// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ConfigureZones3D is independent of the earlier box and altitude preview.
// Enable only once all readers, writers and recovery tools understand zones.
func (api *Api) ConfigureZones3D(getenv func(string) string) error {
	var err error
	api.Zones3D, err = fleetPreviewEnabled(getenv, "DC_ZONES_3D_PREVIEW")
	return err
}

type ZoneConfirmation struct {
	FenceToken, GeometryDigest string
	FrameToken, FrameId        string
	FrameRevision              int32
	FenceSetVersion            int32
}

type zoneConfirmationKey struct{}

// WithZoneConfirmation carries only this mutation's evidence. The caller's
// identity and permissions come separately from the authenticated session.
func WithZoneConfirmation(ctx context.Context, a *ZoneConfirmation) context.Context {
	return context.WithValue(ctx, zoneConfirmationKey{}, a)
}

// canonicalizeZone prepares a document against the tenant frame held by the caller.
func canonicalizeZone(raw string, current *LocalFrame) (string, int, error) {
	if len(raw) > maxGeoFenceRequestBytes || current == nil {
		return "", 0, errors.New("a bounded zone document and its current frame are required")
	}
	frozen := current.frozenPlacement()
	return canonicalZone(raw, &frozen)
}

// canonicalZone keeps the document's own frozen placement when current is nil.
func canonicalZone(raw string, current *geo.BoxFrameDocument) (string, int, error) {
	doc, err := geo.DecodeZone([]byte(raw), current)
	if err != nil {
		return "", 0, err
	}

	// Project the base or centreline. Never trust an author's map coordinates.
	line := make([][2]geo.Decimal, 0, doc.Positions())
	for _, p := range doc.Zone.Points {
		point := geo.Local{X: float64(*p[0]), Y: float64(*p[1])}
		if doc.Kind == geo.KindCorridor3D {
			point.Z = float64(*p[2])
		}
		lat, lon, _ := doc.Frame.ToGeodetic(point)
		line = append(line, [2]geo.Decimal{geo.Decimal(math.Round(lon*1e9) / 1e9), geo.Decimal(math.Round(lat*1e9) / 1e9)})
	}
	outline := map[string]any{"type": "LineString", "coordinates": line}
	if doc.Kind == geo.KindPrism3D {
		line = append(line, line[0])
		outline = map[string]any{"type": "Polygon", "coordinates": [][][2]geo.Decimal{line}}
	}
	doc.Geometry, err = json.Marshal(outline)
	if err != nil {
		return "", 0, err
	}
	canonical, err := json.Marshal(doc)
	if err != nil {
		return "", 0, err
	}
	return boundedGeoFenceGeometry(canonical, doc.Positions())
}

// A zone can only be canonicalized inside the transaction, under its frame lock.
type fenceWrite struct {
	geometry  string
	positions int
	zone      bool
	approval  *ZoneConfirmation
	person    actiongate.Approver
}

func zoneKind(kind string) bool {
	return kind == GeoFenceKindPrism3D || kind == GeoFenceKindCorridor3D
}

func (api *Api) prepareFence(ctx context.Context, raw string) (fenceWrite, error) {
	var w fenceWrite
	var header struct{ Kind string }
	if len(raw) <= maxGeoFenceRequestBytes && json.Unmarshal([]byte(raw), &header) == nil && zoneKind(header.Kind) {
		w.geometry, w.zone = raw, true
		return w, nil
	}
	placed, err := api.placeGeoFenceBox(ctx, raw)
	if err != nil {
		return w, err
	}
	w.geometry, w.positions, err = validateGeoFenceGeometry(placed)
	if err == nil {
		err = api.admitGeoFenceKind(w.geometry)
	}
	return w, err
}

// Check the locked old row too. Neither a label edit nor a conversion back
// to a polygon can bypass a zone's gate.
func (w *fenceWrite) confirm(tx *gorm.DB, enabled bool, token string, old *GeoFence) error {
	if !w.zone && (old == nil || !zoneKind(old.Kind())) {
		return nil
	}
	if !enabled {
		return errors.New("prism and corridor writes require the v2.2 zones Preview")
	}
	ctx := tx.Statement.Context
	person, err := policyPerson(ctx)
	if err != nil {
		return err
	}
	tenant, _ := core.TenantFromContext(ctx)
	if person.Sid == "" || tenant == "" || person.Claims.Tenant != tenant || core.IsSystemContext(ctx) {
		return auth.ErrForbidden
	}
	if err := auth.Authorize(ctx, auth.LocationRead); err != nil {
		return err
	}
	a, _ := ctx.Value(zoneConfirmationKey{}).(*ZoneConfirmation)
	if a == nil || a.FenceToken != token {
		return errors.New("confirm the exact fence token")
	}
	if err := checkZoneToken(tx, tenant, token); err != nil {
		return err
	}
	raw, placement, err := w.confirmFrame(tx, a, old)
	if err != nil {
		return err
	}
	doc, count, err := canonicalZone(raw, placement)
	if err != nil {
		return err
	}
	if w.zone || w.geometry == "" {
		w.geometry, w.positions = doc, count
	}
	if a.GeometryDigest != GeoFenceGeometryHash([]byte(w.geometry)) {
		return errors.New("confirm the canonical geometry digest")
	}
	w.approval, w.person = a, person
	return nil
}

// confirmFrame returns the zone document under review and the placement it must use.
// A new zone needs the live frame, locked. A zone already stored keeps the placement
// frozen in it (nil), so moving or deleting its frame blocks no other edit: there is
// then no live row, and the frame id is not compared.
func (w *fenceWrite) confirmFrame(tx *gorm.DB, a *ZoneConfirmation, old *GeoFence) (string, *geo.BoxFrameDocument, error) {
	changed := errors.New("the confirmed frame has changed")
	if !w.zone {
		stored, err := geo.DecodeZone(old.Geometry, nil)
		if err == nil && (stored.Zone.Frame.Token != a.FrameToken || stored.Zone.Frame.Revision != a.FrameRevision) {
			err = changed
		}
		return string(old.Geometry), nil, err
	}
	var frame LocalFrame
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", a.FrameToken).First(&frame).Error; err != nil {
		return "", nil, err
	}
	if fmt.Sprint(frame.ID) != a.FrameId || frame.Revision != a.FrameRevision {
		return "", nil, changed
	}
	placement := frame.frozenPlacement()
	return w.geometry, &placement, nil
}

// A long wait on any write, including archive or mint, can expire the step-up.
// An error here rolls back the entire transaction, including a metadata-only edit.
func (w *fenceWrite) finish(tx *gorm.DB, err error) error {
	if err != nil || w.approval == nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	return actiongate.CheckStepUp(w.person, auth.StepUp{MaxAge: fleetResolveMaxAge}, now)
}
