// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// The password of an area-bound relational area's database login (areadbrole.go), in a Secret
// of its own: dci-<instance>-rdb-<area>, with the login's username and password.
//
// 🔑 MINTED ONCE AND NEVER REPLACED HERE, the way the area's mint credential is
// (areamintsecret.go). The store keeps only a verifier, so the Secret is the one place the
// password exists; replacing it would leave every running pod of the area on a password the
// login no longer takes. What IS re-asserted on every run is the login's verifier, from the
// Secret: a store restored from a backup taken before a re-mint, or a login re-passworded by
// hand, is brought back to what the pods hold.
//
// 🔴 A RE-MINT MUST ROLL THE AREA'S PODS. A Secret deleted by hand is minted again with a new
// password, and the login is re-passworded to it; a pod that read the old one at its start keeps
// it until it restarts. So a mint stamps the Secret with a fresh, non-secret generation
// (areaDatabaseGenerationAnnotation), and the chart annotates the area's pod template with it,
// which changes the template and rolls the pods exactly when the password changed.

const (
	// areaDatabaseGenerationAnnotation is the non-secret stamp a mint writes, changed by every
	// mint and by nothing else.
	areaDatabaseGenerationAnnotation = "devicechain.io/rdb-login-generation"
	// areaDatabaseGenerationBytes is the size of a generation.
	areaDatabaseGenerationBytes = 8
)

// areaDatabaseSecretName is the Secret holding an area's database login.
func areaDatabaseSecretName(instance, area string) string {
	return "dci-" + instance + "-rdb-" + area
}

// newAreaDatabasePassword mints a password. A variable only so a test can make a mint fail.
var newAreaDatabasePassword = mintPassword

