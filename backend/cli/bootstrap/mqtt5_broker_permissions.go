// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"regexp"

	"github.com/devicechain-io/dc-microservice/natsauth"
)

// mqtt5PreviewBrokerVars is staged infrastructure state. The activation generation is
// supplied together with its broker credentials. An ordinary install or upgrade has
// neither, and keeps the broker config it would have generated before MQTT 5.
type mqtt5PreviewBrokerVars struct {
	Passwords     map[string]string `json:"passwords"`
	AdminSubjects []string          `json:"admin_subjects"`
}

// mqtt5PreviewBcrypt is a complete bcrypt hash in the shape nats-server recognises as one. The
// broker treats a configured password as a hash only when it matches ^\$2[abxy]\$\d{2}\$ and
// compares anything else as PLAINTEXT, so a "$2..." value of another shape would become a literal
// password rather than a refusal. x is left out although the broker takes it: dcctl's own read of
// the deployed hashes (brokerHashPair) recognises a, b and y only, and a hash rendered that it
// cannot read back would fail the next upgrade. deploy/opentofu/modules/nats checks the same pattern.
var mqtt5PreviewBcrypt = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)

func mqtt5PreviewBroker(st *State, users map[string]map[string]natsauth.Permissions) (*mqtt5PreviewBrokerVars, error) {
	generation := st.Values[mqtt5PreviewGenerationValue]
	if generation == "" {
		return nil, nil
	}
	passwords := map[string]string{}
	for _, l := range mqtt5PreviewLoginTable() {
		passwords[l.user] = st.Values[l.bcryptValue]
	}
	for _, hash := range passwords {
		if !mqtt5PreviewBcrypt.MatchString(hash) {
			return nil, fmt.Errorf("MQTT 5 broker activation requires bcrypt hashes for all three dedicated logins")
		}
	}
	subjects, err := natsauth.AddMQTT5PreviewPermissions(st.Instance, generation, users)
	if err != nil {
		return nil, err
	}
	return &mqtt5PreviewBrokerVars{Passwords: passwords, AdminSubjects: subjects}, nil
}
