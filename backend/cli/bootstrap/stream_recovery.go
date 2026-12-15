// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dcctl/backup"
	"golang.org/x/crypto/bcrypt"
	"helm.sh/helm/v3/pkg/releaseutil"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/yaml"
)

const (
	recoveryHoldAnnotation = "core.devicechain.io/stream-recovery-hold"
	recoveryRecordName     = "dc-stream-recovery"
	StreamRecoveryUser     = "dc-stream-restore-g1"
	StreamRecoveryInbox    = "_INBOX_STREAM_RESTORE"
)

func checkRecoveryDeclaration(inst *dcv1beta1.Instance, hold bool) error {
	if inst == nil {
		return nil
	}
	if _, held := inst.Annotations[recoveryHoldAnnotation]; held {
		if !hold {
			return fmt.Errorf("instance %q is held for stream recovery", inst.Name)
		}
		return nil
	}
	if hold {
		return fmt.Errorf("stream recovery requires a fresh target: instance %q already has a declaration", inst.Name)
	}
	return nil
}

func writeHeldInstanceDeclaration(ctx context.Context, st *State, spec dcv1beta1.InstanceSpec, fresh bool) error {
	w, err := newWriters(ctx, st.Claim)
	if err != nil {
		return err
	}
	dyn, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return err
	}
	ns := InstanceNamespace(st.Instance)
	if fresh {
		_, err := typed.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
		if err == nil {
			return fmt.Errorf("stream recovery requires a fresh target: namespace %q already exists", ns)
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
	} else {
		_, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, recoveryRecordName, metav1.GetOptions{})
		if err == nil {
			return fmt.Errorf("instance %q is already held and ready for stream restore", st.Instance)
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
	}
	return writeInstanceDecl(ctx, dyn, st.Instance, spec, st.DcctlVersion, dcv1beta1.PhaseBootstrapping, markLive, w)
}

func prepareRecoveryLogin(ctx context.Context, st *State) error {
	if st.Values["natsCalloutIssuerPublic"] == "" || st.Values[areaLoginsEnabledValue] != "true" || sharedLoginRetainedFor(st) {
		return fmt.Errorf("stream recovery requires the broker's per-area authentication")
	}
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return err
	}
	pw, err := readRecoveryLogin(ctx, typed, st.Instance, st.InstanceUID)
	if apierrors.IsNotFound(err) {
		pw, err = randomSecret(32)
	}
	if err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	st.recoveryPassword, st.recoveryHash = pw, string(hash)
	return nil
}

func writeRecoveryLogin(ctx context.Context, typed kubernetes.Interface, st *State) error {
	w, err := newWriters(ctx, st.Claim)
	if err != nil {
		return err
	}
	return writeOwnedSecret(ctx, typed, instanceOwner(st.Instance, st.InstanceUID), ownedSecret{
		Name: recoveryRecordName, Namespace: InstanceNamespace(st.Instance),
		Type: corev1.SecretTypeOpaque,
		Data: map[string]string{natsLoginPasswordKey: st.recoveryPassword},
	}, time.Now, w)
}

// Recovery shares the Secret reconciliation code with ordinary bootstrap.
// Its ownership checks and reads must finish before we confirm each write.
type recoverySecrets struct {
	typedcorev1.SecretInterface
	w *Writers
}

func secretAPI(typed kubernetes.Interface, ns string, hold []*Writers) typedcorev1.SecretInterface {
	api := typed.CoreV1().Secrets(ns)
	if len(hold) == 0 {
		return api
	}
	return recoverySecrets{api, hold[0]}
}

func (s recoverySecrets) Create(ctx context.Context, obj *corev1.Secret, opts metav1.CreateOptions) (*corev1.Secret, error) {
	var created *corev1.Secret
	err := s.w.Attempt(ctx, "creating recovery Secret "+obj.Name, 0, func(ctx context.Context) error {
		var err error
		created, err = s.SecretInterface.Create(ctx, obj, opts)
		return err
	})
	return created, err
}

