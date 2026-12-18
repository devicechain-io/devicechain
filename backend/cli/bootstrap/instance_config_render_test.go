// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/streams"
	"helm.sh/helm/v3/pkg/chart"
)

// The chart writes the instance configuration as a JSON blob into a Secret, and the
// chart and the Go struct are joined by nothing but spelling: rename a field, or mistype
// a key in values.yaml, and the value the operator wrote binds to nothing.
//
// A key that is not a field is now REFUSED — the services load this document through the
// strict decode, and validateRenderedInstanceConfig runs that same loader here — so the
// silent-discard half of that is closed at the loader. What the loader cannot see is a
// key that binds to the WRONG field, or a chart literal that has drifted away from the
// constant it duplicates: both decode perfectly and deliver a number nobody chose. That
// is what these tests measure, by rendering the real embedded chart through the real Helm
// engine and reading the values off the decoded struct.
//
// They decode the rendered document PERMISSIVELY and without defaults, deliberately: the
// question here is what the chart delivered, and both strictness and defaulting would
// answer a different one.

// renderInstanceConfigFromChart renders the chart and decodes the instance document it
// produces the way an OBSERVER wants it: permissively, and without defaults.
//
// It is a test helper rather than production code because production has exactly one way
// to read this document — core.LoadConfiguration, which is strict and defaults — and a
// second, laxer reader living next to it would be an invitation to use the wrong one.
// The laxness is the point here and only here: a strict decode would report a key that
// binds to nothing as an error, and this is the one place that wants to see the resulting
// zero on the FIELD instead, next to the field that should have received it.
func renderInstanceConfigFromChart(ctx context.Context, ch *chart.Chart, vals map[string]interface{}) (*config.InstanceConfiguration, error) {
	raw, err := renderInstanceConfigDocument(ctx, ch, vals)
	if err != nil || raw == nil {
		return nil, err
	}
	cfg := &config.InstanceConfiguration{}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("decoding rendered instance config: %w", err)
	}
	return cfg, nil
}

// renderInstanceConfig renders the embedded chart with the given
// infrastructure.nats overrides and returns the decoded instance configuration
// from the rendered Secret. Pass nil to render the chart's own defaults.
//
// It deliberately does NOT call ApplyDefaults: the whole point is to observe what
// the chart actually delivered, and ApplyDefaults would paper over a discarded key
// by filling the field back in with the very default the test is trying to
// distinguish from.
func renderInstanceConfig(t *testing.T, natsOverrides map[string]interface{}) *config.InstanceConfiguration {
	t.Helper()

	infra := map[string]interface{}{
		// The chart refuses to render a profile carrying a secret-store area without
		// a root key (ADR-059). dcctl mints a real one; a throwaway is fine here since
		// nothing decrypts anything.
		"secrets": map[string]interface{}{
			"rootKey": base64.StdEncoding.EncodeToString(make([]byte, 32)),
		},
	}
	if natsOverrides != nil {
		infra["nats"] = natsOverrides
	}
	vals := map[string]interface{}{
		"instance": map[string]interface{}{
			"id":     "dctest",
			"config": map[string]interface{}{"infrastructure": infra},
		},
	}

	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatalf("loading embedded chart: %v", err)
	}
	cfg, err := renderInstanceConfigFromChart(t.Context(), ch, vals)
	if err != nil {
		t.Fatalf("rendering instance config: %v", err)
	}
	if cfg == nil {
		t.Fatal("no rendered Secret carried an `instance` key: the instance config " +
			"never reached a pod, so nothing below is measuring the chart")
	}
	return cfg
}

