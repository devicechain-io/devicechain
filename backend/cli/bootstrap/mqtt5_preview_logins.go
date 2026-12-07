// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"golang.org/x/crypto/bcrypt"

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
	return introduceMQTT5PreviewLoginsWith(st, nil)
}

// introduceMQTT5PreviewLoginsWith is introduceMQTT5PreviewLogins preferring the broker's deployed
// hashes (keyed by username) over the recorded ones: a hash that verifies is kept exactly, because a
// fresh salt for the same password would change the broker's configuration and restart its servers.
func introduceMQTT5PreviewLoginsWith(st *State, deployed map[string]string) error {
	generation := st.Values[mqtt5PreviewGenerationValue]
	existing, hashes := map[string]string{}, map[string]string{}
	for _, l := range mqtt5PreviewLoginTable() {
		pw := st.Values[l.passwordValue]
		if pw != "" {
			existing[l.user] = pw
		}
		if h := deployed[l.user]; h != "" && pw != "" && bcrypt.CompareHashAndPassword([]byte(h), []byte(pw)) == nil {
			hashes[l.user] = h
		} else if h := st.Values[l.bcryptValue]; h != "" {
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

// readMQTT5PreviewLogins reads an activated Preview's generation and logins back from their Secrets
// into a run's state, so a fresh dcctl run (an upgrade starts with an empty state) REUSES them:
// without it, the run would either see the Preview as off, or, given a generation, mint three new
// passwords and write them over the Secrets the running listener, worker and hook authenticate with.
//
// No Preview Secret at all is "off", and nothing is recorded. Otherwise every Secret present must
// name its own login, hold a password and carry the same canonical generation, which must be the run's
// own when the run already names one; anything else is refused, never guessed. A login whose Secret
// is gone while the others remain is left to be minted, and its Secret's name is RETURNED so the caller
// says so: only the one consumer that mounted that Secret held it, and that consumer has lost it.
//
// 🔴 LIKE readNatsLoginPasswords, IT READS BY NAME, NOT BY OWNER, and an unreadable Secret is an
// error, never "absent": taking it for absent would mint over a login the broker trusts.
func readMQTT5PreviewLogins(ctx context.Context, typed kubernetes.Interface, st *State) ([]string, error) {
	ns := InstanceNamespace(st.Instance)
	generation := ""
	passwords := map[string]string{}
	var missing []string
	for _, l := range mqtt5PreviewLoginTable() {
		name := natsLoginSecretName(st.Instance, l.principal)
		s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			missing = append(missing, name)
			continue
		case err != nil:
			return nil, fmt.Errorf("reading the MQTT 5 Preview login Secret %s/%s: %w. Refusing to continue: an "+
				"unreadable Secret taken for absent would mint a login over one the broker trusts", ns, name, err)
		}
		user, pw, gen := string(s.Data[natsLoginUserKey]), string(s.Data[natsLoginPasswordKey]), string(s.Data[mqtt5PreviewSecretGenerationKey])
		switch {
		case user != l.user:
			return nil, fmt.Errorf("Secret %s/%s holds the login %q, not the MQTT 5 Preview's %s login %q", ns, name, user, l.principal, l.user)
		case pw == "":
			return nil, fmt.Errorf("Secret %s/%s holds no %q, so the MQTT 5 Preview login the broker trusts for %s "+
				"cannot be recovered from it", ns, name, natsLoginPasswordKey, l.principal)
		}
		if err := messaging.CheckMQTT5Generation(gen); err != nil {
			return nil, fmt.Errorf("Secret %s/%s: %w", ns, name, err)
		}
		if generation != "" && gen != generation {
			return nil, fmt.Errorf("the MQTT 5 Preview login Secrets name different activation generations (%s and %s); "+
				"refusing to pair a login with another generation's topology", generation, gen)
		}
		generation = gen
		passwords[l.passwordValue] = pw
	}
	if generation == "" {
		return nil, nil
	}
	if have := st.Values[mqtt5PreviewGenerationValue]; have != "" && have != generation {
		return nil, fmt.Errorf("this run activates MQTT 5 Preview generation %s, but the cluster's Preview login Secrets "+
			"are generation %s", have, generation)
	}
	st.Values[mqtt5PreviewGenerationValue] = generation
	for k, pw := range passwords {
		st.Values[k] = pw
	}
	return missing, nil
}

// refuseLostMQTT5PreviewActivation refuses a run that would render an instance whose installed
// release runs the Preview (previous, its values) with the Preview off because this run found no
// activation: with every Preview Secret lost, the generation is gone with them, and rendering off would
// drop the Preview's broker accounts under queues that may hold accepted uplinks.
func refuseLostMQTT5PreviewActivation(st *State, previous map[string]interface{}) error {
	if st.Values[mqtt5PreviewGenerationValue] != "" {
		return nil
	}
	admin, _ := previous["brokerAdmin"].(map[string]interface{})
	if on, _ := admin["mqtt5Preview"].(bool); !on {
		return nil
	}
	return fmt.Errorf("the installed release runs the MQTT 5 Preview, but none of its login Secrets "+
		"(%s and the listener's and worker's beside it) remain, so its activation generation is lost. Refusing to "+
		"render the Preview off over queues that may hold accepted uplinks. Nothing has been changed",
		natsLoginSecretName(st.Instance, messaging.MQTT5OpsPrincipal))
}

// isMQTT5PreviewLoginUser reports whether user is one of the Preview's three broker logins.
func isMQTT5PreviewLoginUser(user string) bool {
	for _, l := range mqtt5PreviewLoginTable() {
		if user == l.user {
			return true
		}
	}
	return false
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
