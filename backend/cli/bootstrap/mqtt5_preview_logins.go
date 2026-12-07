// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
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
	existing, recorded := map[string]string{}, map[string]string{}
	for _, l := range mqtt5PreviewLoginTable() {
		if pw := st.Values[l.passwordValue]; pw != "" {
			existing[l.user] = pw
		}
		if h := st.Values[l.bcryptValue]; h != "" {
			recorded[l.user] = h
		}
	}
	if generation == "" {
		if len(existing)+len(recorded) > 0 {
			return fmt.Errorf("the state records MQTT 5 Preview broker logins but no activation generation; " +
				"refusing to guess whether the Preview is on")
		}
		return nil
	}
	if err := messaging.CheckMQTT5Generation(generation); err != nil {
		return err
	}
	// The deployed hash first, then the recorded one, else a fresh hash: the verify that picks one
	// is natsauth's, so dcctl compares no hash itself here.
	logins, err := natsauth.MQTT5PreviewLogins(existing, deployed, recorded)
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

// mqtt5DeployedPreview is what the running broker's configuration holds of the Preview.
type mqtt5DeployedPreview struct {
	// Accounts is whether either Preview account is in the broker's configuration: the broker RUNS
	// the Preview, whatever dcctl's other records say.
	Accounts bool
	// Hashes are the Preview logins' bcrypt hashes the broker holds, keyed by username.
	Hashes map[string]string
}

// readDeployedMQTT5Preview reads the Preview out of the broker's rendered configuration. Unlike the
// hash scrape the infrastructure settle uses, it FAILS CLOSED: an unreadable configuration is an
// error, because reading it as "no Preview" is exactly what would render a live Preview's accounts
// away. A broker with no configuration at all holds nothing to lose.
func readDeployedMQTT5Preview(ctx context.Context, typed kubernetes.Interface, instance string) (mqtt5DeployedPreview, error) {
	ns := InstanceNamespace(instance)
	name := natsStatefulSetName + "-config"
	cm, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return mqtt5DeployedPreview{}, nil
	case err != nil:
		return mqtt5DeployedPreview{}, fmt.Errorf("reading the broker configuration %s/%s to see whether it runs the "+
			"MQTT 5 Preview: %w", ns, name, err)
	}
	out := mqtt5DeployedPreview{Hashes: map[string]string{}}
	for _, conf := range cm.Data {
		if strings.Contains(conf, natsauth.MQTT5PreviewAccount) || strings.Contains(conf, natsauth.MQTT5OpsAccount) {
			out.Accounts = true
		}
		for _, m := range brokerHashPair.FindAllStringSubmatch(conf, -1) {
			if isMQTT5PreviewLoginUser(m[2]) {
				out.Hashes[m[2]] = m[1]
				out.Accounts = true
			}
		}
	}
	return out, nil
}

// checkMQTT5PreviewAgainstBroker holds what an upgrade read back from the Preview's Secrets
// (readMQTT5PreviewLogins; reminted names the Secrets it found missing) against what the running
// broker holds, before anything is rendered or applied:
//
//   - a broker that runs the Preview while the run found no activation is REFUSED: every Preview
//     Secret is gone, and rendering "off" would remove both Preview accounts from a live broker in the
//     infrastructure apply, ahead of every later check.
//   - a broker that runs the Preview must supply every Preview login hash. An incomplete scrape
//     would let a present Secret bypass the password check and be re-hashed for the broker.
//   - a Secret whose password the broker's own hash for that login does not verify is REFUSED: one
//     side is stale, and hashing the Secret's password would roll the broker onto it under pods still
//     holding the other.
//   - under --skip-infrastructure the broker keeps its hashes, so EVERY Preview login must be one the
//     broker already trusts: a lost Secret cannot be re-minted (the new password would be refused),
//     and a login the broker has no hash for cannot be introduced.
func checkMQTT5PreviewAgainstBroker(st *State, reminted []string, broker mqtt5DeployedPreview) error {
	generation := st.Values[mqtt5PreviewGenerationValue]
	if generation == "" {
		if broker.Accounts {
			return fmt.Errorf("the broker runs the MQTT 5 Preview, but none of its login Secrets (%s and the "+
				"listener's and worker's beside it) remain, so its activation generation is lost. Refusing to render "+
				"the broker without the Preview's accounts over queues that may hold accepted uplinks",
				natsLoginSecretName(st.Instance, messaging.MQTT5OpsPrincipal))
		}
		return nil
	}
	if broker.Accounts {
		var missingHashes []string
		for _, l := range mqtt5PreviewLoginTable() {
			if broker.Hashes[l.user] == "" {
				missingHashes = append(missingHashes, l.user)
			}
		}
		if len(missingHashes) > 0 {
			return fmt.Errorf("could not read the deployed bcrypt hash for MQTT 5 Preview login(s) %s. "+
				"Restore the broker configuration with the original Preview login hashes before retrying",
				strings.Join(missingHashes, ", "))
		}
	}
	for _, l := range mqtt5PreviewLoginTable() {
		pw, hash := st.Values[l.passwordValue], broker.Hashes[l.user]
		if pw != "" && hash != "" && bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) != nil {
			return fmt.Errorf("the password in Secret %s does not verify against the broker's hash for %s: one of "+
				"them is stale. Refusing to roll the broker onto it",
				natsLoginSecretName(st.Instance, l.principal), l.user)
		}
	}
	if !st.SkipInfrastructure {
		return nil
	}
	if len(reminted) > 0 {
		return fmt.Errorf("MQTT 5 Preview login Secret(s) %s are missing, and --skip-infrastructure leaves the "+
			"broker's hashes as they are, so a re-minted login would be refused by the broker. Run the upgrade "+
			"without --skip-infrastructure to re-mint it", strings.Join(reminted, ", "))
	}
	for _, l := range mqtt5PreviewLoginTable() {
		if broker.Hashes[l.user] == "" {
			return fmt.Errorf("the broker holds no login %s for the MQTT 5 Preview, and --skip-infrastructure does "+
				"not apply the broker. Run the upgrade without --skip-infrastructure", l.user)
		}
	}
	return nil
}

// checkInstalledMQTT5Preview checks the installed release before infrastructure planning. The
// broker's ConfigMap may have disappeared while its pods still hold the Preview's accounts.
func checkInstalledMQTT5Preview(typed kubernetes.Interface, st *State) error {
	if st.Values[mqtt5PreviewGenerationValue] != "" {
		return nil
	}
	releases := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(helmReleaseNamespace)))
	previous, err := releases.Last(helmReleaseNameFor(st.Instance))
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the installed release to check the MQTT 5 Preview activation: %w", err)
	}
	return refuseLostMQTT5PreviewActivation(st, previous.Config)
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
		"render the Preview off over queues that may hold accepted uplinks",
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
