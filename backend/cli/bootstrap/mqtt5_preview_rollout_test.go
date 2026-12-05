// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// previewRender renders the shipped chart with the given mqtt5Preview values and returns each
// area Deployment's environment, and whether the listener Deployment was rendered.
func previewRender(t *testing.T, preview map[string]interface{}) (map[string]map[string]interface{}, bool, error) {
	t.Helper()
	vals := helmValues(boundState(t))
	setValue(vals, "instance.config.infrastructure.nats.mqttFailClosed", true)
	for k, v := range preview {
		setValue(vals, "mqtt5Preview."+k, v)
	}
	docs, err := renderChartDocsE(t, shippedChart(t), vals)
	if err != nil {
		return nil, false, err
	}
	envs := map[string]map[string]interface{}{}
	listener := false
	for _, doc := range docs {
		if doc["kind"] != "Deployment" {
			continue
		}
		name, _, _ := unstructured.NestedString(doc, "metadata", "name")
		listener = listener || name == "dc-mqtt5-frontend"
		envs[name] = containerEnv(doc)
	}
	return envs, listener, nil
}

func areaEnv(t *testing.T, envs map[string]map[string]interface{}, area string) map[string]interface{} {
	t.Helper()
	for name, env := range envs {
		if strings.HasSuffix(name, area) {
			return env
		}
	}
	t.Fatalf("no %s Deployment rendered", area)
	return nil
}

// The queue caps reach event-sources, the provisioner, from the chart: and only as environment
// variables, which a pod of the previous release ignores during a roll. Drain turns the listener
// off and tells event-sources to keep handing off; it is refused together with enabled.
func TestPreviewChartCarriesQueueCapsAndDrain(t *testing.T) {
	envs, listener, err := previewRender(t, map[string]interface{}{"enabled": true,
		"queues": map[string]interface{}{"maxBytes": 134217728, "maxMessages": 5000}})
	require.NoError(t, err)
	require.True(t, listener)
	es := areaEnv(t, envs, "event-sources")
	require.Equal(t, "true", es["DC_MQTT5_PREVIEW_ENABLED"])
	require.Equal(t, "134217728", es["DC_MQTT5_QUEUE_MAX_BYTES"])
	require.Equal(t, "5000", es["DC_MQTT5_QUEUE_MAX_MESSAGES"])
	require.NotContains(t, es, "DC_MQTT5_PREVIEW_DRAIN")
	require.NotContains(t, areaEnv(t, envs, "device-management"), "DC_MQTT5_QUEUE_MAX_BYTES")

	envs, listener, err = previewRender(t, map[string]interface{}{"enabled": true})
	require.NoError(t, err)
	require.True(t, listener)
	es = areaEnv(t, envs, "event-sources")
	require.Equal(t, "67108864", es["DC_MQTT5_QUEUE_MAX_BYTES"], "the chart's default cap")
	require.Equal(t, "100000", es["DC_MQTT5_QUEUE_MAX_MESSAGES"])

	envs, listener, err = previewRender(t, map[string]interface{}{"enabled": false, "drain": true})
	require.NoError(t, err)
	require.False(t, listener, "a draining instance runs no listener")
	es = areaEnv(t, envs, "event-sources")
	require.Equal(t, "true", es["DC_MQTT5_PREVIEW_DRAIN"])
	require.NotContains(t, es, "DC_MQTT5_PREVIEW_ENABLED")
	require.NotContains(t, areaEnv(t, envs, "device-management"), "DC_MQTT5_PREVIEW_DRAIN")

	_, _, err = previewRender(t, map[string]interface{}{"enabled": true, "drain": true})
	require.ErrorContains(t, err, "mqtt5Preview.drain")

	envs, _, err = previewRender(t, nil)
	require.NoError(t, err)
	for _, key := range []string{"DC_MQTT5_PREVIEW_ENABLED", "DC_MQTT5_PREVIEW_DRAIN", "DC_MQTT5_QUEUE_MAX_BYTES"} {
		require.NotContains(t, areaEnv(t, envs, "event-sources"), key, "Preview off by default")
	}
}

