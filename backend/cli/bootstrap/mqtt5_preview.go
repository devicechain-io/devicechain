// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

type mqtt5PreviewCredentials struct {
	login        natsauth.Login
	seed, public string
}

func mqtt5PreviewEnabled(values map[string]interface{}) bool {
	on, _ := lookupPath(values, splitPath("mqtt5Preview.enabled"))
	return on == true
}

// prepareMQTT5Preview reads the owned Secret before planning and reuses the deployed
// bcrypt hash. A new credential is persisted under the instance claim before applying
// the broker plan, so retrying a partial apply uses the same password and curve key.
func prepareMQTT5Preview(ctx context.Context, typed kubernetes.Interface, st *State) error {
	st.mqtt5Preview = nil
	enabled := mqtt5PreviewEnabled(st.ValuesOverlay)
	if st.SkipInfrastructure && (enabled || mqtt5PreviewEnabled(st.ValuesOverlayRecorded)) {
		return errors.New("MQTT 5 Preview requires a broker apply. Run the upgrade without --skip-infrastructure")
	}
	if !enabled {
		return nil
	}
	if st.Values["natsCalloutIssuerPublic"] == "" || st.Values["natsCalloutXKeyPublic"] == "" {
		return errors.New("MQTT 5 Preview requires the device auth-callout issuer and curve key")
	}

	pw, seed, err := readMQTT5PreviewSecret(ctx, typed, st)
	if err != nil {
		return err
	}
	hashes := lookupDeployedBrokerHashes(ctx, st.KubeContext, InstanceNamespace(st.Instance), natsStatefulSetName)
	hash := hashes.Logins[natsauth.MQTT5FrontendUser]
	if pw == "" && hash != "" {
		return errors.New("the broker has an MQTT 5 Preview login but its Secret is missing. Restore the Secret or disable the Preview with a full upgrade before enabling it again")
	}
	login, err := natsauth.MQTT5FrontendLogin(pw, hash)
	if err != nil {
		return err
	}
	var public string
	if seed == "" {
		seed, public, err = natsauth.GenerateXKey()
	} else {
		public, err = natsauth.XKeyPublicFromSeed(seed)
	}
	if err != nil {
		return errors.New("MQTT 5 Preview could not prepare the listener curve key")
	}
	st.mqtt5Preview = &mqtt5PreviewCredentials{login: login, seed: seed, public: public}
	return nil
}

func readMQTT5PreviewSecret(ctx context.Context, typed kubernetes.Interface, st *State) (string, string, error) {
	ns, name := InstanceNamespace(st.Instance), natsLoginSecretName(st.Instance, messaging.MQTT5FrontendPrincipal)
	s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", "", nil
	}
	if err != nil {
		// A server-side error may include values from the submitted Secret.
		return "", "", fmt.Errorf("reading MQTT 5 Preview Secret %s/%s failed", ns, name)
	}
	if foreignReason(readOwnership(s), instanceOwner(st.Instance, st.InstanceUID)) != "" {
		return "", "", fmt.Errorf("MQTT 5 Preview Secret %s/%s is not owned by this instance", ns, name)
	}
	pw, seed := string(s.Data[natsLoginPasswordKey]), string(s.Data["xkeySeed"])
	if pw == "" || seed == "" || string(s.Data[natsLoginUserKey]) != natsauth.MQTT5FrontendUser {
		return "", "", fmt.Errorf("MQTT 5 Preview Secret %s/%s is missing its broker login or curve seed", ns, name)
	}
	return pw, seed, nil
}

func writeMQTT5PreviewSecret(ctx context.Context, typed kubernetes.Interface, st *State) error {
	if !mqtt5PreviewEnabled(st.ValuesOverlay) {
		return nil
	}
	c := st.mqtt5Preview
	if c == nil {
		return errors.New("MQTT 5 Preview broker credentials were not prepared")
	}
	// The upgrade plans before it takes the claim. Refuse to overwrite a credential
	// created by another completed run while this run was planning.
	pw, seed, err := readMQTT5PreviewSecret(ctx, typed, st)
	if err != nil {
		return err
	}
	if pw != "" && (c.login.Password != pw || c.seed != seed) {
		return errors.New("MQTT 5 Preview credentials changed during planning. Re-run the upgrade")
	}
	ns, name := InstanceNamespace(st.Instance), natsLoginSecretName(st.Instance, messaging.MQTT5FrontendPrincipal)
	data := map[string]string{
		natsLoginUserKey:     c.login.User,
		natsLoginPasswordKey: c.login.Password,
		"xkeySeed":           c.seed,
		"frontendPublic":     c.public,
		"responderPublic":    st.Values["natsCalloutXKeyPublic"],
		"issuerPublic":       st.Values["natsCalloutIssuerPublic"],
	}
	if ca := st.Values["natsCA"]; ca != "" {
		data["ca.crt"] = ca
	}
	if err := writeOwnedSecret(ctx, typed, instanceOwner(st.Instance, st.InstanceUID), ownedSecret{
		Name: name, Namespace: ns, Type: corev1.SecretTypeOpaque,
		Labels: map[string]string{"app.kubernetes.io/component": messaging.MQTT5FrontendPrincipal},
		Data:   data,
	}, time.Now); err != nil {
		return fmt.Errorf("writing MQTT 5 Preview Secret %s/%s failed", ns, name)
	}
	return nil
}
