// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/nats-io/nats.go"
)

// PublishDenied asks the broker whether this login lacks the right to publish suffix for the
// tenant in ctx. A denied publish is otherwise only a request that times out, the same as a
// broker that is away: the broker sends the denial apart from any reply. An error means the broker
// did not answer, and says nothing about the right.
//
// Nothing is stored. The message names a stream that is not the subject's, which JetStream refuses.
func (nmgr *NatsManager) PublishDenied(ctx context.Context, suffix string) (bool, error) {
	subject, err := nmgr.tenantSubject(ctx, suffix, "")
	if err != nil {
		return false, err
	}
	msg := &nats.Msg{Subject: subject, Header: nats.Header{nats.ExpectedStreamHdr: {"dc-publish-check"}}}
	// The connection keeps only its last error. Another denial at the same moment can take the
	// place of this one, so an answer about another subject is asked again.
	for range 3 {
		if err := nmgr.nc.PublishMsg(msg); err != nil {
			return false, err
		}
		// The denial is on the connection before the answer to this flush is.
		if err := nmgr.nc.FlushWithContext(ctx); err != nil {
			return false, err
		}
		last := nmgr.nc.LastError()
		if !errors.Is(last, nats.ErrPermissionViolation) {
			return false, nil
		}
		if strings.Contains(last.Error(), strconv.Quote(subject)) {
			return true, nil
		}
	}
	return false, errors.New("the broker reported denials of other subjects each time")
}
