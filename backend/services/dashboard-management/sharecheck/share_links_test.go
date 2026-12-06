// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharecheck

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
)

type cannedQuerier struct {
	answer   string
	url      string
	tenant   string
	document string
}

func (c *cannedQuerier) Query(_ context.Context, url, tenant, document string, _ map[string]any, out any) error {
	c.url, c.tenant, c.document = url, tenant, document
	return json.Unmarshal([]byte(c.answer), out)
}

func TestSharePeersRefuseAnswersThatAddWhatWasNotAsked(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	q := &cannedQuerier{}
	p := &SharePeers{Issuer: q, Readers: q, IssuerURL: "u", EligibilityURL: "e", ReadingsURL: "r"}
	asked := sharelink.EligibilityInput{Customer: sharelink.Ref{ID: 5, Token: "acme"}, Devices: []sharelink.Ref{{ID: 7, Token: "pump-1"}}}
	for name, answer := range map[string]string{
		"a device not asked about": `{"eligibility":{"customerId":5,"devices":[{"id":8,"token":"valve-1","readableFrom":"` + at + `"}]}}`,
		"another incarnation":      `{"eligibility":{"customerId":5,"devices":[{"id":9,"token":"pump-1","readableFrom":"` + at + `"}]}}`,
		"no lower bound":           `{"eligibility":{"customerId":5,"devices":[{"id":7,"token":"pump-1"}]}}`,
		"another customer":         `{"eligibility":{"customerId":6,"devices":[]}}`,
		"no answer":                `{}`,
	} {
		q.answer = answer
		_, err := p.Eligibility(context.Background(), "tenant-a", asked)
		require.Error(t, err, name)
	}
	q.answer = `{"eligibility":{"customerId":5,"devices":[{"id":7,"token":"pump-1","readableFrom":"` + at + `"}]}}`
	got, err := p.Eligibility(context.Background(), "tenant-a", asked)
	require.NoError(t, err)
	require.Len(t, got.Devices, 1)
	require.Equal(t, "e", q.url)
	require.Equal(t, sharelink.EligibilityDocument, q.document)

	q.answer = `{"issuer":{"qualifies":true,"grant":"short"}}`
	_, err = p.IssuerStanding(context.Background(), "tenant-a", "pat@a.invalid")
	require.Error(t, err, "a qualifying answer without a full grant")
	q.answer = `{"issuer":{"qualifies":true,"grant":"` + strings.Repeat("a", 64) + `"}}`
	standing, err := p.IssuerStanding(context.Background(), "tenant-a", "pat@a.invalid")
	require.NoError(t, err)
	require.True(t, standing.Qualifies)
	require.Equal(t, "u", q.url)

	q.answer = `{"readings":[[],[]]}`
	_, err = p.Readings(context.Background(), "tenant-a", sharelink.ReadingsInput{Series: []sharelink.SeriesRead{{DeviceToken: "pump-1", Measurement: "t"}}})
	require.Error(t, err, "more answers than series")
}
