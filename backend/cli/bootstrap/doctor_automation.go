// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/brokerprobe"
	"github.com/devicechain-io/dc-microservice/config"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

// dcctl doctor: the automation area's boundary, read from the cluster.
//
// The area signs in to the database as a login of its own, mounts a reduced configuration document
// and never holds a broker credential. Each of those is a fact about objects the install wrote,
// and each can drift without a pod noticing: a Secret re-pointed, a Deployment edited, a broker
// opened. This reads those facts and says what each one is. It connects as nobody: it opens no
// database connection and presents no credential, so it adds no new use of one.
//
// 🔴 A CHECK ANSWERS ONLY WHAT IT HAS EVIDENCE FOR, and says so rather than passing when it has
// none:
//   - privileges: ALWAYS unknown. A pod's Readiness, a completed migration Job and the grant report
//     the service takes at startup all describe the moment the pod STARTED; the grants can be
//     revoked afterwards under a Ready pod. Seeing them now takes a database login, which this
//     command never uses. So a healthy instance exits 2, and nothing here may promise 0.
//   - runtime-load: unknown unless every pod running now shows the reduced loader
//     (doctor_runtime_load.go). A pod of another release, an overridden or locally built image, a
//     pod mid-rollout: none of them shows it, and none of them is a failure either.
//   - migration, when the Job is gone: a successful hook Job is deleted by the chart, so a healthy
//     install has none. That is "not retained", which judges nothing and is never a failure.

// DoctorStatus is one check's verdict.
type DoctorStatus string

const (
	DoctorPass DoctorStatus = "pass"
	DoctorFail DoctorStatus = "fail"
	// DoctorUnknown says the check could not be decided from the evidence at hand.
	DoctorUnknown DoctorStatus = "unknown"
	// DoctorNotRetained says the evidence the check reads was deleted by design. It judges nothing:
	// it is neither a pass nor a failure and never changes the exit status.
	DoctorNotRetained DoctorStatus = "not-retained"
)

// The stable check ids.
const (
	CheckDBSecret        = "db-secret"
	CheckMigration       = "migration"
	CheckPrivileges      = "privileges"
	CheckServingPods     = "serving-pods"
	CheckConfigWiring    = "config-wiring"
	CheckConfigDocument  = "config-document"
	CheckRuntimeLoad     = "runtime-load"
	CheckBrokerAnonymous = "broker-anonymous"
)

// privilegesNotReverified is the privileges check's whole verdict, in every run. Nothing the
// cluster holds is fresher than the pod's start: not Readiness, not the migration Job, not the
// grant report the service takes once at startup.
const privilegesNotReverified = "privileges not re-verified since pod start: a Ready pod, a completed migration Job and the grant report taken at startup all describe the moment the pod started, and seeing the grants now takes a database login, which this command never uses"

// DoctorGroup is the group's display name.
const DoctorGroup = "automation boundary"

const doctorArea = "automation"

// DoctorCheckIDs is every check, in report order.
var DoctorCheckIDs = []string{
	CheckDBSecret, CheckMigration, CheckPrivileges, CheckServingPods,
	CheckConfigWiring, CheckConfigDocument, CheckRuntimeLoad, CheckBrokerAnonymous,
}

// healthyBaseline is what each check reads on a healthy install. --expect-fail holds every check
// but the one expected to fail to its baseline, so an unrelated fault cannot satisfy it.
var healthyBaseline = map[string][]DoctorStatus{
	CheckDBSecret:       {DoctorPass},
	CheckMigration:      {DoctorPass, DoctorNotRetained},
	CheckPrivileges:     {DoctorUnknown},
	CheckServingPods:    {DoctorPass},
	CheckConfigWiring:   {DoctorPass},
	CheckConfigDocument: {DoctorPass},
	// Pass needs the release's own image on every pod, so a locally built or mirrored install is
	// healthy and unknown.
	CheckRuntimeLoad:     {DoctorPass, DoctorUnknown},
	CheckBrokerAnonymous: {DoctorPass},
}

