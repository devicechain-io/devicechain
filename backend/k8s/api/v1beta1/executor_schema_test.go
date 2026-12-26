// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1beta1_test

import (
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apivalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/yaml"
)

func TestOperationSpecFieldSet(t *testing.T) {
	typ := reflect.TypeOf(api.InstanceOperationSpec{})
	var got []string
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	sort.Strings(got)
	want := []string{"action", "areaChange", "bootstrap", "bootstrapDigest", "enrollmentUID", "imageVersion", "instance", "instanceUID", "protocolVersion", "release"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("public request field set moved: %v", got)
	}
	s := executorSchema(t, "instanceoperations").Properties["spec"]
	var fields []string
	for name := range s.Properties {
		fields = append(fields, name)
	}
	sort.Strings(fields)
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("schema request field set moved: %v", fields)
	}
}
func TestEnrollmentFieldSetAndListSemantics(t *testing.T) {
	typ := reflect.TypeOf(api.ExecutorEnrollmentSpec{})
	var fields []string
	for i := 0; i < typ.NumField(); i++ {
		fields = append(fields, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	sort.Strings(fields)
	if !reflect.DeepEqual(fields, []string{"approvedReleases", "escrowDelivery", "executorImage", "managedInstances", "owner", "protocolVersion"}) {
		t.Fatal(fields)
	}
	s := executorSchema(t, "executorenrollments")
	status := s.Properties["status"]
	conditions := status.Properties["conditions"]
	capability := status.Properties["capability"]
	actions := capability.Properties["executableActions"]
	if conditions.XListType == nil || *conditions.XListType != "map" || !reflect.DeepEqual(conditions.XListMapKeys, []string{"type"}) || actions.XListType == nil || *actions.XListType != "set" {
		t.Fatal("condition/capability merge semantics changed")
	}
	approved := s.Properties["spec"].Properties["approvedReleases"]
	images := approved.Items.Properties["images"]
	if approved.XListType == nil || *approved.XListType != "map" || !reflect.DeepEqual(approved.XListMapKeys, []string{"release"}) ||
		images.XListType == nil || *images.XListType != "map" || !reflect.DeepEqual(images.XListMapKeys, []string{"name"}) {
		t.Fatal("approved releases must merge by release, their images by name")
	}
}
func cloneJSON(v map[string]interface{}) map[string]interface{} {
	return runtime.DeepCopyJSON(v)
}
func TestExecutorSpecCEL(t *testing.T) {
	enrollment := executorSchema(t, "executorenrollments")
	s := enrollment.Properties["spec"]
	base := map[string]interface{}{"owner": "owner", "escrowDelivery": "OwnerOffline", "executorImage": "a@sha256:" + strings.Repeat("a", 64), "protocolVersion": int64(1)}
	checkCEL(t, &s, base, nil, true)
	for _, name := range []string{"owner", "escrowDelivery"} {
		changed := cloneJSON(base)
		changed[name] = "changed"
		checkCEL(t, &s, changed, base, false)
	}
	changed := cloneJSON(base)
	changed["executorImage"] = "b@sha256:" + strings.Repeat("b", 64)
	checkCEL(t, &s, changed, base, true)
	operation := executorSchema(t, "instanceoperations")
	s = operation.Properties["spec"]
	op := map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": "Upgrade", "protocolVersion": int64(1)}
	checkCEL(t, &s, op, nil, true)
	for name, value := range map[string]interface{}{"instance": "other", "instanceUID": "other", "enrollmentUID": "other", "action": "Teardown", "imageVersion": "v2", "protocolVersion": int64(2)} {
		changed := cloneJSON(op)
		changed[name] = value
		checkCEL(t, &s, changed, op, false)
	}
	// The release is immutable too, tested at protocol 2 where naming one is itself valid, so
	// only immutability can refuse: unset to set, set to another, and set to unset.
	op2 := cloneJSON(op)
	op2["protocolVersion"] = int64(2)
	released := cloneJSON(op2)
	released["release"] = "v1.16.0"
	checkCEL(t, &s, released, nil, true)
	checkCEL(t, &s, released, released, true)
	checkCEL(t, &s, released, op2, false)
	other := cloneJSON(released)
	other["release"] = "v1.17.0"
	checkCEL(t, &s, other, released, false)
	checkCEL(t, &s, op2, released, false)
	for _, action := range []string{"Upgrade", "Teardown", "Bootstrap"} {
		changed := cloneJSON(op)
		changed["action"] = action
		delete(changed, "instanceUID")
		checkCEL(t, &s, changed, nil, action == "Bootstrap")
		changed["instanceUID"] = ""
		checkCEL(t, &s, changed, nil, action == "Bootstrap")
	}
}

func TestClusterInstallSpecCEL(t *testing.T) {
	s := executorSchema(t, "instanceoperations").Properties["spec"]
	for _, action := range []string{"Install", "Bootstrap", "Upgrade", "Teardown"} {
		for _, instance := range []bool{false, true} {
			for _, uid := range []bool{false, true} {
				t.Run(action+"/instance="+strconv.FormatBool(instance)+"/uid="+strconv.FormatBool(uid), func(t *testing.T) {
					op := map[string]interface{}{"action": action, "enrollmentUID": "enrollment", "protocolVersion": int64(1)}
					if instance {
						op["instance"] = "prod"
					}
					if uid {
						op["instanceUID"] = "target"
					}
					valid := instance && (uid || action == "Bootstrap")
					if action == "Install" {
						valid = !instance && !uid
					}
					checkCEL(t, &s, op, nil, valid)
				})
			}
		}
	}
	// Presence matters even when a forbidden field is empty.
	for _, name := range []string{"instance", "instanceUID"} {
		op := map[string]interface{}{"action": "Install", "enrollmentUID": "enrollment", "protocolVersion": int64(1), name: ""}
		checkCEL(t, &s, op, nil, false)
	}
}

func TestOperationConditionsAndTypedCapability(t *testing.T) {
	fieldType, _ := reflect.TypeOf(api.ExecutorCapability{}).FieldByName("ExecutableActions")
	if fieldType.Type != reflect.TypeOf([]api.OperationAction{}) {
		t.Error("capability items must be OperationAction")
	}
	conditions, ok := reflect.TypeOf(api.InstanceOperationStatus{}).FieldByName("Conditions")
	if !ok || conditions.Tag.Get("patchStrategy") != "merge" || conditions.Tag.Get("patchMergeKey") != "type" {
		t.Error("operation conditions must support strategic merge by type")
	}
	s := executorSchema(t, "instanceoperations")
	c := s.Properties["status"].Properties["conditions"]
	if c.XListType == nil || *c.XListType != "map" || !reflect.DeepEqual(c.XListMapKeys, []string{"type"}) {
		t.Fatal("operation condition schema must merge by type")
	}
	old := map[string]interface{}{"status": map[string]interface{}{"phase": "Refused", "reason": "NotExecutableInThisBuild", "message": "Preview", "decidedAt": "2026-11-21T00:00:00Z", "conditions": []interface{}{map[string]interface{}{"type": "Decided", "status": "True", "reason": "NotExecutableInThisBuild", "message": "Preview", "lastTransitionTime": "2026-11-21T00:00:00Z"}}}}
	changed := cloneJSON(old)
	changed["status"].(map[string]interface{})["conditions"].([]interface{})[0].(map[string]interface{})["lastTransitionTime"] = "2026-11-22T00:00:00Z"
	checkCEL(t, s, changed, old, true)
}

func validateExecutorObject(t *testing.T, kind string, object map[string]interface{}, valid bool) {
	t.Helper()
	raw, err := os.ReadFile("../../config/crd/bases/core.devicechain.io_" + kind + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd extv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	var schema apiextensions.JSONSchemaProps
	if err := extv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, &schema, nil); err != nil {
		t.Fatal(err)
	}
	validator, _, err := apivalidation.NewSchemaValidator(&schema)
	if err != nil {
		t.Fatal(err)
	}
	errs := apivalidation.ValidateCustomResource(field.NewPath("obj"), object, validator)
	if (len(errs) == 0) != valid {
		t.Fatalf("valid=%v, errors=%v", valid, errs)
	}
}

func TestExecutorSchemaBoundsAndActionItems(t *testing.T) {
	base := map[string]interface{}{"spec": map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": "Upgrade", "protocolVersion": int64(1)}, "status": map[string]interface{}{"phase": "Refused", "reason": "NotExecutableInThisBuild", "message": "Preview"}}
	for _, tc := range []struct {
		parent, name string
		limit        int
	}{{"spec", "instanceUID", 36}, {"spec", "enrollmentUID", 36}, {"status", "reason", 128}, {"status", "message", 32768}} {
		t.Run(tc.name, func(t *testing.T) {
			for _, size := range []int{tc.limit, tc.limit + 1} {
				obj := cloneJSON(base)
				obj[tc.parent].(map[string]interface{})[tc.name] = strings.Repeat("A", size)
				validateExecutorObject(t, "instanceoperations", obj, size == tc.limit)
			}
		})
	}
	for _, reason := range []string{"", "lowercase", "Has Space", "Has-Hyphen", "_Leading", "1Leading"} {
		t.Run("reason/"+reason, func(t *testing.T) {
			obj := cloneJSON(base)
			obj["status"].(map[string]interface{})["reason"] = reason
			validateExecutorObject(t, "instanceoperations", obj, false)
		})
	}
	for _, reason := range []string{"StaleEnrollment", "InstanceExists", "InstanceNotFound", "StaleTarget", "NotExecutableInThisBuild", "Executable", "Unenrolled", "ReleaseNotAllowed", "BootstrapInputInvalid", "BootstrapDigestMismatch"} {
		obj := cloneJSON(base)
		obj["status"].(map[string]interface{})["reason"] = reason
		validateExecutorObject(t, "instanceoperations", obj, true)
	}
	for _, size := range []int{512, 513} {
		image := strings.Repeat("r", size-72) + "@sha256:" + strings.Repeat("a", 64)
		obj := map[string]interface{}{"spec": map[string]interface{}{"owner": "owner", "executorImage": image, "escrowDelivery": "OwnerOffline", "protocolVersion": int64(1)}}
		validateExecutorObject(t, "executorenrollments", obj, size == 512)
	}
	for _, action := range []string{"Install", "Bootstrap", "Upgrade", "Teardown", "Future"} {
		obj := map[string]interface{}{"spec": map[string]interface{}{"owner": "owner", "executorImage": "r@sha256:" + strings.Repeat("a", 64), "escrowDelivery": "OwnerOffline", "protocolVersion": int64(1)}, "status": map[string]interface{}{"capability": map[string]interface{}{"protocolVersion": int64(1), "executableActions": []interface{}{action}}}}
		validateExecutorObject(t, "executorenrollments", obj, action != "Future")
	}
	install := map[string]interface{}{"spec": map[string]interface{}{"action": "Install", "enrollmentUID": "enrollment", "protocolVersion": int64(1)}}
	validateExecutorObject(t, "instanceoperations", install, true)
}
func TestTerminalVerdictPresenceAndMutationCEL(t *testing.T) {
	s := executorSchema(t, "instanceoperations")
	for _, phase := range []string{"Refused", "Succeeded", "Failed"} {
		old := map[string]interface{}{"status": map[string]interface{}{"phase": phase, "reason": "Original", "message": "Preview", "decidedAt": "2026-11-21T00:00:00Z"}}
		for _, name := range []string{"reason", "message", "decidedAt"} {
			changed := cloneJSON(old)
			delete(changed["status"].(map[string]interface{}), name)
			checkCEL(t, s, changed, old, false)
			changed = cloneJSON(old)
			value := "changed"
			if name == "decidedAt" {
				value = "2026-11-22T00:00:00Z"
			}
			changed["status"].(map[string]interface{})[name] = value
			checkCEL(t, s, changed, old, false)
		}
		minimal := map[string]interface{}{"status": map[string]interface{}{"phase": phase}}
		checkCEL(t, s, minimal, minimal, true)
		changed := cloneJSON(minimal)
		changed["status"].(map[string]interface{})["reason"] = "added"
		checkCEL(t, s, changed, minimal, false)
		changed = cloneJSON(old)
		changed["status"].(map[string]interface{})["observedGeneration"] = int64(2)
		checkCEL(t, s, changed, old, true)
	}
	checkCEL(t, s, map[string]interface{}{"status": map[string]interface{}{}}, nil, false)
	checkCEL(t, s, map[string]interface{}{"status": map[string]interface{}{"reason": "reason"}}, nil, false)
	checkCEL(t, s, map[string]interface{}{}, nil, true)
	checkCEL(t, s, map[string]interface{}{"status": map[string]interface{}{"phase": "Refused"}}, map[string]interface{}{"status": map[string]interface{}{"phase": "Pending"}}, true)
}
func TestExecutorSchemaValidation(t *testing.T) {
	for _, kind := range []string{"executorenrollments", "instanceoperations"} {
		raw, err := os.ReadFile("../../config/crd/bases/core.devicechain.io_" + kind + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		var crd extv1.CustomResourceDefinition
		_ = yaml.Unmarshal(raw, &crd)
		var schema apiextensions.JSONSchemaProps
		if err := extv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, &schema, nil); err != nil {
			t.Fatal(err)
		}
		validator, _, err := apivalidation.NewSchemaValidator(&schema)
		if err != nil {
			t.Fatal(err)
		}
		spec := map[string]interface{}{"owner": "owner", "executorImage": "r/operator@sha256:" + strings.Repeat("a", 64), "escrowDelivery": "OwnerOffline", "protocolVersion": float64(1)}
		if kind == "instanceoperations" {
			spec = map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": "Upgrade", "protocolVersion": float64(1)}
		}
		check := func(spec map[string]interface{}, status interface{}, valid bool) {
			t.Helper()
			o := map[string]interface{}{"spec": spec}
			if status != nil {
				o["status"] = status
			}
			errs := apivalidation.ValidateCustomResource(field.NewPath("obj"), o, validator)
			if (len(errs) == 0) != valid {
				t.Fatalf("%s valid=%v: %v", kind, valid, errs)
			}
		}
		check(spec, nil, true)
		for _, name := range schema.Properties["spec"].Required {
			changed := cloneJSON(spec)
			delete(changed, name)
			check(changed, nil, false)
		}
		cases := map[string][]interface{}{"protocolVersion": {float64(0)}}
		if kind == "executorenrollments" {
			cases["owner"] = []interface{}{"", "Upper", "a/b", strings.Repeat("a", 64)}
			cases["executorImage"] = []interface{}{"r:v1", "r@sha256:abc", "a b@sha256:" + strings.Repeat("a", 64)}
			cases["escrowDelivery"] = []interface{}{"Other"}
		} else {
			cases["instance"] = []interface{}{"", "Upper", "a.b", strings.Repeat("a", 64)}
			cases["enrollmentUID"] = []interface{}{""}
			cases["action"] = []interface{}{"Future"}
			cases["imageVersion"] = []interface{}{"r/v1", "r@abc", "r:v1", ""}
			check(spec, map[string]interface{}{"reason": "missing phase"}, false)
			check(spec, map[string]interface{}{"phase": "Future"}, false)
			check(spec, map[string]interface{}{"phase": "Refused"}, true)
		}
		for name, values := range cases {
			for _, value := range values {
				changed := cloneJSON(spec)
				changed[name] = value
				check(changed, nil, false)
			}
		}
	}
}

func approvedRelease(release string, digest byte) map[string]interface{} {
	d := "sha256:" + strings.Repeat(string(digest), 64)
	return map[string]interface{}{"release": release, "chartDigest": d,
		"images": []interface{}{map[string]interface{}{"name": "operator", "digest": d}}}
}

// The approved-release list only grows: adding an entry is allowed, and editing, removing or
// dropping the whole list is refused.
func TestApprovedReleasesAreAppendOnlyCEL(t *testing.T) {
	s := executorSchema(t, "executorenrollments").Properties["spec"]
	base := map[string]interface{}{"owner": "owner", "escrowDelivery": "OwnerOffline", "executorImage": "a@sha256:" + strings.Repeat("a", 64), "protocolVersion": int64(2)}
	one := cloneJSON(base)
	one["approvedReleases"] = []interface{}{approvedRelease("v1.16.0", 'a')}
	two := cloneJSON(base)
	two["approvedReleases"] = []interface{}{approvedRelease("v1.16.0", 'a'), approvedRelease("v1.17.0", 'b')}
	checkCEL(t, &s, one, base, true) // first approval
	checkCEL(t, &s, two, one, true)  // another release appended
	checkCEL(t, &s, two, two, true)  // unchanged (a re-enroll leaves it)
	checkCEL(t, &s, base, one, false)
	checkCEL(t, &s, one, two, false)
	edited := cloneJSON(one)
	edited["approvedReleases"] = []interface{}{approvedRelease("v1.16.0", 'c')}
	checkCEL(t, &s, edited, one, false)
	emptied := cloneJSON(one)
	emptied["approvedReleases"] = []interface{}{}
	checkCEL(t, &s, emptied, one, false)
	imageDropped := cloneJSON(one)
	r := approvedRelease("v1.16.0", 'a')
	r["images"] = []interface{}{map[string]interface{}{"name": "other", "digest": "sha256:" + strings.Repeat("a", 64)}}
	imageDropped["approvedReleases"] = []interface{}{r}
	checkCEL(t, &s, imageDropped, one, false)
}

func TestApprovedReleaseSchema(t *testing.T) {
	enrollment := func(releases ...interface{}) map[string]interface{} {
		return map[string]interface{}{"spec": map[string]interface{}{"owner": "owner", "executorImage": "r@sha256:" + strings.Repeat("a", 64),
			"escrowDelivery": "OwnerOffline", "protocolVersion": int64(2), "approvedReleases": releases}}
	}
	validateExecutorObject(t, "executorenrollments", enrollment(approvedRelease("v1.16.0", 'a'), approvedRelease("v1.16.0-rc.2", 'b'), approvedRelease("v1.16.0-beta.1", 'c')), true)
	for name, mutate := range map[string]func(map[string]interface{}){
		"tag release":    func(r map[string]interface{}) { r["release"] = "latest" },
		"no v":           func(r map[string]interface{}) { r["release"] = "1.16.0" },
		"build metadata": func(r map[string]interface{}) { r["release"] = "v1.16.0+build" },
		"chart by tag":   func(r map[string]interface{}) { r["chartDigest"] = "1.16.0" },
		"upper hex":      func(r map[string]interface{}) { r["chartDigest"] = "sha256:" + strings.Repeat("A", 64) },
		"no chart":       func(r map[string]interface{}) { delete(r, "chartDigest") },
		"no images":      func(r map[string]interface{}) { r["images"] = []interface{}{} },
		"image by tag": func(r map[string]interface{}) {
			r["images"] = []interface{}{map[string]interface{}{"name": "operator", "digest": "v1.16.0"}}
		},
		"image name upper": func(r map[string]interface{}) {
			r["images"] = []interface{}{map[string]interface{}{"name": "Operator", "digest": "sha256:" + strings.Repeat("a", 64)}}
		},
		"image upper hex": func(r map[string]interface{}) {
			r["images"] = []interface{}{map[string]interface{}{"name": "operator", "digest": "sha256:" + strings.Repeat("A", 64)}}
		},
		"release too long": func(r map[string]interface{}) { r["release"] = "v1.16.0-rc." + strings.Repeat("1", 54) },
		"image no digest": func(r map[string]interface{}) {
			r["images"] = []interface{}{map[string]interface{}{"name": "operator"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := approvedRelease("v1.16.0", 'a')
			mutate(r)
			validateExecutorObject(t, "executorenrollments", enrollment(r), false)
		})
	}
	op := func(release string) map[string]interface{} {
		return map[string]interface{}{"spec": map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment",
			"action": "Upgrade", "protocolVersion": int64(2), "release": release}}
	}
	validateExecutorObject(t, "instanceoperations", op("v1.16.0"), true)
	for _, bad := range []string{"latest", "1.16.0", "v1.16", "v1.16.0+build", "v1.16.0-", "", "v1.16.0-rc." + strings.Repeat("1", 54)} {
		validateExecutorObject(t, "instanceoperations", op(bad), false)
	}
}

// A request that names a release must be of protocol 2 or later, so an executor of protocol 1
// skips it instead of deciding it without the allowlist.
func TestReleaseRequiresProtocolTwoCEL(t *testing.T) {
	s := executorSchema(t, "instanceoperations").Properties["spec"]
	op := func(protocol int64, release string) map[string]interface{} {
		o := map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": "Upgrade", "protocolVersion": protocol}
		if release != "" {
			o["release"] = release
		}
		return o
	}
	checkCEL(t, &s, op(1, "v1.16.0"), nil, false)
	checkCEL(t, &s, op(2, "v1.16.0"), nil, true)
	checkCEL(t, &s, op(1, ""), nil, true)
	checkCEL(t, &s, op(3, "v1.16.0"), nil, true)
}

// An approval needs an enrollment of protocol 2 or later, and the protocol never goes down, so
// an executor of protocol 1 is never handed an enrollment that carries approvals.
func TestApprovalsNeedProtocolTwoAndTheProtocolNeverDecreasesCEL(t *testing.T) {
	s := executorSchema(t, "executorenrollments").Properties["spec"]
	enrollment := func(protocol int64, approved bool) map[string]interface{} {
		e := map[string]interface{}{"owner": "owner", "escrowDelivery": "OwnerOffline", "executorImage": "a@sha256:" + strings.Repeat("a", 64), "protocolVersion": protocol}
		if approved {
			e["approvedReleases"] = []interface{}{approvedRelease("v1.16.0", 'a')}
		}
		return e
	}
	checkCEL(t, &s, enrollment(1, false), nil, true)
	checkCEL(t, &s, enrollment(2, true), nil, true)
	checkCEL(t, &s, enrollment(3, true), nil, true)
	checkCEL(t, &s, enrollment(1, true), nil, false)
	// An approval added to a protocol-1 enrollment, and the protocol lowered under one.
	checkCEL(t, &s, enrollment(1, true), enrollment(1, false), false)
	checkCEL(t, &s, enrollment(1, true), enrollment(2, true), false)
	// A previous release's enroll lowers the protocol of an enrollment with no approval yet:
	// refused too, as the protocol alone never goes down.
	checkCEL(t, &s, enrollment(1, false), enrollment(2, false), false)
	checkCEL(t, &s, enrollment(2, false), enrollment(1, false), true)
	checkCEL(t, &s, enrollment(2, true), enrollment(2, false), true)
	checkCEL(t, &s, enrollment(3, true), enrollment(2, true), true)
}

// The bootstrap block belongs to a Bootstrap request of protocol 2 or later, its digest needs the
// block it is the digest of, and like the rest of the spec it never changes.
func TestBootstrapBlockCEL(t *testing.T) {
	s := executorSchema(t, "instanceoperations").Properties["spec"]
	block := map[string]interface{}{"profile": "default", "size": "base", "extraAreas": []interface{}{"mcp"}}
	digest := "sha256:" + strings.Repeat("a", 64)
	op := func(action string, protocol int64, withBlock, withDigest bool) map[string]interface{} {
		o := map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": action, "protocolVersion": protocol}
		if action == "Install" {
			delete(o, "instance")
			delete(o, "instanceUID")
		}
		if withBlock {
			o["bootstrap"] = runtime.DeepCopyJSONValue(block)
		}
		if withDigest {
			o["bootstrapDigest"] = digest
		}
		return o
	}
	checkCEL(t, &s, op("Bootstrap", 2, true, false), nil, true)
	checkCEL(t, &s, op("Bootstrap", 2, true, true), nil, true)
	checkCEL(t, &s, op("Bootstrap", 3, true, true), nil, true)
	checkCEL(t, &s, op("Bootstrap", 2, false, false), nil, true)
	checkCEL(t, &s, op("Bootstrap", 1, false, false), nil, true)
	checkCEL(t, &s, op("Bootstrap", 1, true, false), nil, false)
	checkCEL(t, &s, op("Bootstrap", 2, false, true), nil, false)
	for _, action := range []string{"Install", "Upgrade", "Teardown"} {
		checkCEL(t, &s, op(action, 2, true, false), nil, false)
		checkCEL(t, &s, op(action, 2, false, false), nil, true)
	}
	// Immutable: the block added, removed or changed, and the digest added or changed. The block
	// alone first, with no digest on either side.
	bare, withBlock := op("Bootstrap", 2, false, false), op("Bootstrap", 2, true, false)
	checkCEL(t, &s, withBlock, bare, false)
	checkCEL(t, &s, bare, withBlock, false)
	with := op("Bootstrap", 2, true, true)
	if size := with["bootstrap"].(map[string]interface{})["size"]; size != "base" {
		t.Fatalf("the block under test is not the block: size %v", size)
	}
	checkCEL(t, &s, with, with, true)
	checkCEL(t, &s, op("Bootstrap", 2, true, false), with, false)
	checkCEL(t, &s, with, op("Bootstrap", 2, true, false), false)
	changed := cloneJSON(with)
	changed["bootstrap"].(map[string]interface{})["size"] = "compact"
	checkCEL(t, &s, changed, with, false)
	changed = cloneJSON(with)
	changed["bootstrapDigest"] = "sha256:" + strings.Repeat("b", 64)
	checkCEL(t, &s, changed, with, false)
}

// The block's vocabulary is closed in the schema: an unknown profile or size, a malformed area
// name, too many areas, and a malformed digest are refused here; a repeated area name is refused
// by the set list type, asserted below and exercised against an API server by the controllers'
// envtest suite.
func TestBootstrapBlockSchema(t *testing.T) {
	object := func(edit func(spec, block map[string]interface{})) map[string]interface{} {
		block := map[string]interface{}{"profile": "default", "size": "base", "extraAreas": []interface{}{"mcp"}}
		spec := map[string]interface{}{"instance": "prod", "enrollmentUID": "enrollment", "action": "Bootstrap", "protocolVersion": int64(2), "bootstrap": block, "bootstrapDigest": "sha256:" + strings.Repeat("a", 64)}
		if edit != nil {
			edit(spec, block)
		}
		return map[string]interface{}{"spec": spec}
	}
	validateExecutorObject(t, "instanceoperations", object(nil), true)
	for _, profile := range []string{"default", "full", "telemetry", "ingest-only"} {
		validateExecutorObject(t, "instanceoperations", object(func(_, b map[string]interface{}) { b["profile"] = profile }), true)
	}
	for _, size := range []string{"base", "compact", "perf-12k", "perf-16k", "perf-20k"} {
		validateExecutorObject(t, "instanceoperations", object(func(_, b map[string]interface{}) { b["size"] = size }), true)
	}
	tooMany := make([]interface{}, 33)
	for i := range tooMany {
		tooMany[i] = "area-" + strings.Repeat("x", i+1)
	}
	for name, edit := range map[string]func(spec, block map[string]interface{}){
		"unknown profile":   func(_, b map[string]interface{}) { b["profile"] = "everything" },
		"no profile":        func(_, b map[string]interface{}) { delete(b, "profile") },
		"unknown size":      func(_, b map[string]interface{}) { b["size"] = "huge" },
		"no size":           func(_, b map[string]interface{}) { delete(b, "size") },
		"area uppercase":    func(_, b map[string]interface{}) { b["extraAreas"] = []interface{}{"MCP"} },
		"area too long":     func(_, b map[string]interface{}) { b["extraAreas"] = []interface{}{strings.Repeat("a", 64)} },
		"too many areas":    func(_, b map[string]interface{}) { b["extraAreas"] = tooMany },
		"digest malformed":  func(s, _ map[string]interface{}) { s["bootstrapDigest"] = "sha256:" + strings.Repeat("A", 64) },
		"digest short":      func(s, _ map[string]interface{}) { s["bootstrapDigest"] = "sha256:" + strings.Repeat("a", 63) },
		"digest other algo": func(s, _ map[string]interface{}) { s["bootstrapDigest"] = "sha512:" + strings.Repeat("a", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			obj := object(edit)
			validateExecutorObject(t, "instanceoperations", obj, false)
		})
	}
	// The largest accepted list: 32 distinct areas.
	validateExecutorObject(t, "instanceoperations", object(func(_, b map[string]interface{}) { b["extraAreas"] = tooMany[:32] }), true)
	areas := executorSchema(t, "instanceoperations").Properties["spec"].Properties["bootstrap"].Properties["extraAreas"]
	if areas.XListType == nil || *areas.XListType != "set" {
		t.Fatal("spec.bootstrap.extraAreas must be a set, so a repeated area is refused")
	}
	// The recorded digest has the same form as the stated one.
	status := func(digest string) map[string]interface{} {
		o := object(nil)
		o["status"] = map[string]interface{}{"phase": "Refused", "inputDigest": digest}
		return o
	}
	validateExecutorObject(t, "instanceoperations", status("sha256:"+strings.Repeat("a", 64)), true)
	for _, digest := range []string{"sha256:" + strings.Repeat("A", 64), "sha256:" + strings.Repeat("a", 63), "sha512:" + strings.Repeat("a", 64), ""} {
		validateExecutorObject(t, "instanceoperations", status(digest), false)
	}
}

// A recorded input digest is kept: it can be written once and never changed or removed, also by
// replacing or removing the whole status of a request that is not yet terminal.
func TestInputDigestIsImmutableCEL(t *testing.T) {
	s := executorSchema(t, "instanceoperations")
	spec := map[string]interface{}{"instance": "prod", "enrollmentUID": "enrollment", "action": "Bootstrap", "protocolVersion": int64(2),
		"bootstrap": map[string]interface{}{"profile": "default", "size": "base"}}
	status := func(digest string) map[string]interface{} {
		st := map[string]interface{}{"phase": "Running"}
		if digest != "" {
			st["inputDigest"] = digest
		}
		return map[string]interface{}{"spec": runtime.DeepCopyJSONValue(spec), "status": st}
	}
	a, b := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	checkCEL(t, s, status(a), status(""), true)
	checkCEL(t, s, status(a), status(a), true)
	checkCEL(t, s, status(b), status(a), false)
	checkCEL(t, s, status(""), status(a), false)
	noStatus := map[string]interface{}{"spec": runtime.DeepCopyJSONValue(spec)}
	checkCEL(t, s, noStatus, status(a), false)
	checkCEL(t, s, noStatus, status(""), true)
	// Replaced by a later non-terminal status: kept only if carried.
	pending := func(digest string) map[string]interface{} {
		o := status(digest)
		o["status"].(map[string]interface{})["phase"] = "Pending"
		return o
	}
	checkCEL(t, s, pending(a), status(a), true)
	checkCEL(t, s, pending(""), status(a), false)
	// A digest is the digest of a Bootstrap block, so a request without one never records it.
	upgrade := func(digest string) map[string]interface{} {
		o := status(digest)
		o["spec"] = map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": "Upgrade", "protocolVersion": int64(2)}
		return o
	}
	checkCEL(t, s, upgrade(a), upgrade(""), false)
	checkCEL(t, s, upgrade(a), map[string]interface{}{"spec": upgrade("")["spec"]}, false)
	checkCEL(t, s, upgrade(""), upgrade(""), true)
	// One an earlier definition admitted is left to the immutability rule, not trapped: kept, it
	// stands; dropped or changed, it is refused as before.
	checkCEL(t, s, upgrade(a), upgrade(a), true)
	refused := upgrade(a)
	refused["status"] = map[string]interface{}{"phase": "Refused", "reason": "InvalidRequest", "inputDigest": a}
	checkCEL(t, s, refused, upgrade(a), true)
	checkCEL(t, s, upgrade(""), upgrade(a), false)
	checkCEL(t, s, upgrade(b), upgrade(a), false)
	// A terminal verdict recorded without a digest never gains one, and one recorded with a
	// digest keeps it, whatever the phase it was decided with.
	for _, phase := range []string{"Refused", "Succeeded", "Failed"} {
		terminal := func(digest string) map[string]interface{} {
			o := status(digest)
			o["status"].(map[string]interface{})["phase"] = phase
			return o
		}
		checkCEL(t, s, terminal(a), terminal(""), false)
		checkCEL(t, s, terminal(b), terminal(a), false)
		checkCEL(t, s, terminal(""), terminal(a), false)
		checkCEL(t, s, terminal(a), terminal(a), true)
		checkCEL(t, s, terminal(""), terminal(""), true)
	}
	// While not terminal, the executor may still record it beside its verdict.
	checkCEL(t, s, status(a), pending(""), true)
}

func TestAreaChangeAndManagementSchema(t *testing.T) {
	operation := executorSchema(t, "instanceoperations").Properties["spec"]
	op := func(action string, change map[string]interface{}) map[string]interface{} {
		o := map[string]interface{}{"instance": "prod", "instanceUID": "target", "enrollmentUID": "enrollment", "action": action, "protocolVersion": int64(2)}
		if change != nil {
			o["areaChange"] = change
		}
		return o
	}
	enable := map[string]interface{}{"enable": []interface{}{"mcp"}}
	checkCEL(t, &operation, op("AreaChange", enable), nil, true)
	checkCEL(t, &operation, op("AreaChange", map[string]interface{}{"disable": "mcp"}), nil, true)
	checkCEL(t, &operation, op("AreaChange", nil), nil, false)
	checkCEL(t, &operation, op("AreaChange", map[string]interface{}{}), nil, false)
	checkCEL(t, &operation, op("AreaChange", map[string]interface{}{"enable": []interface{}{"mcp"}, "disable": "automation"}), nil, false)
	checkCEL(t, &operation, op("Upgrade", enable), nil, false)
	old := op("AreaChange", enable)
	old["protocolVersion"] = int64(1)
	checkCEL(t, &operation, old, nil, false)

	enrollment := func(entry map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"spec": map[string]interface{}{"owner": "owner", "executorImage": "r@sha256:" + strings.Repeat("a", 64), "escrowDelivery": "OwnerOffline", "protocolVersion": int64(2),
			"managedInstances": []interface{}{entry}}}
	}
	entry := map[string]interface{}{"name": "prod", "instanceUID": "target", "planDigest": "sha256:" + strings.Repeat("a", 64), "approvalID": "6f1f0f6e-0000-4000-8000-000000000001", "approvedAt": "2026-12-25T00:00:00Z"}
	validateExecutorObject(t, "executorenrollments", enrollment(entry), true)
	for name := range entry {
		missing := cloneJSON(entry)
		delete(missing, name)
		validateExecutorObject(t, "executorenrollments", enrollment(missing), false)
	}
	managed := executorSchema(t, "executorenrollments").Properties["spec"].Properties["managedInstances"]
	if managed.XListType == nil || *managed.XListType != "map" || !reflect.DeepEqual(managed.XListMapKeys, []string{"name"}) {
		t.Fatal("managed instances must merge by name")
	}
	// An approval can be withdrawn, unlike an approved release.
	spec := executorSchema(t, "executorenrollments").Properties["spec"]
	with := enrollment(entry)["spec"].(map[string]interface{})
	without := cloneJSON(with)
	delete(without, "managedInstances")
	checkCEL(t, &spec, without, with, true)
}
