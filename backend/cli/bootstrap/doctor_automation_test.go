// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/brokerprobe"
	"github.com/devicechain-io/dc-microservice/config"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// doctorWorld is a healthy post-hook install of the automation area, as plain objects, so a test
// breaks exactly one thing.
type doctorWorld struct {
	instance   *corev1.Secret
	db         *corev1.Secret
	runtimeDoc *corev1.Secret
	migrateDoc *corev1.Secret
	deploy     *appsv1.Deployment
	pods       []*corev1.Pod
	job        *batchv1.Job // nil: not retained, as on a healthy install
	probe      brokerprobe.Result
	probeErr   error
}

func secretOf(ns, name string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Data: data}
}

func refusingProbe(context.Context, string, config.NatsConfiguration) (brokerprobe.Result, error) {
	return brokerprobe.Refused, nil
}

func newDoctorWorld(t *testing.T) *doctorWorld {
	t.Helper()
	st := boundState(t)
	_, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The instance owner's login, which the instance document carries and the area must not.
	var m map[string]any
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatal(err)
	}
	rdb := m["persistence"].(map[string]any)["rdb"].(map[string]any)
	rdb["configuration"].(map[string]any)["username"] = "dc_owner"
	if doc, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		t.Fatal(err)
	}
	id := st.Instance
	ns := InstanceNamespace(id)
	var runtimeBytes, migrateBytes []byte
	for _, s := range set.Secrets {
		switch s.Name {
		case areaConfigSecretName(id, doctorArea, config.PurposeRuntime):
			runtimeBytes = []byte(s.Data["instance"])
		case areaConfigSecretName(id, doctorArea, config.PurposeMigrate):
			migrateBytes = []byte(s.Data["instance"])
		}
	}
	if len(runtimeBytes) == 0 || len(migrateBytes) == 0 {
		t.Fatal("the prepared set holds no automation documents")
	}
	labels := map[string]string{"devicechain.io/instance": id, "devicechain.io/functional-area": doctorArea}
	dbName := areaDatabaseSecretName(id, doctorArea)
	ref := func(key string) *corev1.EnvVarSource {
		return &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: dbName}, Key: key}}
	}
	container := corev1.Container{Name: doctorArea, Env: []corev1.EnvVar{
		{Name: config.EnvRdbUser, ValueFrom: ref("username")},
		{Name: config.EnvRdbPassword, ValueFrom: ref("password")},
	}}
	spec := corev1.PodSpec{
		Containers: []corev1.Container{container},
		Volumes: []corev1.Volume{{Name: "instance-config", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: areaConfigSecretName(id, doctorArea, config.PurposeRuntime)}}}},
	}
	sum := sha256.Sum256(runtimeBytes)
	w := &doctorWorld{
		instance:   secretOf(ns, "dci-"+id+"-config", map[string][]byte{"instance": doc}),
		db:         secretOf(ns, dbName, map[string][]byte{"username": []byte(areaRoleName(id, doctorArea)), "password": []byte("pw")}),
		runtimeDoc: secretOf(ns, areaConfigSecretName(id, doctorArea, config.PurposeRuntime), map[string][]byte{"instance": runtimeBytes}),
		migrateDoc: secretOf(ns, areaConfigSecretName(id, doctorArea, config.PurposeMigrate), map[string][]byte{"instance": migrateBytes}),
		deploy: &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: doctorArea},
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: labels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"checksum/instance-secret": hex.EncodeToString(sum[:])}},
					Spec:       spec,
				},
			},
		},
		probe: brokerprobe.Refused,
	}
	w.pods = []*corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "automation-0", Labels: labels},
		Spec:       *spec.DeepCopy(),
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{
			{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}}
	return w
}