// DoctorCheck is one check's outcome.
type DoctorCheck struct {
	ID     string       `json:"id"`
	Status DoctorStatus `json:"status"`
	Detail string       `json:"detail"`
}

// DoctorReport is the automation boundary group's result.
type DoctorReport struct {
	Instance string `json:"instance"`
	Group    string `json:"group"`
	// Applicable is false when the instance does not declare the area; Checks is then empty.
	Applicable bool          `json:"applicable"`
	Note       string        `json:"note,omitempty"`
	Checks     []DoctorCheck `json:"checks"`
	Exit       int           `json:"exit"`
}

// Status returns one check's status, or "" when the report has no such check.
func (r DoctorReport) Status(id string) DoctorStatus {
	for _, c := range r.Checks {
		if c.ID == id {
			return c.Status
		}
	}
	return ""
}

// doctorExit is the exit status of a set of checks: 1 when any fails, else 2 when any is unknown,
// else 0. A not-retained check judges nothing, so it moves neither.
func doctorExit(checks []DoctorCheck) int {
	unknown := false
	for _, c := range checks {
		switch c.Status {
		case DoctorFail:
			return 1
		case DoctorUnknown:
			unknown = true
		}
	}
	if unknown {
		return 2
	}
	return 0
}

// ExpectFailHeld reports whether the run is the negative control's expected shape for id: the run
// exits 1, id itself is fail, and every other check holds its healthy baseline. Exit 2 never
// satisfies it, and neither does a failure of some other check.
func (r DoctorReport) ExpectFailHeld(id string) (bool, string) {
	if !r.Applicable {
		return false, "the instance does not declare the area, so nothing was checked"
	}
	if r.Exit != 1 {
		return false, fmt.Sprintf("the run exited %d, not 1", r.Exit)
	}
	if r.Status(id) != DoctorFail {
		return false, fmt.Sprintf("%s is %q, not fail", id, r.Status(id))
	}
	for _, c := range r.Checks {
		if c.ID == id {
			continue
		}
		ok := false
		for _, want := range healthyBaseline[c.ID] {
			if c.Status == want {
				ok = true
			}
		}
		if !ok {
			return false, fmt.Sprintf("%s is %q, which is not its healthy baseline", c.ID, c.Status)
		}
	}
	return true, ""
}

// ValidDoctorCheckID reports whether id names a check.
func ValidDoctorCheckID(id string) bool {
	for _, c := range DoctorCheckIDs {
		if c == id {
			return true
		}
	}
	return false
}

// Format renders the report for a terminal.
func (r DoctorReport) Format() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (instance %s)\n", r.Group, r.Instance)
	if !r.Applicable {
		fmt.Fprintf(&b, "  %s\n", r.Note)
		return b.String()
	}
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "  %-13s %-17s %s\n", strings.ToUpper(string(c.Status)), c.ID, c.Detail)
	}
	fmt.Fprintf(&b, "exit %d\n", r.Exit)
	return b.String()
}

// DoctorOptions selects the instance.
type DoctorOptions struct {
	KubeContext string
	InstanceId  string
	Timeout     time.Duration
}

// anonymousProber classifies what the broker answers to a client presenting nothing.
type anonymousProber func(ctx context.Context, instance string, nats config.NatsConfiguration) (brokerprobe.Result, error)

