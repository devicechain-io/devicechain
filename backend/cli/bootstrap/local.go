// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/fatih/color"
	yaml "sigs.k8s.io/yaml/goyaml.v3"
)

// localPrefixes are name heuristics for contexts that point at a local cluster.
// We match these as prefix or substring against context names so we can
// auto-detect a target when the user doesn't pass --kube-context.
var localPrefixes = []string{"kind-", "minikube", "k3d-", "docker-desktop", "rancher-desktop"}

// localProvider targets a developer's local Kubernetes cluster.
type localProvider struct{}

func (localProvider) Name() string { return "local" }

// EnsureCluster resolves the kube-context to target on a local cluster. By default that
// is a kind cluster named opts.Cluster (DefaultClusterName when empty); `dcctl install`
// creates it when it is missing, and every other command refuses and names the install
// that would. An explicit --kube-context overrides this and is never auto-created.
func (localProvider) EnsureCluster(ctx context.Context, opts Options) (ClusterBinding, error) {
	c := out(ctx)
	names, _, err := KubeContexts()
	if err != nil {
		return ClusterBinding{}, fmt.Errorf("loading kube contexts: %w", err)
	}

	// Explicit context: verify it exists, then use it (never auto-create — a
	// missing explicit context is almost always a typo).
	//
	// 🔴 THIS IS THE ADOPTED CASE, and it is the one the old code could not represent.
	// The operator pointed dcctl at a cluster BY NAME; dcctl neither created it nor
	// named it. Both validation rigs arrive here.
	if opts.KubeContext != "" {
		if !containsString(names, opts.KubeContext) {
			return ClusterBinding{}, fmt.Errorf("kube-context %q not found; available contexts: %s",
				opts.KubeContext, strings.Join(names, ", "))
		}
		c.println(color.WhiteString("Using kube-context %s.", color.GreenString(opts.KubeContext)))
		return ClusterBinding{
			// Recovered only when the context follows kind's own convention. A context
			// named `prod-eu-west` says nothing about its cluster's name, and an empty
			// string is the honest answer — nothing downstream may declare gone what it
			// cannot name, and the listing prints the context instead.
			Cluster:     clusterNameFromKindContext(opts.KubeContext),
			KubeContext: opts.KubeContext,
			Managed:     false,
		}, nil
	}

	// Default: a kind cluster named for the CLUSTER, never after an instance — one
	// cluster holds any number of them. Managed either way — see the note on
	// ClusterBinding.Managed for why REUSING one still counts as ours.
	clusterName := opts.Cluster
	if clusterName == "" {
		clusterName = DefaultClusterName
	}
	kubeContext := kindContext(clusterName)
	binding := ClusterBinding{Cluster: clusterName, KubeContext: kubeContext, Managed: true}
	if containsString(names, kubeContext) {
		c.println(color.WhiteString("Using kind cluster %s.", color.GreenString(kubeContext)))
		if opts.ExposeLAN {
			// kind fixes a node's port bindings when it creates it; nothing can widen them now.
			c.println(color.YellowString("--expose-lan applies only to a cluster this install creates; kind cluster "+
				"%q already exists and keeps the bindings it was created with.", clusterName))
		}
		return binding, nil
	}

	// 🔴 ONLY AN INSTALL CREATES A CLUSTER. A bootstrap aimed at a cluster that is not
	// there is aimed at the wrong name, and creating one would build an instance on a
	// cluster nobody installed — which it would then refuse anyway, minutes later.
	if !opts.CreateCluster {
		return ClusterBinding{}, fmt.Errorf("there is no kind cluster %q (context %s). Prepare one "+
			"first:\n\n    %s\n", clusterName, kubeContext, InstallCommand("local", binding))
	}
	if opts.DryRun {
		c.println(color.YellowString("[dry-run] would create kind cluster %q (context %s)", clusterName, kubeContext))
		return binding, nil
	}
	if !opts.AssumeYes && !runFrom(ctx).confirmCreateCluster(ctx, clusterName) {
		return ClusterBinding{}, fmt.Errorf(
			"no kind cluster %q, and it was not created (the prompt was declined, or there is no "+
				"terminal to answer it); re-run with --yes to create it, or pass --kube-context to "+
				"install into an existing cluster", clusterName)
	}
	runFrom(ctx).mayChange()
	if err := createKindCluster(ctx, clusterName, opts.ExposeLAN); err != nil {
		return ClusterBinding{}, err
	}
	return binding, nil
}

