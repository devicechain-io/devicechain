// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

type RolloutFenceReport struct {
	Instance string `json:"instance"`
	// Activated is false until the first raise creates the fence in the instance database;
	// until then every floor is 0 and nothing is read from it.
	Activated bool               `json:"activated"`
	Areas     []RolloutFenceArea `json:"areas"`
}

type RolloutFenceArea struct {
	Area      string                     `json:"area"`
	Floor     int64                      `json:"floor"`
	NextLevel *int64                     `json:"nextLevel"`
	Pending   *rolloutfence.PendingRaise `json:"pending,omitempty"`
	Processes []RolloutFenceProcess      `json:"processes"`
	Blockers  []RolloutFenceBlocker      `json:"blockers"`
}

type RolloutFenceProcess struct {
	Pod              string     `json:"pod"`
	PodUID           string     `json:"podUid"`
	ReplicaSet       string     `json:"replicaSet"`
	Container        string     `json:"container"`
	Incarnation      string     `json:"incarnation"`
	State            string     `json:"state"`
	ImageDigest      string     `json:"imageDigest"`
	AdvertisedDigest string     `json:"advertisedDigest"`
	ProtocolLevel    *int64     `json:"protocolLevel"`
	LastHeartbeat    *time.Time `json:"lastHeartbeat"`
	DrainRecorded    bool       `json:"drainRecorded"`
}

type RolloutFenceBlocker struct {
	Pod         string              `json:"pod"`
	PodUID      string              `json:"podUid"`
	ReplicaSet  string              `json:"replicaSet"`
	Incarnation string              `json:"incarnation"`
	Reason      rolloutfence.Reason `json:"reason"`
	Message     string              `json:"message"`
}

type RolloutFenceRaiseResult struct {
	Instance string                `json:"instance"`
	Area     string                `json:"area"`
	Level    int64                 `json:"level"`
	Outcome  string                `json:"outcome"`
	Blockers []RolloutFenceBlocker `json:"blockers"`
}

var ErrInvalidRolloutFenceArgument = errors.New("invalid rollout fence argument")

type fenceLedger interface {
	Inspect(context.Context, []string, rolloutfence.Observe) (rolloutfence.Inspection, error)
	Raise(context.Context, map[string]int64, rolloutfence.Observe) error
}

func RolloutFenceStatus(ctx context.Context, instance, kubeContext string) (RolloutFenceReport, error) {
	var report RolloutFenceReport
	err := withRolloutFence(ctx, instance, kubeContext, false, false, func(inst *dcv1beta1.Instance, ledger *rolloutfence.Ledger, inventory *fenceInventory) error {
		areas, err := fenceEnabledAreas(inst)
		if err != nil {
			return err
		}
		activated, err := ledger.Activated(ctx)
		if err != nil {
			return fmt.Errorf("reading whether the rollout fence is activated: %w", err)
		}
		if !activated {
			report, err = dormantRolloutFence(ctx, instance, areas, inventory)
			return err
		}
		report, err = inspectRolloutFence(ctx, instance, areas, ledger, inventory)
		report.Activated = true
		return err
	})
	return report, err
}

func RaiseRolloutFence(ctx context.Context, instance, kubeContext, area string, level int64) (RolloutFenceRaiseResult, error) {
	if !functionalarea.Known(functionalarea.FunctionalArea(area)) || level <= 0 {
		return RolloutFenceRaiseResult{}, fmt.Errorf("%w: raise requires a known functional area and a positive level", ErrInvalidRolloutFenceArgument)
	}
	var result RolloutFenceRaiseResult
	err := withRolloutFence(ctx, instance, kubeContext, true, true, func(_ *dcv1beta1.Instance, ledger *rolloutfence.Ledger, inventory *fenceInventory) error {
		var err error
		result, err = raiseRolloutFence(ctx, instance, area, level, ledger, inventory)
		return err
	})
	return result, err
}

