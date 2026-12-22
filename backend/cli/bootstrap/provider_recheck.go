// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/tls"
	"errors"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// A recheck of a completed publication can fail in two ways. It can read
// something that contradicts the publication: another pod, image, endpoint,
// trust policy, signer or an open private path. Or it can fail to find out:
// a lost connection, a timeout, an unreadable object, a workload that is not
// ready. Only the first closes the console. Checks say which one it was with
// these types. The text of an error never decides it.

// contradiction marks a check that read a state the publication excludes.
type contradiction struct{ error }

func (e *contradiction) Unwrap() error { return e.error }

// unread marks a check whose object could not be read at all.
type unread struct{ error }

func (e *unread) Unwrap() error { return e.error }

func contradicts(err error) error {
	if err == nil {
		return nil
	}
	return &contradiction{err}
}

func contradicted(err error) bool {
	var c *contradiction
	return errors.As(err, &c)
}

func unreadable(err error) bool {
	var u *unread
	return errors.As(err, &u)
}

// refuse returns refusal for a check that combined a Kubernetes read with
// what it expected to find. NotFound is an answer. Any other read error is
// not.
func refuse(read, refusal error) error {
	if read != nil && !apierrors.IsNotFound(read) {
		return &unread{refusal}
	}
	return contradicts(refusal)
}

// refuseAs replaces the text of err and keeps its class.
func refuseAs(err, refusal error) error {
	switch {
	case contradicted(err):
		return contradicts(refusal)
	case unreadable(err):
		return &unread{refusal}
	}
	return refusal
}

// refuseHTTP classifies a request that got no response. A certificate that
// was presented and refused is an answer. A connection failure is not.
func refuseHTTP(err, refusal error) error {
	var cert *tls.CertificateVerificationError
	if contradicted(err) || errors.As(err, &cert) {
		return contradicts(refusal)
	}
	return refusal
}

// refuseStatus classifies an unexpected status. An overloaded or failing
// hop does not describe the console behind it.
func refuseStatus(code int, refusal error) error {
	if code >= 500 || code == http.StatusTooManyRequests || code == http.StatusRequestTimeout {
		return refusal
	}
	return contradicts(refusal)
}

// firstFailure keeps the first failure that is only inconclusive, so that a
// check can go on looking for a contradiction behind it.
type firstFailure struct{ err error }

func (f *firstFailure) note(err error) {
	if f.err == nil {
		f.err = err
	}
}