// kindContext is kind's context naming convention, in one place so the prefix is not
// spelled into half a dozen callers.
func kindContext(cluster string) string { return kindContextPrefix + cluster }

// clusterNameFromKindContext recovers a kind cluster name from its context, or "" when
// the context is not one of kind's. The empty return is load-bearing: it is what stops a
// destroy naming a cluster it only assumed the name of.
func clusterNameFromKindContext(kubeContext string) string {
	if !strings.HasPrefix(kubeContext, kindContextPrefix) {
		return ""
	}
	return strings.TrimPrefix(kubeContext, kindContextPrefix)
}

const kindContextPrefix = "kind-"

// runKindCommand lets tests inspect the child's descriptors without creating a cluster.
var runKindCommand = (*exec.Cmd).Run

// createKindCluster creates a kind cluster from the embedded topology (the same
// config in deploy/local/kind-cluster.yaml). kind streams its own progress.
func createKindCluster(ctx context.Context, name string, exposeLAN bool) error {
	c := out(ctx)
	if _, err := exec.LookPath("kind"); err != nil {
		return fmt.Errorf("kind not found on PATH; install it (https://kind.sigs.k8s.io) and re-run")
	}
	rendered, err := kindClusterConfig(exposeLAN)
	if err != nil {
		return err
	}
	if mirror := os.Getenv(kindDockerHubMirrorEnv); mirror != "" {
		if rendered, err = withDockerHubMirror(rendered, mirror); err != nil {
			return err
		}
		c.println(color.WhiteString("Docker Hub pulls inside the cluster go through %s first (%s).", mirror, kindDockerHubMirrorEnv))
	}

	cfg, err := os.CreateTemp("", "dcctl-kind-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(cfg.Name())
	if _, err := cfg.Write(rendered); err != nil {
		return err
	}
	if err := cfg.Close(); err != nil {
		return err
	}

	if exposeLAN {
		c.println(color.YellowString("Creating kind cluster %q with its ports published on EVERY host interface "+
			"(--expose-lan): anything on this machine's networks can reach the console and the MQTT broker.", name))
	} else {
		c.println(color.WhiteString("Creating kind cluster %q:", name))
	}
	cmd := exec.CommandContext(ctx, "kind", "create", "cluster",
		"--name", name, "--config", cfg.Name(), "--wait", "90s")
	var flush func()
	cmd.Stdout, cmd.Stderr, flush = c.commandStreams()
	err = runKindCommand(cmd)
	flush()
	if err != nil {
		return fmt.Errorf("creating kind cluster %q: %w", name, err)
	}
	return nil
}

// kindDockerHubMirrorEnv names a registry host (for example mirror.gcr.io) that the kind
// node's containerd tries before Docker Hub for docker.io images. It is OFF by default and
// exists for CI: Docker Hub rate-limits shared runner IPs, and the host Docker daemon's own
// mirror does not reach containerd inside a kind node. A user's cluster is unchanged unless
// they set it. Docker Hub stays the fallback endpoint.
const kindDockerHubMirrorEnv = "DCCTL_KIND_DOCKERIO_MIRROR"

// withDockerHubMirror appends a containerd docker.io mirror patch to a rendered kind config.
// host must be a bare DNS name (optionally :port), since it is written into TOML.
func withDockerHubMirror(rendered []byte, host string) ([]byte, error) {
	for _, r := range host {
		ok := r == '.' || r == '-' || r == ':' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return nil, fmt.Errorf("%s=%q is not a bare registry host (letters, digits, '.', '-', ':')", kindDockerHubMirrorEnv, host)
		}
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(rendered, &doc); err != nil {
		return nil, fmt.Errorf("the kind config is not valid YAML: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the kind config is not a YAML mapping")
	}
	root := doc.Content[0]
	patch := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.LiteralStyle, Value: "" +
		"[plugins.\"io.containerd.grpc.v1.cri\".registry.mirrors.\"docker.io\"]\n" +
		"  endpoint = [\"https://" + host + "\", \"https://registry-1.docker.io\"]"}
	patches := lookupKey(root, "containerdConfigPatches")
	switch {
	case patches == nil:
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "containerdConfigPatches"},
			&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{patch}})
	case patches.Kind == yaml.SequenceNode:
		patches.Content = append(patches.Content, patch)
	default:
		return nil, fmt.Errorf("the kind config's containerdConfigPatches is not a list")
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// kindLoopbackListen is the listen address every host port mapping in the embedded kind
// config carries (as it reads in the file, for messages), and kindLANListen the one --expose-lan
// puts in its place.
const (
	kindListenKey      = "listenAddress"
	kindLoopbackListen = `listenAddress: "127.0.0.1"`
	kindLANListen      = `listenAddress: "0.0.0.0"`
)