func AbortRolloutFence(ctx context.Context, instance, kubeContext string, epoch int64) error {
	if epoch <= 0 {
		return fmt.Errorf("%w: abort requires a positive epoch", ErrInvalidRolloutFenceArgument)
	}
	return withRolloutFence(ctx, instance, kubeContext, true, false, func(_ *dcv1beta1.Instance, ledger *rolloutfence.Ledger, inventory *fenceInventory) error {
		leaseCtx, cancel := context.WithTimeout(ctx, fenceLeaseCheckTimeout)
		defer cancel()
		if err := inventory.checkHeld(leaseCtx); err != nil {
			return err
		}
		return ledger.AbortRaise(ctx, epoch)
	})
}

func raiseRolloutFence(ctx context.Context, instance, area string, level int64, ledger fenceLedger, inventory *fenceInventory) (RolloutFenceRaiseResult, error) {
	result := RolloutFenceRaiseResult{Instance: instance, Area: area, Level: level, Blockers: []RolloutFenceBlocker{}}
	err := ledger.Raise(ctx, map[string]int64{area: level}, inventory.observe)
	var refused *rolloutfence.BlockedError
	switch {
	case err == nil:
		result.Outcome = "committed"
	case errors.As(err, &refused):
		result.Outcome = "blocked"
		pods := indexFencePods(inventory.pods)
		for _, blocker := range refused.Blockers {
			result.Blockers = append(result.Blockers, describeFenceBlocker(blocker, pods))
		}
	case errors.Is(err, rolloutfence.ErrWritersBusy):
		result.Outcome = "writers_busy"
	case errors.Is(err, rolloutfence.ErrGuardsNotAcknowledged):
		result.Outcome = "guards_not_acknowledged"
	case errors.Is(err, rolloutfence.ErrLowerFloor):
		result.Outcome = "lower_floor"
	default:
		result.Outcome = "failed"
	}
	return result, err
}

// withRolloutFence runs a fence command against the instance's control database as the fence
// operator. write takes the instance operation lease; activate (the raise) then creates the fence
// in the instance database first (activateRolloutFence), which install and upgrade never do.
func withRolloutFence(ctx context.Context, instance, kubeContext string, write, activate bool,
	run func(*dcv1beta1.Instance, *rolloutfence.Ledger, *fenceInventory) error,
) error {
	if err := ValidateInstanceName(instance); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRolloutFenceArgument, err)
	}
	binding, source := ResolveBinding(Options{Instance: instance, KubeContext: kubeContext})
	if err := refuseUnreadable(source, instance); err != nil {
		return err
	}
	if err := RefuseConflictingContext(source, binding, kubeContext, instance); err != nil {
		return err
	}
	dyn, _, typed, err := kubeClients(binding.KubeContext)
	if err != nil {
		return err
	}
	uid, err := ClusterUID(ctx, typed)
	if err != nil {
		return err
	}
	if err := RefuseInstanceOnAnotherCluster(instance, binding, uid); err != nil {
		return err
	}
	return runFenceSession(ctx, fenceSession{
		dyn: dyn, typed: typed, kubeContext: binding.KubeContext, namespace: operator.Namespace,
		openLedger: func(ctx context.Context, inst *dcv1beta1.Instance, claim *Claim, fn func(*rolloutfence.Ledger) error) error {
			rec, err := readInstallRecord(ctx, typed, uid)
			if err != nil {
				return err
			}
			if activate {
				if err := activateRolloutFence(ctx, typed, instance, binding.KubeContext, rec.Outputs.Rdb, claim); err != nil {
					return err
				}
			}
			return withFenceOperatorLogin(ctx, binding.KubeContext, dyn, typed, inst, rec.Outputs.Rdb, fn)
		},
	}, instance, write, run)
}

// LeaseNotReturnedError is a fence command's failure to give back the instance operation lease.
// It is joined to whatever else the command returned, and a caller that reshapes that error
// (the raise's blocked and busy outcomes) must carry it over (errors.As), or the stranded lease
// goes unreported.
type LeaseNotReturnedError struct{ Err error }