func (w *doctorWorld) jobWith(cond batchv1.JobConditionType, mount string) *batchv1.Job {
	j := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: w.deploy.Namespace, Name: areaMigrateJobName(testInstance, doctorArea)}}
	j.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: "instance-config", VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: mount}}}}
	if cond != "" {
		j.Status.Conditions = []batchv1.JobCondition{{Type: cond, Status: corev1.ConditionTrue, Reason: "Done"}}
	}
	return j
}

func (w *doctorWorld) objects() []runtime.Object {
	objs := []runtime.Object{w.instance, w.db, w.runtimeDoc, w.migrateDoc, w.deploy}
	for _, p := range w.pods {
		objs = append(objs, p)
	}
	if w.job != nil {
		objs = append(objs, w.job)
	}
	return objs
}

func (w *doctorWorld) run(t *testing.T, reactors ...k8stesting.ReactionFunc) DoctorReport {
	t.Helper()
	c := fake.NewSimpleClientset(w.objects()...)
	for _, r := range reactors {
		c.PrependReactor("*", "*", r)
	}
	probe := func(context.Context, string, config.NatsConfiguration) (brokerprobe.Result, error) {
		return w.probe, w.probeErr
	}
	return runAutomationDoctor(context.Background(), c, probe, testInstance)
}

func statuses(r DoctorReport) map[string]DoctorStatus {
	out := map[string]DoctorStatus{}
	for _, c := range r.Checks {
		out[c.ID] = c.Status
	}
	return out
}

func detail(r DoctorReport, id string) string {
	for _, c := range r.Checks {
		if c.ID == id {
			return c.Detail
		}
	}
	return ""
}

var baselineStatuses = map[string]DoctorStatus{
	CheckDBSecret:        DoctorPass,
	CheckMigration:       DoctorNotRetained,
	CheckPrivileges:      DoctorUnknown,
	CheckServingPods:     DoctorPass,
	CheckConfigWiring:    DoctorPass,
	CheckConfigDocument:  DoctorPass,
	CheckRuntimeLoad:     DoctorUnknown,
	CheckBrokerAnonymous: DoctorPass,
}

// onlyDiffers asserts every check but the named ones holds the baseline.
func onlyDiffers(t *testing.T, r DoctorReport, ids ...string) {
	t.Helper()
	skip := map[string]bool{}
	for _, id := range ids {
		skip[id] = true
	}
	for id, want := range baselineStatuses {
		if !skip[id] && statuses(r)[id] != want {
			t.Errorf("%s = %q, want the baseline %q (only %v should differ)", id, statuses(r)[id], want, ids)
		}
	}
}

// The control's first half: a green baseline, pinned. A healthy post-hook install has no Job, which
// is not judged; the two checks that cannot be decided say so; the run exits 2.
func TestDoctorHealthyInstallBaselineIsPinned(t *testing.T) {
	r := newDoctorWorld(t).run(t)
	if !r.Applicable || len(r.Checks) != len(DoctorCheckIDs) {
		t.Fatalf("report = %+v", r)
	}
	for i, id := range DoctorCheckIDs {
		if r.Checks[i].ID != id {
			t.Errorf("check %d is %q, want %q", i, r.Checks[i].ID, id)
		}
	}
	got := statuses(r)
	for id, want := range baselineStatuses {
		if got[id] != want {
			t.Errorf("%s = %q, want %q (%s)", id, got[id], want, detail(r, id))
		}
	}
	if r.Exit != 2 {
		t.Errorf("exit = %d, want 2: the unknowns are listed, not assumed away", r.Exit)
	}
}

func TestDoctorAnInstanceWithoutTheAreaIsOneLineAndExitZero(t *testing.T) {
	r := runAutomationDoctor(context.Background(), fake.NewSimpleClientset(), nil, testInstance)
	if r.Applicable || r.Exit != 0 || len(r.Checks) != 0 || !strings.Contains(r.Format(), "does not declare") {
		t.Fatalf("report = %+v", r)
	}
	if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held {
		t.Error("a negative control was satisfied by an instance that was not checked")
	}
}