// 🔴 THE OLD-POD RULE. The instance configuration document every pod loads, the previous
// release's included, must not change when the Preview is turned on, sized or drained: that
// document's loader refuses keys it does not know, and an old pod restarted mid-roll would stop.
func TestPreviewSettingsNeverReachTheInstanceConfiguration(t *testing.T) {
	render := func(preview map[string]interface{}) []byte {
		vals := helmValues(boundState(t))
		setValue(vals, "instance.config.infrastructure.nats.mqttFailClosed", true)
		for k, v := range preview {
			setValue(vals, "mqtt5Preview."+k, v)
		}
		doc, err := renderInstanceConfigDocument(t.Context(), shippedChart(t), vals)
		require.NoError(t, err)
		return doc
	}
	off := render(nil)
	require.NotEmpty(t, off)
	require.Equal(t, string(off), string(render(map[string]interface{}{"enabled": true,
		"queues": map[string]interface{}{"maxBytes": 134217728, "maxMessages": 5000}})))
	require.Equal(t, string(off), string(render(map[string]interface{}{"drain": true})))
	require.NotContains(t, strings.ToLower(string(off)), "mqtt5")
}

// A draining broker keeps event-sources' readers and the fence around the queues, and carries no
// listener login; an instance with the Preview off carries neither.
func TestPreviewDrainBrokerPermissions(t *testing.T) {
	read := func(mode mqtt5PreviewBroker) map[string]natsauth.Permissions {
		doc, err := brokerPermissionsJSON("acme", false, nil, mode, false)
		require.NoError(t, err)
		var users map[string]map[string]natsauth.Permissions
		require.NoError(t, json.Unmarshal([]byte(doc), &users))
		return users[natsauth.AppAccount]
	}
	pull := "$JS.API.CONSUMER.MSG.NEXT." + messaging.MQTT5QueueStream("acme", messaging.MQTT5LaneEvents) + ".*"
	worker := natsauth.LoginUser("event-sources")
	drain := read(mqtt5BrokerDrain)
	require.NotContains(t, drain, natsauth.MQTT5FrontendUser)
	require.Contains(t, drain[worker].Publish.Allow, pull)
	require.Contains(t, drain[natsauth.LoginUser("event-management")].Publish.Deny, messaging.MQTT5QueueAllSubjects("acme"))
	off := read(mqtt5BrokerOff)
	require.NotContains(t, off, natsauth.MQTT5FrontendUser)
	require.NotContains(t, off[worker].Publish.Allow, pull)
	require.Equal(t, mqtt5BrokerDrain, mqtt5PreviewBrokerFor(map[string]interface{}{"mqtt5Preview": map[string]interface{}{"drain": true}}))
	require.Equal(t, mqtt5BrokerOn, mqtt5PreviewBrokerFor(map[string]interface{}{"mqtt5Preview": map[string]interface{}{"enabled": true, "drain": true}}))
}

func TestPreviewListenerStartsOnlyAfterTheSupportingServicesRoll(t *testing.T) {
	st := &State{ValuesOverlay: map[string]interface{}{"mqtt5Preview": map[string]interface{}{"enabled": true}}}
	var phases []bool
	require.NoError(t, rolloutMQTT5Preview(st, func() error {
		phases = append(phases, st.mqtt5HoldListener)
		return nil
	}))
	require.Equal(t, []bool{true, false}, phases)

	failed := fmt.Errorf("old device-management pods are still running")
	require.ErrorIs(t, rolloutMQTT5Preview(st, func() error {
		require.True(t, st.mqtt5HoldListener)
		return failed
	}), failed)
}

