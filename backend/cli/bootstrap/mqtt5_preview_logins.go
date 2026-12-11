// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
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
// With no Preview Secrets, no generation is recorded. Every Secret present must
// name its own login, hold a password and carry the same canonical generation, which must be the run's
// own when the run already names one. Return every missing Secret's name so the caller can check for
// evidence that the credential was used before it settles any logins.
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
		return missing, nil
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
	// Generations are the activation generations the broker's Preview grants name, read from the
	// worker's heartbeat grant: the generation the running broker serves, sorted.
	Generations []string
}

// deployedMQTT5Generations reads the generations out of a rendered broker configuration: every
// Preview resource a grant names (each lane's queue and reader, the worker heartbeat bucket, the
// bucket's stream) carries one, and EVERY one is read. A configuration partly restored from another
// time can hold one generation's heartbeat grant beside another's queue grants, and reading only
// one kind would report a single generation for it. The names begin with the instance id, so each
// is anchored on a character that cannot be part of one, or on the bucket stream's "KV_".
func deployedMQTT5Generations(instance, conf string) []string {
	prefixes := []string{
		regexp.QuoteMeta(messaging.MQTT5WorkerBucket(instance, "")),
		regexp.QuoteMeta(messaging.MQTT5RetryStream(instance, "")),
	}
	for _, lane := range messaging.MQTT5Lanes() {
		prefixes = append(prefixes, regexp.QuoteMeta(messaging.MQTT5QueueStream(instance, "", lane)))
	}
	pattern := regexp.MustCompile(`(?:^|[^A-Za-z0-9_-]|KV_)(?:` + strings.Join(prefixes, "|") + `)([0-9]+)`)
	seen := map[string]bool{}
	for _, m := range pattern.FindAllStringSubmatch(conf, -1) {
		seen[m[1]] = true
	}
	out := make([]string, 0, len(seen))
	for g := range seen {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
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
	generations := map[string]bool{}
	for _, conf := range cm.Data {
		for _, g := range deployedMQTT5Generations(instance, conf) {
			generations[g] = true
			out.Accounts = true
		}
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
	for g := range generations {
		out.Generations = append(out.Generations, g)
	}
	sort.Strings(out.Generations)
	return out, nil
}

// checkMQTT5PreviewAgainstBroker verifies the read-back Secrets against the broker's configuration
// and records its verified hashes so both hydration and infrastructure planning can reuse them.
//
//   - a missing Secret with a deployed hash means the login was already provisioned. Its password
//     must come from backup.
//   - a broker that runs the Preview must supply every Preview login hash. An incomplete scrape
//     would let a present Secret bypass the password check and be re-hashed for the broker.
//   - a Secret whose password the broker's own hash for that login does not verify is REFUSED: one
//     side is stale, and hashing the Secret's password would roll the broker onto it under pods still
//     holding the other.
//   - under --skip-infrastructure the broker keeps its hashes, so EVERY Preview login must be one the
//     broker already trusts: a lost Secret cannot be re-minted (the new password would be refused),
//     and a login the broker has no hash for cannot be introduced.
func checkMQTT5PreviewAgainstBroker(st *State, missing []string, broker mqtt5DeployedPreview) error {
	for _, l := range mqtt5PreviewLoginTable() {
		if broker.Hashes[l.user] != "" && st.Values[l.passwordValue] == "" {
			return lostMQTT5PreviewSecrets(missing, fmt.Sprintf("The broker already holds a hash for %s", l.user))
		}
	}
	if broker.Accounts {
		var missingHashes []string
		for _, l := range mqtt5PreviewLoginTable() {
			if broker.Hashes[l.user] == "" {
				missingHashes = append(missingHashes, l.user)
			}
		}
		if len(missingHashes) > 0 {
			if len(missing) > 0 {
				return lostMQTT5PreviewSecrets(missing, fmt.Sprintf("The upgrade could not read the deployed bcrypt hash for MQTT 5 Preview login(s) %s. "+
					"Restore the broker configuration with the original Preview login hashes before retrying",
					strings.Join(missingHashes, ", ")))
			}
			return fmt.Errorf("could not read the deployed bcrypt hash for MQTT 5 Preview login(s) %s. "+
				"Restore the broker configuration with the original Preview login hashes before retrying",
				strings.Join(missingHashes, ", "))
		}
	}
	for _, l := range mqtt5PreviewLoginTable() {
		pw, hash := st.Values[l.passwordValue], broker.Hashes[l.user]
		if hash == "" {
			continue
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) != nil {
			return fmt.Errorf("the password in Secret %s does not verify against the broker's hash for %s: one of "+
				"them is stale. Refusing to roll the broker onto it",
				natsLoginSecretName(st.Instance, l.principal), l.user)
		}
		st.Values[l.bcryptValue] = hash
	}
	// The passwords verifying is not the generation agreeing: the logins are the same across
	// generations, so Secrets of one generation verify against a broker that serves another, and
	// the run would render the broker's grants onto the Secrets' generation under a running listener
	// and workers still on the broker's.
	if gen := st.Values[mqtt5PreviewGenerationValue]; gen != "" && broker.Accounts {
		switch {
		case len(broker.Generations) == 0:
			return fmt.Errorf("could not read which MQTT 5 Preview generation the broker serves, so the Secrets' "+
				"generation %s cannot be checked against it", gen)
		case len(broker.Generations) > 1:
			return fmt.Errorf("the broker's configuration grants several MQTT 5 Preview generations (%s). "+
				"Refusing to pick one", strings.Join(broker.Generations, ", "))
		case broker.Generations[0] != gen:
			return fmt.Errorf("the MQTT 5 Preview login Secrets are generation %s, but the broker serves generation %s: "+
				"one of them was restored from another time. Restore them from the same backup before retrying",
				gen, broker.Generations[0])
		}
	}
	if !st.SkipInfrastructure || st.Values[mqtt5PreviewGenerationValue] == "" {
		return nil
	}
	if len(missing) > 0 {
		return fmt.Errorf("MQTT 5 Preview login Secret(s) %s are missing, and --skip-infrastructure leaves the "+
			"broker's hashes as they are, so a re-minted login would be refused by the broker. Run the upgrade "+
			"without --skip-infrastructure to re-mint it", strings.Join(missing, ", "))
	}
	for _, l := range mqtt5PreviewLoginTable() {
		if broker.Hashes[l.user] == "" {
			return fmt.Errorf("the broker holds no login %s for the MQTT 5 Preview, and --skip-infrastructure does "+
				"not apply the broker. Run the upgrade without --skip-infrastructure", l.user)
		}
	}
	return nil
}

// checkMQTT5PreviewRecovery runs before the upgrade can mint or change anything. Helm writes a
// pending revision before running hooks. The history and workload checks cover a broker whose
// ConfigMap has disappeared while pods can still hold the Preview accounts.
func checkMQTT5PreviewRecovery(ctx context.Context, typed kubernetes.Interface, st *State, missing []string, broker mqtt5DeployedPreview) error {
	evidence, err := checkInstalledMQTT5Preview(ctx, typed, st.Instance)
	if err != nil {
		return err
	}
	if evidence == "" && !broker.Accounts {
		evidence, err = findMQTT5PreviewWorkload(ctx, typed, st.Instance)
		if err != nil {
			return err
		}
	}
	if evidence != "" && len(missing) > 0 {
		return lostMQTT5PreviewSecrets(missing, evidence)
	}
	if evidence != "" && !broker.Accounts {
		return fmt.Errorf("%s. Restore the broker configuration from backup with the original MQTT 5 Preview login hashes before retrying", evidence)
	}
	return checkMQTT5PreviewAgainstBroker(st, missing, broker)
}

// lostMQTT5PreviewSecrets names both ways back, because the evidence cannot tell them apart. Secrets
// that were written and then lost come back from a backup of the namespace. A first activation
// interrupted after the broker took its hashes and before the Secrets were written has no Secrets
// to restore: what comes back from backup there is the broker configuration from before that run,
// which never held the Preview. Either way nothing is re-minted: a fresh password would be refused
// by a broker still holding the old hash.
func lostMQTT5PreviewSecrets(missing []string, evidence string) error {
	return fmt.Errorf("MQTT 5 Preview login Secret(s) %s are missing. %s. If these Secrets were written, restore "+
		"them from backup before retrying. If the upgrade that first enabled the Preview was interrupted "+
		"before writing them, restore the broker configuration from the backup taken before that upgrade, "+
		"then retry",
		strings.Join(missing, ", "), strings.TrimSuffix(evidence, "."))
}

// checkInstalledMQTT5Preview reports a kept Helm revision of any status (pending and failed included)
// that enabled the Preview. History is bounded by helmMaxHistory; a read failure is an error, never
// "no evidence".
func checkInstalledMQTT5Preview(ctx context.Context, typed kubernetes.Interface, instance string) (string, error) {
	releases := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(helmReleaseNamespace)))
	releaseName := helmReleaseNameFor(instance)
	revisions, err := releases.History(releaseName)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading Helm history for %s to check the MQTT 5 Preview activation: %w", releaseName, err)
	}
	// 🔴 Helm's Query LOGS AND SKIPS a revision it cannot decode, so an unreadable revision would read
	// as "not Preview" and a live login could be re-minted. Count the release records independently
	// and refuse unless every one of them was decoded.
	records, err := typed.CoreV1().Secrets(helmReleaseNamespace).List(ctx, metav1.ListOptions{
		LabelSelector: "name=" + releaseName + ",owner=helm",
	})
	if err != nil {
		return "", fmt.Errorf("listing Helm release records for %s to check the MQTT 5 Preview activation: %w", releaseName, err)
	}
	if len(records.Items) != len(revisions) {
		return "", fmt.Errorf("helm holds %d release records for %s but only %d could be read, so whether a kept "+
			"revision enabled the MQTT 5 Preview is unknown. Restore or remove the unreadable release records before retrying",
			len(records.Items), releaseName, len(revisions))
	}
	for _, revision := range revisions {
		if mqtt5PreviewEnabled(revision.Config) {
			return fmt.Sprintf("Helm release %s revision %d enabled the Preview", releaseName, revision.Version), nil
		}
	}
	return "", nil
}

