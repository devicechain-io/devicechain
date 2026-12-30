// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	umconfig "github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	strict "sigs.k8s.io/json"
)

// ProviderInstallOptions adds deployment inputs to the existing bootstrap selectors.
type ProviderInstallOptions struct {
	ProviderOptions
	ConsoleCA, BuiltinCA, ExternalPins, ExternalCA string
	DryRun, ReplacePendingTrust                    bool
	// A dry run found a completed uninstall or restore to reattach.
	retained bool
}

// The receipt of a completed uninstall or restore means the next install
// reattaches the retained state, which takes no enrollment password. The
// live run authenticates the receipt. This read only shapes the preview.
func providerRetained(ctx context.Context, k kubernetes.Interface, ns string) bool {
	cm, err := k.CoreV1().ConfigMaps(ns).Get(ctx, lifecycleName, metav1.GetOptions{})
	if err != nil {
		return false
	}
	var s struct{ Operation struct{ Kind, Phase string } }
	if json.Unmarshal([]byte(cm.Data[lifecycleKey]), &s) != nil || s.Operation.Phase != completedPhase {
		return false
	}
	return s.Operation.Kind == "uninstall" || s.Operation.Kind == "restore"
}

// InstallProvider renders all phases before preparing the offline realm.
// A live run continues under the cluster lease through verified publication.
func InstallProvider(ctx context.Context, o ProviderInstallOptions, out io.Writer) error {
	return installProvider(ctx, o, out, connectProviderInstall)
}

func installProvider(ctx context.Context, o ProviderInstallOptions, out io.Writer, connect func(string) (providerInstallCluster, error)) error {
	return installProviderWithSteps(ctx, o, out, connect, liveProviderSteps())
}

func installProviderWithSteps(ctx context.Context, o ProviderInstallOptions, out io.Writer, connect func(string) (providerInstallCluster, error), steps providerInstallSteps) error {
	if out == nil {
		out = io.Discard
	}
	var problems []error
	namespaceOK := validProviderNamespace(o.Namespace)
	var cluster providerInstallCluster
	if strings.TrimSpace(o.Context) == "" {
		problems = append(problems, errors.New("management context: pass --kube-context explicitly"))
	} else {
		target, err := connect(o.Context)
		if err != nil {
			problems = append(problems, errors.New("management context: check the kubeconfig and credentials for --kube-context"))
		} else {
			cluster = target
		}
	}
	p, planErr := readProviderPlan(o.Plan)
	// Recovery requires the original plan, even when other inputs are unavailable.
	if !o.DryRun && !steps.offlineOnly && namespaceOK && cluster.typed != nil && planErr == nil {
		if err := o.recoverPublication(ctx, cluster, p); err != nil {
			return err
		}
	}
	if planErr != nil {
		problems = append(problems, errors.New("public plan: supply a readable provider JSON plan with --plan and use only the documented fields"))
	}
	if !namespaceOK {
		problems = append(problems, errors.New("namespace: pass a valid management namespace with --namespace"))
	}
	var console *url.URL
	var planProblems []error
	if planErr == nil {
		console, planProblems = p.installProblems(o.Namespace)
		problems = append(problems, planProblems...)
	}
	if o.DryRun && namespaceOK && cluster.typed != nil {
		o.retained = providerRetained(ctx, cluster.typed, o.Namespace)
	}
	problems = append(problems, o.inputProblems(p, planErr == nil, console)...)

	manifest, manifestErr := StampedReleaseManifest()
	images, imageProblems := providerInstallImages(manifest, manifestErr)
	problems = append(problems, imageProblems...)

	// A broken listener must not block withdrawal of an interrupted publication.
	// Live runs diagnose both listeners after checking Helm history.
	problems = append(problems, cluster.preflight(ctx, p, o.Namespace, namespaceOK, console, o.DryRun || steps.offlineOnly)...)
	summary := io.Discard
	if o.DryRun {
		summary = out
		if _, err := fmt.Fprintln(summary, "Preview. Provider install dry run. No changes were made."); err != nil {
			return errors.New("could not write the provider dry-run summary")
		}
	}
	if planErr == nil && len(planProblems) == 0 && namespaceOK {
		if err := p.writeDigests(summary); err != nil {
			return errors.New("could not write the provider dry-run summary")
		}
		if len(imageProblems) == 0 {
			err := renderProviderInstall(p, images, summary)
			if err != nil {
				problems = append(problems, err)
			}
		}
	}
	// Helm keeps its release record in a Secret, and a dry run reads none.
	if _, err := fmt.Fprintf(summary, "Not checked: whether Helm still holds the observer's release record. Confirm it with `helm status %s` in the observer namespace.\n", FleetManagerReleaseName); err != nil {
		return errors.New("could not write the provider dry-run summary")
	}
	if _, err := fmt.Fprintln(summary, "Still required before serving: verify database access and markers, bootstrap the realm and trust Secrets, stage issuer routing, enroll and finalize the first account, and verify readiness and Gateway acceptance before publication."); err != nil {
		return errors.New("could not write the provider dry-run summary")
	}
	if len(problems) != 0 {
		return fmt.Errorf("provider install preflight refused:\n%w", errors.Join(problems...))
	}
	if o.DryRun {
		return nil
	}
	if steps.offlineOnly {
		return o.prepareProvider(ctx, p, cluster, out, steps)
	}
	return deployProvider(ctx, o, p, cluster, images, out, steps)
}

