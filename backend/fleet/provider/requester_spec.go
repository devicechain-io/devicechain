// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/executor"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

var (
	errUnsupportedAction = errors.New("requester: action unsupported by protocol 2")
	errTeardownDisabled  = errors.New("requester: teardown lacks execution authority")
	errClusterAction     = errors.New("requester: Install is a cluster operation")
	errInvalidRequest    = errors.New("requester: invalid instance request")
	requestRelease       = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
)

func requesterAction(action stepapproval.Action) (api.OperationAction, error) {
	switch action {
	case stepapproval.ActionBootstrap:
		return api.ActionBootstrap, nil
	case stepapproval.ActionUpgrade:
		return api.ActionUpgrade, nil
	case stepapproval.ActionAreaChange, stepapproval.ActionRestore:
		return "", fmt.Errorf("%w: %s", errUnsupportedAction, action)
	case stepapproval.ActionTeardown:
		return "", errTeardownDisabled
	case stepapproval.Action(api.ActionInstall):
		return "", errClusterAction
	default:
		return "", fmt.Errorf("%w: unknown action %q", errInvalidRequest, action)
	}
}

type requesterSpec struct {
	Request json.RawMessage
	Spec    api.InstanceOperationSpec
	Step    stepapproval.Step
}

// buildRequesterSpec prepares the exact request to show for approval and its protocol-2
// translation. The caller supplies the registered inventory and snapshots from that cluster.
// A nil Instance means confirmed absence. This function has no client or execution authority.
func buildRequesterSpec(op opjournal.Operation, target InventoryRecord, enrollment *api.ExecutorEnrollment, instance *api.Instance) (requesterSpec, error) {
	action, err := requesterAction(stepapproval.Action(op.Action))
	if err != nil {
		return requesterSpec{}, err
	}
	body, err := decodeRequesterBody(op.Request)
	if err != nil {
		return requesterSpec{}, fmt.Errorf("%w: %v", errInvalidRequest, err)
	}
	canonical, digest, err := opjournal.CanonicalRequest(op.Request)
	if err != nil || digest != op.RequestDigest {
		return requesterSpec{}, fmt.Errorf("%w: request digest mismatch", errInvalidRequest)
	}
	if op.ID == "" || op.Requester.Subject == "" || op.CreatedAt.IsZero() {
		return requesterSpec{}, fmt.Errorf("%w: incomplete journal identity", errInvalidRequest)
	}
	if body.Version != 1 || body.ProtocolVersion != 2 || body.Action != op.Action ||
		len(body.Release) > 64 || !requestRelease.MatchString(body.Release) {
		return requesterSpec{}, fmt.Errorf("%w: version, action or release", errInvalidRequest)
	}
	b := body.Binding
	uid, verified := enrollmentIdentity(enrollment)
	if !target.belongsTo(op.Project) || op.Instance == "" || target.ID != op.Instance ||
		strings.TrimSpace(op.Cluster) == "" || op.Cluster != b.ClusterID || b != target.Binding ||
		!target.Connected || target.Deleting || !target.EnrollmentVerified || target.CurrentEnrollmentUID != b.EnrollmentUID ||
		!verified || uid != b.EnrollmentUID || enrollment.Spec.ProtocolVersion != body.ProtocolVersion ||
		len(validation.IsDNS1123Label(b.InstanceName)) != 0 || len(b.InstanceUID) > 36 || len(uid) > 36 {
		return requesterSpec{}, ErrStaleBinding
	}
	if action == api.ActionBootstrap {
		if !target.PendingLaunch || b.InstanceUID != "" {
			return requesterSpec{}, ErrStaleBinding
		}
	} else if target.PendingLaunch || strings.TrimSpace(b.InstanceUID) == "" ||
		instance == nil || instance.Name != b.InstanceName || instance.DeletionTimestamp != nil {
		return requesterSpec{}, ErrStaleBinding
	}

	spec := api.InstanceOperationSpec{
		Action: action, ProtocolVersion: body.ProtocolVersion, Release: body.Release, ImageVersion: body.ImageVersion,
		EnrollmentUID: b.EnrollmentUID, Instance: b.InstanceName, InstanceUID: b.InstanceUID,
		Bootstrap: body.Bootstrap, BootstrapDigest: body.BootstrapDigest,
	}
	// Decide is pure. A local membership marker lets us reuse the executor's release,
	// incarnation and Bootstrap checks without installing a runner in either process.
	verdict := executor.Decide(executor.DecideInput{
		Enrollment: enrollment, Verification: executor.Verification{Ready: verified},
		Instance: instance, Operation: &api.InstanceOperation{Spec: spec},
		Registry: executor.Registry{action: nil},
	})
	if verdict.Phase != api.OperationRunning {
		return requesterSpec{}, fmt.Errorf("%w: %s", errInvalidRequest, verdict.Reason)
	}
	// Decide computes BootstrapInput.Digest() even when the body omitted its optional assertion.
	spec.BootstrapDigest = verdict.InputDigest
	return requesterSpec{
		Request: canonical, Spec: spec,
		Step: stepapproval.Step{
			Project: op.Project, Token: op.ID, Version: 1, Operation: op.ID, Ordinal: 1,
			Action: stepapproval.Action(op.Action), Instance: op.Instance,
			PlanDigest: op.RequestDigest, ShownDigest: digest,
			Requester: op.Requester.Subject, RequestedAt: op.CreatedAt,
		},
	}, nil
}