// kindClusterConfig is the embedded topology as kind is given it: the cluster name left
// to --name, and the host ports published on loopback, or on every interface when
// exposeLAN.
//
// 🔴 IT REFUSES A CONFIG WHOSE MAPPINGS IT CANNOT ALL ACCOUNT FOR. kind publishes a
// mapping with no listenAddress on every interface, so a mapping added to the file
// without one would quietly put that port on the LAN of every default install. Each
// extraPortMappings entry of every node must carry listenAddress 127.0.0.1.
func kindClusterConfig(exposeLAN bool) ([]byte, error) {
	return kindClusterConfigFrom(assets.KindClusterConfig(), exposeLAN)
}

// kindClusterConfigFrom is kindClusterConfig over a given raw config rather than the
// embedded one, so the refusal can be shown a config the checked-in file never is.
//
// The config is PARSED, not scanned: a commented-out listenAddress or hostPort is not part
// of what kind will read, so it can neither satisfy nor inflate the check. Comments and key
// order survive the round trip (the YAML node tree is edited in place), so the output differs
// from the input only by the dropped `name:` and the re-emitted layout.
func kindClusterConfigFrom(raw []byte, exposeLAN bool) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("the kind config is not valid YAML: %w", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("the kind config must be a single YAML document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the kind config is not a YAML mapping")
	}
	root := doc.Content[0]

	// The cluster name is --name's alone.
	dropKey(root, "name")

	if err := checkKindAPIServerAddress(root); err != nil {
		return nil, err
	}

	var mappings []*yaml.Node
	if nodes := lookupKey(root, "nodes"); nodes != nil {
		if nodes.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("the kind config's nodes is not a list")
		}
		for _, n := range nodes.Content {
			if n.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("the kind config has a node that is not a mapping")
			}
			epm := lookupKey(n, "extraPortMappings")
			if epm == nil {
				continue
			}
			if epm.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("the kind config's extraPortMappings is not a list")
			}
			mappings = append(mappings, epm.Content...)
		}
	}

	loopback := 0
	for _, m := range mappings {
		if kindMappingListen(m) == "127.0.0.1" {
			loopback++
		}
	}
	if loopback != len(mappings) {
		return nil, fmt.Errorf("the embedded kind config publishes %d host ports but %d of them carry %s; "+
			"every mapping must, or it is published on every interface", len(mappings), loopback, kindLoopbackListen)
	}
	if exposeLAN {
		for _, m := range mappings {
			setKey(m, kindListenKey, "0.0.0.0")
		}
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// checkKindAPIServerAddress refuses a networking.apiServerAddress that is not loopback. kind
// publishes the API server on loopback unless told otherwise, and --expose-lan is about the
// host ports, not the control plane.
func checkKindAPIServerAddress(root *yaml.Node) error {
	networking := lookupKey(root, "networking")
	if networking == nil {
		return nil
	}
	if networking.Kind != yaml.MappingNode {
		return fmt.Errorf("the kind config's networking is not a mapping")
	}
	addr := lookupKey(networking, "apiServerAddress")
	if addr == nil {
		return nil
	}
	if addr.Kind != yaml.ScalarNode {
		return fmt.Errorf("the kind config's networking.apiServerAddress is not a plain value")
	}
	if addr.Value == "" {
		return nil // kind's default, loopback
	}
	if ip := net.ParseIP(addr.Value); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("the kind config sets networking.apiServerAddress to %q; the cluster API must stay on loopback", addr.Value)
	}
	return nil
}