func (o ProviderInstallOptions) inputProblems(p providerPlan, planRead bool, console *url.URL) []error {
	var problems []error
	if !fleetNamespaceRE.MatchString(o.Request) {
		problems = append(problems, errors.New("request: set --request to a unique lowercase operation ID and reuse it only on retry"))
	}
	if !providerEscrowTarget(o.Escrow) {
		problems = append(problems, errors.New("escrow: set --escrow to the original escrow file for a retry or a new file in an existing directory"))
	}
	type inputFile struct{ flag, path, purpose string }
	files := []inputFile{
		{"--passphrase-file", o.PassphraseFile, "the escrow passphrase"},
		{"--console-ca", o.ConsoleCA, "the independent console CA bundle"},
		{"--builtin-ca", o.BuiltinCA, "the built-in issuer CA bundle"},
	}
	switch {
	case o.retained && o.TemporaryFile != "":
		problems = append(problems, errors.New("--temporary-file: omit the enrollment password when reattaching a retained or restored provider"))
	case o.retained:
	case o.DryRun || o.TemporaryFile != "":
		files = append(files, inputFile{"--temporary-file", o.TemporaryFile, "the one-time enrollment password"})
	}
	if p.ExternalIssuer != "" || p.ExternalClient != "" || o.ExternalPins != "" || o.ExternalCA != "" {
		files = append(files, inputFile{"--external-pins", o.ExternalPins, "the external OIDC endpoint and callback pins"},
			inputFile{"--external-ca", o.ExternalCA, "the external issuer CA bundle"})
		if planRead && p.ExternalIssuer == "" && p.ExternalClient == "" {
			problems = append(problems, errors.New("external login: add ExternalIssuer and ExternalClient to the plan before supplying external trust files"))
		}
	}
	for _, file := range files {
		info, err := os.Stat(file.path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			problems = append(problems, fmt.Errorf("%s: supply a non-empty file containing %s", file.flag, file.purpose))
		} else if file.flag == "--external-pins" {
			problems = append(problems, externalPinProblems(file.path, console)...)
		}
	}
	return problems
}

type externalProviderPins struct{ DiscoveryURL, JWKSURL, AuthorizationURL, TokenURL, UserinfoURL, Callback string }

func externalPinProblems(path string, console *url.URL) []error {
	raw, err := os.ReadFile(path)
	return validateExternalPins(raw, err, console)
}

func validateExternalPins(raw []byte, err error, console *url.URL) []error {
	var pins externalProviderPins
	if err == nil {
		var issues []error
		if issues, err = strict.UnmarshalStrict(raw, &pins); len(issues) != 0 {
			err = issues[0]
		}
	}
	if err != nil {
		return []error{errors.New("external pins: supply a JSON object in --external-pins with only the documented fields")}
	}
	var problems []error
	// The plan's own check covers the issuer. Use a valid one, to report only pins.
	if err := (provider.IssuerPins{Issuer: providerExampleIssuer, DiscoveryURL: pins.DiscoveryURL, JWKSURL: pins.JWKSURL,
		AuthorizationURL: pins.AuthorizationURL, TokenURL: pins.TokenURL, UserinfoURL: pins.UserinfoURL}).ValidateURLs(); err != nil {
		problems = append(problems, fmt.Errorf("external pins: the console refuses --external-pins: %w", err))
	}
	if console != nil && pins.Callback != console.String()+"/auth/callback/external" {
		problems = append(problems, errors.New("external callback: set Callback in --external-pins to the exact console HTTPS origin followed by /auth/callback/external"))
	}
	return problems
}

func providerEscrowTarget(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Lstat(path)
	if err == nil {
		return info.Mode().IsRegular() && info.Size() != 0
	}
	if !os.IsNotExist(err) {
		return false
	}
	info, err = os.Stat(filepath.Dir(path))
	return err == nil && info.IsDir()
}

func validProviderNamespace(namespace string) bool {
	return ValidateFleetManagerTarget("management", namespace) == nil
}

