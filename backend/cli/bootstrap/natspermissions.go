// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dcctl/backup"
)

// BrokerPermissionsJSON is the generated permissions of every static broker login of an instance,
// as the one JSON document the broker module renders into its users verbatim.
//
// It is GENERATED, from the same stream and bucket declarations the services are held to
// (natsauth.ServiceUsers), at the moment the broker is rendered, so no second description of what
// a login may do exists to drift. `dcctl broker permissions` prints this same value for an
// installation that brings its own broker.
//
// Compact and unescaped: json.Marshal would write ">" as >, which is the same JSON but not what
// anyone reading the printed document, or nats-server's own configuration parser, expects.
//
// withSharedLogin adds the transitional `dc_service` block, for the one broker configuration that
// still has that login (an upgraded instance before its retirement). Every other broker, a fresh
// install and a retired instance included, is rendered without it.
func BrokerPermissionsJSON(instance string, withSharedLogin bool) (string, error) {
	return brokerPermissionsJSON(instance, withSharedLogin, nil)
}

func brokerPermissionsJSON(instance string, withSharedLogin bool, shards *config.NatsShardGroupsConfiguration, features ...bool) (string, error) {
	users, err := brokerPermissions(instance, withSharedLogin, shards, features...)
	if err != nil {
		return "", err
	}
	return encodeBrokerPermissions(users)
}

func brokerPermissions(instance string, withSharedLogin bool, shards *config.NatsShardGroupsConfiguration, features ...bool) (map[string]map[string]natsauth.Permissions, error) {
	var (
		users map[string]map[string]natsauth.Permissions
		err   error
	)
	if withSharedLogin {
		users, err = natsauth.ServiceUsersWithSharedLogin(instance, config.NatsLoginAreas())
	} else {
		users, err = natsauth.ServiceUsers(instance)
	}
	if err != nil {
		return nil, fmt.Errorf("generating the broker permissions for instance %q: %w", instance, err)
	}
	natsauth.AddReplayPermissions(instance, users, len(features) > 0 && features[0])
	if err := natsauth.AddShardGroupPermissions(instance, users, shards); err != nil {
		return nil, err
	}
	natsauth.AddProjectionFeedPermissions(instance, users, shards, len(features) > 1 && features[1])
	return users, nil
}

func encodeBrokerPermissions(users map[string]map[string]natsauth.Permissions) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(users); err != nil {
		return "", err
	}
	return string(bytes.TrimSpace(buf.Bytes())), nil
}

// brokerPermissionsVarFile is the variable file the permissions document travels in. It is a FILE
// and not a -var because the document is large (tens of kilobytes: every area's stream, durable and
// bucket grants) and a command line is not: Windows refuses a process whose command line passes
// 32 KiB, and the document grows with every stream and bucket added to the catalogs. OpenTofu loads
// a *.auto.tfvars.json in the working directory on every plan and apply, so the one file reaches
// both a bootstrap and an upgrade.
const brokerPermissionsVarFile = "dcctl-broker-permissions.auto.tfvars.json"

// writeBrokerPermissionsVarFile hands the instance root its generated grants
// and the affinity relay's payload allowance. It removes a stale file when
// neither broker authentication nor affinity is enabled.
//
// The broker module refuses to render a login it has no block for, so a missing or unreadable file
// stops the apply rather than weakening it.
func writeBrokerPermissionsVarFile(rootdir string, st *State) error {
	path := filepath.Join(rootdir, brokerPermissionsVarFile)
	auth := st.Values["natsCalloutIssuerPublic"] != ""
	observer := st.releaseCatalogue != "" && publisherCensusOn(st)
	if observer && !auth {
		return fmt.Errorf("publisher census requires broker authentication")
	}
	if !auth && st.Values[mqtt5PreviewGenerationValue] != "" {
		return fmt.Errorf("MQTT 5 broker activation requires broker authentication")
	}
	affinity := false
	if deviceAffinityOn(st) {
		areas, err := instanceAreas(st)
		if err != nil {
			return err
		}
		affinity = slices.Contains(areas, functionalarea.DeviceState)
	}
	if !auth && !affinity {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	values := authoringValues(st)
	if err := refuseFailedReplayValues(values); err != nil {
		return err
	}
	vars := map[string]any{}
	if auth {
		shards, err := shardGroupsFromValues(values)
		if err != nil {
			return err
		}
		// Failed-event replay is locked off (refused above), so its grants are never rendered.
		users, err := brokerPermissions(st.Instance, sharedLoginRetainedFor(st), shards, false, affinity)
		if err != nil {
			return err
		}
		// Match the chart's opt-in with a stamped release. The default system
		// login cannot read routes, gateways or leaf connections.
		if observer {
			login, err := natsauth.ObserverLogin(st.observerPassword, st.observerHash)
			if err != nil {
				return fmt.Errorf("preparing the publisher observer: %w", err)
			}
			st.observerPassword, st.observerHash = login.Password, login.PasswordBcrypt
			vars["nats_observer_password_bcrypt"] = login.PasswordBcrypt
			users[natsauth.SystemAccount][login.User] = natsauth.PublisherCensusPermissions()
		} else {
			st.observerPassword, st.observerHash = "", ""
		}
		preview, err := mqtt5PreviewBroker(st, users)
		if err != nil {
			return err
		}
		if preview != nil {
			vars["nats_mqtt5_preview"] = preview
		}
		doc, err := encodeBrokerPermissions(users)
		if err != nil {
			return err
		}
		if st.RecoveryHold {
			permissions, err := backup.StreamRestorePermissions(st.Instance, shards, StreamRecoveryInbox)
			if err != nil {
				return err
			}
			var users map[string]map[string]natsauth.Permissions
			if err := json.Unmarshal([]byte(doc), &users); err != nil {
				return err
			}
			users["APP"][StreamRecoveryUser] = permissions
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(users); err != nil {
				return err
			}
			doc = string(bytes.TrimSpace(buf.Bytes()))
		}
		vars["nats_service_users"] = doc
	}
	if affinity {
		maxSource := int64(config.DefaultStreamMaxMsgSize)
		if value, exists := lookupPath(values, splitPath("instance.config.infrastructure.nats.streamMaxMsgSize")); exists {
			raw, err := json.Marshal(value)
			if err != nil {
				return fmt.Errorf("device-state affinity: invalid streamMaxMsgSize %v: %w", value, err)
			}
			var size int32
			if err := json.Unmarshal(raw, &size); err != nil {
				return fmt.Errorf("device-state affinity: invalid streamMaxMsgSize %v: %w", value, err)
			}
			if size > 0 {
				maxSource = int64(size)
			}
		}
		vars["nats_max_payload"] = max(int64(config.DefaultStreamMaxMsgSize), maxSource+messaging.ProjectionHeaderRoom)
	}
	raw, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("writing the broker permissions for instance %q: %w", st.Instance, err)
	}
	return nil
}