func (s recoverySecrets) Update(ctx context.Context, obj *corev1.Secret, opts metav1.UpdateOptions) (*corev1.Secret, error) {
	var updated *corev1.Secret
	err := s.w.Attempt(ctx, "updating recovery Secret "+obj.Name, 0, func(ctx context.Context) error {
		var err error
		updated, err = s.SecretInterface.Update(ctx, obj, opts)
		return err
	})
	return updated, err
}

func readRecoveryLogin(ctx context.Context, typed kubernetes.Interface, instance, uid string) (string, error) {
	secret, err := typed.CoreV1().Secrets(InstanceNamespace(instance)).Get(ctx, recoveryRecordName, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if err := foreignReason(readOwnership(secret), instanceOwner(instance, uid)); err != "" {
		return "", fmt.Errorf("stream recovery login: %s", err)
	}
	pw := string(secret.Data[natsLoginPasswordKey])
	if pw == "" {
		return "", fmt.Errorf("stream recovery login password is missing")
	}
	return pw, nil
}

func prepareHeldInstanceConfig(ctx context.Context, st *State) error {
	if st.DryRun {
		out(ctx).wouldDo("prepare credentials and keep the instance workloads held")
		return nil
	}
	w, err := newWriters(ctx, st.Claim)
	if err != nil {
		return err
	}
	ch, err := loadEmbeddedChart()
	if err != nil {
		return err
	}
	vals, doc, err := releaseValues(ctx, ch, st, nil)
	if err != nil {
		return err
	}
	if err := validateRenderedInstanceConfig(ctx, ch, vals, doc); err != nil {
		return err
	}
	secrets, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		return err
	}
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return err
	}
	manifest, err := renderChartClientSide(ctx, ch, vals)
	if err != nil {
		return err
	}
	if err := stageRecoveryBlobClaims(ctx, w, typed, st, manifest); err != nil {
		return err
	}
	if err := writeInstanceConfigSecrets(ctx, typed, st, secrets, w); err != nil {
		return err
	}
	ns := InstanceNamespace(st.Instance)
	generation, err := recoveryBrokerGeneration(ctx, typed, ns)
	if err != nil {
		return err
	}
	err = createRecoveryRecord(ctx, w, typed, ns, st.InstanceUID, generation)
	if err == nil {
		out(ctx).println("Instance infrastructure is ready and workloads are held for stream recovery.")
	}
	return err
}

func createRecoveryRecord(ctx context.Context, w *Writers, typed kubernetes.Interface, ns, uid, generation string) error {
	record := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: recoveryRecordName, Namespace: ns},
		Data:       map[string]string{"instance": uid, "generation": generation},
	}
	return w.Attempt(ctx, "creating the stream recovery record", 0, func(ctx context.Context) error {
		_, err := typed.CoreV1().ConfigMaps(ns).Create(ctx, record, metav1.CreateOptions{})
		return err
	})
}