// Every JetStream ceiling the chart states must survive the round trip into the
// Go struct, and must land on the field it names.
//
// A zero here is the failure this test exists for: it means the rendered JSON
// carried a key the struct does not have, so the value was dropped on the floor.
// Comparing against the platform default at the same time catches the second half
// — the chart's literal drifting away from the constant it duplicates, which is a
// hand-maintained mirror of exactly the kind core/streams and core/kv exist to
// eliminate.
func TestChartJetStreamCeilingsReachTheStruct(t *testing.T) {
	t.Parallel()
	cfg := renderInstanceConfig(t, nil)
	n := cfg.Infrastructure.Nats

	for _, tc := range []struct {
		key       string
		got, want int64
	}{
		{"streamMaxBytes", n.StreamMaxBytes, config.DefaultStreamMaxBytes},
		{"streamMaxBytesCold", n.StreamMaxBytesCold, config.DefaultStreamMaxBytesCold},
		{"mqttStoreMaxBytes", n.MqttStoreMaxBytes, config.DefaultMqttStoreMaxBytes},
		{"mqttQoS2StoreMaxBytes", n.MqttQoS2StoreMaxBytes, config.DefaultMqttQoS2StoreMaxBytes},
		{"kvCacheMaxBytes", n.KvCacheMaxBytes, config.DefaultKvCacheMaxBytes},
		{"kvStateMaxBytes", n.KvStateMaxBytes, config.DefaultKvStateMaxBytes},
		{"streamRunwayMinutes", int64(n.StreamRunwayMinutes), config.DefaultStreamRunwayMinutes},
	} {
		if tc.got == 0 {
			t.Errorf("%s decoded as 0: the chart's key does not match the Go field, so "+
				"the rendered value was silently discarded and the service will run on "+
				"its built-in default no matter what an operator writes", tc.key)
			continue
		}
		if tc.got != tc.want {
			t.Errorf("%s = %d, platform default is %d: the chart literal and the Go "+
				"constant have drifted apart", tc.key, tc.got, tc.want)
		}
	}
}

// A value an operator overrides must actually arrive — the property the compact
// preset depends on entirely. The test above would pass even if the chart ignored
// user values completely, since its expected numbers ARE the defaults; this is the
// half that proves the override path works.
func TestChartOverriddenCeilingsReachTheStruct(t *testing.T) {
	t.Parallel()
	const (
		wantHot     int64 = 64 << 20
		wantCold    int64 = 16 << 20
		wantKvCache int64 = 8 << 20
	)
	cfg := renderInstanceConfig(t, map[string]interface{}{
		"streamMaxBytes":     wantHot,
		"streamMaxBytesCold": wantCold,
		"kvCacheMaxBytes":    wantKvCache,
	})
	n := cfg.Infrastructure.Nats

	if n.StreamMaxBytes != wantHot {
		t.Errorf("streamMaxBytes = %d, want %d", n.StreamMaxBytes, wantHot)
	}
	if n.StreamMaxBytesCold != wantCold {
		t.Errorf("streamMaxBytesCold = %d, want %d", n.StreamMaxBytesCold, wantCold)
	}
	if n.KvCacheMaxBytes != wantKvCache {
		t.Errorf("kvCacheMaxBytes = %d, want %d", n.KvCacheMaxBytes, wantKvCache)
	}
	// The keys NOT overridden must survive the deep merge rather than being
	// replaced wholesale by the override map — the failure mode where setting one
	// nats key zeroes the rest of the block.
	if n.KvStateMaxBytes != config.DefaultKvStateMaxBytes {
		t.Errorf("kvStateMaxBytes = %d after overriding its siblings, want the chart "+
			"default %d: the override replaced the nats block instead of merging into it",
			n.KvStateMaxBytes, config.DefaultKvStateMaxBytes)
	}
	if n.Hostname == "" {
		t.Error("nats hostname was lost by the override merge")
	}
}

