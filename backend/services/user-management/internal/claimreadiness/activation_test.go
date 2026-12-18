// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type activationKeys struct{ private ed25519.PrivateKey }

func (k activationKeys) SignActivation(data []byte) ([]byte, error) {
	return ed25519.Sign(k.private, data), nil
}
func (k activationKeys) VerifyActivation(data, sig []byte) bool {
	return ed25519.Verify(k.private.Public().(ed25519.PublicKey), data, sig)
}

func TestActivationOwnerSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	_, signer, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	um := activationKeys{signer}
	v := Census{Writers: map[string][]Writer{
		cj.DeviceManagement: {{UID: "dm", ExpectedArea: true, IP: "127.0.0.1"}},
		cj.CommandDelivery:  {{UID: "cd", ExpectedArea: true, IP: "127.0.0.2"}},
	}}
	proof := cj.ActivationProof{ActivationBinding: cj.ActivationBinding{TenantId: "a", Incarnation: 1, Epoch: 2, Revision: 3, RequestID: "one", Target: "SHADOW"}, ProofRound: 4, CensusHash: v.Hash()}
	want := Requirement{Owner: cj.CommandDelivery, Kind: cj.ReceiptGrantsClear, Subject: cj.StoreSubject}
	for _, fault := range []string{"", "wrong uid", "untrusted key", "different key", "altered observation", "different purge"} {
		t.Run(fault, func(t *testing.T) {
			peer := queryFunc(func(_ context.Context, url, tenant, query string, vars map[string]any, out any) error {
				require.Equal(t, "http://127.0.0.2:8080/graphql", url)
				require.Equal(t, "a", tenant)
				if query == activationProbe {
					uid := "cd"
					if fault == "wrong uid" {
						uid = "old"
					}
					endorsement, err := um.SignActivation(writerKey(want.Owner, uid, pub))
					require.NoError(t, err)
					if fault == "untrusted key" {
						endorsement = ed25519.Sign(priv, writerKey(want.Owner, uid, pub))
					}
					data, err := json.Marshal(map[string]any{"controlActivationIdentity": map[string]any{"tenant": tenant, "writerUID": uid, "publicKey": pub, "endorsement": endorsement, "erasureEpoch": "7"}})
					require.NoError(t, err)
					return json.Unmarshal(data, out)
				}
				require.Equal(t, activationOperation, query)
				decode := func(key string) []byte {
					b, err := base64.StdEncoding.DecodeString(vars[key].(string))
					require.NoError(t, err)
					return b
				}
				require.True(t, um.VerifyActivation(decode("operation"), decode("signature")))
				var operation struct {
					cj.ActivationProof
					Requirement
					WriterUID string
				}
				require.NoError(t, json.Unmarshal(decode("operation"), &operation))
				require.Equal(t, want, operation.Requirement)
				require.Equal(t, "cd", operation.WriterUID)
				require.EqualValues(t, 7, *operation.ErasureEpoch)
				r := cj.ActivationReceipt{ActivationProof: operation.ActivationProof, Subject: want.Subject, Owner: want.Owner, Kind: want.Kind, ObservedAt: time.Now().UTC().Truncate(time.Microsecond)}
				if fault == "different purge" {
					*r.ErasureEpoch = 9
				}
				r.Evidence = ed25519.Sign(priv, Statement(r))
				if fault == "different key" {
					r.Evidence = ed25519.Sign(signer, Statement(r))
				}
				if fault == "altered observation" {
					r.ObservedAt = r.ObservedAt.Add(time.Second)
				}
				raw, err := json.Marshal(r)
				require.NoError(t, err)
				data, err := json.Marshal(map[string]any{"controlActivationReceipt": raw})
				require.NoError(t, err)
				return json.Unmarshal(data, out)
			})
			collect := NewCollector(peer, issueTestToken, um, config.ServiceEndpoint{}, config.ServiceEndpoint{Port: 8080})
			result, err := collect(t.Context(), v, proof, want, nil)
			if fault == "" {
				require.NoError(t, err)
				require.Equal(t, cj.ReceiptGrantsClear, result.Kind)
			} else {
				require.Error(t, err)
			}
		})
	}
}
