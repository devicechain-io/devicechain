// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"
)

// renderReleaseOf renders ch with vals, hooks included (Helm keeps hooks out of the manifest).
func renderReleaseOf(t *testing.T, ch *chart.Chart, vals map[string]interface{}) *release.Release {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName = "dc-acme"
	inst.Namespace = "default"
	inst.DryRun = true
	inst.ClientOnly = true
	inst.APIVersions = []string{"monitoring.coreos.com/v1"}
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	if err != nil {
		t.Fatalf("rendering chart: %v", err)
	}
	return rel
}

// mutatedChart is ch with mutate applied to every template, for a negative control.
func mutatedChart(t *testing.T, ch *chart.Chart, mutate func(string) string) *chart.Chart {
	t.Helper()
	cp := *ch
	cp.Templates = make([]*chart.File, len(ch.Templates))
	changed := false
	for i, f := range ch.Templates {
		data := mutate(string(f.Data))
		changed = changed || data != string(f.Data)
		cp.Templates[i] = &chart.File{Name: f.Name, Data: []byte(data)}
	}
	if !changed {
		t.Fatal("premise: the control's mutation changed no template")
	}
	return &cp
}

// renderedDeploymentOf is the named Deployment of a release, or nil.
func renderedDeploymentOf(t *testing.T, rel *release.Release, name string) *appsv1.Deployment {
	t.Helper()
	for _, doc := range splitManifests(rel.Manifest) {
		d := &appsv1.Deployment{}
		if err := yaml.Unmarshal([]byte(doc), d); err != nil || d.Kind != "Deployment" || d.Name != name {
			continue
		}
		return d
	}
	return nil
}

// migrateHookJob is the hook Job of the given name and the events it runs on, or nil.
func migrateHookJob(t *testing.T, rel *release.Release, name string) (*batchv1.Job, []string) {
	t.Helper()
	for _, h := range rel.Hooks {
		if h.Kind != "Job" {
			continue
		}
		j := &batchv1.Job{}
		if err := yaml.Unmarshal([]byte(h.Manifest), j); err != nil {
			t.Fatal(err)
		}
		if j.Name != name {
			continue
		}
		var events []string
		for _, e := range h.Events {
			events = append(events, string(e))
		}
		slices.Sort(events)
		return j, events
	}
	return nil, nil
}

// areaMigrateHooks are the hooks the area migration template renders, by kind and name.
func areaMigrateHooks(t *testing.T, rel *release.Release) map[string]map[string]interface{} {
	t.Helper()
	out := map[string]map[string]interface{}{}
	for _, h := range rel.Hooks {
		m := map[string]interface{}{}
		if err := yaml.Unmarshal([]byte(h.Manifest), &m); err != nil {
			t.Fatal(err)
		}
		meta, _ := m["metadata"].(map[string]interface{})
		labels, _ := meta["labels"].(map[string]interface{})
		if labels["devicechain.io/component"] == "area-migrate" {
			out[h.Kind+"/"+meta["name"].(string)] = m
		}
	}
	return out
}

// chartHelperList is a chart helper's body read as a comma-separated list, sorted.
func chartHelperList(t *testing.T, name string) []string {
	t.Helper()
	var helpers string
	for _, f := range shippedChart(t).Templates {
		if f.Name == "templates/_helpers.tpl" {
			helpers = string(f.Data)
		}
	}
	start := strings.Index(helpers, `{{- define "`+name+`" -}}`)
	if start < 0 {
		t.Fatalf("the chart defines no %s", name)
	}
	body := helpers[start:]
	body = body[strings.Index(body, "\n")+1 : strings.Index(body, "{{- end -}}")]
	got := strings.Split(strings.TrimSpace(body), ",")
	slices.Sort(got)
	return got
}

func hookAnnotations(m map[string]interface{}) map[string]interface{} {
	a, _ := m["metadata"].(map[string]interface{})["annotations"].(map[string]interface{})
	return a
}

