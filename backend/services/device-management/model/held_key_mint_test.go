// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A revision is derived from every declared attribute, so a write to one key can send the
// device another key that a profile change has just declared. Each writer below is allowed
// to write its own key. It is refused only when the new document changes what the device
// gets for a held key.
var heldKeyPaths = []string{"set", "delete", "import", "bulk", "restore", "copy"}

func heldKeyImportResult(rows []*FacetValueImportRowResult, err error) error {
	if err != nil || rows[0].Code == nil {
		return err
	}
	if *rows[0].Code == "IMPORT_FAILED" {
		return errControlDeferred
	}
	return &ConfigurationRefusal{Code: *rows[0].Code, Message: *rows[0].Message}
}

func TestHeldKeyImportFailureCountsAsRetry(t *testing.T) {
	row := &FacetValueImportRowResult{}
	row.refuse(errControlDeferred)
	require.ErrorIs(t, heldKeyImportResult([]*FacetValueImportRowResult{row}, nil), errControlDeferred)
}

func TestWriteDoesNotSendAnotherHeldKey(t *testing.T) {
	for _, path := range heldKeyPaths {
		t.Run(path, func(t *testing.T) {
			api, ctx := configTestApi(t)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FacetKey{}, &AgentProposal{}, &FleetOperation{}, &FleetOperationRuntime{},
				&FleetOperationContract{}, &controlProjection{}, &controlOwner{}, &controlRelease{},
				&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
				&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &holdIntent{}))
			exerciseHeldKeyMint(t, api, ctx, "acme", path)
		})
	}
}