func TestDoctorMigrationJobVerdicts(t *testing.T) {
	cases := []struct {
		name string
		job  func(*doctorWorld) *batchv1.Job
		want DoctorStatus
		exit int
	}{
		{"absent is not retained and never a failure", func(*doctorWorld) *batchv1.Job { return nil }, DoctorNotRetained, 2},
		{"complete passes", func(w *doctorWorld) *batchv1.Job { return w.jobWith(batchv1.JobComplete, w.migrateDoc.Name) }, DoctorPass, 2},
		{"failed fails", func(w *doctorWorld) *batchv1.Job { return w.jobWith(batchv1.JobFailed, w.migrateDoc.Name) }, DoctorFail, 1},
		{"running is unknown", func(w *doctorWorld) *batchv1.Job { return w.jobWith("", w.migrateDoc.Name) }, DoctorUnknown, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newDoctorWorld(t)
			w.job = tc.job(w)
			r := w.run(t)
			if got := statuses(r)[CheckMigration]; got != tc.want {
				t.Errorf("migration = %q, want %q (%s)", got, tc.want, detail(r, CheckMigration))
			}
			if r.Exit != tc.exit {
				t.Errorf("exit = %d, want %d", r.Exit, tc.exit)
			}
			onlyDiffers(t, r, CheckMigration)
		})
	}
}

func TestDoctorDatabaseSecret(t *testing.T) {
	t.Run("the instance owner's login fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.db.Data["username"] = []byte("dc_owner")
		r := w.run(t)
		if statuses(r)[CheckDBSecret] != DoctorFail || !strings.Contains(detail(r, CheckDBSecret), "instance owner") {
			t.Errorf("db-secret = %q (%s)", statuses(r)[CheckDBSecret], detail(r, CheckDBSecret))
		}
		onlyDiffers(t, r, CheckDBSecret)
		if r.Exit != 1 {
			t.Errorf("exit = %d", r.Exit)
		}
	})
	t.Run("another login fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.db.Data["username"] = []byte("someone_else")
		r := w.run(t)
		if statuses(r)[CheckDBSecret] != DoctorFail {
			t.Errorf("db-secret = %q", statuses(r)[CheckDBSecret])
		}
	})
	t.Run("no password fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		delete(w.db.Data, "password")
		if got := statuses(w.run(t))[CheckDBSecret]; got != DoctorFail {
			t.Errorf("db-secret = %q", got)
		}
	})
	t.Run("a missing Secret fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.db = nil
		c := fake.NewSimpleClientset(w.instance, w.runtimeDoc, w.migrateDoc, w.deploy, w.pods[0])
		r := runAutomationDoctor(context.Background(), c, refusingProbe, testInstance)
		if statuses(r)[CheckDBSecret] != DoctorFail {
			t.Errorf("db-secret = %q", statuses(r)[CheckDBSecret])
		}
	})
	t.Run("an unreadable Secret is unknown, not a verdict", func(t *testing.T) {
		w := newDoctorWorld(t)
		name := w.db.Name
		r := w.run(t, func(a k8stesting.Action) (bool, runtime.Object, error) {
			if g, ok := a.(k8stesting.GetAction); ok && g.GetResource().Resource == "secrets" && g.GetName() == name {
				return true, nil, errors.New("forbidden")
			}
			return false, nil, nil
		})
		if statuses(r)[CheckDBSecret] != DoctorUnknown {
			t.Errorf("db-secret = %q", statuses(r)[CheckDBSecret])
		}
	})
}