func mqtt5PreviewEnabled(values map[string]interface{}) bool {
	admin, _ := values["brokerAdmin"].(map[string]interface{})
	on, _ := admin["mqtt5Preview"].(bool)
	return on
}

// The broker-admin hook is also present on Preview-off installs. Its PodSpec references the
// Preview ops Secret only when the Preview is enabled. Check Pods as well as their controllers:
// a Pod can outlive a deleted Job or Deployment.
func findMQTT5PreviewWorkload(ctx context.Context, typed kubernetes.Interface, instance string) (string, error) {
	ns := InstanceNamespace(instance)
	loginSecrets := map[string]bool{}
	for _, login := range mqtt5PreviewLoginTable() {
		loginSecrets[natsLoginSecretName(instance, login.principal)] = true
	}
	evidence := func(kind, name string) string {
		return fmt.Sprintf("MQTT 5 Preview %s %s/%s still exists", kind, ns, name)
	}
	jobs, err := typed.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("checking Jobs in %s for MQTT 5 Preview workloads: %w", ns, err)
	}
	for _, job := range jobs.Items {
		if usesMQTT5PreviewSecret(job.Spec.Template.Spec, loginSecrets) {
			return evidence("Job", job.Name), nil
		}
	}
	deployments, err := typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("checking Deployments in %s for MQTT 5 Preview workloads: %w", ns, err)
	}
	for _, dep := range deployments.Items {
		if usesMQTT5PreviewSecret(dep.Spec.Template.Spec, loginSecrets) {
			return evidence("Deployment", dep.Name), nil
		}
	}
	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("checking Pods in %s for MQTT 5 Preview workloads: %w", ns, err)
	}
	for _, pod := range pods.Items {
		if usesMQTT5PreviewSecret(pod.Spec, loginSecrets) {
			return evidence("Pod", pod.Name), nil
		}
	}
	return "", nil
}

