// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/rs/zerolog/log"
)

// Provision runs the manifest's whole provisioning chain against
// device-management's (and, for dashboards, dashboard-management's) tenant
// GraphQL API, in the order a real scenario's references demand:
//
//  1. customer/area/asset classifier types, then their instances, and geofences
//  2. device profile(s) (+ metrics + commands + detection rules) -> publish
//  3. device type(s)
//  4. devices (+ credentials)
//  5. assignments (bulk createEntityRelationships, "assigned" type)
//  6. dashboards (create -> publish)
//  7. customer users (invite -> accept, limited to one customer)
//
// Every step checks-then-creates by token (a *ByToken query first, a create
// only if it comes back empty), so re-running Provision against an already-
// provisioned tenant is a no-op except for whatever is genuinely missing —
// this is what makes `reset` an idempotent re-Bootstrap rather than a
// drop-and-recreate. Profiles and geofences also CONVERGE to the manifest's content
// when they already exist (see ensureProfile and ensureGeoFence).
// Everything a profile version snapshots — metrics, commands,
// detection rules — is created before publish (phase 2's own ordering, inside
// ensureProfile) since ADR-045's draft is inert until publish, and ensureProfile
// republishes when a re-run added any of them.
//
// Alarms are raised by a DetectionRule action, not by an AlarmDefinition: ADR-057
// made the DETECT rule the one authoring path and createAlarmDefinition no longer
// exists. This comment claimed "+ alarm defs" long after that was true, which is
// how buildingpulse came to look like it seeds alarms while raising none.
//
// On success, rt.Devices holds the manifest's Expand()'d devices (with their
// credential material and Assignments), ready for Tick to emit against.
func Provision(ctx context.Context, rt *Runtime, manifest SimManifest) error {
	rt.devicesMu.Lock()
	defer rt.devicesMu.Unlock()
	if err := manifest.Validate(); err != nil {
		return fmt.Errorf("invalid manifest: %w", err)
	}

	// Fail fast (before any network call) if this scenario provisions dashboards
	// but no dashboard-management endpoint was resolved into the handshake. This
	// is where the dashboardMgmtGraphQL endpoint is "required" — lazily, by the
	// scenarios that actually need it — rather than unconditionally in
	// Handshake.Validate, so a dashboard-less devicepulse record still loads.
	if len(manifest.Dashboards) > 0 && rt.Endpoints.DashboardMgmtGraphQL == "" {
		return fmt.Errorf("manifest %q declares %d dashboard(s) but the handshake has no endpoints.dashboardMgmtGraphQL",
			manifest.Name, len(manifest.Dashboards))
	}

	// Same shape, for detection rules. verifyDetectionRulesAreLive makes this check
	// too, but only after the profile has published — by which point a customer, its
	// areas, its assets and a profile version already exist. There is nothing to
	// discover on the network here: a handshake with no event-processing endpoint
	// cannot confirm a rule no matter what the cluster is running, so it is decided
	// up front where it costs nothing.
	//
	// 🔴 It does NOT establish that event-processing is DEPLOYED. dcctl mints every
	// endpoint URL from the server name unconditionally, so this string is non-empty
	// even on a chart profile that omits the service; only the post-publish liveness
	// poll can tell those apart. This catches a handshake written by an older dcctl,
	// which is a different failure with a different fix.
	if rules := manifest.EnabledDetectionRuleCount(); rules > 0 && strings.TrimSpace(rt.Endpoints.EventProcessingGraphQL) == "" {
		return fmt.Errorf("manifest %q declares %d enabled detection rule(s) but the handshake "+
			"has no endpoints.eventProcessingGraphQL, so nothing can confirm they are running: "+
			"a rule dropped at load leaves the alarm widgets permanently empty with every step "+
			"reporting success. Re-create the sim with a current dcctl", manifest.Name, rules)
	}

	if err := requireEndpoints(manifest, rt.Endpoints); err != nil {
		return err
	}
	if err := requireFleetOpsEndpoints(manifest, rt.Endpoints); err != nil {
		return err
	}

	for _, ct := range manifest.CustomerTypes {
		if err := ensureCustomerType(ctx, rt, ct); err != nil {
			return fmt.Errorf("provision customer type %q: %w", ct.Token, err)
		}
	}
	for _, c := range manifest.Customers {
		if err := ensureCustomer(ctx, rt, c); err != nil {
			return fmt.Errorf("provision customer %q: %w", c.Token, err)
		}
	}
	for _, at := range manifest.AreaTypes {
		if err := ensureAreaType(ctx, rt, at); err != nil {
			return fmt.Errorf("provision area type %q: %w", at.Token, err)
		}
	}
	for _, a := range manifest.Areas {
		if err := ensureArea(ctx, rt, a); err != nil {
			return fmt.Errorf("provision area %q: %w", a.Token, err)
		}
	}
	for _, at := range manifest.AssetTypes {
		if err := ensureAssetType(ctx, rt, at); err != nil {
			return fmt.Errorf("provision asset type %q: %w", at.Token, err)
		}
	}
	for _, a := range manifest.Assets {
		if err := ensureAsset(ctx, rt, a); err != nil {
			return fmt.Errorf("provision asset %q: %w", a.Token, err)
		}
	}
	// The hierarchy is placed once every asset exists: a parent may be declared after its child.
	if err := ensureAssetParents(ctx, rt, manifest.Assets); err != nil {
		return fmt.Errorf("provision asset hierarchy: %w", err)
	}
	for _, g := range manifest.GeoFences {
		if err := ensureGeoFence(ctx, rt, g); err != nil {
			return fmt.Errorf("provision geofence %q: %w", g.Token, err)
		}
	}

	// A rule's httpCall signs with a handle and its publish names a connector, and neither is
	// checked when the profile publishes, so both exist before the rules that use them.
	for _, h := range manifest.WebhookSigningHandles {
		if err := ensureWebhookSigningHandle(ctx, rt, h); err != nil {
			return fmt.Errorf("provision webhook signing handle %q: %w", h, err)
		}
	}
	for _, c := range manifest.Connectors {
		if err := ensureConnector(ctx, rt, c); err != nil {
			return fmt.Errorf("provision connector %q: %w", c.Token, err)
		}
	}

	// A group-scoped rule is refused at save unless its group is a PUBLISHED dynamic group, and a
	// device type is refused a window that does not exist, so both come before profiles and types.
	// A group is a selector, so it can be published before any device it will hold exists.
	for _, g := range manifest.EntityGroups {
		if err := ensureEntityGroup(ctx, rt, g); err != nil {
			return fmt.Errorf("provision entity group %q: %w", g.Token, err)
		}
	}
	for _, w := range manifest.MaintenanceWindows {
		if err := ensureMaintenanceWindow(ctx, rt, w); err != nil {
			return fmt.Errorf("provision maintenance window %q: %w", w.Token, err)
		}
	}

	for _, p := range manifest.Profiles {
		if err := ensureProfile(ctx, rt, p); err != nil {
			return fmt.Errorf("provision profile %q: %w", p.Token, err)
		}
	}
	for _, dt := range manifest.DeviceTypes {
		if err := ensureDeviceType(ctx, rt, dt); err != nil {
			return fmt.Errorf("provision device type %q: %w", dt.Token, err)
		}
	}

	// An integration is scoped to device types, so it follows them; a device's alias is resolved
	// through it only once both exist.
	for _, in := range manifest.Integrations {
		token, err := ensureIntegration(ctx, rt, in)
		if err != nil {
			return fmt.Errorf("provision integration %q: %w", in.Token, err)
		}
		if rt.IntegrationTokens == nil {
			rt.IntegrationTokens = map[string]string{}
		}
		rt.IntegrationTokens[in.Token] = token
	}

	devices := rt.applyCredentialOverrides(manifest.Expand(manifest.Seed))
	for _, d := range devices {
		if err := ensureDevice(ctx, rt, d); err != nil {
			return fmt.Errorf("provision device %q: %w", d.Token, err)
		}
	}
	rt.Devices = devices
	// The facets a group selector reads, and where each fixture stands: the platform keeps a
	// group's membership as the attributes are written, and plans a SOLAR campaign from positions.
	if err := ensureDeviceAttributes(ctx, rt, devices); err != nil {
		return fmt.Errorf("provision device attributes: %w", err)
	}
	if err := ensureInstalledPositions(ctx, rt, devices); err != nil {
		return fmt.Errorf("provision installed positions: %w", err)
	}

	if err := ensureAssignments(ctx, rt, devices); err != nil {
		return fmt.Errorf("provision assignments: %w", err)
	}
	for _, t := range manifest.RelationshipTypes {
		if err := ensureRelationshipType(ctx, rt, t); err != nil {
			return fmt.Errorf("provision relationship type %q: %w", t.Token, err)
		}
	}
	if err := ensureRelationships(ctx, rt, manifest.Relationships); err != nil {
		return fmt.Errorf("provision relationships: %w", err)
	}

	for _, ds := range manifest.Dashboards {
		if err := ensureDashboard(ctx, rt, ds); err != nil {
			return fmt.Errorf("provision dashboard %q: %w", ds.Token, err)
		}
	}

	for _, c := range manifest.NotificationChannels {
		if err := ensureNotificationChannel(ctx, rt, c); err != nil {
			return fmt.Errorf("provision notification channel %q: %w", c.Token, err)
		}
	}
	for _, p := range manifest.NotificationPolicies {
		if err := ensureNotificationPolicy(ctx, rt, p); err != nil {
			return fmt.Errorf("provision notification policy %q: %w", p.Token, err)
		}
	}

	// A campaign plans from its group's members and, for a SOLAR trigger, their positions, so it
	// follows both.
	for _, c := range manifest.Campaigns {
		if err := ensureCampaign(ctx, rt, c); err != nil {
			return fmt.Errorf("provision campaign %q: %w", c.Token, err)
		}
	}

	// Last: a customer user is limited to a customer that must already exist, and the
	// devices they are meant to see assigned to it.
	for _, a := range manifest.NumericAttributes {
		if err := ensureAttribute(ctx, rt, a); err != nil {
			return fmt.Errorf("provision attribute %s/%s: %w", a.Device, a.Key, err)
		}
	}
	return ensureCustomerUsers(ctx, rt, manifest.CustomerUsers)
}

