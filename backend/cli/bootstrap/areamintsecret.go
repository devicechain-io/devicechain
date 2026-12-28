// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/auth"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The mint credential of an AREA-BOUND area (auth.AreaBoundCallers), in a Secret of its own.
//
// An area-bound area obtains service tokens only by presenting this credential to user-management's
// area-bound endpoint, which derives the token's subject from it and enforces the area's ceiling on
// every token minted that way. Its client never uses the shared service secret — but its pod still
// mounts the instance document, which carries it (helmValues writes infrastructure.serviceAuth into
// every area's document), until the area-bound areas are given a restricted one. The credential
// lives where the per-area broker logins live: a Secret named for the area,
// mounted by that area's Deployment and by user-management (which checks it), and by nothing else
// (templates/deployment.yaml). It is never a key in the instance document, which every pod mounts,
// and never a Helm value.
//
// 🔑 IT IS MINTED ONCE AND NEVER REPLACED HERE. bootstrap, enable-area and upgrade all pass through
// helmInstall, which calls ensureAreaMintSecrets before the release: a Secret that is absent is
// minted; one that is present is left exactly as it is. A present Secret with no usable credential is
// an error, not an invitation to mint over it — the operator who broke it decides.

const (
	// areaMintCredentialKey is the key the chart's volume projects (templates/deployment.yaml) and the
	// file both sides read (auth.AreaMintCredentialKey).
	areaMintCredentialKey = auth.AreaMintCredentialKey

	// areaMintCredentialBytes is the entropy of a minted credential.
	areaMintCredentialBytes = 32
)

// areaMintSecretName is the Secret the chart mounts for an area-bound area by default
// (devicechain.areaMintSecret in templates/_helpers.tpl).
func areaMintSecretName(instance, area string) string {
	return "dci-" + instance + "-mint-" + area
}

// areaMintAreas lists the area-bound areas that need reduced configuration and database setup.
func areaMintAreas(st *State) ([]string, error) {
	return mintCredentialSubjects(st, false)
}

// hostedCallers are the bound callers that run inside an area under a name of their own, and that
// area. Each has a credential when this run installs the area in needs.
var hostedCallers = []struct {
	caller string
	host   functionalarea.FunctionalArea
	needs  functionalarea.FunctionalArea
}{
	{auth.FleetOTACaller, functionalarea.DeviceManagement, functionalarea.UpdateMgmt},
	{auth.FleetCommandsCaller, functionalarea.DeviceManagement, functionalarea.CommandDelivery},
	{auth.BoardReportCaller, functionalarea.NotificationMgmt, functionalarea.NotificationMgmt},
}

// mintCredentialSubjects also includes the hosted callers for credential provisioning.
func mintCredentialSubjects(st *State, includeHosted bool) ([]string, error) {
	areas, err := instanceAreas(st)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range areas {
		if isAreaBound(string(a)) {
			out = append(out, string(a))
		}
	}
	for _, h := range hostedCallers {
		if includeHosted && slices.Contains(areas, h.needs) {
			out = append(out, h.caller)
		}
	}
	return out, nil
}

// isAreaBound is auth.IsAreaBoundCaller. A variable only so a test can stand an area the catalog
// already deploys in for one that is not in it yet; nothing else assigns it.
var isAreaBound = auth.IsAreaBoundCaller