// RunAutomationDoctor checks the automation boundary of one instance on a real cluster.
func RunAutomationDoctor(ctx context.Context, opts DoctorOptions) (DoctorReport, error) {
	if opts.InstanceId == "" {
		return DoctorReport{}, fmt.Errorf("an instance id is required")
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	restCfg, err := RestConfig(opts.KubeContext)
	if err != nil {
		return DoctorReport{}, fmt.Errorf("building kube config: %w", err)
	}
	typed, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return DoctorReport{}, err
	}
	probe := func(ctx context.Context, instance string, nc config.NatsConfiguration) (brokerprobe.Result, error) {
		ns := InstanceNamespace(instance)
		list, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: natsPodSelector})
		if err != nil {
			return "", fmt.Errorf("listing broker pods: %w", err)
		}
		var pod string
		for _, p := range list.Items {
			if p.Status.Phase == corev1.PodRunning {
				pod = p.Name
				break
			}
		}
		if pod == "" {
			return "", fmt.Errorf("no running broker pod matched %q in namespace %s", natsPodSelector, ns)
		}
		local, stop, err := forwardPortCtx(ctx, restCfg, ns, pod, int(nc.Port))
		if err != nil {
			return "", err
		}
		defer stop()
		p, err := brokerprobe.NewVia(nc, fmt.Sprintf("127.0.0.1:%d", local))
		if err != nil {
			return "", err
		}
		return p.Classify(ctx), nil
	}
	return checkedAutomationDoctor(ctx, typed, probe, opts.InstanceId)
}

// checkedAutomationDoctor requires evidence of the selected instance before producing a verdict.
// A missing namespace can still be proved by its config Secret (including clients with no namespace read).
func checkedAutomationDoctor(ctx context.Context, typed kubernetes.Interface, probe anonymousProber, instance string) (DoctorReport, error) {
	ns := InstanceNamespace(instance)
	_, nsErr := typed.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if nsErr != nil {
		_, secretErr := typed.CoreV1().Secrets(ns).Get(ctx, "dci-"+instance+"-config", metav1.GetOptions{})
		if secretErr != nil {
			if apierrors.IsNotFound(nsErr) && apierrors.IsNotFound(secretErr) {
				return DoctorReport{}, fmt.Errorf("no such instance %q in this context (namespace %s and instance config Secret are absent)", instance, ns)
			}
			return DoctorReport{}, fmt.Errorf("could not establish instance %q in this context: namespace: %v; config Secret: %v", instance, nsErr, secretErr)
		}
	}
	return runAutomationDoctor(ctx, typed, probe, instance), nil
}

// read is one object read: the object, whether it exists, and a read error that is not "absent".
type read[T any] struct {
	obj    *T
	exists bool
	err    error
}

func get[T any](obj *T, err error) read[T] {
	switch {
	case err == nil:
		return read[T]{obj: obj, exists: true}
	case apierrors.IsNotFound(err):
		return read[T]{}
	default:
		return read[T]{err: err}
	}
}