// newAreaDatabaseGeneration mints a generation stamp.
func newAreaDatabaseGeneration() (string, error) {
	b := make([]byte, areaDatabaseGenerationBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("minting a login generation: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// ensureAreaDatabaseSecrets makes sure every area login wanted has its Secret, and returns the
// logins with the passwords their Secrets hold. Delete a staged writer Secret and
// re-run upgrade to rotate just that role. A retry reuses any committed mint.
func ensureAreaDatabaseSecrets(ctx context.Context, typed kubernetes.Interface, st *State, want []areaLimit) ([]areaLogin, error) {
	if len(want) == 0 {
		return nil, nil
	}
	ns := InstanceNamespace(st.Instance)
	logins := make([]areaLogin, 0, len(want))
	seen := make(map[string]bool)
	for _, a := range want {
		login, err := ensureAreaDatabaseSecret(ctx, typed, st, a)
		if err != nil {
			if stagedWriter(a.Area) {
				// API errors (including admission errors) may quote the submitted Secret.
				if errors.Is(err, ErrClaimLost) {
					return nil, ErrClaimLost
				}
				return nil, fmt.Errorf("cannot stage Secret %s/%s: check ownership, username, password and API access", ns, areaDatabaseSecretName(st.Instance, a.Area))
			}
			return nil, err
		}
		if stagedWriter(a.Area) && (seen[login.Password] || (st.Credentials != nil && login.Password == st.Credentials.RDBInstancePassword)) {
			return nil, fmt.Errorf("the %s database credential reuses another password, delete its Secret and re-run dcctl", a.Area)
		}
		seen[login.Password] = true
		logins = append(logins, login)
	}
	return logins, nil
}

func ensureAreaDatabaseSecret(ctx context.Context, typed kubernetes.Interface, st *State, a areaLimit) (areaLogin, error) {
	ns := InstanceNamespace(st.Instance)

	if err := validateAreaRoleName(st.Instance, a.Area); err != nil {
		return areaLogin{}, err
	}
	role := areaRoleName(st.Instance, a.Area)
	name := areaDatabaseSecretName(st.Instance, a.Area)
	s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	switch {
	case err == nil:
		return existingAreaDatabaseLogin(st, a, s)
	case !apierrors.IsNotFound(err):
		return areaLogin{}, fmt.Errorf("reading the database login of %s from Secret %s/%s: %w", a.Area, ns, name, err)
	}
	pass, err := newAreaDatabasePassword()
	if err != nil {
		return areaLogin{}, err
	}
	gen, err := newAreaDatabaseGeneration()
	if err != nil {
		return areaLogin{}, err
	}
	if err := stillHoldsTheCluster(ctx, st, "creating the area's database login Secret"); err != nil {
		return areaLogin{}, err
	}
	if err := writeOwnedSecret(ctx, typed, instanceOwner(st.Instance, st.InstanceUID), ownedSecret{
		CreateOnly:  true,
		Name:        name,
		Namespace:   ns,
		Type:        corev1.SecretTypeOpaque,
		Labels:      map[string]string{"app.kubernetes.io/component": a.Area},
		Annotations: map[string]string{areaDatabaseGenerationAnnotation: gen},
		Data:        map[string]string{secretKeyUsername: role, secretKeyPassword: pass},
	}, time.Now); err != nil {
		return areaLogin{}, err
	}
	if !stagedWriter(a.Area) {
		if st.mintedAreaLogins == nil {
			st.mintedAreaLogins = map[string]bool{}
		}
		st.mintedAreaLogins[a.Area] = true
	}
	return areaLogin{Area: a.Area, Password: pass, Limit: a.Limit}, nil
}

func existingAreaDatabaseLogin(st *State, a areaLimit, s *corev1.Secret) (areaLogin, error) {
	ns, name := s.Namespace, s.Name
	role := areaRoleName(st.Instance, a.Area)
	// 🔴 OWNERSHIP FIRST: the password below re-passwords a login, so a Secret that is not this
	// instance's (not dcctl's, or a previous generation's) is refused before anything reads it.
	if reason := foreignReason(readOwnership(s), instanceOwner(st.Instance, st.InstanceUID)); reason != "" {
		return areaLogin{}, &ErrForeignSecret{ns, name, reason}
	}
	user, pass := string(s.Data[secretKeyUsername]), string(s.Data[secretKeyPassword])
	if user != role {
		return areaLogin{}, fmt.Errorf("Secret %s/%s names the login %q, and area %s of this instance signs in as %q. "+
			"Refusing to re-password a login the Secret does not name: delete the Secret to have dcctl mint "+
			"a new password, or correct its %q", ns, name, user, a.Area, role, secretKeyUsername)
	}
	if _, verr := scramSHA256Verifier(pass); verr != nil {
		return areaLogin{}, fmt.Errorf("Secret %s/%s exists but holds no usable %q (%v), so area %s could not sign "+
			"in to the relational store. Refusing to mint over it: delete the Secret to have dcctl mint a new "+
			"password", ns, name, secretKeyPassword, verr, a.Area)
	}
	return areaLogin{Area: a.Area, Password: pass, Limit: a.Limit}, nil
}

// areaDatabaseLogins is ensureAreaDatabaseSecrets on the run's cluster. Indirected so the
// steps that call it can be driven without one. An instance that needs no separate logins
// opens no client for it.
var areaDatabaseLogins = func(ctx context.Context, st *State, want []areaLimit) ([]areaLogin, error) {
	if len(want) == 0 {
		return nil, nil
	}
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return nil, fmt.Errorf("connecting to the cluster to read the areas' database logins: %w", err)
	}
	return ensureAreaDatabaseSecrets(ctx, typed, st, want)
}

// areaDatabaseLoginGenerations reads, from each area login's Secret, the generation its last mint
// stamped, for the release: the chart writes it onto that area's pod template
// (instance.areaDatabaseLoginGenerations), so a re-minted password rolls the pods holding the old
// one. It runs after provisioning has made sure every Secret exists, so a Secret missing here, or
// one that is not this instance's, or one with no stamp, is refused rather than released without
// the stamp: the pods would then keep a password the login no longer takes, with nothing to roll
// them. The tenant deletion login is always among them; it rolls user-management.
func areaDatabaseLoginGenerations(ctx context.Context, typed kubernetes.Interface, st *State) (map[string]string, error) {
	need, err := instanceConnectionNeed(st)
	if err != nil {
		return nil, err
	}
	need.Areas = append(need.Areas, areaLimit{Area: tenantPurgeLogin})
	ns := InstanceNamespace(st.Instance)
	out := make(map[string]string, len(need.Areas))
	for _, a := range need.Areas {
		name := areaDatabaseSecretName(st.Instance, a.Area)
		s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("reading the database login of %s from Secret %s/%s, which provisioning "+
				"writes before the release: %w", a.Area, ns, name, err)
		}
		if reason := foreignReason(readOwnership(s), instanceOwner(st.Instance, st.InstanceUID)); reason != "" {
			return nil, &ErrForeignSecret{ns, name, reason}
		}
		gen := s.Annotations[areaDatabaseGenerationAnnotation]
		if gen == "" {
			return nil, fmt.Errorf("Secret %s/%s carries no %s stamp, so a new password could not roll the %s "+
				"pods. Delete the Secret to have dcctl mint the login again", ns, name, areaDatabaseGenerationAnnotation, a.Area)
		}
		out[a.Area] = gen
	}
	return out, nil
}

// withAreaDatabaseLoginGenerations puts the generations into the release values.
func withAreaDatabaseLoginGenerations(vals map[string]interface{}, gens map[string]string) {
	if len(gens) == 0 {
		return
	}
	inst, _ := vals["instance"].(map[string]interface{})
	if inst == nil {
		inst = map[string]interface{}{}
		vals["instance"] = inst
	}
	m := make(map[string]interface{}, len(gens))
	for k, v := range gens {
		m[k] = v
	}
	inst["areaDatabaseLoginGenerations"] = m
}

// areaDatabaseSecretValues names the Secrets dcctl writes under instance.areaDatabaseSecrets.
// It includes the unconditional area login names for all profiles and the two device-state
// names when the chart will wire affinity credentials.
func areaDatabaseSecretValues(st *State) map[string]interface{} {
	areas := config.AreaDatabaseLoginAreas()
	out := make(map[string]interface{}, len(areas)+1)
	for _, a := range append(areas, tenantPurgeLogin) {
		out[a] = areaDatabaseSecretName(st.Instance, a)
	}
	if hasAreaLogin(st, deviceStateArea) {
		enabled, err := instanceAreas(st)
		if err == nil && slices.Contains(enabled, functionalarea.DeviceState) {
			out[deviceStateArea] = areaDatabaseSecretName(st.Instance, deviceStateArea)
			out[deviceStateOwnerArea] = areaDatabaseSecretName(st.Instance, deviceStateOwnerArea)
		}
	}
	return out
}

// loginDeployment is the Deployment whose pods hold a login, and the pod template annotation that
// carries the login's generation.
func loginDeployment(area string) (deployment, annotation string) {
	if area == tenantPurgeLogin {
		return string(functionalarea.UserManagement), "devicechain.io/tenant-purge-login-generation"
	}
	return area, areaDatabaseGenerationAnnotation
}

// A retry can reuse a Secret minted by a different process. Only the Deployment's
// pod template tells us whether a rollout onto that generation has been requested.
// A successful release rolls the pods itself.
func restartAreasOnNewLogins(ctx context.Context, typed kubernetes.Interface, st *State, gens map[string]string, releaseErr error) error {
	if releaseErr == nil {
		return nil
	}
	var areas []string
	if gens == nil {
		// Cleanup after an upgrade that may not even have reached Helm.
		// Leave fresh mints alone if staging stopped before the active logins.
		need, err := instanceConnectionNeed(st)
		if err != nil {
			return errors.Join(releaseErr, err)
		}
		for _, a := range append(need.Areas, areaLimit{Area: tenantPurgeLogin}) {
			if !st.mintedAreaLogins[a.Area] {
				areas = append(areas, a.Area)
			}
		}
	} else {
		for a := range gens {
			areas = append(areas, a)
		}
	}
	ns := InstanceNamespace(st.Instance)
	slices.Sort(areas)
	var notes []string
	for _, area := range areas {
		if area == deviceStateOwnerArea || isFenceLogin(area) || stagedWriter(area) {
			continue // No Deployment consumes these logins.
		}
		deployment, annotation := loginDeployment(area)
		dep, err := typed.AppsV1().Deployments(ns).Get(ctx, deployment, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue // First install.
		}
		if err != nil {
			notes = append(notes, fmt.Sprintf("checking the database login generation on Deployment %s/%s failed (%v); re-run dcctl upgrade", ns, deployment, err))
			continue
		}
		gen := gens[area]
		var secret *corev1.Secret
		if gens == nil {
			name := areaDatabaseSecretName(st.Instance, area)
			secret, err = typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				releaseErr = errors.Join(releaseErr, err)
				continue
			}
			gen = secret.Annotations[areaDatabaseGenerationAnnotation]
		}
		have, used := dep.Spec.Template.Annotations[annotation]
		if gen == "" || have == gen {
			continue
		}
		if area == tenantPurgeLogin && !used {
			continue // A release from before this login: its pods do not hold it.
		}
		if secret != nil {
			login, err := existingAreaDatabaseLogin(st, areaLimit{Area: area}, secret)
			if err == nil {
				err = recoverAreaPassword(ctx, st, login)
			}
			if err != nil {
				releaseErr = errors.Join(releaseErr, err)
				continue
			}
		}
		patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{%q:%q}}}}}`, annotation, gen)
		if err := stillHoldsTheCluster(ctx, st, "restarting "+deployment+" after the failed release"); err != nil {
			releaseErr = errors.Join(releaseErr, err)
			break
		}
		_, err = typed.AppsV1().Deployments(ns).Patch(ctx, deployment, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{})
		switch {
		case apierrors.IsNotFound(err):
			continue
		case err != nil:
			notes = append(notes, fmt.Sprintf("area %s's database login generation changed, and patching its "+
				"Deployment to restart its pods failed (%v); restart them "+
				"(kubectl -n %s rollout restart deployment/%s)", area, err, ns, deployment))
		default:
			// Says what dcctl did, and no more: the patch was accepted, which starts a rollout; whether
			// the new pods come up, and whether the login takes the password they bring, is not
			// something this path waited for or checked.
			notes = append(notes, fmt.Sprintf("area %s's database login generation changed, so dcctl "+
				"patched its Deployment's pod template (%s=%s) to restart its pods "+
				"onto it, and did not wait for them; follow it with kubectl -n %s rollout status deployment/%s",
				area, annotation, gen, ns, deployment))
		}
	}
	if len(notes) == 0 {
		return releaseErr
	}
	return fmt.Errorf("%w\n\n%s", releaseErr, strings.Join(notes, "\n"))
}

// publishWriterServingSecret projects the staged login into the Secret name
// of the v2 serving area. The v1.18 shared configuration stays available to
// its other users. The probe must authenticate using these exact bytes.
func publishWriterServingSecret(ctx context.Context, typed kubernetes.Interface, st *State, area, staged string,
	probe func(context.Context, string, string) error,
) error {
	ns := InstanceNamespace(st.Instance)
	api := typed.CoreV1().Secrets(ns)
	target := areaDatabaseSecretName(st.Instance, area)
	stagedName := areaDatabaseSecretName(st.Instance, staged)
	s, err := api.Get(ctx, stagedName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("cannot read staged database Secret %s/%s", ns, stagedName)
	}
	login, err := existingAreaDatabaseLogin(st, areaLimit{Area: staged}, s)
	gen := s.Annotations[areaDatabaseGenerationAnnotation]
	if err != nil || gen == "" || s.DeletionTimestamp != nil {
		return fmt.Errorf("staged database Secret %s/%s has invalid credentials, generation or ownership", ns, stagedName)
	}
	user := areaRoleName(st.Instance, staged)
	if err := probe(ctx, user, login.Password); err != nil {
		return fmt.Errorf("cannot authenticate with staged database Secret %s/%s", ns, stagedName)
	}

	current, err := api.Get(ctx, target, metav1.GetOptions{})
	owner := instanceOwner(st.Instance, st.InstanceUID)
	if err == nil {
		if foreignReason(readOwnership(current), owner) == "" && current.DeletionTimestamp == nil &&
			string(current.Data[secretKeyUsername]) == user && string(current.Data[secretKeyPassword]) == login.Password &&
			current.Annotations[areaDatabaseGenerationAnnotation] == gen {
			return nil
		}
		return fmt.Errorf("database Secret %s/%s differs from the staged serving credential; refusing to overwrite it", ns, target)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("cannot read serving database Secret %s/%s", ns, target)
	}
	if err := stillHoldsTheCluster(ctx, st, "publishing the serving database login"); err != nil {
		return err
	}
	if err := writeOwnedSecret(ctx, typed, owner, ownedSecret{
		CreateOnly: true, Name: target, Namespace: ns, Type: corev1.SecretTypeOpaque,
		Annotations: map[string]string{areaDatabaseGenerationAnnotation: gen},
		Data:        map[string]string{secretKeyUsername: user, secretKeyPassword: login.Password},
	}, time.Now); err != nil {
		return fmt.Errorf("cannot publish serving database Secret %s/%s; rerun dcctl to verify its state", ns, target)
	}
	return nil
}
