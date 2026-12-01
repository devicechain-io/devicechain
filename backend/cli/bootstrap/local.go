// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/fatih/color"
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

// kindLoopbackListen is the listen address every host port mapping in the embedded kind
// config carries, and kindLANListen the one --expose-lan puts in its place.
const (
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
// mapping must carry exactly the loopback line this swaps.
func kindClusterConfig(exposeLAN bool) ([]byte, error) {
	return kindClusterConfigFrom(assets.KindClusterConfig(), exposeLAN)
}

// kindClusterConfigFrom is kindClusterConfig over a given raw config rather than the
// embedded one, so the refusal can be shown a config the checked-in file never is.
func kindClusterConfigFrom(raw []byte, exposeLAN bool) ([]byte, error) {
	cfg := string(stripClusterName(raw))
	mappings := strings.Count(cfg, "hostPort:")
	if n := strings.Count(cfg, kindLoopbackListen); n != mappings {
		return nil, fmt.Errorf("the embedded kind config publishes %d host ports but %d of them carry %s; "+
			"every mapping must, or it is published on every interface", mappings, n, kindLoopbackListen)
	}
	if exposeLAN {
		cfg = strings.ReplaceAll(cfg, kindLoopbackListen, kindLANListen)
	}
	return []byte(cfg), nil
}

// stripClusterName drops the top-level `name:` field from the kind config so the
// --name flag is the single source of the cluster name.
func stripClusterName(cfg []byte) []byte {
	lines := strings.Split(string(cfg), "\n")
	kept := lines[:0]
	for _, ln := range lines {
		if strings.HasPrefix(ln, "name:") {
			continue
		}
		kept = append(kept, ln)
	}
	return []byte(strings.Join(kept, "\n"))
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