// runAutomationDoctor is the checks over any cluster client and prober, so a test drives them
// without a cluster.
func runAutomationDoctor(ctx context.Context, typed kubernetes.Interface, probe anonymousProber, instance string) DoctorReport {
	ns := InstanceNamespace(instance)
	rep := DoctorReport{Instance: instance, Group: DoctorGroup, Checks: []DoctorCheck{}}

	dbName := ""
	runtimeName := areaConfigSecretName(instance, doctorArea, config.PurposeRuntime)
	migrateName := areaConfigSecretName(instance, doctorArea, config.PurposeMigrate)
	instanceSecretName := "dci-" + instance + "-config"
	jobName := areaMigrateJobName(instance, doctorArea)

	sec := typed.CoreV1().Secrets(ns)
	runtimeSecretR := func() read[corev1.Secret] { o, e := sec.Get(ctx, runtimeName, metav1.GetOptions{}); return get(o, e) }()
	deployR := func() read[appsv1.Deployment] {
		o, e := typed.AppsV1().Deployments(ns).Get(ctx, doctorArea, metav1.GetOptions{})
		return get(o, e)
	}()
	if deployR.exists {
		dbName = deploymentDBSecret(deployR.obj.Spec.Template.Spec, runtimeName, migrateName, instanceSecretName)
	}
	// The default Secret is also evidence of a partially removed area, even when no
	// Deployment remains to establish the serving login's actual Secret name.
	evidenceName := dbName
	if evidenceName == "" {
		evidenceName = areaDatabaseSecretName(instance, doctorArea)
	}
	o, e := sec.Get(ctx, evidenceName, metav1.GetOptions{})
	dbSecretR := get(o, e)
	jobR := func() read[batchv1.Job] {
		o, e := typed.BatchV1().Jobs(ns).Get(ctx, jobName, metav1.GetOptions{})
		return get(o, e)
	}()

	// Declared: the area has left something in the instance. An unreadable object cannot say it
	// has not, so a read error counts as declared and the checks report what they could not read.
	declared := false
	for _, e := range []struct {
		exists bool
		err    error
	}{{dbSecretR.exists, dbSecretR.err}, {runtimeSecretR.exists, runtimeSecretR.err}, {deployR.exists, deployR.err}} {
		if e.exists || e.err != nil {
			declared = true
		}
	}
	if !declared {
		rep.Note = "the instance does not declare the automation area: nothing to check"
		return rep
	}
	rep.Applicable = true

	add := func(id string, s DoctorStatus, detail string) {
		rep.Checks = append(rep.Checks, DoctorCheck{ID: id, Status: s, Detail: detail})
	}
	unread := func(what string, err error) string { return fmt.Sprintf("could not read %s: %v", what, err) }

	// db-secret
	switch {
	case dbName == "":
		add(CheckDBSecret, DoctorUnknown, "the Deployment does not establish a distinct database login Secret")
	case dbSecretR.err != nil:
		add(CheckDBSecret, DoctorUnknown, unread("Secret "+dbName, dbSecretR.err))
	case !dbSecretR.exists:
		add(CheckDBSecret, DoctorFail, fmt.Sprintf("Secret %s does not exist", dbName))
	default:
		st, detail := judgeDBSecret(ctx, typed, instance, dbName, dbSecretR.obj)
		add(CheckDBSecret, st, detail)
	}

	// migration
	switch {
	case jobR.err != nil:
		add(CheckMigration, DoctorUnknown, unread("Job "+jobName, jobR.err))
	case !jobR.exists:
		add(CheckMigration, DoctorNotRetained, fmt.Sprintf("Job %s is not retained: a successful migration Job is removed once it completes, so its absence is not judged", jobName))
	default:
		st, detail := judgeMigrationJob(jobR.obj)
		add(CheckMigration, st, detail)
	}

	// privileges
	add(CheckPrivileges, DoctorUnknown, privilegesNotReverified)

	// serving-pods and config-wiring
	var pods []corev1.Pod
	podsUnknown := ""
	switch {
	case deployR.err != nil:
		add(CheckServingPods, DoctorUnknown, unread("Deployment "+doctorArea, deployR.err))
		add(CheckConfigWiring, DoctorUnknown, unread("Deployment "+doctorArea, deployR.err))
	case !deployR.exists:
		add(CheckServingPods, DoctorFail, fmt.Sprintf("Deployment %s does not exist", doctorArea))
		add(CheckConfigWiring, DoctorUnknown, fmt.Sprintf("Deployment %s does not exist, so there is no pod template to inspect", doctorArea))
	default:
		pods, podsUnknown = selectedPods(ctx, typed, ns, deployR.obj)
		st, detail := judgeServingPods(pods, podsUnknown, dbName)
		add(CheckServingPods, st, detail)
		st, detail = judgeConfigWiring(deployR.obj, pods, podsUnknown, jobR, runtimeName, migrateName, instanceSecretName, dbName)
		add(CheckConfigWiring, st, detail)
	}

	// config-document
	switch {
	case runtimeSecretR.err != nil:
		add(CheckConfigDocument, DoctorUnknown, unread("Secret "+runtimeName, runtimeSecretR.err))
	case !runtimeSecretR.exists:
		add(CheckConfigDocument, DoctorFail, fmt.Sprintf("Secret %s does not exist", runtimeName))
	case deployR.err != nil:
		add(CheckConfigDocument, DoctorUnknown, unread("Deployment "+doctorArea, deployR.err))
	default:
		var d *appsv1.Deployment
		if deployR.exists {
			d = deployR.obj
		}
		st, detail := judgeConfigDocument(runtimeSecretR.obj, d)
		add(CheckConfigDocument, st, detail)
	}

	// runtime-load
	ev := runtimeLoadEvidence{pods: pods, podsGap: podsUnknown, secretName: runtimeName}
	ev.known, ev.knownOK = knownLoaderImage(ctx, typed)
	switch {
	case deployR.err != nil:
		ev.podsGap = unread("Deployment "+doctorArea, deployR.err)
	case !deployR.exists:
		ev.podsGap = fmt.Sprintf("Deployment %s does not exist, so its pods cannot be found", doctorArea)
	}
	switch {
	case runtimeSecretR.err != nil:
		ev.docGap = unread("Secret "+runtimeName, runtimeSecretR.err)
	case !runtimeSecretR.exists:
		ev.docGap = fmt.Sprintf("Secret %s does not exist", runtimeName)
	default:
		ev.doc, ev.docGap = readRuntimeDocument(runtimeSecretR.obj)
	}
	st, detail := judgeRuntimeLoad(ev)
	add(CheckRuntimeLoad, st, detail)

	// broker-anonymous
	st, detail = judgeBroker(ctx, typed, probe, instance)
	add(CheckBrokerAnonymous, st, detail)

	rep.Exit = doctorExit(rep.Checks)
	return rep
}