// 🔴 THE JOB HAS ITS DOCUMENTS AT HOOK TIME, whichever way the instance document is supplied, and
// its instance document is the area's REDUCED MIGRATE document, under ONE name on both paths
// (devicechain.areaConfigSecret, purpose migrate; areaConfigSecretName in Go). With the document
// inline the chart renders that reduction as a hook-scoped Secret, since its release Secrets come
// only after the hooks; under instance.existingSecret (dcctl's way) the Job mounts the Secret dcctl
// writes under that name before the release. Never the instance document: it carries every shared
// credential, and the Job needs the database alone. The area's own configuration is a release
// ConfigMap in both, so it always gets a hook-scoped copy. The copies run before the Job (-10) and go
// when the hooks end; the Job runs after the broker administrator (-5) and is KEPT when it fails, so
// its log can be read.
func TestTheMigrationJobHasItsDocumentsAtHookTime(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	jobName := areaMigrateJobName(st.Instance, "automation")
	copyName := areaConfigSecretName(st.Instance, "automation", config.PurposeMigrate)
	cmName := "dct-" + st.Instance + "-config-automation-migrate"

	check := func(t *testing.T, vals map[string]interface{}, wantInstanceSecret string, wantCopy bool) {
		rel := renderReleaseOf(t, shippedChart(t), vals)
		hooks := areaMigrateHooks(t, rel)
		job, _ := migrateHookJob(t, rel, jobName)
		if job == nil {
			t.Fatalf("no migration Job; hooks %v", hookNames(hooks))
		}
		if got := job.Annotations["helm.sh/hook-weight"]; got != "-3" {
			t.Errorf("Job hook-weight %q, want -3: after its documents (-10) and the broker administrator (-5)", got)
		}
		policy := job.Annotations["helm.sh/hook-delete-policy"]
		if !strings.Contains(policy, "before-hook-creation") || !strings.Contains(policy, "hook-succeeded") || strings.Contains(policy, "hook-failed") {
			t.Errorf("Job delete policy %q: removed on success, KEPT on failure", policy)
		}
		spec := job.Spec.Template.Spec
		if spec.RestartPolicy != corev1.RestartPolicyNever || spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
			t.Errorf("the Job's pod restarts %q and mounts an API token: %v", spec.RestartPolicy, spec.AutomountServiceAccountToken)
		}
		if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds >= int64(helmTimeout/time.Second) {
			t.Errorf("activeDeadlineSeconds %v must end the Job before Helm gives up on the hook (%s)", job.Spec.ActiveDeadlineSeconds, helmTimeout)
		}
		if _, ok := job.Spec.Template.Labels["devicechain.io/functional-area"]; ok {
			t.Error("the Job's pod carries the area's labels, so the area's Service would route to it")
		}
		vols := map[string]corev1.Volume{}
		for _, v := range spec.Volumes {
			vols[v.Name] = v
		}
		if v := vols["instance-config"]; v.Secret == nil || v.Secret.SecretName != wantInstanceSecret {
			t.Errorf("the Job mounts instance document %+v, want Secret %s", v.Secret, wantInstanceSecret)
		}
		if v := vols["microservice-config"]; v.ConfigMap == nil || v.ConfigMap.Name != cmName {
			t.Errorf("the Job mounts its configuration from %+v, want ConfigMap %s", v.ConfigMap, cmName)
		}
		mounts := map[string]string{}
		for _, m := range spec.Containers[0].VolumeMounts {
			mounts[m.Name] = m.MountPath
		}
		if mounts["instance-config"] != "/etc/dci-config" || mounts["microservice-config"] != "/etc/dct-config" {
			t.Errorf("the Job mounts its documents at %v; the service reads /etc/dci-config and /etc/dct-config", mounts)
		}

		cm := hooks["ConfigMap/"+cmName]
		if cm == nil {
			t.Fatalf("no hook-scoped copy of the area's configuration; hooks %v", hookNames(hooks))
		}
		if data, _ := cm["data"].(map[string]interface{}); data["automation"] == nil {
			t.Errorf("the configuration copy carries %v, want the automation key", data)
		}
		_, hasCopy := hooks["Secret/"+copyName]
		if hasCopy != wantCopy {
			t.Errorf("hook-scoped instance document copy rendered: %v, want %v", hasCopy, wantCopy)
		}
		for name, h := range hooks {
			if strings.HasPrefix(name, "Job/") {
				continue
			}
			a := hookAnnotations(h)
			if a["helm.sh/hook-weight"] != "-10" || a["helm.sh/hook"] != "pre-install,pre-upgrade" ||
				!strings.Contains(a["helm.sh/hook-delete-policy"].(string), "hook-succeeded") {
				t.Errorf("%s is not a hook-scoped copy run before the Job: %v", name, a)
			}
		}
		if wantCopy {
			sd, _ := hooks["Secret/"+copyName]["stringData"].(map[string]interface{})
			got, _ := sd["instance"].(string)
			// The instance document the release renders, reduced by the Go reducer dcctl uses.
			var instanceDoc string
			for _, d := range splitManifests(rel.Manifest) {
				sec := &corev1.Secret{}
				if err := yaml.Unmarshal([]byte(d), sec); err == nil && sec.Kind == "Secret" && sec.Name == "dci-"+st.Instance+"-config" {
					instanceDoc = sec.StringData["instance"]
				}
			}
			if instanceDoc == "" {
				t.Fatal("premise: the release renders the instance document")
			}
			want, err := config.AreaDocument([]byte(instanceDoc), "automation", config.PurposeMigrate)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("the Job's document is\n%s\nwant the migrate reduction of the instance document\n%s", got, want)
			}
			if !strings.Contains(got, `"username":"`+st.Instance+`"`) {
				t.Error("the Job's document does not carry the instance's own login")
			}
		}
	}

	t.Run("inline document", func(t *testing.T) {
		check(t, helmValues(st), copyName, true)
	})
	t.Run("instance.existingSecret", func(t *testing.T) {
		vals, _, err := releaseValues(t.Context(), shippedChart(t), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		existing, _ := vals["instance"].(map[string]interface{})["existingSecret"].(string)
		if existing == "" || existing == copyName {
			t.Fatalf("premise: dcctl's install values name an existing instance Secret other than %s: %q", copyName, existing)
		}
		check(t, vals, copyName, false)
	})
}