// kindMappingListen is the listenAddress a port mapping carries, "" when it has none, has it
// more than once, or has it as anything but a plain string; every one of those is "not
// provably loopback".
func kindMappingListen(m *yaml.Node) string {
	if m.Kind != yaml.MappingNode {
		return ""
	}
	// a YAML merge key could supply listenAddress from elsewhere; refuse rather than resolve it
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "<<" {
			return ""
		}
	}
	var found *yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == kindListenKey {
			if found != nil {
				return ""
			}
			found = m.Content[i+1]
		}
	}
	if found == nil || found.Kind != yaml.ScalarNode || found.Tag != "!!str" {
		return ""
	}
	return found.Value
}

// lookupKey is the value node under key in a mapping node, nil when absent.
func lookupKey(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// dropKey removes key from a mapping node.
func dropKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// setKey sets an existing string key of a mapping node to value, double-quoted.
func setKey(m *yaml.Node, key, value string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle}
			return
		}
	}
}

// Confirm asks the user a yes/no question on stdin, defaulting to no. Exported for the
// cmd layer's bulk teardown, which asks once for a whole run rather than per instance.
func Confirm(prompt string) bool { return confirm(prompt) }

// confirm asks the user a yes/no question on stdin, defaulting to no.
func confirm(prompt string) bool {
	fmt.Print(color.WhiteString("%s [y/N]: ", prompt))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false
	}
	switch strings.TrimSpace(strings.ToLower(line)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}

// looksLocal reports whether a context name matches a local-cluster heuristic.
func looksLocal(name string) bool {
	for _, p := range localPrefixes {
		if strings.HasPrefix(name, p) || strings.Contains(name, p) {
			return true
		}
	}
	return false
}

// containsString reports whether s is in the slice.
func containsString(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}

// Register the local provider at package load time.
func init() {
	register(localProvider{})
}

// ClusterExists reports whether the kind cluster the binding names is present.
//
// 🔴 A FAILURE TO ASK IS NOT AN ANSWER OF "NO", AND CONFLATING THEM REBUILDS THE ORIGINAL
// DEFECT EXACTLY. An earlier version of this function returned (false, nil) on any
// non-zero exit from kind, on the stated belief that kind exits non-zero when there are
// no clusters. That belief is FALSE — kind v0.32 logs "No kind clusters found." and exits
// 0 — so the only thing the swallow actually caught was kind failing to reach Docker: an
// unset socket, a DOCKER_HOST pointing at a remote builder, a `docker context use`. Every
// live cluster then reads as absent, and `dcctl destroy` deletes the instance's tfstate
// and prints "destroyed" over a cluster that is still running. That is the sentence this
// whole record exists to stop printing, reintroduced one level down.
//
// So a broken query is an ERROR. An empty list is exit 0 with no output, and is "no".
func (localProvider) ClusterExists(ctx context.Context, binding ClusterBinding) (bool, error) {
	if binding.Cluster == "" {
		// 🔴 THIS ANSWER IS WEAKER THAN THE ONE ABOVE, AND ONLY THE LISTING MAY USE IT.
		// An adopted context that follows no convention dcctl can read leaves us with no
		// cluster name to ask about, so the best available signal is whether kubeconfig
		// still carries the context — and a kubeconfig entry's absence is NOT a cluster's
		// absence. Someone pointing at a different KUBECONFIG would look like a deleted
		// cluster. Destroy therefore refuses to conclude "gone" from an unnamed
		// binding at all; this branch exists so `instances list` has something to print.
		names, _, err := KubeContexts()
		if err != nil {
			return false, fmt.Errorf("loading kube contexts: %w", err)
		}
		return containsString(names, binding.KubeContext), nil
	}
	if _, err := exec.LookPath("kind"); err != nil {
		return false, fmt.Errorf("kind not found on PATH; install it (https://kind.sigs.k8s.io) and re-run")
	}
	out, err := exec.CommandContext(ctx, "kind", "get", "clusters").Output()
	if err != nil {
		detail := ""
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			detail = ": " + strings.TrimSpace(string(ee.Stderr))
		}
		return false, fmt.Errorf(
			"could not ask kind which clusters exist%s (is Docker running, and is DOCKER_HOST/docker context pointing at it?): %w",
			detail, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == binding.Cluster {
			return true, nil
		}
	}
	return false, nil
}

// KindContext is the kube context of the kind cluster named cluster, the one a run with no
// --kube-context targets ("" meaning the default cluster name, as EnsureCluster reads it).
func KindContext(cluster string) string {
	if cluster == "" {
		cluster = DefaultClusterName
	}
	return kindContext(cluster)
}