// judgeDBSecret: the Secret names the area's own login, and not the instance owner's.
func judgeDBSecret(ctx context.Context, typed kubernetes.Interface, instance, name string, s *corev1.Secret) (DoctorStatus, string) {
	user, pass := string(s.Data[secretKeyUsername]), string(s.Data[secretKeyPassword])
	if user == "" || pass == "" {
		return DoctorFail, fmt.Sprintf("Secret %s holds no %q or no %q", name, secretKeyUsername, secretKeyPassword)
	}
	cfg, err := deployedInstanceConfig(ctx, typed, instance)
	if err != nil {
		return DoctorUnknown, "could not read the instance owner's login to compare with: " + err.Error()
	}
	for k, v := range cfg.Persistence.Rdb.Configuration {
		if strings.EqualFold(k, "username") {
			if owner, _ := v.(string); owner != "" && owner == user {
				return DoctorFail, fmt.Sprintf("Secret %s names the instance owner's login %q: the area must sign in as a login of its own", name, user)
			}
		}
	}
	if want := areaRoleName(instance, doctorArea); user != want {
		return DoctorFail, fmt.Sprintf("Secret %s names the login %q, not the area's own %q", name, user, want)
	}
	return DoctorPass, fmt.Sprintf("Secret %s names the area's own login %q, not the instance owner's", name, user)
}

// judgeMigrationJob: Complete is a pass, Failed is a fail, anything else is still running.
func judgeMigrationJob(j *batchv1.Job) (DoctorStatus, string) {
	for _, c := range j.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobFailed:
			return DoctorFail, fmt.Sprintf("Job %s failed: %s", j.Name, c.Reason)
		case batchv1.JobComplete:
			return DoctorPass, fmt.Sprintf("Job %s completed", j.Name)
		}
	}
	return DoctorUnknown, fmt.Sprintf("Job %s has neither completed nor failed", j.Name)
}

// servingPodReady reports a pod running with its Ready condition true.
func servingPodReady(p corev1.Pod) bool {
	if p.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// selectedPods lists the pods the Deployment's own selector matches. The second result says why
// they could not be listed, and is "" when they were: the template describes the pods the next
// rollout will create, and only this list describes the ones running now.
func selectedPods(ctx context.Context, typed kubernetes.Interface, ns string, d *appsv1.Deployment) ([]corev1.Pod, string) {
	if d.Spec.Selector == nil || len(d.Spec.Selector.MatchLabels) == 0 {
		return nil, "the Deployment has no label selector to find its pods by"
	}
	list, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(d.Spec.Selector.MatchLabels).String(),
	})
	if err != nil {
		return nil, "could not list the serving pods: " + err.Error()
	}
	return list.Items, ""
}