// A Ready pod proves only that the grant checks passed when it started, so privileges is never a
// pass, even with every pod Ready and the Job complete.
func TestDoctorPrivilegesIsNeverAPass(t *testing.T) {
	w := newDoctorWorld(t)
	w.job = w.jobWith(batchv1.JobComplete, w.migrateDoc.Name)
	r := w.run(t)
	if statuses(r)[CheckServingPods] != DoctorPass {
		t.Fatalf("the pods are Ready in this scenario: %v", statuses(r))
	}
	if statuses(r)[CheckPrivileges] != DoctorUnknown || statuses(r)[CheckRuntimeLoad] != DoctorUnknown {
		t.Fatalf("statuses = %v", statuses(r))
	}
	if r.Exit != 2 {
		t.Errorf("exit = %d", r.Exit)
	}
	if !strings.Contains(detail(r, CheckPrivileges), "since pod start") {
		t.Errorf("detail = %q", detail(r, CheckPrivileges))
	}
}

func TestDoctorServingPods(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*doctorWorld)
	}{
		{"a pod that is not Ready", func(w *doctorWorld) { w.pods[0].Status.Conditions[0].Status = corev1.ConditionFalse }},
		{"a pod that is not Running", func(w *doctorWorld) { w.pods[0].Status.Phase = corev1.PodPending }},
		{"no pod at all", func(w *doctorWorld) { w.pods = nil }},
		{"a pod whose login comes from another Secret", func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Env[0].ValueFrom.SecretKeyRef.Name = "dci-" + testInstance + "-config"
		}},
		{"a pod with only one half of the login", func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Env = w.pods[0].Spec.Containers[0].Env[:1]
		}},
		{"a pod with a literal login", func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Env[1] = corev1.EnvVar{Name: config.EnvRdbPassword, Value: "x"}
		}},
		{"a pod with no login at all", func(w *doctorWorld) { w.pods[0].Spec.Containers[0].Env = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newDoctorWorld(t)
			tc.mutate(w)
			r := w.run(t)
			if statuses(r)[CheckServingPods] != DoctorFail {
				t.Errorf("serving-pods = %q (%s)", statuses(r)[CheckServingPods], detail(r, CheckServingPods))
			}
			onlyDiffers(t, r, CheckServingPods)
			if r.Exit != 1 {
				t.Errorf("exit = %d", r.Exit)
			}
		})
	}
	t.Run("one bad pod among good ones", func(t *testing.T) {
		w := newDoctorWorld(t)
		second := w.pods[0].DeepCopy()
		second.Name = "automation-1"
		second.Status.Conditions[0].Status = corev1.ConditionFalse
		w.pods = append(w.pods, second)
		if got := statuses(w.run(t))[CheckServingPods]; got != DoctorFail {
			t.Errorf("serving-pods = %q", got)
		}
	})
	t.Run("no Deployment", func(t *testing.T) {
		w := newDoctorWorld(t)
		c := fake.NewSimpleClientset(w.instance, w.db, w.runtimeDoc, w.migrateDoc)
		r := runAutomationDoctor(context.Background(), c, refusingProbe, testInstance)
		if statuses(r)[CheckServingPods] != DoctorFail || statuses(r)[CheckConfigWiring] != DoctorUnknown {
			t.Errorf("statuses = %v", statuses(r))
		}
	})
}

