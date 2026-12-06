// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

// The MQTT 5 Preview's activation in dcctl's state: the generation (the switch: absent means off,
// and then nothing below writes or renders anything) and the three broker logins, each a
// plaintext for its own Secret and a bcrypt hash for the broker.
//
// 🔴 NOT IN THE INSTANCE DOCUMENT. v1.13 pods parse that document strictly and every pod mounts
// it, so the Preview's logins travel only in their own Secrets, each mounted by its one consumer:
// the hook's by the broker-admin Job, the listener's and the worker's by theirs.
const mqtt5PreviewGenerationValue = "natsMQTT5PreviewGeneration"

type mqtt5PreviewLogin struct {
	user, principal, passwordValue, bcryptValue string
}

func mqtt5PreviewLoginTable() []mqtt5PreviewLogin {
	return []mqtt5PreviewLogin{
		{natsauth.MQTT5PreviewListenerUser, messaging.MQTT5ListenerPrincipal,
			"natsMQTT5PreviewListenerPassword", "natsMQTT5PreviewListenerPasswordBcrypt"},
		{natsauth.MQTT5PreviewWorkerUser, messaging.MQTT5WorkerPrincipal,
			"natsMQTT5PreviewWorkerPassword", "natsMQTT5PreviewWorkerPasswordBcrypt"},
		{natsauth.MQTT5OpsUser, messaging.MQTT5OpsPrincipal,
			"natsMQTT5PreviewOpsPassword", "natsMQTT5PreviewOpsPasswordBcrypt"},
	}
}

// mqtt5PreviewSecretGenerationKey is the key the broker-admin Job reads the generation from
// (templates/broker-admin-job.yaml), beside the natsLoginUserKey and natsLoginPasswordKey every
// login Secret has.
const mqtt5PreviewSecretGenerationKey = "generation"

// introduceMQTT5PreviewLogins settles the Preview's three logins for a run whose state carries an
// activation generation: each recorded password is reused (with its recorded hash when that still
// verifies), and each missing one is minted. With no generation it does nothing, and a recorded
// Preview login without a generation is refused: that is a broken record, never "off".
func introduceMQTT5PreviewLogins(st *State) error {
	generation := st.Values[mqtt5PreviewGenerationValue]
	existing, hashes := map[string]string{}, map[string]string{}
	for _, l := range mqtt5PreviewLoginTable() {
		if pw := st.Values[l.passwordValue]; pw != "" {
			existing[l.user] = pw
		}
		if h := st.Values[l.bcryptValue]; h != "" {
			hashes[l.user] = h
		}
	}
	if generation == "" {
		if len(existing)+len(hashes) > 0 {
			return fmt.Errorf("the state records MQTT 5 Preview broker logins but no activation generation; " +
				"refusing to guess whether the Preview is on")
		}
		return nil
	}
	if err := messaging.CheckMQTT5Generation(generation); err != nil {
		return err
	}
	logins, err := natsauth.MQTT5PreviewLogins(existing, hashes)
	if err != nil {
		return err
	}
	for _, l := range mqtt5PreviewLoginTable() {
		st.Values[l.passwordValue] = logins[l.user].Password
		st.Values[l.bcryptValue] = logins[l.user].PasswordBcrypt
	}
	return nil
}

// mqtt5PreviewSecrets are the Preview's login Secrets for this run: none while it is off. Each
// carries the activation generation, so a pod and the hook can never pair a login with another
// generation's names.
func mqtt5PreviewSecrets(st *State) ([]ownedSecret, error) {
	generation := st.Values[mqtt5PreviewGenerationValue]
	if generation == "" {
		return nil, nil
	}
	var out []ownedSecret
	for _, l := range mqtt5PreviewLoginTable() {
		pw := st.Values[l.passwordValue]
		if pw == "" {
			return nil, fmt.Errorf("the MQTT 5 Preview is active (generation %s) but its %s login has no password", generation, l.principal)
		}
		out = append(out, ownedSecret{
			Name:      natsLoginSecretName(st.Instance, l.principal),
			Namespace: InstanceNamespace(st.Instance),
			Type:      corev1.SecretTypeOpaque,
			Labels:    map[string]string{"app.kubernetes.io/component": l.principal},
			Data: map[string]string{
				natsLoginUserKey:                l.user,
				natsLoginPasswordKey:            pw,
				mqtt5PreviewSecretGenerationKey: generation,
			},
		})
	}
	return out, nil
}

// writeMQTT5PreviewSecrets writes the Preview's login Secrets before the release, like the area
// logins, so the hook can mount its own at pre-upgrade. Off writes nothing.
func writeMQTT5PreviewSecrets(ctx context.Context, typed kubernetes.Interface, st *State) error {
	secrets, err := mqtt5PreviewSecrets(st)
	if err != nil {
		return err
	}
	for _, spec := range secrets {
		if err := writeOwnedSecret(ctx, typed, instanceOwner(st.Instance, st.InstanceUID), spec, time.Now); err != nil {
			return err
		}
	}
	return nil
}

// mqtt5PreviewReservation is what the Preview's topology reserves on one broker server: four lanes
// at their byte cap and the heartbeat bucket. Zero while it is off.
func mqtt5PreviewReservation(st *State) int64 {
	if st.Values[mqtt5PreviewGenerationValue] == "" {
		return 0
	}
	return int64(messaging.MQTT5LaneCount)*messaging.MQTT5DefaultQueueMaxBytes + messaging.MQTT5WorkerBucketMaxBytes
}