func (e *LeaseNotReturnedError) Error() string {
	return "giving back the instance operation lease: " + e.Err.Error()
}

func (e *LeaseNotReturnedError) Unwrap() error { return e.Err }

// fenceSession is what a fence command runs against once its cluster is resolved: the clients,
// the operator namespace the instance operation lease lives in, and how the instance's fence
// ledger is opened (the install record, the activation a raise performs, the operator login).
type fenceSession struct {
	dyn         dynamic.Interface
	typed       kubernetes.Interface
	kubeContext string
	namespace   func() (string, error)
	// openLedger is handed the lease the session took (nil when it took none), so the database
	// work it does under that lease asks it.
	openLedger func(context.Context, *dcv1beta1.Instance, *Claim, func(*rolloutfence.Ledger) error) error
}

// runFenceSession takes the instance operation lease when write is set, reads the instance
// declaration, and runs fn against the fence ledger.
//
// 🔴 A LEASE THAT CANNOT BE GIVEN BACK IS THE COMMAND'S FAILURE. The lease is released before the
// command reports anything, and a release the API server refused (rather than a lease another
// operator has since reclaimed, which is left alone) is joined into the error: a verdict printed
// over a stranded lease would send the next operator down the reclaim path without saying why.
func runFenceSession(ctx context.Context, s fenceSession, instance string, write bool,
	run func(*dcv1beta1.Instance, *rolloutfence.Ledger, *fenceInventory) error,
) (err error) {
	inventory := &fenceInventory{kube: s.typed}
	var held *Claim
	if write {
		ns, nerr := s.namespace()
		if nerr != nil {
			return nerr
		}
		claim, cerr := AcquireClaim(ctx, s.typed, ns, instance, s.kubeContext)
		if cerr != nil {
			return cerr
		}
		// The release joins into the NAMED result: nothing in this block may shadow err.
		defer func() {
			release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if rerr := claim.ReleaseChecked(release); rerr != nil {
				err = errors.Join(err, &LeaseNotReturnedError{Err: rerr})
			}
		}()
		// 🔴 STRICT, NOT THE STEP FENCE. Claim.CheckHeld falls back to the renewal loop's cached
		// answer when the Lease GET fails, which suits a pipeline step boundary. A fence session's
		// checks guard ledger WRITES (a raise's prepare and commit, an abort), and a reclaimed run
		// that carried on past a failed GET would commit or abort an epoch its successor owns. So
		// a check must be answered, and the lease must outlast the write that follows it.
		inventory.checkHeld = func(ctx context.Context) error { return claim.ConfirmHeldFor(ctx, fenceWriteWindow) }
		inventory.confirmHeld = claim.ConfirmHeld
		held = claim
	}
	inst, err := readInstanceCR(ctx, s.dyn, instance)
	if err != nil {
		return err
	}
	// readInstanceCR answers nil, nil for a declaration that is not there: nothing below may
	// dereference it.
	if inst == nil {
		return fmt.Errorf("instance %q has no declaration on this cluster (kube context %q)", instance, s.kubeContext)
	}
	if write && inst.DeletionTimestamp != nil {
		return fmt.Errorf("instance %q is being deleted", instance)
	}
	return s.openLedger(ctx, inst, held, func(ledger *rolloutfence.Ledger) error {
		return run(inst, ledger, inventory)
	})
}