func TestDoctorConfigWiring(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*doctorWorld)
	}{
		{"the instance Secret mounted as the configuration", func(w *doctorWorld) {
			w.deploy.Spec.Template.Spec.Volumes[0].Secret.SecretName = w.instance.Name
		}},
		{"the migrate Secret mounted as the configuration", func(w *doctorWorld) {
			w.deploy.Spec.Template.Spec.Volumes[0].Secret.SecretName = w.migrateDoc.Name
		}},
		{"the instance Secret mounted beside the right one", func(w *doctorWorld) {
			w.deploy.Spec.Template.Spec.Volumes = append(w.deploy.Spec.Template.Spec.Volumes, corev1.Volume{
				Name: "extra", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: w.instance.Name}}})
		}},
		{"the instance Secret read through envFrom", func(w *doctorWorld) {
			w.deploy.Spec.Template.Spec.Containers[0].EnvFrom = []corev1.EnvFromSource{{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: w.instance.Name}}}}
		}},
		{"the migration Job given the instance Secret", func(w *doctorWorld) {
			w.job = w.jobWith(batchv1.JobComplete, w.instance.Name)
		}},
		{"the migration Job given the runtime document", func(w *doctorWorld) {
			w.job = w.jobWith(batchv1.JobComplete, w.runtimeDoc.Name)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newDoctorWorld(t)
			tc.mutate(w)
			r := w.run(t)
			if statuses(r)[CheckConfigWiring] != DoctorFail {
				t.Errorf("config-wiring = %q (%s)", statuses(r)[CheckConfigWiring], detail(r, CheckConfigWiring))
			}
			if r.Exit != 1 {
				t.Errorf("exit = %d", r.Exit)
			}
		})
	}
	t.Run("the migrate Secret on the Job is the right wiring", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.job = w.jobWith(batchv1.JobComplete, w.migrateDoc.Name)
		if got := statuses(w.run(t))[CheckConfigWiring]; got != DoctorPass {
			t.Errorf("config-wiring = %q", got)
		}
	})
}

func TestDoctorConfigDocument(t *testing.T) {
	t.Run("a withheld key fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.runtimeDoc.Data = map[string][]byte{"other": []byte("x")}
		r := w.run(t)
		if statuses(r)[CheckConfigDocument] != DoctorFail {
			t.Errorf("config-document = %q (%s)", statuses(r)[CheckConfigDocument], detail(r, CheckConfigDocument))
		}
		onlyDiffers(t, r, CheckConfigDocument)
	})
	t.Run("the whole instance document fails the allow-list", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.runtimeDoc.Data["instance"] = w.instance.Data["instance"]
		// The digest follows the bytes, so only the allow-list can catch it.
		sum := sha256.Sum256(w.runtimeDoc.Data["instance"])
		w.deploy.Spec.Template.Annotations["checksum/instance-secret"] = hex.EncodeToString(sum[:])
		r := w.run(t)
		if statuses(r)[CheckConfigDocument] != DoctorFail || !strings.Contains(detail(r, CheckConfigDocument), "does not accept") {
			t.Errorf("config-document = %q (%s)", statuses(r)[CheckConfigDocument], detail(r, CheckConfigDocument))
		}
	})
	t.Run("a checksum mismatch fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.deploy.Spec.Template.Annotations["checksum/instance-secret"] = strings.Repeat("0", 64)
		r := w.run(t)
		if statuses(r)[CheckConfigDocument] != DoctorFail || !strings.Contains(detail(r, CheckConfigDocument), "checksum") {
			t.Errorf("config-document = %q (%s)", statuses(r)[CheckConfigDocument], detail(r, CheckConfigDocument))
		}
		onlyDiffers(t, r, CheckConfigDocument)
	})
	t.Run("a missing annotation fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		delete(w.deploy.Spec.Template.Annotations, "checksum/instance-secret")
		if got := statuses(w.run(t))[CheckConfigDocument]; got != DoctorFail {
			t.Errorf("config-document = %q", got)
		}
	})
	t.Run("the digest of the migrate document is the wrong Secret's", func(t *testing.T) {
		w := newDoctorWorld(t)
		sum := sha256.Sum256(w.migrateDoc.Data["instance"])
		w.deploy.Spec.Template.Annotations["checksum/instance-secret"] = hex.EncodeToString(sum[:])
		if got := statuses(w.run(t))[CheckConfigDocument]; got != DoctorFail {
			t.Errorf("config-document = %q: a digest of another Secret satisfied it", got)
		}
	})
	t.Run("a missing runtime Secret fails", func(t *testing.T) {
		w := newDoctorWorld(t)
		c := fake.NewSimpleClientset(w.instance, w.db, w.migrateDoc, w.deploy, w.pods[0])
		r := runAutomationDoctor(context.Background(), c, refusingProbe, testInstance)
		if statuses(r)[CheckConfigDocument] != DoctorFail {
			t.Errorf("config-document = %q", statuses(r)[CheckConfigDocument])
		}
	})
}