// 🔴 THE SECRET THE JOB MOUNTS UNDER instance.existingSecret IS ONE dcctl WRITES. The chart cannot
// read or create it there, so a name the two spell differently is a Job that waits on a volume
// forever. dcctl's write set for the instance names it, holding the migrate reduction of the very
// document it writes as the instance's; the control is that the runtime document is a different
// Secret with different bytes.
func TestTheJobsMigrateDocumentIsOneDcctlWrites(t *testing.T) {
	st := boundState(t)
	vals, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	rel := renderReleaseOf(t, shippedChart(t), vals)
	job, _ := migrateHookJob(t, rel, areaMigrateJobName(st.Instance, "automation"))
	if job == nil {
		t.Fatal("no migration Job")
	}
	var mounted string
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == "instance-config" && v.Secret != nil {
			mounted = v.Secret.SecretName
		}
	}
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		t.Fatal(err)
	}
	written := map[string]string{}
	for _, s := range set.Secrets {
		written[s.Name] = s.Data[instanceConfigSecretKey]
	}
	got, ok := written[mounted]
	if !ok {
		t.Fatalf("the Job mounts %q, which dcctl does not write; it writes %v", mounted, hookNames(written))
	}
	want, err := config.AreaDocument(doc, "automation", config.PurposeMigrate)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s holds\n%s\nwant the migrate reduction\n%s", mounted, got, want)
	}
	if runtime := areaConfigSecretName(st.Instance, "automation", config.PurposeRuntime); runtime == mounted || written[runtime] == got {
		t.Errorf("control: the runtime document %s is the Job's", runtime)
	}
}

func hookNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// The migration Job needs nothing of the broker administrator: switching that one off leaves this
// one, and its documents, in place. The control is the broker administrator's own hooks, which go.
func TestTheMigrationJobDoesNotDependOnTheBrokerAdministrator(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	vals := helmValues(st)
	vals["brokerAdmin"] = map[string]interface{}{"enabled": false}
	rel := renderReleaseOf(t, shippedChart(t), vals)
	if job, _ := migrateHookJob(t, rel, areaMigrateJobName(st.Instance, "automation")); job == nil {
		t.Fatal("brokerAdmin.enabled=false removed automation's migration Job")
	}
	// The replacement preflight is device-management's and needs no broker either (with inline
	// config its document is a hook-scoped Secret beside it).
	preflight := 0
	for _, h := range rel.Hooks {
		if strings.Contains(h.Manifest, "devicechain.io/component: replacement-preflight") {
			preflight++
		}
	}
	if len(areaMigrateHooks(t, rel))+preflight != len(rel.Hooks) || preflight == 0 {
		t.Errorf("brokerAdmin.enabled=false still rendered hooks other than the migration Job's and the replacement preflight: %d of %d", len(areaMigrateHooks(t, rel)), len(rel.Hooks))
	}
}

// 🔴 AN INSTANCE THAT DOES NOT RUN THE AREA RENDERS NONE OF THIS: no migration Job or copy, no
// database login projected into any pod, no generation stamp, whatever the values say. That is what
// keeps every other area's pods, of any release, exactly as they were. The control is full.
func TestAnInstanceWithoutALoginAreaRendersNoneOfIt(t *testing.T) {
	for _, profile := range []string{"default", "telemetry", "ingest-only", "full"} {
		t.Run(profile, func(t *testing.T) {
			st := automationChartState(t, profile)
			vals := helmValues(st)
			vals["instance"].(map[string]interface{})["areaDatabaseLoginGenerations"] = map[string]interface{}{"automation": "g1"}
			rel := renderReleaseOf(t, shippedChart(t), vals)
			hooks := areaMigrateHooks(t, rel)
			// The areas that own their schema: each one it runs has its login, and no migration Job.
			serving := 1
			if profile == "default" || profile == "full" {
				serving = 2
			}
			var withLogin []string
			for _, doc := range splitManifests(rel.Manifest) {
				d := &appsv1.Deployment{}
				if err := yaml.Unmarshal([]byte(doc), d); err != nil || d.Kind != "Deployment" {
					continue
				}
				_, stamped := d.Spec.Template.Annotations[areaDatabaseGenerationAnnotation]
				for _, e := range d.Spec.Template.Spec.Containers[0].Env {
					if e.Name != config.EnvRdbUser && e.Name != config.EnvRdbPassword {
						continue
					}
					if key := config.SchemaOwnerLoginKey(d.Name); key == "" {
						withLogin = append(withLogin, d.Name)
					} else if got := e.ValueFrom.SecretKeyRef.Name; got != areaDatabaseSecretName(st.Instance, key) {
						t.Errorf("%s takes its login from %s", d.Name, got)
					} else {
						serving--
					}
					break
				}
				if stamped && d.Name != "automation" {
					t.Errorf("Deployment %s carries the login generation stamp", d.Name)
				}
			}
			if serving != 0 {
				t.Errorf("%d areas that own their schema have no login", serving)
			}
			if profile == "full" {
				if len(hooks) == 0 || !slices.Equal(withLogin, []string{"automation"}) {
					t.Fatalf("control: full renders hooks %v and projects a login into %v", hookNames(hooks), withLogin)
				}
				return
			}
			if len(hooks) != 0 || len(withLogin) != 0 {
				t.Fatalf("%s renders migration hooks %v and projects a database login into %v", profile, hookNames(hooks), withLogin)
			}
		})
	}
}

// 🔴 THE AREA'S LOGIN IS ITS ALONE: in every object the full profile renders, hooks included, only
// the automation Deployment names the Secret holding it. The migration Job in particular does not:
// it signs in as the instance.
func TestOnlyTheAreaMountsItsDatabaseLogin(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	rel := renderReleaseOf(t, shippedChart(t), helmValues(st))
	secret := `"` + areaDatabaseSecretName(st.Instance, "automation") + `"`
	var holders []string
	check := func(manifest string) {
		var d map[string]interface{}
		if err := yaml.Unmarshal([]byte(manifest), &d); err != nil || d == nil {
			return
		}
		b, _ := json.Marshal(d)
		if strings.Contains(string(b), secret) {
			holders = append(holders, d["kind"].(string)+"/"+d["metadata"].(map[string]interface{})["name"].(string))
		}
	}
	for _, doc := range splitManifests(rel.Manifest) {
		check(doc)
	}
	for _, h := range rel.Hooks {
		check(h.Manifest)
	}
	if !slices.Equal(holders, []string{"Deployment/automation"}) {
		t.Fatalf("the area's database login is referenced by %v; only Deployment/automation may", holders)
	}
}