// A hold placed after a person's write must also cover a profile change
// that would first deliver that value or remove it from the device.
func TestHeldManualKeySideEffect(t *testing.T) {
	for _, path := range append([]string{"service"}, heldKeyPaths...) {
		for _, variant := range []string{"add", "drop", "add/another person's", "drop/another person's"} {
			change, _, another := strings.Cut(variant, "/")
			t.Run(path+"/"+variant, func(t *testing.T) {
				armed(t)
				api, ctx := configTestApi(t)
				// The held value is the caller's own, or that of a person who has no part
				// in this write or in the hold.
				author := ctx
				if another {
					author = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "zoe"})
				}
				db := api.RDB.DB(core.WithSystemContext(ctx))
				require.NoError(t, db.AutoMigrate(&FacetKey{}, &AgentProposal{}, &FleetOperation{}, &FleetOperationRuntime{}, &FleetOperationContract{},
					&controlProjection{}, &controlOwner{}, &controlRelease{},
					&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
					&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &holdIntent{}))
				base := []ConfigurationKey{{Key: "k", ValueType: "STRING"}}
				if path == "import" {
					base = append(base, ConfigurationKey{Key: "f1", ValueType: "STRING"})
				}
				before, after := base, append(slices.Clone(base), ConfigurationKey{Key: "held", ValueType: "STRING"})
				if change == "drop" {
					before, after = after, before
				}
				declare := func(keys []ConfigurationKey) {
					t.Helper()
					_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", keys)
					require.NoError(t, err)
					_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
					require.NoError(t, err)
				}
				// Seed a restore target. Copy uses the same values on a second device.
				dev := seedConfiguredDevice(t, api, ctx, after)
				setShared(t, api, author, "dev", "held", AttributeValueString, "manual")
				if path == "import" {
					_, err := api.SetFacetKey(ctx, &FacetKeySetRequest{MemberType: "device", Key: "f1", ValueType: "STRING"})
					require.NoError(t, err)
					setShared(t, api, ctx, "dev", "f1", AttributeValueString, "old")
				}
				setShared(t, api, ctx, "dev", "k", AttributeValueString, "target")
				target := countRevisions(t, api, ctx)
				if path == "copy" {
					_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "src", DeviceTypeToken: "sensor"})
					require.NoError(t, err)
					setShared(t, api, author, "src", "held", AttributeValueString, "manual")
					setShared(t, api, ctx, "src", "k", AttributeValueString, "target")
					target = desiredOf(t, api, ctx, "src").Revision
				}
				declare(before)
				setShared(t, api, ctx, "dev", "k", AttributeValueString, "current")
				latest := readConfig(t, api, ctx).Desired
				require.Equal(t, change == "drop", strings.Contains(latest.Document, `"held"`))
				activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
				installHoldFake(api)
				forceClaimsWriter(t, "acme")
				request := deviceHold(dev.Token)
				request.Points = []control.Point{{Kind: control.PointKey, Name: "held"}}
				request.ExpiresAt = time.Now().Add(time.Hour)
				hold, err := api.PlaceControlHold(ctx, request)
				require.NoError(t, err)
				declare(after)

				recorded, known := headOf(t, api, ctx, dev.ID, "SHARED", "held").Origin()
				require.True(t, known)
				require.Equal(t, attributeStampFor(author), recorded)
				require.Equal(t, control.ClassManual, recorded.Class)
				require.Equal(t, another, recorded.Writer != attributeStampFor(ctx).Writer)

				var observed []control.Effect
				boundary := attributeBoundary
				attributeBoundary = func(j *controljournal.Journal, row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
					if row.Point == "held" {
						observed = append(observed, control.Effect{Stamp: control.Stamp{Class: row.Class, Writer: row.Writer}, Kind: row.Kind})
					}
					return boundary(j, row, active, stamp)
				}
				writer := heldKeyWriterFor(t, api, ctx, dev, path, [4]int64{1: target})
				if path == "restore" || path == "copy" {
					checkDocumentAdmissionOrder(t, db)
				}
				head := headOf(t, api, ctx, dev.ID, "SHARED", writer.key(1))
				var refusal *ConfigurationRefusal
				require.ErrorAs(t, writer.write(1), &refusal)
				require.Equal(t, control.CodeControlHold, refusal.Code)
				require.Contains(t, refusal.Message, `"held"`)
				class := control.ClassManual
				if path == "service" {
					class = control.ClassOptimization
				}
				require.Equal(t, []control.Effect{{Stamp: control.Stamp{Class: class}, Kind: control.KindBulk}}, observed)
				require.Equal(t, latest, readConfig(t, api, ctx).Desired)
				require.Equal(t, head, headOf(t, api, ctx, dev.ID, "SHARED", writer.key(1)))
				_, err = api.ReleaseControlHold(ctx, hold.Token)
				require.NoError(t, err)
				require.NoError(t, writer.write(1))
				got := readConfig(t, api, ctx).Desired
				require.Equal(t, latest.Revision+1, got.Revision)
				require.Equal(t, change == "add", strings.Contains(got.Document, `"held"`))
			})
		}
	}
}

// The patch also reads policy before writing. Only a read after the upsert
// witnesses the configuration admission locks taken before membership.
func checkDocumentAdmissionOrder(t *testing.T, db *gorm.DB) {
	t.Helper()
	var wrote, captured, recomputed bool
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:document-write", func(tx *gorm.DB) {
		if tx.Statement.Table == "entity_attributes" {
			wrote, captured = true, false
		}
	}))
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:document-order", func(tx *gorm.DB) {
		if !wrote {
			return
		}
		switch tx.Statement.Table {
		case "control_admission_policies":
			captured = true
		case "entity_group_facet_refs":
			recomputed = true
			require.True(t, captured, "membership recomputed before admission capture")
		}
	}))
	t.Cleanup(func() { require.True(t, recomputed) })
}

// heldKeyWriter writes one key of device dev by the given path.
type heldKeyWriter struct {
	// key is what write n changes.
	key func(n int) string
	// write returns the error, or nil when the write was applied.
	write func(n int) error
}