// newAreaMintCredential returns a fresh credential: 32 random bytes, base64url without padding.
// A variable only so a test can make a mint fail.
var newAreaMintCredential = func() (string, error) {
	b := make([]byte, areaMintCredentialBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("minting an area credential: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ensureAreaMintSecrets makes sure every mint subject this run deploys has its credential Secret.
// It runs before the release, beside the other per-area Secrets, so the pods find it at container
// start.
func ensureAreaMintSecrets(ctx context.Context, typed kubernetes.Interface, st *State) error {
	areas, err := mintCredentialSubjects(st, true)
	if err != nil {
		return err
	}
	ns := InstanceNamespace(st.Instance)
	for _, area := range areas {
		name := areaMintSecretName(st.Instance, area)
		s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		switch {
		case err == nil:
			if reason := areaMintSecretRefusal(s, instanceOwner(st.Instance, st.InstanceUID)); reason != "" {
				return fmt.Errorf("Secret %s/%s holds the mint credential of area %s, but %s", ns, name, area, reason)
			}
			// Measured as both readers see it: user-management and svcclient trim the mounted
			// file before checking its length, so a value that is only long enough with its
			// whitespace would pass here and fail at every mint.
			if len(strings.TrimSpace(string(s.Data[areaMintCredentialKey]))) < auth.MinAreaCredentialLen {
				return fmt.Errorf("Secret %s/%s exists but holds no usable %q, so area %s can obtain no service token. "+
					"Refusing to mint over it: delete the Secret to have dcctl mint a new credential, or put one of at least %d characters under %q",
					ns, name, areaMintCredentialKey, area, auth.MinAreaCredentialLen, areaMintCredentialKey)
			}
			continue // present: never replaced here
		case !apierrors.IsNotFound(err):
			return fmt.Errorf("reading the mint credential of %s from Secret %s/%s: %w", area, ns, name, err)
		}
		cred, err := newAreaMintCredential()
		if err != nil {
			return err
		}
		if err := stillHoldsTheCluster(ctx, st, "creating the area's mint credential Secret"); err != nil {
			return err
		}
		if err := writeOwnedSecret(ctx, typed, instanceOwner(st.Instance, st.InstanceUID), ownedSecret{
			CreateOnly: true,
			Name:       name,
			Namespace:  ns,
			Type:       corev1.SecretTypeOpaque,
			Labels:     map[string]string{"app.kubernetes.io/component": area},
			Data:       map[string]string{areaMintCredentialKey: cred},
		}, time.Now); err != nil {
			return err
		}
	}
	return nil
}

// areaMintSecretRefusal says why a present mint Secret must not be used by this run, or "" when it
// may be.
//
// 🔴 A SECRET DCCTL WROTE IS USED ONLY IF IT IS THIS GENERATION'S. A destroy that died halfway
// leaves the previous instance's mint Secret behind under the same name; a rebuild that kept it
// would hand the new instance the dead one's credential, which whoever held a copy of the old
// Secret can still present. So a dcctl-stamped Secret is held to foreignReason, the same test every
// other dcctl-written credential is held to. A Secret with NO dcctl stamp is the operator's own
// credential, put there on purpose (the refusal message above invites exactly that), and is used
// as it is: dcctl never writes it, so there is no generation to confuse it with.
func areaMintSecretRefusal(s *corev1.Secret, want secretOwner) string {
	own := readOwnership(s)
	if !own.managed {
		return ""
	}
	return foreignReason(own, want)
}

// prepareAreaMintCredentials is the mint credentials' part of the release, before it: every Secret
// made sure of (ensureAreaMintSecrets), then each one's stamp put into the release values
// (areaMintCredentialStamps), so a Secret this run created rolls the pods that mount it.
//
// It returns the stamps, so the run can tell which of them the release changes
// (changedAreaMintStamps).
func prepareAreaMintCredentials(ctx context.Context, typed kubernetes.Interface, st *State, vals map[string]interface{}) (map[string]string, error) {
	if err := ensureAreaMintSecrets(ctx, typed, st); err != nil {
		return nil, err
	}
	stamps, err := areaMintCredentialStamps(ctx, typed, st)
	if err != nil {
		return nil, err
	}
	withAreaMintCredentialStamps(vals, stamps)
	return stamps, nil
}

// areaMintStampAnnotationPrefix is the pod-template annotation the chart writes, one per mint
// credential the pod mounts, as this prefix followed by the area (templates/deployment.yaml).
const areaMintStampAnnotationPrefix = "checksum/area-mint-"

// areaMintCredentialStamps turns each mint Secret's identity and version into a
// non-secret stamp. The chart writes it onto each pod template that mounts the credential.
//
// 🔴 A MOUNTED SECRET THAT CHANGES DOES NOT REACH A RUNNING POD UNTIL THE KUBELET SYNCS IT. A Secret
// this run minted because it was absent (lost, deleted to rotate it) is a new credential, and the
// running user-management pods keep checking the area's mint against the value they mounted, for as
// long as the kubelet takes to refresh the volume (up to a couple of minutes). In that window every
// mint the area makes is refused, the area's fail-closed tenant gate refuses tenant work, and the
// release, which changed nothing in either pod template, has already reported the instance ready.
// With the stamp on the pod templates, a new or replaced Secret changes them, so the release rolls
// user-management and the area onto it and its bounded wait (newHelmUpgrade) holds the report until
// the new pods are ready. dcctl presents no credential to find out: the rollout is the proof.
//
// The stamp is the Secret's UID and resourceVersion, salted per instance (credentialsStamp), so a
// re-run that minted nothing and an operator who changed nothing roll nothing, while a Secret that
// was re-created, or whose value was edited in place, rolls both. It is read after
// ensureAreaMintSecrets, which leaves every area this run deploys with a Secret, so a missing one is
// an error, not a release without the stamp.
func areaMintCredentialStamps(ctx context.Context, typed kubernetes.Interface, st *State) (map[string]string, error) {
	areas, err := mintCredentialSubjects(st, true)
	if err != nil {
		return nil, err
	}
	if len(areas) == 0 {
		return nil, nil
	}
	ns := InstanceNamespace(st.Instance)
	out := make(map[string]string, len(areas))
	for _, area := range areas {
		name := areaMintSecretName(st.Instance, area)
		s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("reading the mint credential of %s from Secret %s/%s, which dcctl writes "+
				"before the release: %w", area, ns, name, err)
		}
		out[area] = credentialsStamp("area-mint-stamp", st.InstanceUID, s)
	}
	return out, nil
}

// withAreaMintCredentialStamps puts the stamps into the release values.
func withAreaMintCredentialStamps(vals map[string]interface{}, stamps map[string]string) {
	if len(stamps) == 0 {
		return
	}
	inst, _ := vals["instance"].(map[string]interface{})
	if inst == nil {
		inst = map[string]interface{}{}
		vals["instance"] = inst
	}
	m := make(map[string]interface{}, len(stamps))
	for k, v := range stamps {
		m[k] = v
	}
	inst["areaMintCredentialStamps"] = m
}

// changedAreaMintStamps is the areas whose mint stamp this release changes from the one the release
// it replaces was installed with, sorted: the areas whose Deployments it re-stamps. A release that
// carried no stamp (a first install, or the first upgrade onto stamps) changes every one.
func changedAreaMintStamps(previous map[string]interface{}, stamps map[string]string) []string {
	var before map[string]interface{}
	if inst, ok := previous["instance"].(map[string]interface{}); ok {
		before, _ = inst["areaMintCredentialStamps"].(map[string]interface{})
	}
	var out []string
	for area, stamp := range stamps {
		if was, _ := before[area].(string); was != stamp {
			out = append(out, area)
		}
	}
	slices.Sort(out)
	return out
}

// areaMintRolloutPoll is how often awaitAreaMintRollouts reads the Deployments. A variable only so
// a test need not wait seconds.
var areaMintRolloutPoll = 2 * time.Second

// awaitAreaMintRollouts waits, until deadline, for user-management and each area in areas to finish
// rolling onto the pod template this release stamped, and fails naming what is unfinished if they
// have not by then. No area, nothing read.
//
// 🔴 THE RELEASE'S OWN WAIT DOES NOT PROVE THIS. Helm accepts a Deployment once its new ReplicaSet
// has spec.replicas minus maxUnavailable pods ready, and the chart lets maxUnavailable be tuned:
// with one replica and maxUnavailable 1 that is zero, so the release can report success while the
// only user-management pod that would accept the new credential is still starting, and the old
// one, holding the old credential, is still serving. So this holds the report to what
// `kubectl rollout status` holds a Deployment to: the controller has observed the new template,
// every desired replica is updated and ready, and no replica of an older ReplicaSet is left.
func awaitAreaMintRollouts(ctx context.Context, typed kubernetes.Interface, st *State, areas []string, deadline time.Time) error {
	if len(areas) == 0 {
		return nil
	}
	deployments := []string{"user-management"}
	for _, area := range areas {
		for _, h := range hostedCallers {
			if area == h.caller {
				area = string(h.host)
			}
		}
		if !slices.Contains(deployments, area) {
			deployments = append(deployments, area)
		}
	}
	return awaitCredentialRollouts(ctx, typed, st, deployments,
		"the mint credential of "+strings.Join(areas, ", "), deadline)
}

func awaitCredentialRollouts(ctx context.Context, typed kubernetes.Interface, st *State, pending []string, change string, deadline time.Time) error {
	ns := InstanceNamespace(st.Instance)
	for {
		var still []string
		var why []string
		for _, name := range pending {
			d, err := typed.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("reading Deployment %s/%s to confirm %s: %w", ns, name, change, err)
			}
			if reason := rolloutUnfinished(d); reason != "" {
				still = append(still, name)
				why = append(why, fmt.Sprintf("%s: %s (kubectl -n %s rollout status deployment/%s)", name, reason, ns, name))
			}
		}
		if len(still) == 0 {
			return nil
		}
		pending = still
		wait := time.Until(deadline)
		if wait <= 0 {
			return fmt.Errorf("the release succeeded, but the Deployments affected by %s did not finish rolling in time:\n  %s",
				change, strings.Join(why, "\n  "))
		}
		if wait > areaMintRolloutPoll {
			wait = areaMintRolloutPoll
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// rolloutUnfinished says why a Deployment has not finished its rollout, or "" when it has.
func rolloutUnfinished(d *appsv1.Deployment) string {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	s := d.Status
	switch {
	case s.ObservedGeneration < d.Generation:
		return "the controller has not yet observed the new pod template"
	case s.UpdatedReplicas < want:
		return fmt.Sprintf("%d of %d replicas updated", s.UpdatedReplicas, want)
	case s.Replicas > s.UpdatedReplicas:
		return fmt.Sprintf("%d old replicas still running", s.Replicas-s.UpdatedReplicas)
	case s.ReadyReplicas < want || s.AvailableReplicas < want:
		return fmt.Sprintf("%d of %d updated replicas ready", min(s.ReadyReplicas, s.AvailableReplicas), want)
	}
	return ""
}