// The chart's Job name is dcctl's, which is how a failed Job's log is found, at an ordinary instance
// name and at the longest one dcctl accepts, where the plain name would not fit a label value and
// both sides must shorten it the same way.
func TestTheChartsMigrationJobNameIsDcctls(t *testing.T) {
	for _, instance := range []string{"acme", strings.Repeat("a", maxInstanceNameLen-3) + "-zz"} {
		st := automationChartState(t, string(functionalarea.ProfileFull))
		st.Instance = instance
		want := areaMigrateJobName(instance, "automation")
		job, _ := migrateHookJob(t, renderReleaseOf(t, shippedChart(t), helmValues(st)), want)
		if job == nil {
			t.Errorf("instance %q: the chart renders no Job named %q", instance, want)
		}
		if len(want) > maxJobNameLen {
			t.Errorf("instance %q: Job name %q is %d bytes", instance, want, len(want))
		}
	}
	if long := strings.Repeat("a", maxInstanceNameLen) + "-automation" + areaMigrateJobSuffix; len(long) <= maxJobNameLen {
		t.Fatal("premise: at the longest instance name the plain Job name does not fit, so the shortening is exercised")
	}
}

// 🔴 A NEW PASSWORD ROLLS THE AREA'S PODS: the generation dcctl reads from the Secret is stamped on
// the area's pod template, so a re-mint changes the template and nothing else does. The control is a
// render with no generation, which carries no stamp.
func TestTheLoginGenerationIsStampedOnTheAreasPods(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	stamp := func(gens map[string]string) (string, bool) {
		vals := helmValues(st)
		withAreaDatabaseLoginGenerations(vals, gens)
		d := renderedDeploymentOf(t, renderReleaseOf(t, shippedChart(t), vals), "automation")
		g, ok := d.Spec.Template.Annotations[areaDatabaseGenerationAnnotation]
		return g, ok
	}
	g1, ok := stamp(map[string]string{"automation": "0a1b2c3d4e5f6071"})
	if !ok || g1 != "0a1b2c3d4e5f6071" {
		t.Fatalf("the generation is stamped as %q (%v)", g1, ok)
	}
	if g2, _ := stamp(map[string]string{"automation": "1111111111111111"}); g2 == g1 {
		t.Fatal("a new generation did not change the pod template")
	}
	if _, ok := stamp(nil); ok {
		t.Fatal("control: a render with no generation carries a stamp")
	}
}