// Stage the chart's storage so the existing object apply can run during the hold.
// Helm can adopt the claim when workloads are eventually released.
func stageRecoveryBlobClaims(ctx context.Context, w *Writers, typed kubernetes.Interface, st *State, manifest string) error {
	ns := InstanceNamespace(st.Instance)
	claims := typed.CoreV1().PersistentVolumeClaims(ns)
	for _, doc := range releaseutil.SplitManifests(manifest) {
		var kind metav1.TypeMeta
		if err := yaml.Unmarshal([]byte(doc), &kind); err != nil {
			return err
		}
		if kind.Kind != "PersistentVolumeClaim" {
			continue
		}
		var pvc corev1.PersistentVolumeClaim
		if err := yaml.Unmarshal([]byte(doc), &pvc); err != nil {
			return err
		}
		if pvc.Namespace != ns || pvc.Name == "" {
			return fmt.Errorf("invalid object-store claim for held instance %q", st.Instance)
		}
		identity := map[string]string{
			"meta.helm.sh/release-name":                 helmReleaseNameFor(st.Instance),
			"meta.helm.sh/release-namespace":            helmReleaseNamespace,
			"core.devicechain.io/recovery-instance-uid": st.InstanceUID,
		}
		if pvc.Annotations == nil {
			pvc.Annotations = map[string]string{}
		}
		if pvc.Labels == nil {
			pvc.Labels = map[string]string{}
		}
		maps.Copy(pvc.Annotations, identity)
		pvc.Labels["app.kubernetes.io/managed-by"] = "Helm"
		err := w.Attempt(ctx, "creating recovery volume claim "+pvc.Name, 0, func(ctx context.Context) error {
			_, err := claims.Create(ctx, &pvc, metav1.CreateOptions{})
			return err
		})
		if apierrors.IsAlreadyExists(err) {
			existing, err := claims.Get(ctx, pvc.Name, metav1.GetOptions{})
			if err != nil {
				return err
			}
			for key, value := range identity {
				if existing.Annotations[key] != value {
					return fmt.Errorf("object-store claim %q belongs to a different recovery target", pvc.Name)
				}
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

// A pod restart preserves the generation. Replacing the StatefulSet or one of
// its bound stores requires a new target, even when the same DNS names recur.
func recoveryBrokerGeneration(ctx context.Context, typed kubernetes.Interface, ns string) (string, error) {
	sts, err := typed.AppsV1().StatefulSets(ns).Get(ctx, natsStatefulSetName, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if sts.UID == "" || sts.Spec.Replicas == nil || *sts.Spec.Replicas == 0 ||
		sts.Status.ReadyReplicas != *sts.Spec.Replicas || len(sts.Spec.VolumeClaimTemplates) == 0 {
		return "", fmt.Errorf("held broker and its persistent volumes must be ready")
	}
	sum := sha256.New()
	fmt.Fprintln(sum, sts.UID)
	for i := range *sts.Spec.Replicas {
		for _, tmpl := range sts.Spec.VolumeClaimTemplates {
			name := fmt.Sprintf("%s-%s-%d", tmpl.Name, sts.Name, i)
			pvc, err := typed.CoreV1().PersistentVolumeClaims(ns).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return "", err
			}
			if pvc.UID == "" || pvc.Status.Phase != corev1.ClaimBound || pvc.Spec.VolumeName == "" {
				return "", fmt.Errorf("held broker volume %q is not bound", name)
			}
			fmt.Fprintln(sum, pvc.UID, pvc.Spec.VolumeName)
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// HeldStreamTarget connects stream restore to the instance's own broker and
// persistent receipt. Save is supplied only while the mutation claim is held.
type HeldStreamTarget struct {
	Nats       config.NatsConfiguration
	Areas      []string
	Password   string
	Generation string
	Journal    backup.StreamJournal
	Save       func(backup.StreamJournal) error
}

func WithHeldStreamTarget(ctx context.Context, kubeContext, instance string, apply bool, run func(HeldStreamTarget) error) error {
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return err
	}
	var claim *Claim
	if apply {
		claim, _, err = ClaimCluster(ctx, kubeContext, instance)
		if err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			claim.Release(cleanup)
		}()
	}
	inst, err := readInstanceCR(ctx, dyn, instance)
	if err != nil {
		return err
	}
	if inst == nil || inst.UID == "" || inst.DeletionTimestamp != nil || inst.Annotations[recoveryHoldAnnotation] != "held" ||
		inst.Annotations[dcv1beta1.AnnotationPhase] == dcv1beta1.PhaseDestroying {
		return fmt.Errorf("instance %q has no active stream recovery hold", instance)
	}
	ns := InstanceNamespace(instance)
	maps := typed.CoreV1().ConfigMaps(ns)
	record, err := maps.Get(ctx, recoveryRecordName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read held stream recovery record: %w", err)
	}
	generation, err := recoveryBrokerGeneration(ctx, typed, ns)
	if err != nil {
		return err
	}
	if record.Data["instance"] != string(inst.UID) || record.Data["generation"] != generation {
		return fmt.Errorf("stream recovery record belongs to a different broker generation")
	}
	var target HeldStreamTarget
	target.Generation = generation
	if raw := record.Data["journal"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &target.Journal); err != nil {
			return fmt.Errorf("read stream recovery journal: %w", err)
		}
	}
	cfg, err := DeployedInstanceConfig(ctx, kubeContext, instance)
	if err != nil {
		return err
	}
	if cfg == nil {
		return fmt.Errorf("held instance configuration is missing")
	}
	cfg.ApplyDefaults()
	target.Nats = cfg.Infrastructure.Nats
	target.Password, err = readRecoveryLogin(ctx, typed, instance, string(inst.UID))
	if err != nil {
		return err
	}
	areas, err := ResolveEnabledAreas(inst.Spec.Profile, inst.Spec.ExtraFunctionalAreas)
	if err != nil {
		return err
	}
	if len(areas) == 0 {
		base, err := functionalarea.ResolveAndValidate(inst.Spec.Profile, nil)
		if err != nil {
			return err
		}
		for _, area := range base {
			areas = append(areas, string(area))
		}
	}
	target.Areas = areas
	if claim != nil {
		w, err := newWriters(ctx, claim)
		if err != nil {
			return err
		}
		target.Save = recoveryJournalSaver(ctx, w, typed, record, generation)
	}
	return run(target)
}

func recoveryJournalSaver(ctx context.Context, w *Writers, typed kubernetes.Interface, record *corev1.ConfigMap, generation string) func(backup.StreamJournal) error {
	ns := record.Namespace
	maps := typed.CoreV1().ConfigMaps(ns)
	return func(journal backup.StreamJournal) error {
		live, err := recoveryBrokerGeneration(ctx, typed, ns)
		if err != nil {
			return err
		}
		if live != generation {
			return fmt.Errorf("held broker generation changed during stream restore")
		}
		raw, err := json.Marshal(journal)
		if err != nil {
			return err
		}
		next := record.DeepCopy()
		next.Data["journal"] = string(raw)
		return w.Attempt(ctx, "updating the stream recovery journal", 0, func(ctx context.Context) error {
			updated, err := maps.Update(ctx, next, metav1.UpdateOptions{})
			if err == nil {
				record = updated
			}
			return err
		})
	}
}

// ResumeStreamRecovery evaluates the held receipt under the apply claim.
func ResumeStreamRecovery(ctx context.Context, kubeContext, instance string) error {
	return WithHeldStreamTarget(ctx, kubeContext, instance, true, func(target HeldStreamTarget) error {
		return checkRecoveryResume(target.Journal, target.Generation, func(cut backup.CheckpointCut) error {
			points, err := ReadStreamRecoveryPoints(ctx, kubeContext, instance)
			if err != nil {
				return err
			}
			if err := cut.CheckRecovered(points); err != nil {
				return err
			}
			db, err := openCheckpointDatabases(ctx, kubeContext, instance)
			if err != nil {
				return err
			}
			return db.verifyPurgeEvidence(ctx, cut)
		})
	})
}

func checkRecoveryResume(journal backup.StreamJournal, generation string, verify func(backup.CheckpointCut) error) error {
	if !journal.Complete || journal.Set == "" || journal.Generation != generation || len(journal.Streams) == 0 {
		return fmt.Errorf("stream recovery receipt is incomplete")
	}
	for _, incarnation := range journal.Streams {
		if incarnation == "" {
			return fmt.Errorf("stream recovery receipt is incomplete")
		}
	}
	if journal.Checkpoint == nil || journal.Checkpoint.ID == "" || journal.Checkpoint.At.IsZero() || journal.Checkpoint.SetDigest == "" {
		return fmt.Errorf("stream evidence missing: receipt has no usable checkpoint")
	}
	if verify == nil {
		return fmt.Errorf("off-cluster purge evidence missing")
	}
	if err := verify(*journal.Checkpoint); err != nil {
		return err
	}
	return fmt.Errorf("recovery remains held pending the slice-4 release proof")
}