const (
	builtinProviderCallback = "/auth/callback/builtin"
	providerExampleIssuer   = "https://login.example.org"
	providerExampleCallback = "https://fleet.example.org" + builtinProviderCallback
)

func (p providerPlan) installProblems(namespace string) (*url.URL, []error) {
	var problems []error
	if p.ClusterUID == "" {
		problems = append(problems, errors.New("cluster UID: set ClusterUID to the management cluster's kube-system namespace UID"))
	}
	if p.Namespace != namespace || !validProviderNamespace(p.Namespace) {
		problems = append(problems, errors.New("namespace: set plan Namespace to the selected --namespace"))
	}
	first, err := emailaddr.Canonical(p.First)
	if err != nil || first != p.First || !fleetNamespaceRE.MatchString(p.Project) {
		problems = append(problems, errors.New("realm: supply a canonical First email and a lowercase Project name"))
	}
	if umconfig.ValidateProviderLogin(providerExampleIssuer, p.Client, providerExampleCallback) != nil {
		problems = append(problems, errors.New("client: set Client to the valid public client ID to seed"))
	}
	issuer, issuerErr := url.Parse(p.Issuer)
	callback, callbackErr := url.Parse(p.Callback)
	var console *url.URL
	if callbackErr == nil && callback.User == nil &&
		umconfig.ValidateProviderLogin(providerExampleIssuer, "fleet", "https://"+callback.Host+builtinProviderCallback) == nil && callback.Scheme == "https" {
		console = &url.URL{Scheme: "https", Host: callback.Host}
	}
	if issuerErr != nil || issuer.Path != "" || umconfig.ValidateProviderLogin(p.Issuer, "fleet", providerExampleCallback) != nil ||
		console == nil || issuer.Hostname() == console.Hostname() {
		problems = append(problems, errors.New("HTTPS origins: use a dedicated HTTPS issuer origin and a different HTTPS console hostname, with no default port"))
	}
	if console != nil && !validTLSRouteHostname(console.Hostname()) {
		problems = append(problems, errors.New("console hostname: use a DNS name in Callback, because a Gateway TLSRoute refuses an IP address"))
	}
	if console == nil || p.Callback != console.String()+builtinProviderCallback {
		problems = append(problems, errors.New("callback: set Callback to the exact console HTTPS origin followed by /auth/callback/builtin"))
	}
	if !p.Identity.valid() {
		problems = append(problems, errors.New("identity database target: set Identity host, port and database name for the dedicated identity database"))
	}
	if !p.Fleet.valid() {
		problems = append(problems, errors.New("fleet database target: set Fleet host, port and database name for the dedicated fleet database"))
	}
	if p.Identity.Database != "" && p.Identity.Database == p.Fleet.Database {
		problems = append(problems, errors.New("database targets conflict: provide two distinctly named databases and independent owner and runtime roles"))
	}
	if (p.ExternalIssuer != "" || p.ExternalClient != "") &&
		(p.ExternalIssuer == p.Issuer || umconfig.ValidateProviderLogin(p.ExternalIssuer, p.ExternalClient, providerExampleCallback) != nil) {
		problems = append(problems, errors.New("external login: set a separate HTTPS ExternalIssuer and its public ExternalClient together"))
	}
	if !p.validManagedInventory() {
		problems = append(problems, errors.New("managed-key inventory: supply Managed with distinct managed HTTPS issuers and their signing-key thumbprints, or an explicit empty array"))
	}
	if len(problems) == 0 && p.validate(namespace) != nil {
		problems = append(problems, errors.New("public plan: correct the plan until dcctl fleet-manager provider plan validates it"))
	}
	return console, problems
}

// The login checks also allow an IPv4 address and names DNS refuses. The console is
// published on a TLSRoute, whose schema allows neither.
func validTLSRouteHostname(host string) bool {
	return net.ParseIP(host) == nil && len(validation.IsDNS1123Subdomain(host)) == 0
}

func (p providerPlan) validManagedInventory() bool {
	seen := map[string]bool{p.Issuer: true, p.ExternalIssuer: true}
	for _, entry := range p.Managed {
		if seen[entry.Issuer] || len(entry.Kids) == 0 ||
			umconfig.ValidateProviderLogin(entry.Issuer, "fleet", providerExampleCallback) != nil {
			return false
		}
		seen[entry.Issuer] = true
		for _, kid := range entry.Kids {
			fingerprint, err := base64.RawURLEncoding.Strict().DecodeString(kid)
			if err != nil || len(fingerprint) != sha256.Size || len(kid) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
				return false
			}
		}
	}
	return p.Managed != nil
}

type providerImages struct {
	reader                         bool
	session                        int
	operator, observer             fleetImage
	provider, identity, broker, ui string
}

