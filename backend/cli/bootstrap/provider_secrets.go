// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets/escrow"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
)

const providerRoot = "fleet-identity-root"

var errCustody = errors.New("provider Secret or escrow absent, invalid or conflicting")

func providerEntropy() []byte {
	key := make([]byte, 32)
	rand.Read(key)
	return key
}

// Reuse the instance envelope and its exclusive, verified publication.
// A colon keeps this identity outside the instance token grammar.
func providerEscrow(path, passFile, binding string, create bool) (string, string, error) {
	return providerEscrowChecked(path, passFile, binding, create, nil, nil)
}

func providerEscrowChecked(path, passFile, binding string, create bool, confirm func() error, reserve func(string) error) (string, string, error) {
	if path == "" || passFile == "" || binding == "" {
		return "", "", errCustody
	}
	name := "fleet:" + binding
	data, err := os.ReadFile(path)
	var key string
	switch {
	case err == nil:
		art, err := escrow.Decode(data)
		if err != nil || art.Instance != name {
			return "", "", errCustody
		}
		plan, err := ResolveEscrowPlan(name, EscrowFlags{RestoreFile: path, PassphraseFile: passFile})
		if err != nil {
			return "", "", errCustody
		}
		key = plan.RestoredRootKey
	case os.IsNotExist(err) && create:
		plan, err := ResolveEscrowPlan(name, EscrowFlags{File: path, PassphraseFile: passFile})
		if err != nil || plan.Path == "" || plan.Passphrase == "" {
			return "", "", errCustody
		}
		root := providerEntropy()
		defer zeroBytes(root)
		key = base64.StdEncoding.EncodeToString(root)
		var bind func() error
		reserving := false
		if reserve != nil {
			bind = func() error {
				reserving = true
				return reserve(escrow.Fingerprint(root))
			}
		}
		if err = writeEscrow(plan, key, name, time.Now(), confirm, bind); err != nil {
			if errors.Is(err, errEscrowPublishLocked) {
				return "", "", providerPublishLock(path)
			}
			if reserving {
				return "", "", errInstallEscrow
			}
			return "", "", errCustody
		}
	default:
		return "", "", errCustody
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return "", "", errCustody
	}
	defer zeroBytes(raw)
	return key, escrow.Fingerprint(raw), nil
}

type providerSecrets struct {
	refs                              providerGenerations
	api                               typed.SecretInterface
	binding, target, cluster, request string
	install                           *providerInstallFence
	offline                           *providerInstallFence
	inspect                           bool
	requireAll                        bool
	seed                              []byte
}

func fenceFromSecrets(s providerSecrets) *providerLifecycle {
	if s.install != nil {
		return s.install.lifecycle
	}
	if s.offline != nil {
		return s.offline.lifecycle
	}
	return nil
}

func (s providerSecrets) beforeWrite(ctx context.Context) error {
	if s.inspect {
		return errCustody
	}
	if s.install != nil {
		return s.install.check(ctx)
	}
	if s.offline != nil {
		if err := s.offline.check(ctx); err != nil {
			return err
		}
		if l := s.offline.lifecycle; l != nil && !providerWritersOffline(ctx, s.offline.k, l.state.Namespace) {
			return errTarget
		}
	}
	return ctx.Err()
}

func providerSecretError(name string) error {
	return fmt.Errorf("provider Secret %s absent, inaccessible or conflicting", name)
}

func (s providerSecrets) labels() map[string]string {
	return map[string]string{"app.kubernetes.io/managed-by": "dcctl", "app.kubernetes.io/part-of": "devicechain-fleet", "devicechain.io/cluster": s.cluster}
}