// judgeServingPods inspects the pods the Deployment's own selector matches: at least one, every one
// non-terminating and non-terminal pod Ready, and each projecting its database login from the area's Secret.
func judgeServingPods(pods []corev1.Pod, podsUnknown, dbName string) (DoctorStatus, string) {
	if podsUnknown != "" {
		return DoctorUnknown, podsUnknown
	}
	if len(pods) == 0 {
		return DoctorFail, "no serving pod exists"
	}
	var problems []string
	serving := 0
	for _, p := range pods {
		if p.DeletionTimestamp != nil || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		serving++
		if !servingPodReady(p) {
			problems = append(problems, fmt.Sprintf("pod %s is not Ready", p.Name))
		}
		if bad := loginWiringProblem(podContainers(p.Spec), dbName); dbName != "" && bad != "" {
			problems = append(problems, fmt.Sprintf("pod %s: %s", p.Name, bad))
		}
	}
	if serving == 0 {
		return DoctorFail, "no serving pod exists"
	}
	if len(problems) > 0 {
		return DoctorFail, strings.Join(problems, "; ")
	}
	if dbName == "" {
		return DoctorUnknown, "the Deployment does not establish a distinct database login Secret"
	}
	return DoctorPass, fmt.Sprintf("%d serving pod(s) Ready, each signing in with the login from Secret %s", serving, dbName)
}

// loginWiringProblem returns what is wrong with the DC_RDB_USER / DC_RDB_PASSWORD projection of
// the containers, or "" when every container that carries one takes both from dbName.
func loginWiringProblem(containers []corev1.Container, dbName string) string {
	seen := false
	for _, c := range containers {
		wants := []struct{ env, key string }{{config.EnvRdbUser, secretKeyUsername}, {config.EnvRdbPassword, secretKeyPassword}}
		present := 0
		for _, want := range wants {
			for _, e := range c.Env {
				if e.Name != want.env {
					continue
				}
				present++
				ref := e.ValueFrom
				if ref == nil || ref.SecretKeyRef == nil || ref.SecretKeyRef.Name != dbName || ref.SecretKeyRef.Key != want.key {
					return fmt.Sprintf("%s does not come from key %q of Secret %s", want.env, want.key, dbName)
				}
			}
		}
		if present > 0 && present != len(wants) {
			return fmt.Sprintf("only one of %s and %s is set", config.EnvRdbUser, config.EnvRdbPassword)
		}
		if present > 0 {
			seen = true
		}
	}
	if !seen {
		return fmt.Sprintf("no container takes its database login from Secret %s", dbName)
	}
	return ""
}

// podContainers includes every place a pod can carry environment references.
func podContainers(spec corev1.PodSpec) []corev1.Container {
	out := append([]corev1.Container{}, spec.Containers...)
	out = append(out, spec.InitContainers...)
	for _, c := range spec.EphemeralContainers {
		out = append(out, corev1.Container{Name: c.Name, Env: c.Env, EnvFrom: c.EnvFrom})
	}
	return out
}

// deploymentDBSecret follows the chart's DC_RDB_USER reference, then checks both login halves.
// Without an unambiguous distinct reference the database identity is unknown, never guessed.
func deploymentDBSecret(spec corev1.PodSpec, runtimeName, migrateName, instanceName string) string {
	name := ""
	for _, c := range podContainers(spec) {
		for _, e := range c.Env {
			if e.Name == config.EnvRdbUser && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				name = e.ValueFrom.SecretKeyRef.Name
				break
			}
		}
		if name != "" {
			break
		}
	}
	if name == "" || name == runtimeName || name == migrateName || name == instanceName || loginWiringProblem(podContainers(spec), name) != "" {
		return ""
	}
	return name
}