func exerciseHeldKeyMint(t *testing.T, api *Api, ctx context.Context, tenant, path string) {
	t.Helper()
	armed(t)
	declare := func(keys ...string) {
		t.Helper()
		declared := make([]ConfigurationKey, 0, len(keys))
		for _, key := range keys {
			declared = append(declared, ConfigurationKey{Key: key, ValueType: "STRING"})
		}
		_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", declared)
		require.NoError(t, err)
		_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
	}
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	var restoreTo [4]int64
	document := path == "restore" || path == "copy"
	if document {
		// Revisions to go back to, or to copy: 1 without the new key, 2 and 3 with it.
		from := dev.Token
		if path == "copy" {
			from = "src"
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: from, DeviceTypeToken: "sensor"})
			require.NoError(t, err)
		}
		setShared(t, api, originService(ctx), from, "kept", AttributeValueString, "kept")
		declare("k", "kept")
		setShared(t, api, ctx, from, "k", AttributeValueString, "v1")
		restoreTo[1] = desiredOf(t, api, ctx, from).Revision
		setShared(t, api, originService(ctx), from, "new", AttributeValueString, "new")
		declare("k", "kept", "new")
		for _, n := range []int{2, 3} {
			setShared(t, api, ctx, from, "k", AttributeValueString, fmt.Sprintf("v%d", n))
			restoreTo[n] = desiredOf(t, api, ctx, from).Revision
		}
	}
	base := []string{"k", "kept", "f1", "f2", "f3"}
	declare(base...)
	for _, key := range []string{"kept", "new"} {
		setConfigAttr(t, api, originService(ctx), AttributeScopeShared, key, AttributeValueString, key)
	}
	setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v0")
	if document {
		declare("k", "kept")
		base = []string{"k", "kept"}
		setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v0b")
	}
	require.NotContains(t, readConfig(t, api, ctx).Desired.Document, "new")
	if path == "import" {
		for _, key := range []string{"f1", "f2"} {
			_, err := api.SetFacetKey(ctx, &FacetKeySetRequest{MemberType: "device", Key: key, ValueType: "STRING"})
			require.NoError(t, err)
		}
	}

	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	installHoldFake(api)
	forceClaimsWriter(t, tenant)
	hold, err := api.PlaceControlHold(ctx, &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeDevice, Token: dev.Token},
		Points: []control.Point{{Kind: control.PointKey, Name: "kept"}, {Kind: control.PointKey, Name: "new"}},
		Reason: "pump service", ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)

	writer := heldKeyWriterFor(t, api, ctx, dev, path, restoreTo)
	stored := func(key string) (string, AttributeGeneration) {
		t.Helper()
		var rows []EntityAttribute
		require.NoError(t, api.RDB.DB(ctx).Where("entity_type = 'device' AND entity_id = ? AND scope = 'SHARED' AND attr_key = ?", dev.ID, key).Find(&rows).Error)
		var heads []AttributeGeneration
		require.NoError(t, api.RDB.DB(ctx).Where("device_id = ? AND scope = 'SHARED' AND attr_key = ?", dev.ID, key).Find(&heads).Error)
		value, head := "", AttributeGeneration{}
		if len(rows) == 1 {
			value = rows[0].Value.String
		}
		if len(heads) == 1 {
			head = heads[0]
		}
		return value, head
	}

	// The held value stays as it is: the write goes through and the device gets it.
	before := readConfig(t, api, ctx).Desired
	require.Contains(t, before.Document, `"kept":"kept"`)
	require.NoError(t, writer.write(1))
	after := readConfig(t, api, ctx).Desired
	require.Equal(t, before.Revision+1, after.Revision)
	require.Contains(t, after.Document, `"kept":"kept"`)
	require.NotContains(t, after.Document, "new")

	if path == "delete" {
		setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "again")
	}
	// A profile change declares a held key. The next write would be the one to send it.
	declare(append(base, "new")...)
	before = readConfig(t, api, ctx).Desired
	value, head := stored(writer.key(2))
	err = writer.write(2)
	var refusal *ConfigurationRefusal
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, control.CodeControlHold, refusal.Code)
	require.Contains(t, refusal.Message, `"new"`, "the refusal names the held key")
	require.NotContains(t, refusal.Message, `"kept"`)
	require.Equal(t, before, readConfig(t, api, ctx).Desired)
	valueNow, headNow := stored(writer.key(2))
	require.Equal(t, value, valueNow, "the whole write rolls back")
	require.Equal(t, head, headNow)

	_, err = api.ReleaseControlHold(ctx, hold.Token)
	require.NoError(t, err)
	require.NoError(t, writer.write(2))
	after = readConfig(t, api, ctx).Desired
	require.Equal(t, before.Revision+1, after.Revision)
	require.Contains(t, after.Document, `"new":"new"`)
}

