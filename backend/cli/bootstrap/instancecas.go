// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
)

type instanceWrite func(context.Context) error

type instanceCAS struct {
	read     func() (*dcv1beta1.Instance, error)
	validate func(first, current *dcv1beta1.Instance) error
	prepare  func(current *dcv1beta1.Instance) (instanceWrite, error)
	confirm  func(context.Context) error

	missingVersion func() error
	backoff        wait.Backoff
	retryable      func(error) bool
}

// retryInstanceCAS takes one fresh read per attempt. The validator gets nil on
// the first attempt and the original, unedited snapshot on every retry. A nil
// read (absent) or nil write (unchanged) ends the operation without dispatch.
func retryInstanceCAS(ctx context.Context, cas instanceCAS) error {
	var first *dcv1beta1.Instance
	return retry.OnError(cas.backoff, cas.retryable, func() error {
		cur, err := cas.read()
		if err != nil || cur == nil {
			return err
		}
		if err := cas.validate(first, cur); err != nil {
			return err
		}
		if first == nil {
			first = cur.DeepCopy()
		}
		version := cur.ResourceVersion
		write, err := cas.prepare(cur)
		if err != nil || write == nil {
			return err
		}
		if version == "" {
			return cas.missingVersion()
		}
		if cur.ResourceVersion != version {
			return fmt.Errorf("refusing to write instance %q with a changed resourceVersion", cur.Name)
		}
		if err := cas.confirm(ctx); err != nil {
			return err
		}
		return write(ctx)
	})
}
