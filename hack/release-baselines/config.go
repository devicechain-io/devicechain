// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Run inside the release workspace to reflect its configuration types.
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"

	aiinference "github.com/devicechain-io/dc-ai-inference/config"
	automation "github.com/devicechain-io/dc-automation/config"
	commanddelivery "github.com/devicechain-io/dc-command-delivery/config"
	dashboardmanagement "github.com/devicechain-io/dc-dashboard-management/config"
	devicemanagement "github.com/devicechain-io/dc-device-management/config"
	devicestate "github.com/devicechain-io/dc-device-state/config"
	eventmanagement "github.com/devicechain-io/dc-event-management/config"
	eventprocessing "github.com/devicechain-io/dc-event-processing/config"
	eventsources "github.com/devicechain-io/dc-event-sources/config"
	lwm2m "github.com/devicechain-io/dc-lwm2m-ingest/config"
	mcp "github.com/devicechain-io/dc-mcp/config"
	instance "github.com/devicechain-io/dc-microservice/config"
	notificationmanagement "github.com/devicechain-io/dc-notification-management/config"
	outboundconnectors "github.com/devicechain-io/dc-outbound-connectors/config"
	sparkplug "github.com/devicechain-io/dc-sparkplug-ingest/config"
	updatemanagement "github.com/devicechain-io/dc-update-management/config"
	usermanagement "github.com/devicechain-io/dc-user-management/config"
)

type node struct {
	Fields map[string]*node `json:"fields,omitempty"`
	Map    *node            `json:"map,omitempty"`
	Elem   *node            `json:"elem,omitempty"`
	Any    bool             `json:"any,omitempty"`
}

type snapshot struct {
	Retired map[string]string `json:"retired"`
	Tree    *node             `json:"tree"`
}

var (
	unmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	rawMessageType  = reflect.TypeFor[json.RawMessage]()
)

func build(t reflect.Type) *node {
	if t == rawMessageType || t.Implements(unmarshalerType) || reflect.PointerTo(t).Implements(unmarshalerType) {
		return &node{Any: true}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return build(t.Elem())
	case reflect.Interface:
		return &node{Any: true}
	case reflect.Map:
		return &node{Map: build(t.Elem())}
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return &node{} // []byte decodes from a base64 string
		}
		return &node{Elem: build(t.Elem())}
	case reflect.Struct:
		n := &node{Fields: map[string]*node{}}
		addFields(n, t)
		return n
	default:
		return &node{}
	}
}

func addFields(n *node, t reflect.Type) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag, hasTag := f.Tag.Lookup("json")
		name := tag
		if j := bytes.IndexByte([]byte(tag), ','); j >= 0 {
			name = tag[:j]
		}
		if name == "-" && tag == "-" {
			continue
		}
		if f.Anonymous && (!hasTag || name == "") {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				addFields(n, ft) // promote embedded untagged struct
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		n.Fields[name] = build(f.Type)
	}
}

func retired(v any) map[string]string {
	out := map[string]string{}
	if r, ok := v.(interface{ RetiredConfigKeys() map[string]string }); ok {
		for k, val := range r.RetiredConfigKeys() {
			out[k] = val
		}
	}
	return out
}

func snap(v any) snapshot { return snapshot{Retired: retired(v), Tree: build(reflect.TypeOf(v))} }

func write(path string, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		panic(err)
	}
}

func main() {
	write(os.Args[1], snap(instance.NewDefaultInstanceConfiguration()))
	areas := map[string]snapshot{
		"ai-inference":            snap(aiinference.NewAiInferenceConfiguration()),
		"automation":              snap(&automation.AutomationConfiguration{}),
		"command-delivery":        snap(commanddelivery.NewCommandDeliveryConfiguration()),
		"dashboard-management":    snap(dashboardmanagement.NewDashboardManagementConfiguration()),
		"device-management":       snap(devicemanagement.NewDeviceManagementConfiguration()),
		"device-state":            snap(devicestate.NewDeviceStateConfiguration()),
		"event-management":        snap(eventmanagement.NewEventManagementConfiguration()),
		"event-processing":        snap(eventprocessing.NewEventProcessingConfiguration()),
		"event-sources":           snap(eventsources.NewEventSourcesConfiguration()),
		"lwm2m-ingest":            snap(lwm2m.NewLwm2mConfiguration()),
		"mcp":                     snap(mcp.NewMcpConfiguration()),
		"notification-management": snap(notificationmanagement.NewNotificationManagementConfiguration()),
		"outbound-connectors":     snap(outboundconnectors.NewOutboundConnectorsConfiguration()),
		"sparkplug-ingest":        snap(sparkplug.NewSparkplugConfiguration()),
		"update-management":       snap(updatemanagement.NewUpdateManagementConfiguration()),
		"user-management":         snap(usermanagement.NewUserManagementConfiguration()),
	}
	write(os.Args[2], map[string]any{"areas": areas})
}