// --- device profile + metrics -------------------------------------------------

// deviceProfileInfo carries the profile plus its DRAFT definitions, fetched in one
// query so ensureProfile can compare what a scenario declares against what the
// tenant already holds — not merely whether a token exists.
type deviceProfileInfo struct {
	Token             string `json:"token"`
	ActiveVersion     *int   `json:"activeVersion"`
	MetricDefinitions []struct {
		Token      string  `json:"token"`
		Name       string  `json:"name"`
		DataType   string  `json:"dataType"`
		Unit       string  `json:"unit"`
		Expression *string `json:"expression"`
		Calculated bool    `json:"calculated"`
	} `json:"metricDefinitions"`
	CommandDefinitions []struct {
		Token           string `json:"token"`
		CommandKey      string `json:"commandKey"`
		Name            string `json:"name"`
		ParameterSchema string `json:"parameterSchema"`
		Impact          string `json:"impact"`
		Encoder         string `json:"encoder"`
	} `json:"commandDefinitions"`
	DetectionRules []struct {
		Token              string  `json:"token"`
		Name               string  `json:"name"`
		Definition         string  `json:"definition"`
		Enabled            bool    `json:"enabled"`
		EntityGroupToken   *string `json:"entityGroupToken"`
		EntityGroupVersion *int    `json:"entityGroupVersion"`
	} `json:"detectionRules"`
}

const queryDeviceProfilesByToken = `query($tokens:[String!]!){` +
	`deviceProfilesByToken(tokens:$tokens){token activeVersion ` +
	`metricDefinitions{token name dataType unit expression calculated} ` +
	`commandDefinitions{token commandKey name parameterSchema impact encoder} ` +
	`detectionRules{token name definition enabled entityGroupToken entityGroupVersion}}}`

const mutationCreateDeviceProfile = `mutation($request:DeviceProfileCreateRequest){` +
	`createDeviceProfile(request:$request){token activeVersion}}`

const mutationPublishDeviceProfile = `mutation($token:String!,$label:String,$description:String){` +
	`publishDeviceProfile(token:$token,label:$label,description:$description){version}}`