// secretsReferenced is every Secret a pod spec names, by volume or by environment.
func secretsReferenced(spec corev1.PodSpec) map[string]bool {
	out := map[string]bool{}
	for _, v := range spec.Volumes {
		if v.Secret != nil {
			out[v.Secret.SecretName] = true
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.Secret != nil {
					out[s.Secret.Name] = true
				}
			}
		}
	}
	for _, c := range podContainers(spec) {
		for _, e := range c.EnvFrom {
			if e.SecretRef != nil {
				out[e.SecretRef.Name] = true
			}
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				out[e.ValueFrom.SecretKeyRef.Name] = true
			}
		}
	}
	return out
}

// configVolumeSecret is the Secret the pod spec's instance-config volume names.
func configVolumeSecret(spec corev1.PodSpec) string {
	for _, v := range spec.Volumes {
		if v.Name == "instance-config" && v.Secret != nil {
			return v.Secret.SecretName
		}
	}
	return ""
}

// wiringProblems is what one pod spec gets wrong about the area's configuration: it mounts the
// runtime document as its configuration, and names no Secret outside the runtime document, the
// area's database login and its mint credential. subject names the spec in each problem.
func wiringProblems(subject string, spec corev1.PodSpec, runtimeName, migrateName, instanceName, dbName string) []string {
	var problems []string
	if got := configVolumeSecret(spec); got != runtimeName {
		problems = append(problems, fmt.Sprintf("%s mounts %q as its configuration, not %s", subject, got, runtimeName))
	}
	// The chart permits only the runtime document, the area's DB login, and its mint credential.
	// The mint Secret's name may be overridden by instance.areaMintSecrets, so it is not known
	// here, and what is permitted is therefore ONE REFERENCE, not a name: the chart's own
	// mint volume projecting the credential key alone. An operator-supplied mint Secret may hold
	// other keys, so the same Secret named by a second volume, by envFrom or by another key is
	// judged like any other Secret outside the allow-list.
	allowed := map[string]bool{runtimeName: true}
	if dbName != "" {
		allowed[dbName] = true
	}
	delete(allowed, instanceName)
	delete(allowed, migrateName)
	judged := spec
	judged.Volumes = nil
	for _, v := range spec.Volumes {
		if v.Name == "mint-"+doctorArea && v.Secret != nil && v.Secret.SecretName != instanceName && v.Secret.SecretName != migrateName &&
			len(v.Secret.Items) == 1 && v.Secret.Items[0].Key == areaMintCredentialKey && v.Secret.Items[0].Path == areaMintCredentialKey {
			continue
		}
		judged.Volumes = append(judged.Volumes, v)
	}
	var names []string
	for name := range secretsReferenced(judged) {
		if !allowed[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		problems = append(problems, fmt.Sprintf("%s references Secret %s outside the area's runtime, database and mint allow-list", subject, name))
	}
	return problems
}

// judgeConfigWiring: the pod template AND every pod still running mount the runtime document and
// neither the instance document nor the migrate one; the migration Job, when one exists, mounts the
// migrate document. The template alone is not the serving pods: during a rolling upgrade it already
// describes the new pods while the old ones, which it no longer describes, keep the mounts they
// started with. A terminating pod is inspected too, since it holds its mounts until it is gone;
// only a pod whose containers have all stopped (Succeeded or Failed) is skipped.
func judgeConfigWiring(d *appsv1.Deployment, pods []corev1.Pod, podsUnknown string, job read[batchv1.Job], runtimeName, migrateName, instanceName, dbName string) (DoctorStatus, string) {
	spec := d.Spec.Template.Spec
	problems := wiringProblems("the pod template", spec, runtimeName, migrateName, instanceName, dbName)
	if bad := loginWiringProblem(podContainers(spec), dbName); dbName != "" && bad != "" {
		problems = append(problems, bad)
	}
	live := 0
	for _, p := range pods {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		live++
		problems = append(problems, wiringProblems("pod "+p.Name, p.Spec, runtimeName, migrateName, instanceName, dbName)...)
	}
	jobNote := "the migration Job is not retained, so its mount is not judged"
	if job.err != nil {
		return DoctorUnknown, "could not read the migration Job: " + job.err.Error()
	}
	if job.exists {
		jobSpec := job.obj.Spec.Template.Spec
		if got := configVolumeSecret(jobSpec); got != migrateName {
			problems = append(problems, fmt.Sprintf("the migration Job mounts %q as its configuration, not %s", got, migrateName))
		}
		if jobRefs := secretsReferenced(jobSpec); jobRefs[instanceName] {
			problems = append(problems, fmt.Sprintf("the migration Job references the instance Secret %s", instanceName))
		}
		jobNote = "the migration Job mounts " + migrateName
	}
	if len(problems) > 0 {
		return DoctorFail, strings.Join(problems, "; ")
	}
	if dbName == "" {
		return DoctorUnknown, "the Deployment does not establish a distinct database login Secret"
	}
	if podsUnknown != "" {
		return DoctorUnknown, "the pod template is wired correctly, but the pods running now could not be inspected: " + podsUnknown
	}
	return DoctorPass, fmt.Sprintf("the pod template and the %d pod(s) running now mount %s and never the instance or migrate document; %s", live, runtimeName, jobNote)
}

// judgeConfigDocument: the runtime Secret's document passes the allow-list the pod applies, loads
// as the pod loads it, and its digest is the one the pod template was stamped with.
func judgeConfigDocument(s *corev1.Secret, d *appsv1.Deployment) (DoctorStatus, string) {
	raw, ok := s.Data["instance"]
	if !ok {
		return DoctorFail, fmt.Sprintf("Secret %s has no %q key", s.Name, "instance")
	}
	refused, err := config.CheckAreaDocument(raw, doctorArea, config.PurposeRuntime)
	if err != nil {
		return DoctorFail, "the document is refused: " + err.Error()
	}
	if len(refused) > 0 {
		return DoctorFail, "the document carries keys the area does not accept: " + strings.Join(refused, ", ")
	}
	if _, err := config.AreaBoundInstanceConfiguration(raw, doctorArea, config.PurposeRuntime); err != nil {
		return DoctorFail, "the document would not load: " + err.Error()
	}
	if d == nil {
		return DoctorUnknown, "the document is accepted, but there is no Deployment whose digest annotation it can be compared with"
	}
	sum := sha256.Sum256(raw)
	have := hex.EncodeToString(sum[:])
	got := d.Spec.Template.Annotations["checksum/instance-secret"]
	if got != have {
		return DoctorFail, fmt.Sprintf("the pod template's checksum/instance-secret is %q, but the document in %s hashes to %s", got, s.Name, have)
	}
	return DoctorPass, "the document passes the area's allow-list and matches the pod template's digest"
}

// judgeBroker classifies the broker's answer to an anonymous client. Only the broker's own refusal
// is a pass.
func judgeBroker(ctx context.Context, typed kubernetes.Interface, probe anonymousProber, instance string) (DoctorStatus, string) {
	cfg, err := deployedInstanceConfig(ctx, typed, instance)
	if err != nil {
		return DoctorUnknown, "could not read the broker's address: " + err.Error()
	}
	res, err := probe(ctx, instance, cfg.Infrastructure.Nats)
	if err != nil {
		return DoctorUnknown, "could not probe the broker: " + err.Error()
	}
	const scope = " (the client listener was probed; the MQTT listener was not)"
	switch res {
	case brokerprobe.Refused:
		return DoctorPass, "the broker refused a client presenting no credential" + scope
	case brokerprobe.Open:
		return DoctorFail, "the broker admitted a client presenting no credential" + scope
	default:
		return DoctorUnknown, fmt.Sprintf("the probe answered %q, which does not show the broker refusing%s", res, scope)
	}
}