// The reservation the chart actually delivers must fit the JetStream store the
// PV the chart is deployed against actually provides.
//
// core/config already pins this arithmetic, but against values it computes for
// itself. This asserts it across the seam between the two halves of the
// deployment — Helm states the ceilings, OpenTofu sizes the volume, and nothing
// but this test reads both. That seam is where the crashloop comes from: the
// budget is only ever violated by what the chart rendered against the volume tofu
// provisioned, never by what the Go defaults say.
//
// Both sides are read from the shipped artifacts rather than restated here. An
// earlier draft of this test summed via StreamMaxBytesFor/KvMaxBytesFor and
// compared against a hardcoded 12Gi, which made it unfalsifiable in both
// directions at once: those accessors fall back to the Go default on a zero, so a
// chart that dropped every key would compute the same total, and a hardcoded
// ceiling cannot notice the PV shrinking underneath it. Both halves have to come
// from the artifact for the comparison to mean anything.
func TestRenderedReservationFitsTheJetStreamStore(t *testing.T) {
	t.Parallel()
	cfg := renderInstanceConfig(t, nil)
	n := cfg.Infrastructure.Nats

	// Every ceiling must have arrived from the chart. Without this the sum below
	// silently measures the Go defaults instead: StreamMaxBytesFor and
	// KvMaxBytesFor both substitute the platform default for a zero, so a chart
	// that delivered nothing at all would produce an identical — and passing —
	// total.
	for _, f := range []struct {
		key string
		got int64
	}{
		{"streamMaxBytes", n.StreamMaxBytes},
		{"streamMaxBytesCold", n.StreamMaxBytesCold},
		{"mqttStoreMaxBytes", n.MqttStoreMaxBytes},
		{"mqttQoS2StoreMaxBytes", n.MqttQoS2StoreMaxBytes},
		{"kvCacheMaxBytes", n.KvCacheMaxBytes},
		{"kvStateMaxBytes", n.KvStateMaxBytes},
	} {
		if f.got <= 0 {
			t.Fatalf("%s did not arrive from the chart: the sum below would fall back "+
				"to the Go default and measure nothing about the deployment", f.key)
		}
	}

	var reserved int64
	for _, s := range streams.Suffixes() {
		reserved += n.StreamMaxBytesFor(s)
	}
	reserved += n.MqttStoreReservation()
	reserved += n.KvReservation()

	maxFileStore := shippedMaxFileStore(t)
	if reserved > maxFileStore {
		t.Errorf("the chart's ceilings reserve %d B against the %d B store the shipped "+
			"PV provides: a fresh bring-up crashloops with \"insufficient storage "+
			"resources available\"", reserved, maxFileStore)
	}
	// L5: with infrastructure.nats.mqttFailClosed on, the message store takes the capture
	// stream's ceiling instead of the safety cap, and the capture stream keeps its own. It is
	// turned on the way dcctl turns it on -- through the State's choice (--mqtt-fail-closed),
	// rendered by the chart -- so what is measured is the document an operator who asked for it
	// gets, on the ceilings the chart rendered.
	onSt := compactState(false)
	onSt.MqttFailClosed = boolPtr(true)
	on := renderFromState(t, onSt).Infrastructure.Nats
	if !on.MqttFailClosed {
		t.Fatal("--mqtt-fail-closed did not reach the rendered document, so the 'on' reservation below measures nothing")
	}
	onReserved := reserved - cfg.Infrastructure.Nats.MqttStoreReservation() + on.MqttStoreReservation()
	if onReserved <= reserved {
		t.Fatalf("premise: with mqttFailClosed on the reservation grows (%d B, from %d B)", onReserved, reserved)
	}
	if onReserved > maxFileStore {
		t.Errorf("with mqttFailClosed on the chart's ceilings reserve %d B against the %d B store the shipped "+
			"PV provides: a fresh bring-up with the setting on crashloops", onReserved, maxFileStore)
	}
	if kv.Count(kv.Cache) == 0 || len(streams.Suffixes()) == 0 {
		t.Fatal("an inventory is empty — the sum above is vacuous")
	}
}