func heldKeyWriterFor(t *testing.T, api *Api, ctx context.Context, dev *Device, path string, restoreTo [4]int64) heldKeyWriter {
	t.Helper()
	k := func(int) string { return "k" }
	switch path {
	case "copy":
		return heldKeyWriter{k, func(n int) error {
			_, err := api.CopyDeviceConfiguration(ctx, "src", dev.Token, &restoreTo[n])
			return err
		}}
	case "set", "service":
		if path == "service" {
			ctx = originService(ctx)
		}
		return heldKeyWriter{k, func(n int) error {
			_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: dev.Token, Scope: "SHARED",
				AttrKey: "k", ValueType: "STRING", Value: sptr(fmt.Sprintf("v%d", n))})
			return err
		}}
	case "delete":
		return heldKeyWriter{k, func(int) error {
			_, err := api.DeleteEntityAttribute(ctx, "device", dev.Token, "SHARED", "k")
			return err
		}}
	case "import":
		key := func(n int) string { return fmt.Sprintf("f%d", n) }
		return heldKeyWriter{key, func(n int) error {
			rows, err := api.ImportFacetValues(ctx, []*FacetValueImportRow{{MemberType: "device", Token: dev.Token, Key: key(n), Value: "imported"}}, false)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			if rows[0].Outcome == "SET" {
				return nil
			}
			require.Equal(t, "REFUSED", rows[0].Outcome)
			require.NotContains(t, *rows[0].Message, "re-run this row", "a hold does not go away on a re-run")
			return &ConfigurationRefusal{Code: *rows[0].Code, Message: *rows[0].Message}
		}}
	case "bulk":
		runs := 0
		return heldKeyWriter{k, func(n int) error {
			runs++
			e := startFacetFleet(t, &postEnv{api: api, ctx: ctx, dev: dev,
				lease: FleetLease{Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}},
				&FleetOperationCreateRequest{Token: fmt.Sprintf("held-%d", runs), Name: "held", Kind: FleetKindConfigSet, DeviceTokens: []string{dev.Token},
					ConfigSet: &FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr(fmt.Sprintf("bulk%d", n))}})
			posted, line := e.post(t), e.reload(t)
			_, err := api.AbortFleetOperation(ctx, e.op.Token, alice.Name)
			require.NoError(t, err)
			if posted.Outcome == FleetPosted {
				return nil
			}
			require.Equal(t, FleetPostRefused, posted.Outcome)
			require.Equal(t, FleetPostingRefused, line.Posting)
			return &ConfigurationRefusal{Code: line.Code, Message: line.Detail}
		}}
	// Sync and repair write no key. They send what the profile has declared since.
	case "sync":
		return heldKeyWriter{k, func(int) error {
			_, err := api.SyncDeviceConfiguration(ctx, dev.Token, 0)
			return err
		}}
	case "repair":
		return heldKeyWriter{k, func(int) error {
			require.NoError(t, api.RDB.DB(ctx).Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SHARED", AttrKey: "k"}).Error)
			return api.DrainAttributeRepairs(ctx)
		}}
	case "restore":
		return heldKeyWriter{k, func(n int) error {
			_, err := api.RestoreDeviceConfiguration(ctx, dev.Token, restoreTo[n])
			return err
		}}
	}
	t.Fatalf("unknown path %s", path)
	return heldKeyWriter{}
}

