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
// logins with the passwords their Secrets hold. It writes nothing for an instance that runs no
// area-bound relational area.
func ensureAreaDatabaseSecrets(ctx context.Context, typed kubernetes.Interface, st *State, want []areaLimit) ([]areaLogin, error) {
	if len(want) == 0 {
		return nil, nil
	}
	ns := InstanceNamespace(st.Instance)
	logins := make([]areaLogin, 0, len(want))
	for _, a := range want {
		if err := validateAreaRoleName(st.Instance, a.Area); err != nil {
			return nil, err
		}
		role := areaRoleName(st.Instance, a.Area)
		name := areaDatabaseSecretName(st.Instance, a.Area)
		s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		switch {
		case err == nil:
			// 🔴 OWNERSHIP FIRST: the password below re-passwords a login, so a Secret that is not this
			// instance's (not dcctl's, or a previous generation's) is refused before anything reads it.
			if reason := foreignReason(readOwnership(s), instanceOwner(st.Instance, st.InstanceUID)); reason != "" {
				return nil, &ErrForeignSecret{ns, name, reason}
			}
			user, pass := string(s.Data[secretKeyUsername]), string(s.Data[secretKeyPassword])
			if user != role {
				return nil, fmt.Errorf("Secret %s/%s names the login %q, and area %s of this instance signs in as %q. "+
					"Refusing to re-password a login the Secret does not name: delete the Secret to have dcctl mint "+
					"a new password, or correct its %q", ns, name, user, a.Area, role, secretKeyUsername)
			}
			if _, verr := scramSHA256Verifier(pass); verr != nil {
				return nil, fmt.Errorf("Secret %s/%s exists but holds no usable %q (%v), so area %s could not sign "+
					"in to the relational store. Refusing to mint over it: delete the Secret to have dcctl mint a new "+
					"password", ns, name, secretKeyPassword, verr, a.Area)
			}
			logins = append(logins, areaLogin{Area: a.Area, Password: pass, Limit: a.Limit})
			continue // present: never replaced here
		case !apierrors.IsNotFound(err):
			return nil, fmt.Errorf("reading the database login of %s from Secret %s/%s: %w", a.Area, ns, name, err)
		}
		pass, err := newAreaDatabasePassword()
		if err != nil {
			return nil, err
		}
		gen, err := newAreaDatabaseGeneration()
		if err != nil {
			return nil, err
		}
		if err := stillHoldsTheCluster(ctx, st, "creating the area's database login Secret"); err != nil {
			return nil, err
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
			return nil, err
		}
		if st.mintedAreaLogins == nil {
			st.mintedAreaLogins = map[string]bool{}
		}
		st.mintedAreaLogins[a.Area] = true
		logins = append(logins, areaLogin{Area: a.Area, Password: pass, Limit: a.Limit})
	}
	return logins, nil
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
// them. An instance that runs no area-bound relational area reads nothing.
func areaDatabaseLoginGenerations(ctx context.Context, typed kubernetes.Interface, st *State) (map[string]string, error) {
	need, err := instanceConnectionNeed(st)
	if err != nil {
		return nil, err
	}
	if len(need.Areas) == 0 {
		return nil, nil
	}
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
	out := make(map[string]interface{}, len(areas))
	for _, a := range areas {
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

// restartAreasOnNewLogins is releaseErr, after a FAILED release, with the pods of every area whose
// login this run re-passworded restarted onto the new password.
//
// 🔴 THE LOGIN WAS RE-PASSWORDED BEFORE THE RELEASE, so a release that fails afterwards (a hook Job,
// a timeout) leaves the area's running pods holding a password the login no longer takes: they keep
// serving on the connections they have and cannot open another. The release would have rolled them
// through the generation stamp on their pod template, and it did not get that far. So the stamp is
// patched onto the Deployment here, which restarts its pods with the Secret's new password, and the
// error says so. A Deployment that does not exist yet (a first install) has no pods to restart. A
// release that succeeded is returned untouched: it rolled them itself.
func restartAreasOnNewLogins(ctx context.Context, typed kubernetes.Interface, st *State, gens map[string]string, releaseErr error) error {
	if releaseErr == nil || len(st.mintedAreaLogins) == 0 {
		return releaseErr
	}
	ns := InstanceNamespace(st.Instance)
	areas := make([]string, 0, len(st.mintedAreaLogins))
	for a := range st.mintedAreaLogins {
		if a == deviceStateOwnerArea || isFenceLogin(a) {
			continue // Neither is a Deployment's login: the affinity bootstrap Job, or the fence control path.
		}
		areas = append(areas, a)
	}
	slices.Sort(areas)
	var notes []string
	for _, area := range areas {
		gen := gens[area]
		if gen == "" {
			notes = append(notes, fmt.Sprintf("this run minted a new password for area %s's database login before "+
				"the release failed, and no generation was read for it; restart its pods (kubectl -n %s rollout "+
				"restart deployment/%s)", area, ns, area))
			continue
		}
		patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{%q:%q}}}}}`, areaDatabaseGenerationAnnotation, gen)
		if err := stillHoldsTheCluster(ctx, st, "restarting "+area+" after the failed release"); err != nil {
			releaseErr = errors.Join(releaseErr, err)
			break
		}
		_, err := typed.AppsV1().Deployments(ns).Patch(ctx, area, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{})
		switch {
		case apierrors.IsNotFound(err):
			continue
		case err != nil:
			notes = append(notes, fmt.Sprintf("this run minted a new password for area %s's database login before "+
				"the release failed, and patching its Deployment to restart its pods failed (%v); restart them "+
				"(kubectl -n %s rollout restart deployment/%s)", area, err, ns, area))
		default:
			// Says what dcctl did, and no more: the patch was accepted, which starts a rollout; whether
			// the new pods come up, and whether the login takes the password they bring, is not
			// something this path waited for or checked.
			notes = append(notes, fmt.Sprintf("this run minted a new password for area %s's database login before "+
				"the release failed, so dcctl patched its Deployment's pod template (%s=%s) to restart its pods "+
				"onto it, and did not wait for them; follow it with kubectl -n %s rollout status deployment/%s",
				area, areaDatabaseGenerationAnnotation, gen, ns, area))
		}
	}
	if len(notes) == 0 {
		return releaseErr
	}
	return fmt.Errorf("%w\n\n%s", releaseErr, strings.Join(notes, "\n"))
}