func ensureProfile(ctx context.Context, rt *Runtime, p ProfileSpec) error {
	profile, err := deviceProfileByToken(ctx, rt, p.Token)
	if err != nil {
		return err
	}
	if profile == nil {
		var created struct {
			CreateDeviceProfile deviceProfileInfo `json:"createDeviceProfile"`
		}
		req := map[string]any{
			"token":    p.Token,
			"name":     p.Name,
			"category": p.Category,
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateDeviceProfile,
			map[string]any{"request": req}, &created); err != nil {
			return fmt.Errorf("createDeviceProfile: %w", err)
		}
		profile = &created.CreateDeviceProfile
		log.Info().Str("token", p.Token).Msg("created device profile")
	}

	// Everything a profile version SNAPSHOTS is reconciled before the publish below,
	// because ADR-045's draft is inert until published: a metric, command or rule
	// that is not in the active version is one the running platform behaves as
	// though nobody declared.
	//
	// Reconciled, not merely created. Matching on token alone never converges
	// CONTENT: a scenario that ships a corrected rule definition would find its own
	// token already present and leave the broken one in place, so a fix could not be
	// delivered to any tenant that had already run the old build. That is not
	// hypothetical — this scenario shipped a rule the compiler rejects, and a
	// create-or-get provisioner could not have healed it.
	for _, m := range p.Metrics {
		if err := ensureMetricDefinition(ctx, rt, p.Token, m, profile); err != nil {
			return err
		}
	}
	for _, c := range p.Commands {
		if err := ensureCommandDefinition(ctx, rt, p.Token, c, profile); err != nil {
			return err
		}
	}
	for _, r := range p.DetectionRules {
		if err := ensureDetectionRule(ctx, rt, p.Token, r, profile); err != nil {
			return err
		}
	}
	if p.Decoder != "" {
		if err := setProfileDecoder(ctx, rt, p.Token, p.Decoder); err != nil {
			return err
		}
	}

	if p.ConfigurationKeys != nil {
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationS6Declaration,
			map[string]any{"token": p.Token, "keys": p.ConfigurationKeys}, &struct{}{}); err != nil {
			return fmt.Errorf("setDeviceProfileConfigurationDeclaration: %w", err)
		}
	}

	// Publish when the ACTIVE version does not already carry THIS content.
	//
	// The obvious formulation — publish when this run created something — is wrong
	// in a way that fails silently and permanently. If a run adds a rule and the
	// publish then fails (the ADR-044 validation gate fails CLOSED, so a transiently
	// unavailable event-processing is enough), the next run finds the rule already
	// present, concludes it added nothing, sees a non-nil activeVersion, and skips
	// the publish forever. The addition is stranded as a draft: the tenant looks
	// fully provisioned and the widget bound to it renders empty, which is exactly
	// the failure this whole reconciliation exists to prevent.
	//
	// So the decision is made against durable state instead of against what this
	// process happened to do. The publish stamps a version label derived from the
	// declared content; if the content has never been published — because it
	// changed, because a publish failed, or because the profile is new — the label
	// is not there and the publish is retried automatically, while an unchanged
	// re-bootstrap publishes nothing and repeated resets accumulate no junk versions.
	//
	// 🔴 The question is asked of the ACTIVE version, not of every version that has
	// ever existed. Only the active version is live (ADR-045: a draft is inert), and
	// matching against the whole history means a marker in a SUPERSEDED version
	// answers "yes, published" forever. Concretely: the sim publishes its content,
	// a console user edits the draft and republishes, and the new active version does
	// not carry the scenario's rule — but the old label is still in history, so every
	// later bootstrap skips the publish and reports success over an active version
	// missing the very thing it was asked to provision. Reading the active label
	// instead makes that self-healing: it does not match, so the reconciled content
	// is republished.
	marker := profileContentMarkerScoped(p, rt.GroupVersions)
	active, hasActive, err := activeVersionOf(ctx, rt, p.Token)
	if err != nil {
		return err
	}
	if !hasActive || active.Marker != marker {
		var out struct {
			PublishDeviceProfile struct {
				Version int `json:"version"`
			} `json:"publishDeviceProfile"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationPublishDeviceProfile,
			map[string]any{
				"token":       p.Token,
				"label":       profileVersionLabel(p),
				"description": profileVersionDescription(marker),
			}, &out); err != nil {
			if n := calculatedMetricCount(p); n > 0 {
				return fmt.Errorf("publishDeviceProfile: %w (profile %q declares %d calculated metric(s), which the "+
					"tenant's tier must allow: set calculatedMetricsPerProfile to at least %d on the tier the sim "+
					"tenant is packaged at, in the console under Administration > Tiers or with updateTenantTier, "+
					"then create the sim at that tier with `dcctl sim create --tier`. The default is 0, so a "+
					"calculated metric is refused until an operator raises it)", err, p.Token, n, n)
			}
			return fmt.Errorf("publishDeviceProfile: %w", err)
		}
		log.Info().Str("token", p.Token).Int("version", out.PublishDeviceProfile.Version).
			Str("label", profileVersionLabel(p)).Str("marker", marker).Msg("published device profile")

		// Post-assert the ACTIVE version now carries this content. publishDeviceProfile
		// returning a version number says a row was written, not that the row is the
		// one the platform will serve — and everything downstream reads the active
		// version, not the one this call happened to create.
		republished, hasActive, verifyErr := activeVersionOf(ctx, rt, p.Token)
		if verifyErr != nil {
			return verifyErr
		}
		if !hasActive || republished.Marker != marker {
			return fmt.Errorf("published profile %q but its active version carries marker %q, not %q "+
				"(hasActive=%t): something republished it concurrently, and the running platform is "+
				"serving content this scenario did not declare", p.Token, republished.Marker, marker, hasActive)
		}
		active = republished
	}

	// Whether or not this run published, prove the rules are LIVE before returning —
	// and specifically live for THIS version, which is why the active version number
	// is threaded through rather than re-derived.
	return verifyDetectionRulesAreLive(ctx, rt, p, active.Version)
}

// profileContentMarker is a stable, short digest of everything a ProfileSpec
// contributes to a published version. It is used as the version LABEL, which makes
// "has this exact content ever been published?" a question the tenant itself can
// answer — see ensureProfile.
//
// The marker is stored in the version's DESCRIPTION (see profileVersionDescription),
// not its label: the label is what a console user reads in the version history, so
// it is a human name. Versions published by older builds carry the marker AS the
// label; versionMarker still recognises those.
//
// It hashes the declared content in declaration order. Order is part of the
// identity on purpose: reordering is a change a reader would expect to see
// published, and pretending otherwise would need a canonicalisation step whose only
// job is to hide it.
func profileContentMarker(p ProfileSpec) string { return profileContentMarkerScoped(p, nil) }

// profileContentMarkerScoped is profileContentMarker with the group version each scoped rule is
// pinned to: a group republished at a new version re-pins its rules, and that is new content.
func profileContentMarkerScoped(p ProfileSpec, groupVersions map[string]int) string {
	h := sha256.New()
	if p.ConfigurationKeys != nil {
		fmt.Fprintln(h, "configuration-declaration")
	}
	for _, k := range p.ConfigurationKeys {
		fmt.Fprintf(h, "configuration\x00%s\x00%s\n", k.Key, k.ValueType)
	}
	for _, m := range p.Metrics {
		fmt.Fprintf(h, "metric\x00%s\x00%s\x00%s\x00%s\n", m.Key, m.Name, m.DataType, m.Unit)
	}
	for _, m := range p.Metrics {
		// Only a calculated metric adds a line, so a profile with none keeps the marker it
		// had before formulas existed and is not republished by this build for nothing.
		if m.Expression != "" {
			fmt.Fprintf(h, "formula\x00%s\x00%s\n", m.Key, m.Expression)
		}
	}
	for _, c := range p.Commands {
		fmt.Fprintf(h, "command\x00%s\x00%s\x00%s\x00%s\n", c.Token, c.CommandKey, c.Name, c.ParameterSchema)
		if c.Encoder != "" {
			fmt.Fprintf(h, "encoder\x00%s\x00%s\n", c.Token, c.Encoder)
		}
	}
	for _, c := range p.Commands {
		// Only a command with a declared impact adds a line, so every earlier profile keeps its marker.
		if c.Impact != "" {
			fmt.Fprintf(h, "impact\x00%s\x00%s\n", c.Token, c.Impact)
		}
	}
	for _, r := range p.DetectionRules {
		fmt.Fprintf(h, "rule\x00%s\x00%s\x00%s\x00%t\n", r.Token, r.Name, r.Definition, r.Enabled)
	}
	for _, r := range p.DetectionRules {
		// Likewise only a scoped rule.
		if r.Group != "" {
			fmt.Fprintf(h, "scope\x00%s\x00%s\x00%d\n", r.Token, r.Group, groupVersions[r.Group])
		}
	}
	// Only a profile with a decoder adds a line, so every earlier profile keeps its marker.
	if p.Decoder != "" {
		fmt.Fprintf(h, "decoder\x00%s\n", p.Decoder)
	}
	return markerPrefix + hex.EncodeToString(h.Sum(nil))[:16]
}

const markerPrefix = "sim-"

// markerDescriptionKey introduces the marker inside a version description.
const markerDescriptionKey = "Content marker: "

var markerInDescription = regexp.MustCompile(regexp.QuoteMeta(markerDescriptionKey) + `(sim-[0-9a-f]{16})`)

// profileVersionLabel is the human-readable label of the version the sim publishes.
func profileVersionLabel(p ProfileSpec) string {
	label := "Initial profile"
	if name := strings.TrimSpace(p.Name); name != "" {
		label = name
		if !strings.HasSuffix(strings.ToLower(name), "profile") {
			label += " profile"
		}
	}
	if r := []rune(label); len(r) > 128 { // the API's label limit
		label = string(r[:128])
	}
	return label
}

// profileVersionDescription is the notes text of the published version; it carries
// the scenario content marker the republish decision reads back.
func profileVersionDescription(marker string) string {
	return "Published by the sim scenario that declares this profile. " + markerDescriptionKey + marker
}

// versionMarker extracts the scenario content marker from a published version: the
// description's marker, else a legacy label of the form sim-<16 hex> (written by
// builds that used the marker as the label). "" means the version is not the sim's.
func versionMarker(label, description string) string {
	if m := markerInDescription.FindStringSubmatch(description); m != nil {
		return m[1]
	}
	if strings.HasPrefix(label, markerPrefix) {
		return label
	}
	return ""
}

const queryDeviceProfileVersions = `query($token:String!){deviceProfileVersions(token:$token){version label description}}`

// activeProfileVersion is the profile's ACTIVE published version: its number and its
// label. Superseded versions are ignored — only the active version is live (ADR-045:
// a draft, and every version behind the active one, is inert), so it is the only one
// whose label answers "is this content published?".
//
// The NUMBER is returned as well as the label because it is what identifies the
// version to event-processing: a rule id embeds "{profileToken}@{version}", so it is
// the only way to tell the engine serving what was just published from the engine
// still serving what came before it.
type activeProfileVersion struct {
	Version int
	Label   string
	// Marker is the scenario content marker this version carries, or "" when it
	// carries none (a version somebody else published). See versionMarker.
	Marker string
}

func activeVersionOf(ctx context.Context, rt *Runtime, token string) (activeProfileVersion, bool, error) {
	profile, err := deviceProfileByToken(ctx, rt, token)
	if err != nil {
		return activeProfileVersion{}, false, err
	}
	if profile == nil || profile.ActiveVersion == nil {
		return activeProfileVersion{}, false, nil
	}

	var out struct {
		DeviceProfileVersions []struct {
			Version     int    `json:"version"`
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"deviceProfileVersions"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryDeviceProfileVersions,
		map[string]any{"token": token}, &out); err != nil {
		return activeProfileVersion{}, false, fmt.Errorf("deviceProfileVersions: %w", err)
	}
	for _, v := range out.DeviceProfileVersions {
		if v.Version == *profile.ActiveVersion {
			return activeProfileVersion{Version: v.Version, Label: v.Label, Marker: versionMarker(v.Label, v.Description)}, true, nil
		}
	}
	// An active version number with no matching row is not "unpublished" — it is the
	// two reads disagreeing. Treating it as unpublished would republish on every
	// bootstrap; saying so is better than either guess.
	return activeProfileVersion{}, false, fmt.Errorf("profile %q reports active version %d, which "+
		"deviceProfileVersions does not list", token, *profile.ActiveVersion)
}

func deviceProfileByToken(ctx context.Context, rt *Runtime, token string) (*deviceProfileInfo, error) {
	var out struct {
		DeviceProfilesByToken []deviceProfileInfo `json:"deviceProfilesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryDeviceProfilesByToken,
		map[string]any{"tokens": []string{token}}, &out); err != nil {
		return nil, fmt.Errorf("deviceProfilesByToken: %w", err)
	}
	if len(out.DeviceProfilesByToken) == 0 {
		return nil, nil
	}
	return &out.DeviceProfilesByToken[0], nil
}

