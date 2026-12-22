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

// Persist the acknowledged identities with intent. Closing traffic must
// work even if Helm, the installation files or both databases are gone.
type providerWithdrawal struct {
	Operation, Issuer, Console string
	UID                        [2]types.UID
}

// recoverPublication closes what an interrupted publication or withdrawal left public, before any
// installation preflight. A publication is unverified until the receipt says complete, even if
// Helm already marked it deployed.
func (o ProviderInstallOptions) recoverPublication(ctx context.Context, c providerInstallCluster) error {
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
	// An uninstall publishes nothing. Once it has recorded the routes it is
	// withdrawing, the same request closes them here. Before that, its own
	// checks still apply.
	uninstall := s.Operation.Kind == "uninstall"
	if uninstall && o.Operation == "uninstall" && s.Operation.Request == o.Request && (s.Operation.Phase != "withdrawing" || s.Operation.Withdrawal == nil) {
		return nil
	}
	// Uninstall can close an interrupted install even when the installer
	// lost node access after both acknowledgements. It cannot take over
	// the open request.
	w := s.Operation.Withdrawal
	rescue := o.Operation == "uninstall" && !uninstall && w != nil && (s.Operation.Kind == "install" || s.Operation.Phase == "withdrawing" || w.UID[0] == "" || w.UID[1] == "")
	if !rescue && (s.Operation.Kind != "install" && !uninstall || s.Operation.Request != o.Request || uninstall != (o.Operation == "uninstall")) {
		return s.conflict()
	}
	if s.Namespace != o.Namespace || s.NamespaceUID == "" || s.Cluster == "" || s.Release != FleetManagerReleaseName || s.ReservationUID == "" || s.Revision < 1 || s.RevisionUID == "" || s.Operation.Target == "" {
		return errReceipt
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
	if rescue {
		// Only withdrawal may use a discovered UID. Persist it with the
		// withdrawal intent before deleting, never as a published object.
		recovered := *w
		routes := providerRoutes(&url.URL{Host: w.Issuer}, &url.URL{Host: w.Console})
		for i, route := range routes {
			if w.UID[i] != "" {
				continue
			}
			obj, err := c.dyn.Resource(route.gvr).Namespace(s.Namespace).Get(work, route.name, metav1.GetOptions{})
			if err == nil && s.ownsWithdrawalRoute(obj, route, w) {
				recovered.UID[i] = obj.GetUID()
			}
		}
		w = &recovered
	}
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
// and the lease. Never gate it on the release or its installation prerequisites.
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
			problems = append(problems, fmt.Errorf("%w. After verifying ownership, delete %s in namespace %s", ambiguousRoute(key), key, s.Namespace))
			continue
		}
		if err = l.f.check(ctx); err != nil {
			return err
		}
		uid, rv := obj.GetUID(), obj.GetResourceVersion()
		err = providerWrite(ctx, l.f.claim, "withdrawing "+t.name, func(ctx context.Context) error {
			return api.Delete(ctx, t.name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
		})
		if err != nil && !apierrors.IsNotFound(err) {
			problems = append(problems, fmt.Errorf("%s withdrawal failed", t.name))
			continue
		}
		if _, err = api.Get(ctx, t.name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			problems = append(problems, fmt.Errorf("%s withdrawal unconfirmed", t.name))
		}
	}
	return errors.Join(problems...)
}