// requesterBody is the versioned journal input. Its version is independent of the
// executor protocol. The optional Bootstrap digest asserts previously reviewed choices.
type requesterBody struct {
	Version         int                 `json:"version"`
	ProtocolVersion int32               `json:"protocolVersion"`
	Action          string              `json:"action"`
	Binding         Binding             `json:"binding"`
	Release         string              `json:"release"`
	ImageVersion    string              `json:"imageVersion,omitempty"`
	Bootstrap       *api.BootstrapInput `json:"bootstrap,omitempty"`
	BootstrapDigest string              `json:"bootstrapDigest,omitempty"`
}

func decodeRequesterBody(raw json.RawMessage) (requesterBody, error) {
	var body requesterBody
	var binding, bootstrap json.RawMessage
	if err := requestFields(raw, map[string]any{
		"version": &body.Version, "protocolVersion": &body.ProtocolVersion, "action": &body.Action,
		"binding": &binding, "release": &body.Release, "imageVersion": &body.ImageVersion,
		"bootstrap": &bootstrap, "bootstrapDigest": &body.BootstrapDigest,
	}); err != nil {
		return body, err
	}
	b := &body.Binding
	if err := requestFields(binding, map[string]any{
		"clusterId": &b.ClusterID, "enrollmentUid": &b.EnrollmentUID,
		"instanceName": &b.InstanceName, "instanceUid": &b.InstanceUID,
	}); err != nil {
		return body, err
	}
	if bootstrap != nil {
		body.Bootstrap = &api.BootstrapInput{}
		if err := requestFields(bootstrap, map[string]any{
			"profile": &body.Bootstrap.Profile, "size": &body.Bootstrap.Size, "extraAreas": &body.Bootstrap.ExtraAreas,
		}); err != nil {
			return body, err
		}
	}
	return body, nil
}

// requestFields consumes each exact key at most once. Decoding straight into a struct
// would accept case aliases, repeated keys and null in place of an omitted optional field.
func requestFields(raw json.RawMessage, fields map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') || !utf8.Valid(raw) {
		return errors.New("expected a JSON object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := tok.(string)
		dst := fields[key]
		if !ok || dst == nil {
			return fmt.Errorf("unknown or repeated field %q", key)
		}
		delete(fields, key)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if string(value) == "null" || string(value) == `""` && key != "instanceUid" {
			return fmt.Errorf("empty field %q", key)
		}
		if err := json.Unmarshal(value, dst); err != nil {
			return err
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return errors.New("incomplete object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}