func withFenceOperatorLogin(ctx context.Context, kubeContext string, dyn dynamic.Interface, typed kubernetes.Interface,
	inst *dcv1beta1.Instance, rdb ClusterRdb, run func(*rolloutfence.Ledger) error,
) error {
	instance := inst.Name
	namespace, name := InstanceNamespace(instance), areaDatabaseSecretName(instance, rolloutfence.OperatorLoginKey)
	secret, err := typed.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("rollout fence operator credentials are missing for %q; run dcctl upgrade to provision them", instance)
	}
	if err != nil {
		return fmt.Errorf("reading the rollout fence operator credentials: %w", err)
	}
	if reason := foreignReason(readOwnership(secret), instanceOwner(instance, string(inst.UID))); reason != "" {
		return &ErrForeignSecret{namespace, name, reason}
	}
	role, password := string(secret.Data[secretKeyUsername]), string(secret.Data[secretKeyPassword])
	if role != rolloutfence.LoginRoleName(instance, rolloutfence.OperatorLoginKey) || password == "" {
		return fmt.Errorf("Secret %s/%s lacks the instance's rollout fence operator login", namespace, name)
	}
	return withInstancePrimary(ctx, kubeContext, dyn, rdb, instance, role, password, func(db *sql.DB) error {
		ledger, err := rolloutfence.NewOperatorLedger(db, instance)
		if err != nil {
			return err
		}
		return run(ledger)
	})
}

func withInstancePrimary(ctx context.Context, kubeContext string, dyn dynamic.Interface, rdb ClusterRdb,
	instance, role, password string, run func(*sql.DB) error,
) error {
	cluster, err := dyn.Resource(clusterGVR).Namespace(rdb.Namespace).Get(ctx, rdb.ClusterName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading the instance database Cluster: %w", err)
	}
	primary, _, err := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
	if err != nil || primary == "" {
		return fmt.Errorf("the instance database Cluster %s/%s has no known primary", rdb.Namespace, rdb.ClusterName)
	}
	restCfg, err := RestConfig(kubeContext)
	if err != nil {
		return err
	}
	port, stop, err := forwardPortCtx(ctx, restCfg, rdb.Namespace, primary, 5432)
	if err != nil {
		return fmt.Errorf("opening a port-forward to the instance database: %w", err)
	}
	defer stop()
	conn, err := pgx.ParseConfig(localPostgresURL(role, password, port, instance))
	if err != nil {
		return errors.New("could not configure the instance database login")
	}
	db := stdlib.OpenDB(*conn)
	defer db.Close()
	db.SetMaxOpenConns(1)
	connect, cancel := context.WithTimeout(ctx, 15*time.Second)
	err = db.PingContext(connect)
	cancel()
	if err != nil {
		return fmt.Errorf("connecting to the instance database as %q: %w", role, err)
	}
	return run(db)
}

type fenceProcessKey struct{ area, uid, incarnation string }

func indexFencePods(pods []fencePod) map[fenceProcessKey]fencePod {
	out := make(map[fenceProcessKey]fencePod, len(pods))
	for _, pod := range pods {
		out[fenceProcessKey{pod.Area, pod.PodUID, pod.Incarnation}] = pod
	}
	return out
}

func describeFenceBlocker(b rolloutfence.Blocker, pods map[fenceProcessKey]fencePod) RolloutFenceBlocker {
	p := pods[fenceProcessKey{b.Area, b.PodUID, b.Incarnation}]
	return RolloutFenceBlocker{Pod: p.name, PodUID: b.PodUID, ReplicaSet: p.replicaSet, Incarnation: b.Incarnation, Reason: b.Reason, Message: b.Reason.Message()}
}

// dormantRolloutFence reports an instance whose fence routines are not installed yet: every floor
// is 0, and the Pods are listed without evidence, since nothing has been recorded.
func dormantRolloutFence(ctx context.Context, instance string, areas []string, inventory *fenceInventory) (RolloutFenceReport, error) {
	if _, err := inventory.observe(ctx, instance, areas, nil); err != nil {
		return RolloutFenceReport{}, err
	}
	report := RolloutFenceReport{Instance: instance, Areas: make([]RolloutFenceArea, 0, len(areas))}
	index := make(map[string]int, len(areas))
	for _, area := range slices.Sorted(slices.Values(areas)) {
		index[area] = len(report.Areas)
		report.Areas = append(report.Areas, RolloutFenceArea{
			Area: area, Processes: []RolloutFenceProcess{}, Blockers: []RolloutFenceBlocker{},
		})
	}
	for _, p := range inventory.pods {
		i, ok := index[p.Area]
		if !ok {
			continue
		}
		report.Areas[i].Processes = append(report.Areas[i].Processes, RolloutFenceProcess{
			Pod: p.name, PodUID: p.PodUID, ReplicaSet: p.replicaSet, Container: p.container, Incarnation: p.Incarnation,
			State: fenceState(p.State), ImageDigest: p.ImageDigest,
		})
	}
	for i := range report.Areas {
		slices.SortFunc(report.Areas[i].Processes, func(a, b RolloutFenceProcess) int {
			return cmp.Or(cmp.Compare(a.PodUID, b.PodUID), cmp.Compare(a.Incarnation, b.Incarnation))
		})
	}
	return report, nil
}