func TestDoctorBrokerAnonymousClassification(t *testing.T) {
	cases := []struct {
		name string
		res  brokerprobe.Result
		err  error
		want DoctorStatus
		exit int
	}{
		{"refused", brokerprobe.Refused, nil, DoctorPass, 2},
		{"open", brokerprobe.Open, nil, DoctorFail, 1},
		{"unreachable", brokerprobe.Unreachable, nil, DoctorUnknown, 2},
		{"inconclusive", brokerprobe.Inconclusive, nil, DoctorUnknown, 2},
		{"probe error", "", errors.New("no tunnel"), DoctorUnknown, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newDoctorWorld(t)
			w.probe, w.probeErr = tc.res, tc.err
			r := w.run(t)
			if got := statuses(r)[CheckBrokerAnonymous]; got != tc.want {
				t.Errorf("broker-anonymous = %q, want %q (%s)", got, tc.want, detail(r, CheckBrokerAnonymous))
			}
			if r.Exit != tc.exit {
				t.Errorf("exit = %d, want %d", r.Exit, tc.exit)
			}
			onlyDiffers(t, r, CheckBrokerAnonymous)
		})
	}
}

// The control's second half: from the green baseline, ONLY the listener answers anonymous, and the
// negative control holds. Every other way of exiting non-zero must not satisfy it.
func TestDoctorExpectFailHoldsOnlyForThatCheckAlone(t *testing.T) {
	t.Run("only the broker opened", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.probe = brokerprobe.Open
		r := w.run(t)
		onlyDiffers(t, r, CheckBrokerAnonymous)
		if r.Exit != 1 || r.Status(CheckBrokerAnonymous) != DoctorFail {
			t.Fatalf("exit %d, statuses %v", r.Exit, statuses(r))
		}
		if held, why := r.ExpectFailHeld(CheckBrokerAnonymous); !held {
			t.Errorf("the control did not hold: %s", why)
		}
		if held, _ := r.ExpectFailHeld(CheckDBSecret); held {
			t.Error("the control held for a check that did not fail")
		}
	})
	t.Run("an unrelated missing Secret with the broker refused", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.db.Data["username"] = []byte("dc_owner")
		r := w.run(t)
		if r.Exit != 1 {
			t.Fatalf("exit = %d", r.Exit)
		}
		if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held {
			t.Error("an unrelated failure satisfied the control for the broker")
		}
	})
	t.Run("the broker open and something else broken too", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.probe = brokerprobe.Open
		w.db.Data["username"] = []byte("dc_owner")
		r := w.run(t)
		if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held {
			t.Error("a second failure was accepted as the baseline")
		}
	})
	t.Run("an unknown elsewhere moves it off the baseline", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.probe = brokerprobe.Open
		w.job = w.jobWith("", w.migrateDoc.Name) // still running: migration is unknown
		r := w.run(t)
		if r.Exit != 1 {
			t.Fatalf("exit = %d", r.Exit)
		}
		if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held {
			t.Error("a changed status on another check was accepted")
		}
	})
	t.Run("a healthy run exits 2, which never satisfies it", func(t *testing.T) {
		r := newDoctorWorld(t).run(t)
		if r.Exit != 2 {
			t.Fatalf("exit = %d", r.Exit)
		}
		if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held {
			t.Error("exit 2 satisfied the control")
		}
	})
}

func TestValidDoctorCheckID(t *testing.T) {
	for _, id := range DoctorCheckIDs {
		if !ValidDoctorCheckID(id) {
			t.Errorf("%s is not valid", id)
		}
	}
	if ValidDoctorCheckID("db-secrets") || ValidDoctorCheckID("") {
		t.Error("an invalid id was accepted")
	}
}
