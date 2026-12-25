// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// Hash JSON-compatible inputs. Only aggregate pins may leave the process.
func providerHash(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// Pod UIDs identify port-forward targets within a snapshot. They are not
// part of the durable proof. Template hashes include every pinned image.
func (s privateInventory) digest() string {
	return providerHash([]any{s.identity.deployment, s.identity.service, s.identity.template,
		s.console.deployment, s.console.service, s.console.template, s.inputs})
}

// Keep resourceVersions throughout a single proof. Across runs compare
// immutable ConfigMaps by UID and Secrets by UID and contents. Only the
// aggregate hash (including high-entropy keys) goes into Helm or a template.
func (s privateInventory) publishedDigest() string {
	s.inputs = stableInputs(s.inputs)
	return providerPinVersion + s.digest()
}

func stableInputs(inputs map[string]string) map[string]string {
	inputs = maps.Clone(inputs)
	for key, value := range inputs {
		inputs[key] = value[:strings.LastIndexByte(value, '/')]
	}
	return inputs
}

const providerPinVersion = "v3/"
const providerInputs = "devicechain.io/provider-inputs"

func (s privateInventory) matchesPublication(want string) error {
	if want == s.publishedDigest() {
		return nil
	}
	return fmt.Errorf("published provider workload changed")
}

func providerSecretVersion(obj *v1.Secret) string {
	return string(obj.UID) + "/" + providerHash(obj.Data) + "/" + obj.ResourceVersion
}

var providerTLSSecrets = []string{"fleet-identity-tls", "fleet-identity-broker-tls", "fleet-tls"}

func unownedProviderSecret(obj *v1.Secret) bool {
	return obj.Immutable != nil && *obj.Immutable && obj.UID != "" && obj.ResourceVersion != "" &&
		obj.DeletionTimestamp == nil && len(obj.OwnerReferences) == 0
}

func (r *providerRollout) secretVersions(ctx context.Context) (map[string]string, error) {
	versions := map[string]string{}
	inputs := []string{"fleet-identity-db", providerRoot, "fleet-identity-broker", "fleet-db", "fleet-auth", r.img.browser(), "fleet-standing", consoleTrust}
	for _, name := range slices.Concat(inputs, providerTLSSecrets) {
		name = r.refs.name(name)
		obj, err := r.c.typed.CoreV1().Secrets(r.p.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || !unownedProviderSecret(obj) {
			return nil, refuse(err, ownershipError("Secret/"+name))
		}
		versions[name] = providerSecretVersion(obj)
	}
	return versions, nil
}

func (r *providerRollout) inputVersions(ctx context.Context) (map[string]string, error) {
	versions, err := r.secretVersions(ctx)
	if err != nil {
		return nil, err
	}
	if !maps.Equal(versions, r.versions) {
		return nil, contradicts(fmt.Errorf("provider Secret versions changed"))
	}
	cm, err := r.c.typed.CoreV1().ConfigMaps(r.p.Namespace).Get(ctx, brokerService, metav1.GetOptions{})
	want := r.phases[providerPrivatePhase].objects["ConfigMap/"+brokerService]
	data, _, _ := unstructured.NestedStringMap(want.Object, "data")
	if r.policyCA == "" {
		return nil, fmt.Errorf("immutable %s ConfigMap unverified", brokerService)
	}
	if err != nil || !r.owned(cm) || cm.Immutable == nil || !*cm.Immutable || !maps.Equal(cm.Data, data) || len(cm.BinaryData) != 0 {
		return nil, refuse(err, fmt.Errorf("immutable %s ConfigMap unverified", brokerService))
	}
	if r.brokerVersion != "" && r.brokerVersion != cm.ResourceVersion {
		return nil, fmt.Errorf("provider immutable inputs changed during verification (broker ConfigMap changed)")
	}
	r.brokerVersion = cm.ResourceVersion
	versions["broker-config"] = string(cm.UID) + "/" + cm.ResourceVersion
	versions["issuer-ca"] = r.policyCA
	return versions, nil
}

// Live stamps, like release ownership, are added only by the installer.
func (r *providerRollout) pinTemplate(obj *unstructured.Unstructured) {
	spec := obj.Object["spec"].(map[string]any)["template"].(map[string]any)
	meta := spec["metadata"].(map[string]any)
	meta["annotations"] = map[string]any{providerInputs: providerPinVersion + providerHash(stableInputs(r.versions))}
	c := spec["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	pin := providerHash([]any{r.p.Issuer, r.certs[0].leaf})
	if obj.GetName() == providerService {
		pin = providerHash([]any{r.p.Issuer, r.certs[1].leaf, r.trust})
	}
	c["env"] = append(c["env"].([]any), map[string]any{"name": "DC_PROVIDER_SERVING_PIN", "value": pin})
}

// Compare the full template against the chart, allowing only known API
// defaults. In particular a matching image or a copied hash label alone
// does not authorize different commands, probes, environment or volumes.
func (r *providerRollout) verifiedTemplate(dep *apps.Deployment) (*v1.PodTemplateSpec, error) {
	obj := r.phases[r.phase].objects["Deployment/"+dep.Name].DeepCopy()
	r.pinTemplate(obj)
	raw, _, _ := unstructured.NestedMap(obj.Object, "spec", "template")
	var want v1.PodTemplateSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &want); err != nil {
		return nil, errRevision
	}
	current := dep.Spec.Template.DeepCopy()
	normalizeTemplate(&want.Spec)
	normalizeTemplate(&current.Spec)
	if !equality.Semantic.DeepEqual(&want, current) {
		return nil, fmt.Errorf("%s pod template differs from verified chart", dep.Name)
	}
	return &dep.Spec.Template, nil
}

func normalizeTemplate(s *v1.PodSpec) {
	if s.RestartPolicy == v1.RestartPolicyAlways {
		s.RestartPolicy = ""
	}
	if s.DNSPolicy == v1.DNSClusterFirst {
		s.DNSPolicy = ""
	}
	if s.SchedulerName == v1.DefaultSchedulerName {
		s.SchedulerName = ""
	}
	if s.TerminationGracePeriodSeconds != nil && *s.TerminationGracePeriodSeconds == 30 {
		s.TerminationGracePeriodSeconds = nil
	}
	if s.DeprecatedServiceAccount == s.ServiceAccountName {
		s.DeprecatedServiceAccount = ""
	}
	for i := range s.Volumes {
		if secret := s.Volumes[i].Secret; secret != nil && secret.DefaultMode != nil && *secret.DefaultMode == 0644 {
			secret.DefaultMode = nil
		}
	}
	for _, containers := range [][]v1.Container{s.Containers, s.InitContainers} {
		for i := range containers {
			c := &containers[i]
			if c.TerminationMessagePath == v1.TerminationMessagePathDefault {
				c.TerminationMessagePath = ""
			}
			if c.TerminationMessagePolicy == v1.TerminationMessageReadFile {
				c.TerminationMessagePolicy = ""
			}
			for j, p := range c.Ports {
				if p.Protocol == v1.ProtocolTCP {
					c.Ports[j].Protocol = ""
				}
			}
			for _, p := range []*v1.Probe{c.StartupProbe, c.ReadinessProbe, c.LivenessProbe} {
				if p == nil {
					continue
				}
				if p.TimeoutSeconds == 1 {
					p.TimeoutSeconds = 0
				}
				if p.PeriodSeconds == 10 {
					p.PeriodSeconds = 0
				}
				if p.SuccessThreshold == 1 {
					p.SuccessThreshold = 0
				}
				if p.FailureThreshold == 3 {
					p.FailureThreshold = 0
				}
				if p.HTTPGet != nil && p.HTTPGet.Scheme == v1.URISchemeHTTP {
					p.HTTPGet.Scheme = ""
				}
			}
		}
	}
}

// Network plugins annotate running pods, and recent API servers copy the node's topology
// labels onto them. Neither changes what the pod runs, so both are allowed. Any other label
// is refused, because Services and NetworkPolicies select on it.
func matchesProviderMetadata(pod *v1.Pod, template *v1.PodTemplateSpec) bool {
	labels := maps.Clone(pod.Labels)
	maps.DeleteFunc(labels, func(key, _ string) bool {
		_, wanted := template.Labels[key]
		return !wanted && (key == apps.DefaultDeploymentUniqueLabelKey || strings.HasPrefix(key, "topology.kubernetes.io/"))
	})
	for key, want := range template.Annotations {
		if pod.Annotations[key] != want {
			return false
		}
	}
	return maps.Equal(labels, template.Labels)
}

func matchesProviderPod(spec, template v1.PodSpec) bool {
	// Scheduling and service-account admission populate these on Pods only.
	spec.NodeName = ""
	spec.Tolerations = nil
	spec.Priority = nil
	spec.PreemptionPolicy = nil
	if spec.ServiceAccountName == "default" && template.ServiceAccountName == "" {
		spec.ServiceAccountName = ""
	}
	if spec.DeprecatedServiceAccount == "default" && template.DeprecatedServiceAccount == "" {
		spec.DeprecatedServiceAccount = ""
	}
	if spec.EnableServiceLinks != nil && *spec.EnableServiceLinks && template.EnableServiceLinks == nil {
		spec.EnableServiceLinks = nil
	}
	return equality.Semantic.DeepEqual(spec, template)
}