const queryMetricDefinitionsByToken = `query($tokens:[String!]!){` +
	`metricDefinitionsByToken(tokens:$tokens){token}}`

const mutationCreateMetricDefinition = `mutation($request:MetricDefinitionCreateRequest){` +
	`createMetricDefinition(request:$request){token}}`

const mutationUpdateMetricDefinition = `mutation($token:String!,$request:MetricDefinitionUpdateRequest!){` +
	`updateMetricDefinition(token:$token,request:$request){token}}`

// ensureMetricDefinition creates the metric when the profile's draft lacks it, and
// updates it when the draft holds a different shape. Both paths leave the draft
// matching what the scenario declares; the publish decision is ensureProfile's.
func ensureMetricDefinition(ctx context.Context, rt *Runtime, profileToken string, m MetricSpec, profile *deviceProfileInfo) error {
	metricToken := profileToken + "-" + m.Key
	req := map[string]any{
		"token":              metricToken,
		"deviceProfileToken": profileToken,
		"metricKey":          m.Key,
		"name":               m.Name,
		"dataType":           m.DataType,
		"unit":               m.Unit,
	}
	if m.Expression != "" {
		req["expression"] = m.Expression
	}

	for _, existing := range profile.MetricDefinitions {
		if existing.Token != metricToken {
			continue
		}
		// Measured or calculated is fixed when a metric is created, so a draft holding the
		// other kind cannot be converged by an update. Said plainly, because the platform's
		// refusal would name neither the metric nor the scenario that asked.
		if existing.Calculated != (m.Expression != "") {
			return fmt.Errorf("metric %q on profile %q is %s but the scenario declares it %s, and a metric's kind "+
				"cannot change after it is created: delete the metric (or recreate the sim) and bootstrap again",
				m.Key, profileToken, kindOf(existing.Calculated), kindOf(m.Expression != ""))
		}
		currentFormula := ""
		if existing.Expression != nil {
			currentFormula = *existing.Expression
		}
		if existing.Name == m.Name && existing.DataType == m.DataType && existing.Unit == m.Unit &&
			currentFormula == m.Expression {
			return nil
		}
		var updated struct {
			UpdateMetricDefinition struct {
				Token string `json:"token"`
			} `json:"updateMetricDefinition"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateMetricDefinition,
			map[string]any{"token": metricToken, "request": asUpdateRequest(req)}, &updated); err != nil {
			return fmt.Errorf("updateMetricDefinition: %w", err)
		}
		log.Info().Str("token", metricToken).Str("profile", profileToken).Msg("updated metric definition")
		return nil
	}

	var created struct {
		CreateMetricDefinition struct {
			Token string `json:"token"`
		} `json:"createMetricDefinition"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateMetricDefinition,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createMetricDefinition: %w", err)
	}
	log.Info().Str("token", metricToken).Str("profile", profileToken).Msg("created metric definition")
	return nil
}

// kindOf names a metric's kind for the messages that compare two of them.
func kindOf(calculated bool) string {
	if calculated {
		return "calculated"
	}
	return "measured"
}

// calculatedMetricCount is how many of a profile's metrics are calculated.
func calculatedMetricCount(p ProfileSpec) int {
	n := 0
	for _, m := range p.Metrics {
		if m.Expression != "" {
			n++
		}
	}
	return n
}

// --- command definitions + detection rules (ADR-043 / ADR-051, ADR-057) ---------
//
// Both are profile-version content, so both are created BEFORE ensureProfile's
// publish and both report whether they created anything, so a re-bootstrap that
// introduces one republishes rather than leaving it a draft.
//
// Both are create-or-get, unlike the load-test harnesses this is ported from
// (loadtest/detection.go, loadtest/command.go) which REFUSE a pre-existing rule.
// That refusal is right for a measurement tool — residual state skews a verdict —
// and wrong here: `reset` is a re-Bootstrap, so a scenario must converge on the
// topology it declares rather than demand a fresh tenant.

const mutationCreateCommandDefinition = `mutation($request:CommandDefinitionCreateRequest){` +
	`createCommandDefinition(request:$request){token}}`

const mutationUpdateCommandDefinition = `mutation($token:String!,$request:CommandDefinitionUpdateRequest!){` +
	`updateCommandDefinition(token:$token,request:$request){token}}`

func ensureCommandDefinition(ctx context.Context, rt *Runtime, profileToken string, c CommandSpec, profile *deviceProfileInfo) error {
	req := map[string]any{
		"token":              c.Token,
		"deviceProfileToken": profileToken,
		"commandKey":         c.CommandKey,
		"name":               c.Name,
	}
	req["parameterSchema"] = nil
	req["encoder"] = nil
	if c.ParameterSchema != "" {
		req["parameterSchema"] = c.ParameterSchema
	}
	impact := c.Impact
	if impact == "" {
		impact = impactNormal
	}
	if c.Impact != "" {
		req["impact"] = c.Impact
	}
	if c.Encoder != "" {
		req["encoder"] = c.Encoder
	}

	for _, existing := range profile.CommandDefinitions {
		if existing.Token != c.Token {
			continue
		}
		if existing.CommandKey == c.CommandKey && existing.Name == c.Name && existing.ParameterSchema == c.ParameterSchema &&
			existing.Encoder == c.Encoder && (existing.Impact == "" || existing.Impact == impact) {
			return nil
		}
		// An impact that changed back to the default is written explicitly: an omitted field is
		// left alone by the partial update.
		if existing.Impact != "" && existing.Impact != impact {
			req["impact"] = impact
		}
		var updated struct {
			UpdateCommandDefinition struct {
				Token string `json:"token"`
			} `json:"updateCommandDefinition"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateCommandDefinition,
			map[string]any{"token": c.Token, "request": asUpdateRequest(req)}, &updated); err != nil {
			return fmt.Errorf("updateCommandDefinition: %w", err)
		}
		log.Info().Str("token", c.Token).Str("profile", profileToken).Msg("updated command definition")
		return nil
	}

	var created struct {
		CreateCommandDefinition struct {
			Token string `json:"token"`
		} `json:"createCommandDefinition"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateCommandDefinition,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createCommandDefinition: %w", err)
	}
	log.Info().Str("token", c.Token).Str("profile", profileToken).Str("commandKey", c.CommandKey).
		Msg("created command definition")
	return nil
}

const mutationCreateDetectionRule = `mutation($request:DetectionRuleCreateRequest!){` +
	`createDetectionRule(request:$request){token}}`

const mutationUpdateDetectionRule = `mutation($token:String!,$request:DetectionRuleUpdateRequest!){` +
	`updateDetectionRule(token:$token,request:$request){token}}`

func ensureDetectionRule(ctx context.Context, rt *Runtime, profileToken string, r DetectionRuleSpec, profile *deviceProfileInfo) error {
	req := map[string]any{
		"token":              r.Token,
		"deviceProfileToken": profileToken,
		"name":               r.Name,
		"definition":         r.Definition,
		"enabled":            r.Enabled,
	}
	wantGroup, wantVersion := "", 0
	if r.Group != "" {
		v, ok := rt.GroupVersions[r.Group]
		if !ok {
			return fmt.Errorf("detection rule %q is scoped to group %q, which has no published version yet", r.Token, r.Group)
		}
		wantGroup, wantVersion = r.Group, v
		req["entityGroupToken"], req["entityGroupVersion"] = r.Group, v
	}

	for _, existing := range profile.DetectionRules {
		if existing.Token != r.Token {
			continue
		}
		haveGroup, haveVersion := "", 0
		if existing.EntityGroupToken != nil && existing.EntityGroupVersion != nil {
			haveGroup, haveVersion = *existing.EntityGroupToken, *existing.EntityGroupVersion
		}
		if haveGroup != "" && wantGroup == "" {
			// A scope the scenario no longer declares is cleared explicitly: an omitted field
			// is left alone by the partial update.
			req["entityGroupToken"], req["entityGroupVersion"] = nil, nil
		}
		// Compared as JSON VALUES, not as strings: the platform round-trips a
		// definition through its own marshaller, so key order and whitespace differ
		// from what was sent. A byte comparison would report every unchanged rule as
		// changed and rewrite it on every bootstrap.
		if existing.Name == r.Name && existing.Enabled == r.Enabled && sameJSON(existing.Definition, r.Definition) &&
			haveGroup == wantGroup && haveVersion == wantVersion {
			return nil
		}
		var updated struct {
			UpdateDetectionRule struct {
				Token string `json:"token"`
			} `json:"updateDetectionRule"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateDetectionRule,
			map[string]any{"token": r.Token, "request": asUpdateRequest(req)}, &updated); err != nil {
			return fmt.Errorf("updateDetectionRule: %w", err)
		}
		log.Info().Str("token", r.Token).Str("profile", profileToken).Msg("updated detection rule")
		return nil
	}

	var created struct {
		CreateDetectionRule struct {
			Token string `json:"token"`
		} `json:"createDetectionRule"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateDetectionRule,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createDetectionRule: %w", err)
	}
	log.Info().Str("token", r.Token).Str("profile", profileToken).Bool("enabled", r.Enabled).
		Msg("created detection rule")
	return nil
}

// sameJSON reports whether two JSON documents carry the same value, ignoring key
// order and formatting. Either side failing to parse means "not the same" — an
// unparseable stored definition is precisely one that should be rewritten.
func sameJSON(a, b string) bool {
	var av, bv any
	if json.Unmarshal([]byte(a), &av) != nil || json.Unmarshal([]byte(b), &bv) != nil {
		return false
	}
	return reflect.DeepEqual(av, bv)
}

// --- device type ---------------------------------------------------------------

const queryDeviceTypesByToken = `query($tokens:[String!]!){deviceTypesByToken(tokens:$tokens){token maintenanceWindow{token}}}`

const mutationUpdateDeviceTypeWindow = `mutation($token:String!,$request:DeviceTypeUpdateRequest!){` +
	`updateDeviceType(token:$token,request:$request){token}}`

const mutationCreateDeviceType = `mutation($request:DeviceTypeCreateRequest){` +
	`createDeviceType(request:$request){token}}`

func ensureDeviceType(ctx context.Context, rt *Runtime, dt DeviceTypeSpec) error {
	var existing struct {
		DeviceTypesByToken []struct {
			Token             string `json:"token"`
			MaintenanceWindow *struct {
				Token string `json:"token"`
			} `json:"maintenanceWindow"`
		} `json:"deviceTypesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryDeviceTypesByToken,
		map[string]any{"tokens": []string{dt.Token}}, &existing); err != nil {
		return fmt.Errorf("deviceTypesByToken: %w", err)
	}
	if len(existing.DeviceTypesByToken) > 0 {
		if dt.CommandChannel != "" {
			if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationS6TypeChannel,
				map[string]any{"token": dt.Token, "channel": dt.CommandChannel}, &struct{}{}); err != nil {
				return fmt.Errorf("converge command channel: %w", err)
			}
		}
		// Only the maintenance window is converged on an existing type: it is what decides when
		// the type's disruptive commands may start.
		have := ""
		if w := existing.DeviceTypesByToken[0].MaintenanceWindow; w != nil {
			have = w.Token
		}
		if have == dt.MaintenanceWindowToken {
			return nil
		}
		var updated struct {
			UpdateDeviceType struct {
				Token string `json:"token"`
			} `json:"updateDeviceType"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateDeviceTypeWindow,
			map[string]any{"token": dt.Token, "request": map[string]any{"maintenanceWindowToken": dt.MaintenanceWindowToken}}, &updated); err != nil {
			return fmt.Errorf("updateDeviceType: %w", err)
		}
		log.Info().Str("token", dt.Token).Str("window", dt.MaintenanceWindowToken).Msg("converged device type maintenance window")
		return nil
	}

	req := map[string]any{
		"token":        dt.Token,
		"name":         dt.Name,
		"profileToken": dt.ProfileToken,
	}
	if dt.MaintenanceWindowToken != "" {
		req["maintenanceWindowToken"] = dt.MaintenanceWindowToken
	}
	if dt.CommandChannel != "" {
		req["commandChannel"] = dt.CommandChannel
	}
	var created struct {
		CreateDeviceType struct {
			Token string `json:"token"`
		} `json:"createDeviceType"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateDeviceType,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createDeviceType: %w", err)
	}
	log.Info().Str("token", dt.Token).Msg("created device type")
	return nil
}

// --- device + credential ---------------------------------------------------------

const queryDevicesByToken = `query($tokens:[String!]!){devicesByToken(tokens:$tokens){token metadata aliases{scheme value}}}`

const mutationUpdateDevice = `mutation($token:String!,$request:DeviceUpdateRequest!){` +
	`updateDevice(token:$token,request:$request){token}}`

const mutationCreateDevice = `mutation($request:DeviceCreateRequest){createDevice(request:$request){token}}`

const queryDeviceCredentialsByToken = `query($tokens:[String!]!){deviceCredentialsByToken(tokens:$tokens){token}}`

const mutationCreateDeviceCredential = `mutation($request:DeviceCredentialCreateRequest){` +
	`createDeviceCredential(request:$request){token}}`

// credentialTypeAccessToken is device-management's model.CredentialAccessToken
// value (ADR-014); mirrored here as a literal since dc-simulator only ever
// speaks the wire, not the Go model package.
const credentialTypeAccessToken = "ACCESS_TOKEN"

func ensureDevice(ctx context.Context, rt *Runtime, d DeviceInstance) error {
	var existingDevice struct {
		DevicesByToken []struct {
			Token    string      `json:"token"`
			Metadata *string     `json:"metadata"`
			Aliases  []AliasSpec `json:"aliases"`
		} `json:"devicesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryDevicesByToken,
		map[string]any{"tokens": []string{d.Token}}, &existingDevice); err != nil {
		return fmt.Errorf("devicesByToken: %w", err)
	}
	if len(existingDevice.DevicesByToken) == 0 {
		req := map[string]any{
			"token":           d.Token,
			"externalId":      d.ExternalId,
			"deviceTypeToken": d.DeviceTypeToken,
		}
		if d.Name != "" {
			req["name"] = d.Name
		}
		if d.Metadata != "" {
			req["metadata"] = d.Metadata
		}
		if len(d.Aliases) > 0 {
			req["aliases"] = aliasInputs(d.Aliases)
		}
		var created struct {
			CreateDevice struct {
				Token string `json:"token"`
			} `json:"createDevice"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateDevice,
			map[string]any{"request": req}, &created); err != nil {
			return fmt.Errorf("createDevice: %w", err)
		}
		log.Info().Str("token", d.Token).Str("externalId", d.ExternalId).Msg("created device")
	} else if d.Metadata != "" {
		// The constants a formula reads live in the device's metadata, so a device created
		// by an earlier run with other values would silently feed a calculated metric the
		// wrong number. Converge them; leave a device that already agrees alone.
		current := ""
		if m := existingDevice.DevicesByToken[0].Metadata; m != nil {
			current = *m
		}
		if !sameJSON(current, d.Metadata) {
			var updated struct {
				UpdateDevice struct {
					Token string `json:"token"`
				} `json:"updateDevice"`
			}
			if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateDevice,
				map[string]any{"token": d.Token, "request": map[string]any{"metadata": d.Metadata}}, &updated); err != nil {
				return fmt.Errorf("updateDevice: %w", err)
			}
			log.Info().Str("token", d.Token).Msg("updated device metadata")
		}
	}
	if len(existingDevice.DevicesByToken) > 0 && len(d.Aliases) > 0 && !sameAliases(existingDevice.DevicesByToken[0].Aliases, d.Aliases) {
		// An alias is what a network server's uplink resolves to this device by; one that drifted
		// would leave every uplink counted as an unknown device while provisioning stays green.
		var updated struct {
			UpdateDevice struct {
				Token string `json:"token"`
			} `json:"updateDevice"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateDevice,
			map[string]any{"token": d.Token, "request": map[string]any{"aliases": aliasInputs(d.Aliases)}}, &updated); err != nil {
			return fmt.Errorf("updateDevice aliases: %w", err)
		}
		log.Info().Str("token", d.Token).Msg("updated device aliases")
	}

	var existingCred struct {
		DeviceCredentialsByToken []struct {
			Token string `json:"token"`
		} `json:"deviceCredentialsByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryDeviceCredentialsByToken,
		map[string]any{"tokens": []string{d.CredentialToken}}, &existingCred); err != nil {
		return fmt.Errorf("deviceCredentialsByToken: %w", err)
	}
	if len(existingCred.DeviceCredentialsByToken) > 0 {
		return nil
	}

	req := map[string]any{
		"token":          d.CredentialToken,
		"deviceToken":    d.Token,
		"credentialType": credentialTypeAccessToken,
		"credentialId":   d.CredentialId,
		"enabled":        true,
	}
	var created struct {
		CreateDeviceCredential struct {
			Token string `json:"token"`
		} `json:"createDeviceCredential"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateDeviceCredential,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createDeviceCredential: %w", err)
	}
	log.Info().Str("token", d.CredentialToken).Str("device", d.Token).Msg("created device credential")
	return nil
}

// --- customer/area/asset hierarchy ----------------------------------------------
//
// Same create-or-get-by-token shape as everything above, applied to the three
// entity-type hierarchies device assignments anchor against (ADR-013/044).
// Each instance needs its classifier type created first, exactly like a device
// needs its device type.

const queryCustomerTypesByToken = `query($tokens:[String!]!){customerTypesByToken(tokens:$tokens){token}}`

const mutationCreateCustomerType = `mutation($request:CustomerTypeCreateRequest){` +
	`createCustomerType(request:$request){token}}`

func ensureCustomerType(ctx context.Context, rt *Runtime, ct CustomerTypeSpec) error {
	var existing struct {
		CustomerTypesByToken []struct {
			Token string `json:"token"`
		} `json:"customerTypesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryCustomerTypesByToken,
		map[string]any{"tokens": []string{ct.Token}}, &existing); err != nil {
		return fmt.Errorf("customerTypesByToken: %w", err)
	}
	if len(existing.CustomerTypesByToken) > 0 {
		return nil
	}

	req := map[string]any{"token": ct.Token, "name": ct.Name}
	var created struct {
		CreateCustomerType struct {
			Token string `json:"token"`
		} `json:"createCustomerType"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateCustomerType,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createCustomerType: %w", err)
	}
	log.Info().Str("token", ct.Token).Msg("created customer type")
	return nil
}

const queryCustomersByToken = `query($tokens:[String!]!){customersByToken(tokens:$tokens){token}}`

const mutationCreateCustomer = `mutation($request:CustomerCreateRequest){createCustomer(request:$request){token}}`

func ensureCustomer(ctx context.Context, rt *Runtime, c CustomerSpec) error {
	var existing struct {
		CustomersByToken []struct {
			Token string `json:"token"`
		} `json:"customersByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryCustomersByToken,
		map[string]any{"tokens": []string{c.Token}}, &existing); err != nil {
		return fmt.Errorf("customersByToken: %w", err)
	}
	if len(existing.CustomersByToken) > 0 {
		return nil
	}

	req := map[string]any{
		"token":             c.Token,
		"name":              c.Name,
		"customerTypeToken": c.CustomerTypeToken,
	}
	var created struct {
		CreateCustomer struct {
			Token string `json:"token"`
		} `json:"createCustomer"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateCustomer,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createCustomer: %w", err)
	}
	log.Info().Str("token", c.Token).Msg("created customer")
	return nil
}

const queryAreaTypesByToken = `query($tokens:[String!]!){areaTypesByToken(tokens:$tokens){token}}`

const mutationCreateAreaType = `mutation($request:AreaTypeCreateRequest){` +
	`createAreaType(request:$request){token}}`

func ensureAreaType(ctx context.Context, rt *Runtime, at AreaTypeSpec) error {
	var existing struct {
		AreaTypesByToken []struct {
			Token string `json:"token"`
		} `json:"areaTypesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryAreaTypesByToken,
		map[string]any{"tokens": []string{at.Token}}, &existing); err != nil {
		return fmt.Errorf("areaTypesByToken: %w", err)
	}
	if len(existing.AreaTypesByToken) > 0 {
		return nil
	}

	req := map[string]any{"token": at.Token, "name": at.Name}
	var created struct {
		CreateAreaType struct {
			Token string `json:"token"`
		} `json:"createAreaType"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateAreaType,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createAreaType: %w", err)
	}
	log.Info().Str("token", at.Token).Msg("created area type")
	return nil
}

const queryAreasByToken = `query($tokens:[String!]!){areasByToken(tokens:$tokens){token}}`

const mutationCreateArea = `mutation($request:AreaCreateRequest){createArea(request:$request){token}}`

func ensureArea(ctx context.Context, rt *Runtime, a AreaSpec) error {
	var existing struct {
		AreasByToken []struct {
			Token string `json:"token"`
		} `json:"areasByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryAreasByToken,
		map[string]any{"tokens": []string{a.Token}}, &existing); err != nil {
		return fmt.Errorf("areasByToken: %w", err)
	}
	if len(existing.AreasByToken) > 0 {
		return nil
	}

	req := map[string]any{
		"token":         a.Token,
		"name":          a.Name,
		"areaTypeToken": a.AreaTypeToken,
	}
	var created struct {
		CreateArea struct {
			Token string `json:"token"`
		} `json:"createArea"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateArea,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createArea: %w", err)
	}
	log.Info().Str("token", a.Token).Msg("created area")
	return nil
}

const queryAssetTypesByToken = `query($tokens:[String!]!){assetTypesByToken(tokens:$tokens){token}}`

const mutationCreateAssetType = `mutation($request:AssetTypeCreateRequest){` +
	`createAssetType(request:$request){token}}`

func ensureAssetType(ctx context.Context, rt *Runtime, at AssetTypeSpec) error {
	var existing struct {
		AssetTypesByToken []struct {
			Token string `json:"token"`
		} `json:"assetTypesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryAssetTypesByToken,
		map[string]any{"tokens": []string{at.Token}}, &existing); err != nil {
		return fmt.Errorf("assetTypesByToken: %w", err)
	}
	if len(existing.AssetTypesByToken) > 0 {
		return nil
	}

	req := map[string]any{"token": at.Token, "name": at.Name}
	var created struct {
		CreateAssetType struct {
			Token string `json:"token"`
		} `json:"createAssetType"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateAssetType,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createAssetType: %w", err)
	}
	log.Info().Str("token", at.Token).Msg("created asset type")
	return nil
}

const queryAssetsByToken = `query($tokens:[String!]!){assetsByToken(tokens:$tokens){token}}`

const mutationCreateAsset = `mutation($request:AssetCreateRequest){createAsset(request:$request){token}}`

func ensureAsset(ctx context.Context, rt *Runtime, a AssetSpec) error {
	var existing struct {
		AssetsByToken []struct {
			Token string `json:"token"`
		} `json:"assetsByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryAssetsByToken,
		map[string]any{"tokens": []string{a.Token}}, &existing); err != nil {
		return fmt.Errorf("assetsByToken: %w", err)
	}
	if len(existing.AssetsByToken) > 0 {
		return nil
	}

	req := map[string]any{
		"token":          a.Token,
		"name":           a.Name,
		"assetTypeToken": a.AssetTypeToken,
	}
	var created struct {
		CreateAsset struct {
			Token string `json:"token"`
		} `json:"createAsset"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateAsset,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createAsset: %w", err)
	}
	log.Info().Str("token", a.Token).Msg("created asset")
	return nil
}

// Both mutation arguments are NON-NULL in the served schema, unlike createArea's, so the
// area documents above are not a template for these: a nullable variable bound to a
// non-null argument is refused at validation. documents_test.go holds them to the schema.
const queryGeoFencesByToken = `query($tokens:[String!]!){geoFencesByToken(tokens:$tokens){token name description geometry}}`

const mutationCreateGeoFence = `mutation($request:GeoFenceCreateRequest!){createGeoFence(request:$request){token}}`

const mutationUpdateGeoFence = `mutation($token:String!,$request:GeoFenceUpdateRequest!){` +
	`updateGeoFence(token:$token,request:$request){token}}`

// ensureGeoFence creates the fence if it is missing and CONVERGES one that differs.
//
// Converged rather than existence-only (areas, assets) because a fence is the one spec
// here whose content is a contract with another process: the scene draws the same
// outline, so a corrected ring left silently stale on every reset would make the two
// disagree with nothing to say so.
//
// Compare-then-write rather than an unconditional update, matching ensureDetectionRule:
// an unchanged fence costs no write, no tier-cap resolution and no updatedAt bump on a
// reset. (The platform itself mints a new fence-set version only when the stored shape
// changes, so a redundant write would not churn versions either; it would only be work.)
// The geometry is compared as JSON VALUES because the stored document is re-rendered by
// the database, with different whitespace and key order.
func ensureGeoFence(ctx context.Context, rt *Runtime, g GeoFenceSpec) error {
	doc, err := g.geometryDocument()
	if err != nil {
		return fmt.Errorf("render geometry: %w", err)
	}
	req := map[string]any{
		"token":       g.Token,
		"name":        g.Name,
		"description": g.Description,
		"geometry":    doc,
	}

	var existing struct {
		GeoFencesByToken []struct {
			Token       string  `json:"token"`
			Name        *string `json:"name"`
			Description *string `json:"description"`
			Geometry    string  `json:"geometry"`
		} `json:"geoFencesByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryGeoFencesByToken,
		map[string]any{"tokens": []string{g.Token}}, &existing); err != nil {
		return fmt.Errorf("geoFencesByToken: %w", err)
	}

	if len(existing.GeoFencesByToken) > 0 {
		cur := existing.GeoFencesByToken[0]
		deref := func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		}
		if deref(cur.Name) == g.Name && deref(cur.Description) == g.Description && sameJSON(cur.Geometry, doc) {
			return nil
		}
		var updated struct {
			UpdateGeoFence struct {
				Token string `json:"token"`
			} `json:"updateGeoFence"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationUpdateGeoFence,
			map[string]any{"token": g.Token, "request": asUpdateRequest(req)}, &updated); err != nil {
			return fmt.Errorf("updateGeoFence: %w", err)
		}
		log.Info().Str("token", g.Token).Msg("updated geofence")
		return nil
	}

	var created struct {
		CreateGeoFence struct {
			Token string `json:"token"`
		} `json:"createGeoFence"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateGeoFence,
		map[string]any{"request": req}, &created); err != nil {
		return fmt.Errorf("createGeoFence: %w", err)
	}
	log.Info().Str("token", g.Token).Msg("created geofence")
	return nil
}

// --- assignments (tracked EntityRelationships) ----------------------------------

const queryEntityRelationshipsByToken = `query($tokens:[String!]!){` +
	`entityRelationshipsByToken(tokens:$tokens){token relationshipType{token} sourceType source{token} targetType target{token}}}`

const mutationCreateEntityRelationships = `mutation($requests:[EntityRelationshipCreateRequest!]!){` +
	`createEntityRelationships(requests:$requests){token}}`

// assignmentRelationshipType is device-management's reserved "assigned"
// EntityRelationshipType token (model/api_membership.go's
// AssignmentRelationshipType) — mirrored here as a literal since dc-simulator
// only ever speaks the wire. Using it auto-provisions the type as tracked=true
// on first use in a tenant, which is what makes a device's assignment targets
// show up as anchors on its events (event_resolver.go's deviceAnchors).
const assignmentRelationshipType = "assigned"

// ensureAssignments create-or-gets every device's rendered Assignment set in
// one batched existence check plus one bulk createEntityRelationships call —
// preferred over per-relationship round-trips per the wire facts (bulk create
// is transactional). Devices with no Assignments (e.g. devicepulse, which
// declares no customers/areas) make this a no-op.
func ensureAssignments(ctx context.Context, rt *Runtime, devices []DeviceInstance) error {
	type pendingAssignment struct {
		deviceToken string
		assignment  Assignment
	}
	var all []pendingAssignment
	for _, d := range devices {
		for _, a := range d.Assignments {
			all = append(all, pendingAssignment{deviceToken: d.Token, assignment: a})
		}
	}
	if len(all) == 0 {
		return nil
	}

	tokens := make([]string, len(all))
	for i, p := range all {
		tokens[i] = p.assignment.RelationshipToken
	}
	var existing struct {
		EntityRelationshipsByToken []struct {
			Token string `json:"token"`
		} `json:"entityRelationshipsByToken"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, queryEntityRelationshipsByToken,
		map[string]any{"tokens": tokens}, &existing); err != nil {
		return fmt.Errorf("entityRelationshipsByToken: %w", err)
	}
	existingTokens := make(map[string]bool, len(existing.EntityRelationshipsByToken))
	for _, r := range existing.EntityRelationshipsByToken {
		existingTokens[r.Token] = true
	}

	var missing []pendingAssignment
	for _, p := range all {
		if !existingTokens[p.assignment.RelationshipToken] {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	requests := make([]map[string]any, len(missing))
	for i, p := range missing {
		requests[i] = map[string]any{
			"token":            p.assignment.RelationshipToken,
			"sourceType":       "device",
			"source":           p.deviceToken,
			"targetType":       p.assignment.TargetType,
			"target":           p.assignment.TargetToken,
			"relationshipType": assignmentRelationshipType,
		}
	}
	var created struct {
		CreateEntityRelationships []struct {
			Token string `json:"token"`
		} `json:"createEntityRelationships"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, mutationCreateEntityRelationships,
		map[string]any{"requests": requests}, &created); err != nil {
		return fmt.Errorf("createEntityRelationships: %w", err)
	}
	log.Info().Int("count", len(missing)).Msg("created assignment relationships")
	return nil
}

// --- dashboards ------------------------------------------------------------------

const queryDashboardByToken = `query($token:String!){dashboard(token:$token){token}}`

const queryDashboardVersions = `query($token:String!){dashboardVersions(token:$token){version}}`

const mutationCreateDashboard = `mutation($request:DashboardCreateRequest!){` +
	`createDashboard(request:$request){token}}`

// expectedUpdatedAt is omitted, so the update is UNCONDITIONAL (no optimistic-
// concurrency precondition) — the sim owns its dashboard and always writes the
// current spec, it isn't reconciling against a concurrent human editor.
//
// 🔴 THE UPDATE TAKES A DIFFERENT INPUT FROM THE CREATE, and it carries no `token`.
// updateDashboard is a partial update: the mutation's own `token` argument names the
// dashboard, and a second one in the payload would be an undeclared field the schema
// REFUSES (the unknown-input-field guard), so reusing the create request map here
// would fail every sync rather than silently doing the wrong thing.
const mutationUpdateDashboard = `mutation($token:String!,$request:DashboardUpdateRequest!){` +
	`updateDashboard(token:$token,request:$request){token}}`

const mutationPublishDashboard = `mutation($token:String!){publishDashboard(token:$token){version{version} dashboard{publishedVersion}}}`

// ensureDashboard makes a dashboard match the spec (create-or-UPDATE the draft),
// then publishes it if it has no published version yet. Updating rather than
// create-or-getting is deliberate: createDashboard is create-or-get, so a
// pre-existing dashboard (e.g. from an earlier sim run, or one left behind because
// deleting the tenant does not yet cascade dashboard-management rows) would keep its
// stale definition forever and a changed sim spec — a new layout, the fill-area
// grid-schema cutover — would silently never reach the viewer. The console renders
// the mutable DRAFT, so syncing the draft is what makes the current spec visible;
// the publish gate only ensures at least one published version exists (publishing
// on every run would pile up redundant versions since publish does not de-dup).
func ensureDashboard(ctx context.Context, rt *Runtime, ds DashboardSpec) error {
	if err := ensureDashboardContent(ctx, rt, ds); err != nil {
		return err
	}
	return ensureDashboardShared(ctx, rt, ds)
}

const mutationShareDashboard = `mutation($token:String!,$anchors:[ScopeAnchorInput!]!){` +
	`shareDashboard(token:$token,anchors:$anchors){token}}`

// ensureDashboardShared shares the dashboard with the customers the spec names. The mutation
// replaces the whole list, so it converges by itself and a re-run repairs a share someone removed.
func ensureDashboardShared(ctx context.Context, rt *Runtime, ds DashboardSpec) error {
	if len(ds.SharedWithCustomers) == 0 {
		return nil
	}
	anchors := make([]map[string]any, 0, len(ds.SharedWithCustomers))
	for _, c := range ds.SharedWithCustomers {
		anchors = append(anchors, map[string]any{"kind": scopeKindCustomer, "token": c})
	}
	var out struct {
		ShareDashboard struct {
			Token string `json:"token"`
		} `json:"shareDashboard"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DashboardMgmtGraphQL, mutationShareDashboard,
		map[string]any{"token": ds.Token, "anchors": anchors}, &out); err != nil {
		return fmt.Errorf("shareDashboard: %w", err)
	}
	log.Info().Str("token", ds.Token).Strs("customers", ds.SharedWithCustomers).Msg("shared dashboard")
	return nil
}

func ensureDashboardContent(ctx context.Context, rt *Runtime, ds DashboardSpec) error {
	var existing struct {
		Dashboard *struct {
			Token string `json:"token"`
		} `json:"dashboard"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DashboardMgmtGraphQL, queryDashboardByToken,
		map[string]any{"token": ds.Token}, &existing); err != nil {
		return fmt.Errorf("dashboard: %w", err)
	}
	req := map[string]any{
		"token":       ds.Token,
		"name":        ds.Name,
		"description": ds.Description,
		"definition":  ds.Definition,
	}
	// The update input is the create one WITHOUT the token. Every field is named on
	// purpose: the sim converges a dashboard onto its spec, so "leave it alone" is
	// never what it means — a field omitted here would keep whatever an earlier run or
	// a human editor left behind, which is the drift ensureDashboard exists to end.
	updateReq := map[string]any{
		"name":        ds.Name,
		"description": ds.Description,
		"definition":  ds.Definition,
	}
	if existing.Dashboard == nil {
		var created struct {
			CreateDashboard struct {
				Token string `json:"token"`
			} `json:"createDashboard"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DashboardMgmtGraphQL, mutationCreateDashboard,
			map[string]any{"request": req}, &created); err != nil {
			return fmt.Errorf("createDashboard: %w", err)
		}
		log.Info().Str("token", ds.Token).Msg("created dashboard")
	} else {
		var updated struct {
			UpdateDashboard struct {
				Token string `json:"token"`
			} `json:"updateDashboard"`
		}
		if err := rt.Session.Query(ctx, rt.Endpoints.DashboardMgmtGraphQL, mutationUpdateDashboard,
			map[string]any{"token": ds.Token, "request": updateReq}, &updated); err != nil {
			return fmt.Errorf("updateDashboard: %w", err)
		}
		log.Info().Str("token", ds.Token).Msg("updated dashboard")
	}

	var versions struct {
		DashboardVersions []struct {
			Version int `json:"version"`
		} `json:"dashboardVersions"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DashboardMgmtGraphQL, queryDashboardVersions,
		map[string]any{"token": ds.Token}, &versions); err != nil {
		return fmt.Errorf("dashboardVersions: %w", err)
	}
	if len(versions.DashboardVersions) > 0 {
		return nil
	}

	var published struct {
		PublishDashboard struct {
			Version struct {
				Version int `json:"version"`
			} `json:"version"`
			Dashboard struct {
				PublishedVersion *int `json:"publishedVersion"`
			} `json:"dashboard"`
		} `json:"publishDashboard"`
	}
	if err := rt.Session.Query(ctx, rt.Endpoints.DashboardMgmtGraphQL, mutationPublishDashboard,
		map[string]any{"token": ds.Token}, &published); err != nil {
		return fmt.Errorf("publishDashboard: %w", err)
	}
	// Publishing activates: the pointer viewers are served must now name the version
	// just minted, or the dashboard is "published" yet serves nothing.
	if pv := published.PublishDashboard.Dashboard.PublishedVersion; pv == nil || *pv != published.PublishDashboard.Version.Version {
		return fmt.Errorf("publishDashboard %q minted version %d but the published pointer is %v",
			ds.Token, published.PublishDashboard.Version.Version, pv)
	}
	log.Info().Str("token", ds.Token).Int("version", published.PublishDashboard.Version.Version).
		Msg("published dashboard")
	return nil
}

// asUpdateRequest turns a create request into an update request by dropping the token.
//
// 🔴 THE DROP IS REQUIRED, NOT TIDINESS. These three mutations take a dedicated
// *UpdateRequest input which has no `token` member: the mutation's own argument names the
// record, and an update cannot move it. Sending the create shape now fails the schema's
// unknown-input-field check — which is the right direction to fail in, but only because
// the check exists; without it the server would silently drop the field and the ensure
// paths would look correct while being one silent difference away from wrong.
//
// The rest of the map is sent unchanged. Under three-state semantics that makes each of
// these a FULL restatement — every field the bootstrap knows about is named — which is
// exactly what an ensure path wants: it is converging the draft on what the scenario
// declares, not editing one field of it.
func asUpdateRequest(req map[string]any) map[string]any {
	out := make(map[string]any, len(req))
	for k, v := range req {
		if k == "token" {
			continue
		}
		out[k] = v
	}
	return out
}