// shippedMaxFileStore is the JetStream store ceiling the shipped OpenTofu
// actually provisions, read from the embedded infrastructure config.
//
// It is read rather than restated because the alternative had already gone wrong:
// the PV magnitude was hand-copied into three separate places, and a test holding
// its own copy keeps asserting against the old volume after the real one changes —
// passing loudest exactly when the PV shrinks, which is the change most likely to
// break the budget. That matters immediately: the compact preset drops this PV,
// and a hardcoded ceiling would wave it through.
//
// The derivation must match modules/nats/main.tf exactly. It is NOT 90% of the
// size: the module splits the value into magnitude and unit, floors 90% of the
// MAGNITUDE, and reattaches the unit — so 12Gi yields floor(12 * 0.9) = 10 ->
// "10Gi", not 10.8Gi. Modelling it as a true 90% would overstate the real ceiling
// by 819 MiB and hand this test headroom that does not exist.
func shippedMaxFileStore(t *testing.T) int64 {
	t.Helper()

	raw, err := fs.ReadFile(assets.OpenTofuInstance(), "variables.tf")
	if err != nil {
		t.Fatalf("reading embedded variables.tf: %v", err)
	}
	// The `default` immediately following the nats_jetstream_storage declaration.
	decl := regexp.MustCompile(`(?s)variable\s+"nats_jetstream_storage"\s*\{.*?default\s*=\s*"([0-9]+)([A-Za-z]+)"`)
	m := decl.FindSubmatch(raw)
	if m == nil {
		t.Fatal("could not find the nats_jetstream_storage default in the embedded " +
			"variables.tf: this test can no longer see the PV it is checking against, " +
			"so it must fail rather than assume one")
	}
	magnitude, err := strconv.ParseInt(string(m[1]), 10, 64)
	if err != nil {
		t.Fatalf("parsing PV magnitude %q: %v", m[1], err)
	}

	units := map[string]int64{"Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40}
	unit, ok := units[string(m[2])]
	if !ok {
		t.Fatalf("PV unit %q is not one this test knows how to convert; add it rather "+
			"than letting the comparison silently use the wrong scale", m[2])
	}
	// floor(90% of the MAGNITUDE), unit reattached — see the doc comment.
	return (magnitude * 9 / 10) * unit
}

// dcctl must reject a config the services would refuse, before it starts waiting
// on workloads.
//
// The services already fail closed on this — but everything after the install call
// waits on readiness, so a rejected config never reaches the operator AS a config
// error. It reaches them as a ten-minute timeout whose real cause is in the logs of
// pods that have already been replaced. The gate does not add a rule; it moves an
// existing rule's verdict to where someone can act on it.
func TestBootstrapRejectsAConfigTheServicesWouldRefuse(t *testing.T) {
	t.Parallel()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatalf("loading embedded chart: %v", err)
	}
	vals := func(nats map[string]interface{}) map[string]interface{} {
		infra := map[string]interface{}{
			"secrets": map[string]interface{}{
				"rootKey": base64.StdEncoding.EncodeToString(make([]byte, 32)),
			},
		}
		// A nil value here would not mean "no override" — Helm reads an explicit null
		// as DELETE THIS KEY, which would strip the chart's whole nats block
		// (hostname and port included) and make the gate reject for the wrong reason.
		if nats != nil {
			infra["nats"] = nats
		}
		return map[string]interface{}{
			"instance": map[string]interface{}{
				"id":     "dctest",
				"config": map[string]interface{}{"infrastructure": infra},
			},
		}
	}

	// The realistic mistake: lowering the hot bound for a small deployment and
	// leaving the cold one at its default, which silently makes the control-plane
	// streams the largest on disk.
	err = validateRenderedInstanceConfig(t.Context(), ch, vals(map[string]interface{}{
		"streamMaxBytes": int64(64 << 20),
	}), nil)
	if err == nil {
		t.Fatal("a half-lowered stream bound passed the bootstrap gate: the operator " +
			"will learn about it as a readiness timeout instead")
	}
	if !strings.Contains(err.Error(), "streamMaxBytesCold") {
		t.Errorf("error %q does not name the offending key, which is the whole reason "+
			"to check here rather than let the pods report it", err)
	}

	// The counterweight. A gate that rejects a good configuration is worse than the
	// timeout it replaces, because it fails a bring-up that would have succeeded.
	if err := validateRenderedInstanceConfig(t.Context(), ch, vals(map[string]interface{}{
		"streamMaxBytes":     int64(64 << 20),
		"streamMaxBytesCold": int64(16 << 20),
	}), nil); err != nil {
		t.Errorf("a correctly lowered pair was rejected: %v", err)
	}
	if err := validateRenderedInstanceConfig(t.Context(), ch, vals(nil), nil); err != nil {
		t.Errorf("the chart's own defaults were rejected: %v", err)
	}

	// A log level the services do not know. The chart passes the value through
	// untouched, so this is the only check between the operator's typo and a
	// crash-looping instance.
	withLevel := func(level string) map[string]interface{} {
		v := vals(nil)
		infra := v["instance"].(map[string]interface{})["config"].(map[string]interface{})["infrastructure"].(map[string]interface{})
		infra["logging"] = map[string]interface{}{"level": level}
		return v
	}
	err = validateRenderedInstanceConfig(t.Context(), ch, withLevel("verbose"), nil)
	if err == nil {
		t.Fatal("an unknown log level passed the bootstrap gate")
	}
	if !strings.Contains(err.Error(), "infrastructure.logging.level") {
		t.Errorf("error %q does not name the log level key", err)
	}
	if err := validateRenderedInstanceConfig(t.Context(), ch, withLevel("debug"), nil); err != nil {
		t.Errorf("a valid log level was rejected: %v", err)
	}
}