// 🔴 A workload is Preview evidence only when it references a Preview login Secret, never by its
// name or labels: an operator's own workload called mqtt5-worker in the instance namespace would
// otherwise make a Preview-off upgrade refuse and ask for Secrets the instance never had.
func usesMQTT5PreviewSecret(pod corev1.PodSpec, secrets map[string]bool) bool {
	for _, volume := range pod.Volumes {
		if volume.Secret != nil && secrets[volume.Secret.SecretName] {
			return true
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.Secret != nil && secrets[source.Secret.Name] {
					return true
				}
			}
		}
	}
	for _, containers := range [][]corev1.Container{pod.InitContainers, pod.Containers} {
		for _, container := range containers {
			for _, env := range container.Env {
				if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil && secrets[env.ValueFrom.SecretKeyRef.Name] {
					return true
				}
			}
			for _, from := range container.EnvFrom {
				if from.SecretRef != nil && secrets[from.SecretRef.Name] {
					return true
				}
			}
		}
	}
	return false
}

// refuseLostMQTT5PreviewActivation refuses a run that would render an instance whose installed
// release runs the Preview (previous, its values) with the Preview off because this run found no
// activation: with every Preview Secret lost, the generation is gone with them, and rendering off would
// drop the Preview's broker accounts under queues that may hold accepted uplinks.
func refuseLostMQTT5PreviewActivation(st *State, previous map[string]interface{}) error {
	if st.Values[mqtt5PreviewGenerationValue] != "" {
		return nil
	}
	if !mqtt5PreviewEnabled(previous) {
		return nil
	}
	var missing []string
	for _, login := range mqtt5PreviewLoginTable() {
		missing = append(missing, natsLoginSecretName(st.Instance, login.principal))
	}
	return lostMQTT5PreviewSecrets(missing, "The installed release runs the MQTT 5 Preview")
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
// at their byte cap, the retry stream and the heartbeat bucket. Zero while it is off.
func mqtt5PreviewReservation(st *State) int64 {
	if st.Values[mqtt5PreviewGenerationValue] == "" {
		return 0
	}
	return int64(messaging.MQTT5LaneCount)*messaging.MQTT5DefaultQueueMaxBytes +
		messaging.MQTT5WorkerBucketMaxBytes + messaging.MQTT5RetryMaxBytes
}