// All outputs are create-only. A lost reply resumes only within this
// cluster, installation plan and request. No apply/overwrite on mismatch.
func (s providerSecrets) ensure(ctx context.Context, name string, fixed map[string][]byte, random ...string) (*v1.Secret, error) {
	if id := s.refs[name]; id != "" {
		s.request = id
		name = s.refs.name(name)
	}
	l := fenceFromSecrets(s)
	created := false
	obj, err := s.api.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if s.requireAll {
			return nil, providerSecretError(name)
		}
		if s.inspect {
			return nil, nil
		}
		data := map[string][]byte{}
		for k, v := range fixed {
			data[k] = v
		}
		for _, k := range random {
			data[k] = []byte(base64.StdEncoding.EncodeToString(providerEntropy()))
		}
		immutable := true
		if err := s.beforeWrite(ctx); err != nil {
			return nil, err
		}
		if l != nil {
			if l.state.Objects["Secret/"+name] != "" {
				return nil, providerSecretError(name)
			}
			if err := l.plan(ctx, "create Secret/"+name, ""); err != nil {
				return nil, err
			}
		}
		created = true
		fence := s.install
		if fence == nil {
			fence = s.offline
		}
		if fence == nil {
			return nil, errCustody
		}
		err = providerWrite(ctx, fence.claim, "creating Secret/"+name, func(ctx context.Context) error {
			var e error
			obj, e = s.api.Create(ctx, &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: s.labels(), Annotations: s.annotations()}, Immutable: &immutable, Data: data}, metav1.CreateOptions{})
			return e
		})
		fixed, random = data, nil
	}
	if err != nil || obj == nil || obj.Name != name {
		return nil, providerSecretError(name)
	}
	if _, err := s.check(obj, fixed, random...); err != nil {
		return nil, providerSecretError(name)
	}
	if l != nil && !s.inspect {
		if created {
			if err = l.observed(ctx, "Secret/"+name, obj.UID, string(obj.Data["fingerprint"])); err != nil {
				return nil, err
			}
		} else if obj.UID == "" || l.state.Objects["Secret/"+name] != obj.UID {
			return nil, providerSecretError(name)
		}
	}
	return obj, nil
}

func (s providerSecrets) annotations() map[string]string {
	return map[string]string{"devicechain.io/target": s.target, "devicechain.io/plan": s.binding, "devicechain.io/cluster": s.cluster, "devicechain.io/request": s.request}
}

func (s providerSecrets) check(obj *v1.Secret, fixed map[string][]byte, random ...string) (*v1.Secret, error) {
	if obj == nil || obj.Immutable == nil || !*obj.Immutable || len(obj.Data) != len(fixed)+len(random) {
		return nil, errCustody
	}
	if obj.DeletionTimestamp != nil {
		return nil, errCustody
	}
	if s.install != nil {
		for k, v := range s.labels() {
			if obj.Labels[k] != v {
				return nil, errCustody
			}
		}
	}
	for k, v := range s.annotations() {
		// Older standalone bootstrap tickets carry the target in data only.
		if s.install == nil && k == "devicechain.io/target" && obj.Annotations[k] == "" {
			continue
		}
		if v == "" || obj.Annotations[k] != v {
			return nil, errCustody
		}
	}
	for k, v := range fixed {
		if len(v) == 0 || !bytes.Equal(v, obj.Data[k]) {
			return nil, errCustody
		}
	}
	for _, k := range random {
		raw, err := base64.StdEncoding.DecodeString(string(obj.Data[k]))
		if err != nil || len(raw) != 32 {
			return nil, errCustody
		}
	}
	return obj, nil
}