// The gate has to be WIRED, not merely present.
//
// The test above exercises validateRenderedInstanceConfig directly, which means it
// passes just as happily when helmInstall never calls it — the function is not the
// risky part, the call site is. This drives the real helmInstall and asserts the
// failure it reports is the config verdict rather than anything downstream, which
// is only true if the check runs where it was put: before the install starts
// waiting on a cluster.
//
// The lever is the secret-store root key. The chart's own guard only checks that
// one is PRESENT (templates/_helpers.tpl), so a malformed key renders cleanly and
// is caught by config.Validate — reaching the gate through State exactly as a real
// bootstrap would.
func TestHelmInstallChecksTheConfigBeforeTouchingTheCluster(t *testing.T) {
	t.Parallel()
	st := &State{
		Instance: "dctest",
		Profile:  "default",
		// Deliberately unreachable. If the gate does not run first, the error we get
		// back will be about this rather than about the config.
		KubeContext:   "dc-nonexistent-context-for-test",
		ImageRegistry: DefaultImageRegistry,
		ImageVersion:  "v0.0.0-test",
		Values: map[string]string{
			"secretsRootKey": "this is not valid base64 !!!",
			"ingressHost":    "localhost",
		},
	}

	err := helmInstall(t.Context(), st)
	if err == nil {
		t.Fatal("helmInstall accepted a malformed secret-store root key")
	}
	if !strings.Contains(err.Error(), "the instance configuration this deploy would render") {
		t.Errorf("helmInstall failed with %q, not the config verdict: the gate either "+
			"does not run or does not run before the cluster work, which is the only "+
			"thing that makes it better than a readiness timeout", err)
	}
}