func TestPreviewStreamMutationFenceSurvivesDisableUntilBrokerConfirmsAbsence(t *testing.T) {
	for _, mode := range []mqtt5PreviewBroker{mqtt5BrokerOn, mqtt5BrokerDrain, mqtt5BrokerOff, mqtt5BrokerOffVerified} {
		doc, err := brokerPermissionsJSON("acme", true, nil, mode, false)
		require.NoError(t, err)
		var users map[string]map[string]natsauth.Permissions
		require.NoError(t, json.Unmarshal([]byte(doc), &users))
		rules := users[natsauth.AppAccount][natsauth.ServiceUser].Publish
		for _, subject := range []string{"$JS.API.STREAM.CREATE.*", "$JS.API.STREAM.UPDATE.*"} {
			if mode == mqtt5BrokerOffVerified {
				require.NotContains(t, rules.Deny, subject)
			} else {
				require.Contains(t, rules.Deny, subject)
			}
		}
	}
}

// The Preview's queues are reserved on the same broker servers as the platform streams: three lanes
// of maxBytes, while the Preview runs and while it drains. A volume that holds the platform but not
// the queues is refused by name before anything is applied.
func TestPreviewQueuesAreReservedBesideThePlatformStreams(t *testing.T) {
	on := map[string]interface{}{"mqtt5Preview": map[string]interface{}{"enabled": true}}
	require.Equal(t, 3*messaging.MQTT5DefaultQueueMaxBytes+messaging.MQTT5DecisionMaxBytes, mqtt5PreviewReservation(on))
	sized := map[string]interface{}{"mqtt5Preview": map[string]interface{}{"enabled": true,
		"queues": map[string]interface{}{"maxBytes": float64(256 << 20)}}}
	require.EqualValues(t, 3*(256<<20)+messaging.MQTT5DecisionMaxBytes, mqtt5PreviewReservation(sized))
	draining := map[string]interface{}{"mqtt5Preview": map[string]interface{}{"drain": true}}
	require.Equal(t, 3*messaging.MQTT5DefaultQueueMaxBytes+messaging.MQTT5DecisionMaxBytes, mqtt5PreviewReservation(draining))
	require.Zero(t, mqtt5PreviewReservation(map[string]interface{}{}))

	var n config.NatsConfiguration
	doc, err := loadInstanceConfigDocument(mustInstanceConfig(t))
	require.NoError(t, err)
	n = doc.Infrastructure.Nats
	platform := jetStreamReservation(&n)
	preview := mqtt5PreviewReservation(sized)
	require.NoError(t, checkJetStreamReservationWithPreview(&n, 0, platform, "exact", false), "control: the platform alone fits")
	err = checkJetStreamReservationWithPreview(&n, preview, platform, "exact", false)
	require.ErrorContains(t, err, "mqtt5Preview.queues.maxBytes")
	require.NoError(t, checkJetStreamReservationWithPreview(&n, preview, platform+preview, "grown", false))
}

func mustInstanceConfig(t *testing.T) []byte {
	t.Helper()
	vals := helmValues(boundState(t))
	doc, err := renderInstanceConfigDocument(t.Context(), shippedChart(t), vals)
	require.NoError(t, err)
	return doc
}

// The upgrade precheck itself counts the Preview's queues: a broker ceiling that holds the
// platform streams exactly is let through with the Preview off and refused with it on or draining.
func TestThePrecheckRefusesAPreviewTheBrokerCannotHold(t *testing.T) {
	st := reservationState(false, "64Gi", "", boolPtr(true))
	raw, err := renderInstanceConfigDocument(t.Context(), shippedChart(t), renderOnlyAuthoring(st))
	require.NoError(t, err)
	doc, err := loadInstanceConfigDocument(raw)
	require.NoError(t, err)
	platform := jetStreamReservation(&doc.Infrastructure.Nats)
	st.LiveMaxFileStore = fmt.Sprintf("%dMi", (platform+(1<<20)-1)>>20)
	require.NoError(t, precheckJetStreamReservation(t.Context(), st), "control: the platform alone fits")
	for _, preview := range []map[string]interface{}{{"enabled": true}, {"drain": true}} {
		st.ValuesOverlay = map[string]interface{}{"mqtt5Preview": preview}
		err := precheckJetStreamReservation(t.Context(), st)
		require.ErrorContains(t, err, "mqtt5Preview.queues.maxBytes", "%v", preview)
	}
}