func inspectRolloutFence(ctx context.Context, instance string, areas []string, ledger fenceLedger, inventory *fenceInventory) (RolloutFenceReport, error) {
	inspection, err := ledger.Inspect(ctx, areas, inventory.observe)
	if err != nil {
		return RolloutFenceReport{}, err
	}
	report := RolloutFenceReport{Instance: instance, Areas: make([]RolloutFenceArea, 0, len(inspection.Floors))}
	index := make(map[string]int, len(inspection.Floors))
	for _, area := range slices.Sorted(maps.Keys(inspection.Floors)) {
		row := RolloutFenceArea{
			Area: area, Floor: inspection.Floors[area], Processes: []RolloutFenceProcess{}, Blockers: []RolloutFenceBlocker{},
		}
		if next, ok := inspection.NextLevels[area]; ok {
			row.NextLevel = &next
		}
		if pending, ok := inspection.Pending[area]; ok {
			row.Pending = &pending
		}
		index[area] = len(report.Areas)
		report.Areas = append(report.Areas, row)
	}
	pods := indexFencePods(inventory.pods)
	processes := make(map[fenceProcessKey]RolloutFenceProcess, len(pods)+len(inspection.Evidence))
	for k, p := range pods {
		processes[k] = RolloutFenceProcess{
			Pod: p.name, PodUID: p.PodUID, ReplicaSet: p.replicaSet, Container: p.container, Incarnation: p.Incarnation,
			State: fenceState(p.State), ImageDigest: p.ImageDigest,
		}
	}
	for _, evidence := range inspection.Evidence {
		k := fenceProcessKey{evidence.Area, evidence.PodUID, evidence.Incarnation}
		p, observed := processes[k]
		if !observed {
			p = RolloutFenceProcess{Pod: evidence.PodName, PodUID: evidence.PodUID, Incarnation: evidence.Incarnation, State: "unobserved"}
		}
		p.AdvertisedDigest, p.DrainRecorded = evidence.ImageDigest, evidence.Drained
		if evidence.Level > 0 {
			p.ProtocolLevel = &evidence.Level
		}
		if evidence.LastSeenMillis > 0 {
			instant := time.UnixMilli(evidence.LastSeenMillis).UTC()
			p.LastHeartbeat = &instant
		}
		processes[k] = p
	}
	for key, p := range processes {
		i := index[key.area]
		report.Areas[i].Processes = append(report.Areas[i].Processes, p)
	}
	for _, b := range inspection.Blockers {
		i := index[b.Area]
		report.Areas[i].Blockers = append(report.Areas[i].Blockers, describeFenceBlocker(b, pods))
	}
	for i := range report.Areas {
		slices.SortFunc(report.Areas[i].Processes, func(a, b RolloutFenceProcess) int {
			return cmp.Or(cmp.Compare(a.PodUID, b.PodUID), cmp.Compare(a.Incarnation, b.Incarnation))
		})
	}
	return report, nil
}

func fenceState(state rolloutfence.ProcessState) string {
	switch state {
	case rolloutfence.Running:
		return "running"
	case rolloutfence.Terminating:
		return "terminating"
	case rolloutfence.Departed, rolloutfence.ContainerExited:
		return "departed"
	case rolloutfence.UnknownController:
		return "unknown_controller"
	case rolloutfence.ActiveJob:
		return "job_active"
	default:
		return "not_running"
	}
}