// Refuse conflicting custody before migrations or offline key rotation.
func (s providerSecrets) checkRoot(ctx context.Context, key string) error {
	obj, err := s.api.Get(ctx, providerRoot, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || obj.Immutable == nil || !*obj.Immutable || obj.Annotations["devicechain.io/cluster"] != s.cluster || obj.Annotations["devicechain.io/plan"] != s.binding || !bytes.Equal(obj.Data["root-key"], []byte(key)) {
		return errCustody
	}
	return nil
}

func (s providerSecrets) derived(name, k string) ([]byte, error) {
	if len(s.seed) == 0 {
		return nil, errCustody
	}
	raw, err := hkdf.Key(sha256.New, s.seed, nil, "dcctl/provider/"+s.target+"/"+s.refs.request(name, s.request)+"/"+name+"/"+k, 32)
	if err != nil {
		return nil, errCustody
	}
	return []byte(base64.StdEncoding.EncodeToString(raw)), nil
}

func (s providerSecrets) publish(ctx context.Context, key string, um, fleet *providerConnection, dbCA, brokerCA []byte) error {
	if _, err := s.ensure(ctx, providerRoot, map[string][]byte{"root-key": []byte(key)}); err != nil {
		return err
	}
	if _, err := s.ensure(ctx, "fleet-identity-db", map[string][]byte{"host": []byte(um.Host), "port": []byte(strconv.Itoa(int(um.Port))), "database": []byte(um.Database), "username": []byte(um.runtime), "password": []byte(um.runtimePass), "ca.crt": dbCA}); err != nil {
		return err
	}
	if _, err := s.ensure(ctx, "fleet-db", map[string][]byte{"dsn": []byte(fleet.dsn(true)), "ca.crt": dbCA}); err != nil {
		return err
	}
	seen := map[string]bool{key: true}
	for _, plan := range []struct {
		name   string
		fixed  map[string][]byte
		random []string
	}{
		{"fleet-identity-broker", map[string][]byte{"ca.crt": brokerCA}, []string{"app-password", "identity-password"}},
		{"fleet-browser", nil, []string{"cookie-key"}},
		{"fleet-standing", nil, []string{"credential"}},
	} {
		random := plan.random
		if s.install != nil || s.offline != nil && s.offline.lifecycle != nil && s.offline.lifecycle.state.Operation.Kind == "restore" {
			// Only the offline intent holds the independent install seed. Pin
			// every generated value across lost replies and detect replacement
			// even when the substitute is a valid 32-byte key.
			if plan.fixed == nil {
				plan.fixed = map[string][]byte{}
			}
			for _, k := range random {
				if len(s.seed) == 0 {
					// No authenticated intent yet. Refuse any existing material.
					if !s.inspect {
						return errCustody
					}
					plan.fixed[k] = nil
					continue
				}
				value, err := s.derived(plan.name, k)
				if err != nil {
					return err
				}
				plan.fixed[k] = value
			}
			random = nil
		}
		obj, err := s.ensure(ctx, plan.name, plan.fixed, random...)
		if err != nil {
			return err
		}
		if obj == nil {
			continue
		}
		for _, k := range plan.random {
			v := string(obj.Data[k])
			if seen[v] {
				return providerSecretError(plan.name)
			}
			seen[v] = true
		}
	}
	return nil
}

func providerAdoption(data []byte, project string) ([]byte, error) {
	var keys map[string]string
	if json.Unmarshal(data, &keys) != nil || len(keys) != 1 {
		return nil, errCustody
	}
	raw, err := hex.DecodeString(keys[project])
	if err != nil || len(raw) != 32 {
		return nil, errCustody
	}
	sum := sha256.Sum256([]byte(keys[project]))
	return sum[:], nil
}

func checkProviderTLS(ctx context.Context, api typed.SecretInterface, name, hostname string, ca []byte) error {
	obj, err := api.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return errCustody
	}
	pair, err := tls.X509KeyPair(obj.Data["tls.crt"], obj.Data["tls.key"])
	if err != nil {
		return errCustody
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.VerifyHostname(hostname) != nil || time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
		return errCustody
	}
	if ca != nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return errCustody
		}
		chain := x509.NewCertPool()
		for _, der := range pair.Certificate[1:] {
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				return errCustody
			}
			chain.AddCert(cert)
		}
		if _, err = leaf.Verify(x509.VerifyOptions{Roots: pool, Intermediates: chain, DNSName: hostname}); err != nil {
			return errCustody
		}
	}
	return nil
}