// A bulk change over a captured group writes several keys in one line and checks them
// against one profile read, so it reaches the mint by a call of its own.
func TestCapturedBulkLineDoesNotSendAnotherHeldKey(t *testing.T) {
	e := snapshotPostFixture(t, true, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("bulk")})
	setConfigAttr(t, e.api, originService(e.ctx), AttributeScopeShared, "new", AttributeValueString, "new")
	_, err := e.api.PlaceControlHold(e.ctx, &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeDevice, Token: e.dev.Token},
		Points: []control.Point{{Kind: control.PointKey, Name: "new"}}, Reason: "pump service", ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	_, err = e.api.SetDeviceProfileConfigurationDeclaration(e.ctx, "prof", []ConfigurationKey{{Key: "z", ValueType: "LONG"},
		{Key: "k", ValueType: "STRING"}, {Key: "new", ValueType: "STRING"}})
	require.NoError(t, err)
	_, err = e.api.PublishDeviceProfile(e.ctx, "prof", nil, nil, "tester")
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: control.CodeControlHold}, e.post(t))
	require.Contains(t, e.reload(t).Detail, `"new"`)
	_, found := attrOf(t, e)
	require.False(t, found, "the whole line rolls back")
	require.Zero(t, countRevisions(t, e.api, e.ctx))
}

// A write can itself move a device into a held group. The device would then be given a new
// value for a key that is held, so the write is refused, and the device does not join. A
// person may write past the hold, and the device joins.
func TestWriteThatJoinsAHeldGroup(t *testing.T) {
	api, ctx := configTestApi(t)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
		&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{},
		&controljournal.ActivationStage{}, &ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &holdIntent{}))
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "climate", ValueType: "STRING"}})
	setConfigAttr(t, api, originService(ctx), AttributeScopeShared, "climate", AttributeValueString, "humid")
	g, v := publishAridGroup(t, api, ctx, "arid")
	require.NoError(t, api.RegisterGroupVersionForScoping(ctx, "arid", v))
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	installHoldFake(api)
	forceClaimsWriter(t, "acme")
	request := groupHold("arid", v)
	request.Points, request.ExpiresAt = []control.Point{{Kind: control.PointAll}}, time.Now().Add(time.Hour)
	_, err := api.PlaceControlHold(ctx, request)
	require.NoError(t, err)
	before := readConfig(t, api, ctx).Desired
	write := func(ctx context.Context) error {
		_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "dev", Scope: "SHARED",
			AttrKey: "climate", ValueType: "STRING", Value: sptr("arid")})
		return err
	}
	var refusal *ConfigurationRefusal
	require.ErrorAs(t, write(originService(ctx)), &refusal)
	require.Equal(t, control.CodeControlHold, refusal.Code)
	require.Equal(t, before, readConfig(t, api, ctx).Desired)
	require.False(t, isMemberOf(t, api, ctx, "device", dev.ID, g.ID, v))
	require.NoError(t, write(ctx))
	require.JSONEq(t, `{"climate":"arid"}`, readConfig(t, api, ctx).Desired.Document)
	require.True(t, isMemberOf(t, api, ctx, "device", dev.ID, g.ID, v))
}