func providerInstallImages(m releasemanifest.Manifest, manifestErr error) (providerImages, []error) {
	images := providerImages{reader: true, operator: fleetImage{Registry: m.Registry, Tag: m.Release}}
	var problems []error
	if manifestErr != nil {
		problems = append(problems, errors.New("stamped release: use a released dcctl carrying its matching release manifest"))
	}
	artifacts := releaseImageArtifacts(m)
	for _, wanted := range []struct {
		name   string
		digest *string
	}{
		{"operator", &images.operator.Digest},
		{"fleet-provider", &images.provider},
		{"user-management", &images.identity},
		{"dc-nats-server", &images.broker},
		{"frontend", &images.ui},
	} {
		a := artifacts[wanted.name]
		if a.Repository != wanted.name || !imageDigestRE.MatchString(a.Digest) {
			problems = append(problems, fmt.Errorf("image %s: use a released dcctl with the stamped digest for the chart's repository", wanted.name))
			continue
		}
		*wanted.digest = a.Digest
	}
	return images, problems
}

// Only validated public identifiers and fixed Secret references cross this boundary.
func providerInstallValues(p providerPlan, img providerImages, phase providerInstallPhase) map[string]interface{} {
	values := fleetValues(img.operator)
	if img.observer.Tag != "" {
		values["observerImage"] = fleetValues(img.observer)["image"]
	}
	if phase >= providerIdentityPhase {
		values["providerIdentity"] = map[string]interface{}{
			"enabled": true, "imageDigest": img.identity, "brokerImageDigest": img.broker,
			"issuer": p.Issuer, "login": map[string]interface{}{"clientId": p.Client, "callback": p.Callback},
			"databaseSecretName": "fleet-identity-db", "rootSecretName": "fleet-identity-root", "tlsSecretName": "fleet-identity-tls",
			"brokerSecretName": "fleet-identity-broker", "brokerTlsSecretName": "fleet-identity-broker-tls",
		}
	}
	if phase >= providerPrivatePhase {
		console := map[string]interface{}{
			"origin": strings.TrimSuffix(p.Callback, builtinProviderCallback), "clientId": p.Client,
			"frontendDigest": img.ui, "replicasReady": phase == providerPublishPhase,
		}
		if img.session > 0 {
			console["keySecretName"] = img.browser()
		}
		if p.ExternalIssuer != "" {
			console["external"] = map[string]interface{}{"issuer": p.ExternalIssuer, "clientId": p.ExternalClient}
		}
		provider := map[string]interface{}{
			"enabled": true, "imageDigest": img.provider, "issuer": p.Issuer, "console": console,
			"databaseSecretName": "fleet-db", "authSecretName": "fleet-auth", "tlsSecretName": "fleet-tls",
		}
		if img.reader {
			provider["reader"] = map[string]any{"databaseSecretName": "fleet-observer-db", "credentialsSecretName": readerSecret}
		}
		values["provider"] = provider
	}
	return values
}

type providerInstallPhase int

const (
	providerObserverPhase providerInstallPhase = iota
	providerIdentityPhase
	providerPrivatePhase
	providerPublishPhase
)

var providerInstallPhases = [...]string{
	providerObserverPhase: "observer",
	providerIdentityPhase: "private identity and broker",
	providerPrivatePhase:  "private provider console",
	providerPublishPhase:  "console publication",
}

func renderProviderInstall(p providerPlan, images providerImages, out io.Writer) error {
	ch, err := fleetChart(images.operator.Tag)
	if err != nil {
		return errors.New("chart: use a released dcctl with an intact embedded fleet chart")
	}
	var problems []error
	for index, name := range providerInstallPhases {
		_, err := renderProviderInstallPhase(ch, p, images, providerInstallPhase(index))
		if err != nil {
			problems = append(problems, fmt.Errorf("chart phase %s: check that the plan and stamped images match the embedded fleet chart", name))
			continue
		}
		if _, err := fmt.Fprintf(out, "  Rendered phase %s\n", name); err != nil {
			return errors.New("could not write the provider dry-run summary")
		}
	}
	return errors.Join(problems...)
}

func renderProviderInstallPhase(ch *chart.Chart, p providerPlan, images providerImages, phase providerInstallPhase) (map[string]string, error) {
	return renderProviderValues(ch, p, providerInstallValues(p, images, phase))
}
func renderProviderValues(ch *chart.Chart, p providerPlan, values map[string]any) (map[string]string, error) {
	data, err := chartutil.ToRenderValues(ch, values, chartutil.ReleaseOptions{
		Name: FleetManagerReleaseName, Namespace: p.Namespace, Revision: 1,
	}, chartutil.DefaultCapabilities)
	if err != nil {
		return nil, err
	}
	return engine.Render(ch, data)
}
