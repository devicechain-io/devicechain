// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// Persist the acknowledged identities with intent.
type providerWithdrawal struct {
	Operation, Issuer, Console string
	UID                        [2]types.UID
}

// recoverPublication closes what an interrupted publication or withdrawal left public, before any
// installation preflight. A publication is unverified until the receipt says complete, even if
// Helm already marked it deployed.
func (o ProviderInstallOptions) recoverPublication(ctx context.Context, c providerInstallCluster, p providerPlan) error {
	f := &providerInstallFence{k: c.typed}
	l := &providerLifecycle{f: f, api: c.typed.CoreV1().ConfigMaps(o.Namespace)}
	if err := l.load(ctx); err != nil {
		return err
	}
	if l.current == nil {
		return checkProviderHistory(ctx, c.typed.CoreV1().Secrets(o.Namespace))
	}
	s := l.state
	if s.Operation.Phase != "publishing" && s.Operation.Phase != "withdrawing" {
		return nil
	}
	op := s.Operation
	// Uninstall can close an interrupted install whose routes were both
	// acknowledged, even when the installer lost node access, under a request
	// of its own. It cannot take over the open install request, and no plan of
	// the install is available to it. A route without an acknowledged UID is
	// never guessed at.
	w := op.Withdrawal
	rescue := o.Operation == "uninstall" && op.Kind != "uninstall" && w != nil && w.UID[0] != "" && w.UID[1] != ""
	if rescue {
		if s.Namespace != o.Namespace || s.NamespaceUID == "" || s.Cluster == "" || s.Release != FleetManagerReleaseName || s.ReservationUID == "" || s.Revision < 1 || s.RevisionUID == "" || op.Target == "" {
			return errReceipt
		}
	} else {
		if op.Kind != "install" && op.Kind != "uninstall" || op.Request != o.Request || (op.Kind == "uninstall") != (o.Operation == "uninstall") {
			return fmt.Errorf("namespace %s: %w", o.Namespace, s.conflict())
		}
		if p.validate(o.Namespace) != nil || op.Target != p.digest() || s.Cluster != p.ClusterUID || s.Namespace != p.Namespace {
			return fmt.Errorf("plan does not match open provider %s request %s in namespace %s", op.Kind, op.Request, o.Namespace)
		}
		if s.NamespaceUID == "" || s.Release != FleetManagerReleaseName || s.ReservationUID == "" || s.Revision < 1 || s.RevisionUID == "" {
			return errReceipt
		}
	}
	if o.Operation != "uninstall" {
		if err := c.requireNodeAccess(ctx); err != nil {
			return err
		}
	}
	f.uid, f.lifecycle = s.Cluster, l
	if err := f.acquireSettled(ctx, o.Context); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	f.claim.cancelWorkOnLoss(cancel)
	err := l.closePublication(work, c.dyn, w)
	if rescue {
		err = errors.Join(err, s.conflict())
	}
	if releaseErr := f.claim.ReleaseHeld(context.WithoutCancel(ctx)); releaseErr != nil {
		return errors.Join(err, errors.New("provider cluster lease lost or release unverified"))
	}
	return err
}

// Closing traffic requires ownership, the unchanged receipt and reservation,
// the retained objects and the lease.
func (l *providerLifecycle) closePublication(ctx context.Context, dyn dynamic.Interface, w *providerWithdrawal) error {
	return l.withdrawOperation(ctx, dyn, w, l.state.Operation)
}

func (l *providerLifecycle) withdrawOperation(ctx context.Context, dyn dynamic.Interface, w *providerWithdrawal, op providerOperation) error {
	if w == nil || w.Operation == "" {
		return errReceipt
	}
	closing := *l
	closing.f = &providerInstallFence{k: l.f.k, uid: l.f.uid, claim: l.f.claim, lifecycle: &closing}
	next := l.state
	next.Operation = op
	if op.Request != l.state.Operation.Request || op.Kind != l.state.Operation.Kind {
		next = l.state.begin(op)
	}
	if saved := next.Operation.Withdrawal; saved != nil {
		if saved.Operation != w.Operation {
			return errReceipt
		}
		for i, uid := range saved.UID {
			if uid != "" {
				w.UID[i] = uid
			}
		}
	}
	next.Operation.Phase = "withdrawing"
	next.Operation.Withdrawal = w
	next.Objects = maps.Clone(next.Objects)
	delete(next.Objects, "HTTPRoute/"+issuerRoute)
	delete(next.Objects, "TLSRoute/"+consoleRoute)
	if err := closing.save(ctx, next); err != nil {
		return err
	}
	l.current, l.state = closing.current, closing.state
	return closing.withdrawRoutes(ctx, dyn)
}

func (s providerReceipt) ownsWithdrawalRoute(obj *unstructured.Unstructured, t routeTarget, w *providerWithdrawal) bool {
	scope := "dcctl-provider/" + s.Operation.Target + "/" + s.installID()
	return providerOwned(obj, s.Namespace, scope) && obj.GetAnnotations()[operationKey] == w.Operation &&
		obj.GetAnnotations()[attemptKey] == fmt.Sprint(s.Revision) && t.matches(obj, s.Namespace)
}

func (l *providerLifecycle) withdrawRoutes(ctx context.Context, dyn dynamic.Interface) error {
	s := l.state
	w := s.Operation.Withdrawal
	if w == nil || w.Operation == "" || w.Issuer == "" || w.Console == "" || dyn == nil {
		return errReceipt
	}
	routes := providerRoutes(&url.URL{Host: w.Issuer}, &url.URL{Host: w.Console})
	// Inspect both names before touching either.
	var checked [2]*unstructured.Unstructured
	var problems []error
	for _, i := range []int{1, 0} {
		t := routes[i]
		api := dyn.Resource(t.gvr).Namespace(s.Namespace)
		obj, err := api.Get(ctx, t.name, metav1.GetOptions{})
		key := t.kind + "/" + t.name
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil || w.UID[i] == "" || obj.GetUID() != w.UID[i] || !s.ownsWithdrawalRoute(obj, t, w) {
			problems = append(problems, ambiguousRoute(key))
			continue
		}
		checked[i] = obj
	}
	if len(problems) != 0 {
		return errors.Join(problems...)
	}
	for _, i := range []int{1, 0} {
		obj := checked[i]
		if obj == nil {
			continue
		}
		if err := l.retainedUnowned(ctx); err != nil {
			return err
		}
		t := routes[i]
		api := dyn.Resource(t.gvr).Namespace(s.Namespace)
		if err := l.f.check(ctx); err != nil {
			return err
		}
		uid, rv := obj.GetUID(), obj.GetResourceVersion()
		err := providerWrite(ctx, l.f.claim, "withdrawing "+t.name, func(ctx context.Context) error {
			return api.Delete(ctx, t.name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
		})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("%s withdrawal failed: %w", t.name, ambiguousRoute(t.kind+"/"+t.name))
		}
		if _, err = api.Get(ctx, t.name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			problems = append(problems, fmt.Errorf("%s withdrawal unconfirmed", t.name))
		}
	}
	return errors.Join(problems...)
}