// 🔴 THE COUNTERWEIGHT TO THE STRICT DECODE, and the one that matters most.
//
// The services refuse an instance document carrying a key that is not a field. That is
// only safe while the document THIS CHART RENDERS is not such a document — and a chart
// whose own output the platform refuses would be discovered on somebody's install, with
// every pod in the instance crash-looping on a key the chart itself wrote.
//
// It renders the real embedded chart and runs the services' own loader over the result,
// at the chart's defaults and at a configuration that sets essentially everything an
// operator can set. The second half is not decoration: values.yaml is a DEEP MERGE base,
// so a key the chart ships as a default survives into every operator's document whether
// they wrote it or not, and the failure this catches is one shipped key, not one written
// key.
func TestChartRenderedInstanceConfigLoadsThroughTheServiceLoader(t *testing.T) {
	t.Parallel()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatalf("loading embedded chart: %v", err)
	}
	rootKey := base64.StdEncoding.EncodeToString(make([]byte, 32))

	t.Run("at the chart's defaults", func(t *testing.T) {
		vals := map[string]interface{}{
			"instance": map[string]interface{}{
				"id": "dctest",
				"config": map[string]interface{}{
					"infrastructure": map[string]interface{}{
						"secrets": map[string]interface{}{"rootKey": rootKey},
					},
				},
			},
		}
		if err := validateRenderedInstanceConfig(t.Context(), ch, vals, nil); err != nil {
			t.Errorf("the chart's own default document does not load: %v", err)
		}
	})

	// Everything an operator can put in this document, at once: every cross-service
	// coordinate, both credential blocks, all the ceilings, the egress allowance, the
	// object store, the shutdown budget, the log level and both persistence stores. The profile is
	// `full` so the ai-inference coordinate is not filtered back out of the render.
	t.Run("fully populated", func(t *testing.T) {
		vals := map[string]interface{}{
			"profile": "full",
			// mcp (in `full`) derives its resource URL from the ingress, and refuses to
			// render without one.
			"ingress":                       map[string]interface{}{"enabled": true, "host": "dc.example.com"},
			"shutdownDrainSeconds":          10,
			"terminationGracePeriodSeconds": 60,
			"instance": map[string]interface{}{
				"id":                  "dctest",
				"areaDatabaseSecrets": namedAreaLoginSecrets("dctest"),
				"config": map[string]interface{}{
					"infrastructure": map[string]interface{}{
						"nats": map[string]interface{}{
							"hostname": "dc-nats.dc-system", "port": 4222,
							"streamReplicas":        3,
							"streamMaxBytes":        int64(2 << 30),
							"streamMaxBytesCold":    int64(256 << 20),
							"streamMaxMsgs":         int64(9_000_000),
							"streamMaxMsgSize":      int64(2 << 20),
							"mqttStoreMaxBytes":     int64(512 << 20),
							"mqttQoS2StoreMaxBytes": int64(128 << 20),
							"kvCacheMaxBytes":       int64(128 << 20),
							"kvStateMaxBytes":       int64(256 << 20),
							"tls":                   map[string]interface{}{"enabled": false, "ca": ""},
							"auth": map[string]interface{}{
								"user": "dc_service", "password": "p",
								"sysUser": "dc_sys", "sysPassword": "p",
								"calloutIssuerPublic": "A",
							},
						},
						"metrics":          map[string]interface{}{"enabled": true},
						"graphql":          map[string]interface{}{"maxSubscriptionMessageBytes": int64(8 << 20)},
						"tracing":          map[string]interface{}{"enabled": true, "protocol": "grpc", "endpoint": "collector:4317", "insecure": true, "samplingRatio": 0.25},
						"logging":          map[string]interface{}{"level": "debug"},
						"userManagement":   map[string]interface{}{"hostname": "user-management", "port": 8080},
						"deviceManagement": map[string]interface{}{"hostname": "device-management", "port": 8080},
						"eventProcessing":  map[string]interface{}{"hostname": "event-processing", "port": 8080},
						"deviceState":      map[string]interface{}{"hostname": "device-state", "port": 8080},
						"commandDelivery":  map[string]interface{}{"hostname": "command-delivery", "port": 8080},
						"aiInference":      map[string]interface{}{"hostname": "ai-inference", "port": 8080},
						"serviceAuth":      map[string]interface{}{"secret": "svc"},
						"secrets": map[string]interface{}{
							"backend": "postgres", "kekProvider": "instance", "rootKey": rootKey,
						},
						"egress": map[string]interface{}{
							"allowedDestinations":    []interface{}{"10.42.0.17/32"},
							"devAllowedDestinations": []interface{}{"192.168.1.0/24"},
						},
						"blob": map[string]interface{}{
							"backend": "s3", "directory": "", "bucket": "b", "region": "r",
							"endpoint": "https://minio.example.com", "usePathStyle": true,
						},
					},
					"persistence": map[string]interface{}{
						"rdb": map[string]interface{}{
							"type": "postgres95",
							"configuration": map[string]interface{}{
								"hostname": "h", "port": 5432, "maxConnections": 20,
								"username": "u", "password": "p",
							},
						},
						"tsdb": map[string]interface{}{
							"type": "timescaledb",
							"configuration": map[string]interface{}{
								"hostname": "h", "port": 5432, "maxConnections": 20,
								"username": "u", "password": "p",
							},
						},
					},
				},
			},
		}
		if err := validateRenderedInstanceConfig(t.Context(), ch, vals, nil); err != nil {
			t.Errorf("a fully-populated operator configuration does not load: %v", err)
		}
	})
}

func TestUpgradeRenderRefusesRemovedAreaKeys(t *testing.T) {
	for _, tc := range []struct {
		area, key, remedy string
		value             any
	}{
		{"event-processing", "MaxEventFutureSkewSeconds", "functionalAreas.device-management.config.maxEventFutureSkewSeconds", 600},
		{"event-sources", "InboundEventBatching", "no replacement setting", map[string]any{"maxBatchSize": 100}},
		{"event-sources", "MaxReadingsPerMessage", "256 readings per event", 5000},
	} {
		t.Run(tc.key, func(t *testing.T) {
			st := compactState(false)
			st.ValuesOverlay = map[string]interface{}{
				"functionalAreas": map[string]interface{}{
					tc.area: map[string]interface{}{"config": map[string]interface{}{tc.key: tc.value}},
				},
			}
			err := precheckValuesOverlay(t.Context(), st)
			path := "functionalAreas." + tc.area + ".config." + tc.key
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.remedy) {
				t.Fatalf("expected render to refuse %s with its remedy, got %v", path, err)
			}
		})
	}
}
