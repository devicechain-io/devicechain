// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package workload holds what the v2 workload credentials share: the pod-bound
// service account projection and the canonical form of a signed statement.
//
// Pattern-exempt: private coordination and owner proof wire protocol.
package workload

import (
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var ErrInvalid = errors.New("workload: statement has no canonical form")

// Canonical rejects lossy encodings (including invalid UTF-8) before signing.
func Canonical[T any](value T) ([]byte, error) {
	data, err := json.Marshal(value)
	var decoded T
	if err != nil || json.Unmarshal(data, &decoded) != nil || !reflect.DeepEqual(value, decoded) {
		return nil, ErrInvalid
	}
	return data, nil
}

type objectRef struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// Projection is a pod-bound Kubernetes service account credential.
type Projection struct {
	jwt.RegisteredClaims
	Kubernetes struct {
		Namespace string    `json:"namespace"`
		Account   objectRef `json:"serviceaccount"`
		Pod       objectRef `json:"pod"`
	} `json:"kubernetes.io"`
}

// Matches checks the binding only. The caller must first authenticate the
// exact token through TokenReview or trusted cluster signature verification.
func (c Projection) Matches(namespace, account, accountUID, pod, podUID, audience string, now time.Time) bool {
	k := c.Kubernetes
	return namespace != "" && account != "" && accountUID != "" && pod != "" && podUID != "" &&
		c.IssuedAt != nil && !c.IssuedAt.After(now) && c.ExpiresAt != nil && c.ExpiresAt.After(now) &&
		(c.NotBefore == nil || !c.NotBefore.After(now)) &&
		len(c.Audience) == 1 && c.Audience[0] == audience &&
		c.Subject == "system:serviceaccount:"+namespace+":"+account &&
		k.Namespace == namespace && k.Account == (objectRef{account, accountUID}) && k.Pod == (objectRef{pod, podUID})
}