// dcctl reads each area login's generation from its Secret for the release, and refuses one it
// cannot: a missing Secret, a Secret that is not this instance's, or one with no stamp would release
// pods a re-mint could never roll. An instance that runs no area with a login reads nothing.
func TestTheLoginGenerationIsReadFromTheAreasSecret(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	st.Profile = string(functionalarea.ProfileFull)
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientset()
	if _, err := ensureAreaDatabaseSecrets(ctx, c, st, append(need.Areas, areaLimit{Area: tenantPurgeLogin})); err != nil {
		t.Fatal(err)
	}
	gens, err := areaDatabaseLoginGenerations(ctx, c, st)
	if err != nil {
		t.Fatal(err)
	}
	ns, name := InstanceNamespace(st.Instance), areaDatabaseSecretName(st.Instance, "automation")
	s, err := c.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := s.Annotations[areaDatabaseGenerationAnnotation]; want == "" || gens["automation"] != want || len(gens) != 4 || gens[tenantPurgeLogin] == "" {
		t.Fatalf("generations %v, the Secret's stamp %q", gens, want)
	}
	vals := map[string]interface{}{"instance": map[string]interface{}{"id": st.Instance}}
	withAreaDatabaseLoginGenerations(vals, gens)
	if got := vals["instance"].(map[string]interface{})["areaDatabaseLoginGenerations"]; got.(map[string]interface{})["automation"] != gens["automation"] {
		t.Fatalf("the values carry %v", got)
	}

	// No stamp.
	delete(s.Annotations, areaDatabaseGenerationAnnotation)
	if _, err := c.CoreV1().Secrets(ns).Update(ctx, s, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := areaDatabaseLoginGenerations(ctx, c, st); err == nil || !strings.Contains(err.Error(), areaDatabaseGenerationAnnotation) {
		t.Errorf("a Secret with no stamp: %v", err)
	}
	// Another instance's.
	other := mintState(t)
	other.Profile, other.InstanceUID = st.Profile, "another-uid"
	if _, err := areaDatabaseLoginGenerations(ctx, c, other); !errors.As(err, new(*ErrForeignSecret)) {
		t.Errorf("another instance's Secret: %v", err)
	}
	// Missing.
	if err := c.CoreV1().Secrets(ns).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := areaDatabaseLoginGenerations(ctx, c, st); err == nil {
		t.Error("a missing Secret was released without a generation")
	}

	// An instance without the area reads the logins that every instance has.
	def := mintState(t)
	def.Profile = string(functionalarea.ProfileDefault)
	quiet := fake.NewClientset()
	mintPurgeSecret(t, quiet, def)
	if gens, err := areaDatabaseLoginGenerations(ctx, quiet, def); err != nil || len(gens) != 3 || gens[tenantPurgeLogin] == "" {
		t.Fatalf("the default profile read generations %v (%v)", gens, err)
	}
}

// renderReleaseErr is renderReleaseOf that returns the render's error instead of failing.
func renderReleaseErr(t *testing.T, ch *chart.Chart, vals map[string]interface{}) error {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName = "dc-acme"
	inst.Namespace = "default"
	inst.DryRun = true
	inst.ClientOnly = true
	inst.APIVersions = []string{"monitoring.coreos.com/v1"}
	_, err := inst.RunWithContext(t.Context(), ch, vals)
	return err
}

// 🔴 A RELEASE THAT CANNOT SEE THE AREA'S LOGIN REFUSES TO RENDER. A plain Helm upgrade of an
// instance that never had the login (one built by v1.10) would otherwise run the migration Job into
// a login that does not exist and leave the pods waiting on a Secret nobody wrote. So an enabled
// login area with no instance.areaDatabaseSecrets entry fails the render, naming the value and
// `dcctl upgrade`. dcctl's own values name the Secret, so a dcctl run renders; an instance that does
// not run the area needs nothing.
func TestAReleaseWithoutTheAreasLoginSecretRefusesToRender(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	vals := helmValues(st)
	inst := vals["instance"].(map[string]interface{})
	if got, _ := inst["areaDatabaseSecrets"].(map[string]interface{}); got["automation"] != areaDatabaseSecretName(st.Instance, "automation") {
		t.Fatalf("dcctl's values name area login Secrets %v, want automation's", got)
	}
	if err := renderReleaseErr(t, shippedChart(t), vals); err != nil {
		t.Fatalf("control: dcctl's own values do not render: %v", err)
	}

	delete(inst, "areaDatabaseSecrets")
	err := renderReleaseErr(t, shippedChart(t), vals)
	if err == nil {
		t.Fatal("a full release that names no Secret for automation's login rendered")
	}
	for _, want := range []string{"instance.areaDatabaseSecrets.automation", "dcctl upgrade", st.Instance + "_automation"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "ADR") {
		t.Errorf("the refusal is printed to whoever runs helm, and cites a design record: %v", err)
	}

	def := helmValues(automationChartState(t, string(functionalarea.ProfileDefault)))
	delete(def["instance"].(map[string]interface{}), "areaDatabaseSecrets")
	if err := renderReleaseErr(t, shippedChart(t), def); err != nil {
		t.Fatalf("an instance without the area is refused for its login: %v", err)
	}
}

// namedAreaLoginSecrets is instance.areaDatabaseSecrets as dcctl writes it, for a test that builds
// its values by hand and renders a profile running a login area: without it the chart refuses.
func namedAreaLoginSecrets(instance string) map[string]interface{} {
	return areaDatabaseSecretValues(&State{Instance: instance})
}

// 🔴 A RELEASE UNDER instance.existingSecret STATES THE MIGRATE DOCUMENT IT EXPECTS, OR IS REFUSED.
// The chart cannot create or read dci-<id>-config-<area>-migrate there (render-time lookup is
// banned from this chart: what it reads under install is invisible to every render-based gate), so
// it asks for the document's sha256, instance.areaMigrateConfigChecksums.<area>, as it asks for the
// runtime document's. A Helm-only upgrade from a release that predates the migrate document has
// every other prerequisite and not this value, so it is refused at render, naming the Secret to
// create, rather than leaving the Job waiting on a volume. dcctl sets the value from the bytes it
// writes; the control is dcctl's values, which render, and stamp the Job's pod with that digest.
func TestAnExternalConfigReleaseStatesItsMigrateDocument(t *testing.T) {
	st := boundState(t)
	dcctl := func(t *testing.T) map[string]interface{} {
		vals, _, err := releaseValues(t.Context(), shippedChart(t), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		return vals
	}
	migrateName := areaConfigSecretName(st.Instance, "automation", config.PurposeMigrate)

	t.Run("dcctl's values", func(t *testing.T) {
		vals := dcctl(t)
		_, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		migrate, err := config.AreaDocument(doc, "automation", config.PurposeMigrate)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("%x", sha256.Sum256(migrate))
		job, _ := migrateHookJob(t, renderReleaseOf(t, shippedChart(t), vals), areaMigrateJobName(st.Instance, "automation"))
		if job == nil {
			t.Fatal("no migration Job")
		}
		if got := job.Spec.Template.Annotations["checksum/instance-secret"]; got != want {
			t.Errorf("the Job's pod is stamped %q, want the migrate document's digest %s", got, want)
		}
	})
	for name, c := range map[string]struct {
		set  func(vals map[string]interface{})
		want string
	}{
		"no migrate digest (a Helm-only upgrade from a release before it)": {func(vals map[string]interface{}) {
			delete(vals["instance"].(map[string]interface{})["areaMigrateConfigChecksums"].(map[string]interface{}), "automation")
		}, "instance.areaMigrateConfigChecksums.automation must be set too"},
		"a malformed migrate digest": {func(vals map[string]interface{}) {
			vals["instance"].(map[string]interface{})["areaMigrateConfigChecksums"] = map[string]interface{}{"automation": "abc"}
		}, "automation"},
	} {
		t.Run(name, func(t *testing.T) {
			vals := dcctl(t)
			c.set(vals)
			err := renderReleaseErr(t, shippedChart(t), vals)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a refusal naming %q", err, c.want)
			}
			if strings.Contains(c.want, "must be set") && !strings.Contains(err.Error(), migrateName) {
				t.Errorf("the refusal does not name the Secret to create, %s: %v", migrateName, err)
			}
			if strings.Contains(err.Error(), "ADR") {
				t.Errorf("the refusal cites a decision record: %v", err)
			}
		})
	}
}

// The Job's volume is OPTIONAL, so a migrate Secret that is missing, or lacks the `instance` key,
// starts the pod and fails it at once with the service's own message (core.PrepareMigrate names
// the Secret), instead of a pod pending on its volume until the hook's deadline.
func TestTheMigrationJobsDocumentVolumeIsOptional(t *testing.T) {
	vals, _, err := releaseValues(t.Context(), shippedChart(t), boundState(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	job, _ := migrateHookJob(t, renderReleaseOf(t, shippedChart(t), vals), areaMigrateJobName("acme", "automation"))
	if job == nil {
		t.Fatal("no migration Job")
	}
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == "instance-config" {
			if v.Secret == nil || v.Secret.Optional == nil || !*v.Secret.Optional {
				t.Errorf("the Job's document volume is not optional: %+v", v.Secret)
			}
			return
		}
	}
	t.Fatal("the Job mounts no instance-config volume")
}