// Removing the only declared key of a device that was never given a configuration still
// records the empty document, as it does with enforcement off. A bulk line settles on it.
func TestHeldKeyCheckAllowsAnEmptyFirstDocument(t *testing.T) {
	for _, path := range []string{"delete", "bulk unset"} {
		t.Run(path, func(t *testing.T) {
			armed(t)
			api, ctx := configTestApi(t)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&AgentProposal{}, &FleetOperation{}, &FleetOperationRuntime{},
				&FleetOperationContract{}, &controlProjection{}, &controlOwner{}, &controlRelease{},
				&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
				&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &holdIntent{}))
			dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{})
			setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v")
			_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
			require.NoError(t, err)
			_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
			require.NoError(t, err)
			require.Zero(t, countRevisions(t, api, ctx))
			activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
			installHoldFake(api)
			forceClaimsWriter(t, "acme")
			if path == "delete" {
				_, err = api.DeleteEntityAttribute(ctx, "device", dev.Token, "SHARED", "k")
				require.NoError(t, err)
			} else {
				e := startFacetFleet(t, &postEnv{api: api, ctx: ctx, dev: dev,
					lease: FleetLease{Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}},
					&FleetOperationCreateRequest{Token: "unset", Name: "unset", Kind: FleetKindConfigSet, DeviceTokens: []string{dev.Token},
						ConfigSet: &FleetConfigSetIntent{Key: "k", Unset: true}})
				require.Equal(t, FleetPosted, e.post(t).Outcome)
				require.True(t, e.reload(t).PostedRevision.Valid)
			}
			require.Equal(t, "{}", readConfig(t, api, ctx).Desired.Document)
		})
	}
}

// With enforcement off none of these writers asks the claims check anything: no control
// table is read and no lock is taken for it, and the new key is sent as it always was.
func TestDormantWritesSkipConfigurationAdmission(t *testing.T) {
	for _, path := range append([]string{"sync", "repair"}, heldKeyPaths...) {
		t.Run(path, func(t *testing.T) {
			require.False(t, attributeClaimsEnabled)
			armed(t)
			api, ctx := configTestApi(t)
			db := api.RDB.DB(core.WithSystemContext(ctx))
			// The control tables do not exist here, so a read of one would also fail the write.
			require.NoError(t, db.AutoMigrate(&FacetKey{}, &AgentProposal{}, &FleetOperation{}, &FleetOperationRuntime{}, &FleetOperationContract{}, &PendingAttributeRepair{}))
			dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}, {Key: "new", ValueType: "STRING"}, {Key: "f1", ValueType: "STRING"}})
			setConfigAttr(t, api, ctx, AttributeScopeShared, "new", AttributeValueString, "new")
			setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v0")
			_, err := api.SetFacetKey(ctx, &FacetKeySetRequest{MemberType: "device", Key: "f1", ValueType: "STRING"})
			require.NoError(t, err)
			target := countRevisions(t, api, ctx)
			setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v0b")
			switch path {
			case "copy":
				_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "src", DeviceTypeToken: "sensor"})
				require.NoError(t, err)
				setShared(t, api, ctx, "src", "k", AttributeValueString, "copied")
				target = desiredOf(t, api, ctx, "src").Revision
			case "sync", "repair":
				_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
				require.NoError(t, err)
				_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
				require.NoError(t, err)
			}
			writer := heldKeyWriterFor(t, api, ctx, dev, path, [4]int64{1: target})

			var asked []string
			record := func(tx *gorm.DB) {
				sql := tx.Statement.SQL.String()
				if strings.Contains(sql, "control_") || strings.Contains(sql, "dm:control") || strings.Contains(sql, "SAVEPOINT") {
					asked = append(asked, sql)
				}
			}
			callbacks := api.RDB.Database.Callback()
			require.NoError(t, callbacks.Query().After("gorm:query").Register("test:dormant", record))
			require.NoError(t, callbacks.Row().After("gorm:row").Register("test:dormant", record))
			require.NoError(t, callbacks.Raw().After("gorm:raw").Register("test:dormant", record))
			before := countRevisions(t, api, ctx)
			require.NoError(t, writer.write(1))
			require.Equal(t, before+1, countRevisions(t, api, ctx))
			require.Empty(t, asked)
		})
	}
}
