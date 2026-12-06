// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/natsauth"
)

// mqtt5PreviewBrokerVars is staged infrastructure state. The activation generation is
// supplied together with its broker credentials. An ordinary install or upgrade has
// neither, and keeps the broker config it would have generated before MQTT 5.
type mqtt5PreviewBrokerVars struct {
	Passwords     map[string]string `json:"passwords"`
	AdminSubjects []string          `json:"admin_subjects"`
}

func mqtt5PreviewBroker(st *State, users map[string]map[string]natsauth.Permissions) (*mqtt5PreviewBrokerVars, error) {
	generation := st.Values["natsMQTT5PreviewGeneration"]
	if generation == "" {
		return nil, nil
	}
	passwords := map[string]string{
		natsauth.MQTT5PreviewListenerUser: st.Values["natsMQTT5PreviewListenerPasswordBcrypt"],
		natsauth.MQTT5PreviewWorkerUser:   st.Values["natsMQTT5PreviewWorkerPasswordBcrypt"],
		natsauth.MQTT5OpsUser:             st.Values["natsMQTT5PreviewOpsPasswordBcrypt"],
	}
	for _, hash := range passwords {
		if !strings.HasPrefix(hash, "$2") {
			return nil, fmt.Errorf("MQTT 5 broker activation requires bcrypt hashes for all three dedicated logins")
		}
	}
	subjects, err := natsauth.AddMQTT5PreviewPermissions(st.Instance, generation, users)
	if err != nil {
		return nil, err
	}
	return &mqtt5PreviewBrokerVars{Passwords: passwords, AdminSubjects: subjects}, nil
}
