// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

// kubectl port-forward in the published docs, resolved against the chart.
//
// A `kubectl -n <ns> port-forward <kind>/<name> [local:]remote ...` in a shell block names
// an object and a port that a reader's cluster has to have. When the namespace is an
// INSTANCE's namespace — decided by dcctl's own contract (bootstrap.InstanceNamespace and
// bootstrap.ValidateInstanceName), not by reading Helm output — the object is one the
// instance chart renders, so the chart is rendered offline (the same docsRenderChart the
// Helm install check uses, with a throwaway root key and the `full` profile, so an object
// any profile deploys is found) and the target is looked up in it:
//
//   - a Service must exist, and every remote port must be one of its ports, by number
//     (spec.ports[].port) or by name (spec.ports[].name) — what kubectl itself resolves
//     against — and over TCP, the only protocol port-forward carries;
//   - a Deployment must exist; a NAMED remote port must be a container port name, and a
//     numeric one is checked only when a container declares it. kubectl forwards an
//     undeclared numeric pod port without asking (the profiling listener on 6060 is one),
//     so an undeclared number is reported as not checked rather than as wrong.
//
// 🔴 NOT CHECKED IS NEVER COUNTED AS CHECKED. Every invocation lands in exactly one of
// three places: a finding (something that resolved and is wrong), checked (the object and
// every remote port resolved and are right), or not checked, with the reason. A namespace
// that is not an instance's (monitoring, dc-system), no namespace at all, a placeholder or
// variable in a position that matters, a pod target, an unsupported kind or flag, and an
// object a different installer renders into the instance namespace are all "not checked".
// A `dci-<instance>` namespace is the one placeholder that still resolves: it says "an
// instance's namespace", which is all the check needs.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/bootstrap"
	"helm.sh/helm/v3/pkg/releaseutil"
	"sigs.k8s.io/yaml"
)

// minPortForwardsPerTree is the per-tree floor of port-forward invocations seen (checked
// plus not checked). Each tree held five when this check landed; it trips only on an
// extractor that has stopped seeing them, never on a reworded page.
const minPortForwardsPerTree = 3

// docsPortForwardFixtureInstance stands in for the id of a `dci-<instance>` namespace.
const docsPortForwardFixtureInstance = "docs-fixture"

// docsPortForwardRootKey is a throwaway: the chart refuses to render without a root key.
const docsPortForwardRootKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// docsPortForwardExternal are objects a reader finds in an instance namespace that the
// instance chart does not render, keyed "Kind/name", with the repository file that renders
// them and the literal that file must contain — asserted by a test, so an entry whose
// source stops naming it fails instead of exempting a stale name.
var docsPortForwardExternal = map[string]struct{ file, literal string }{
	"Service/dc-timescaledb-single": {"deploy/opentofu/instance/main.tf", `alias_service_name = "dc-timescaledb-single"`},
}

// docsPortForwardKinds maps the resource spellings kubectl accepts for the two supported
// kinds. pod/po/pods are deliberately absent: a pod name is generated.
var docsPortForwardKinds = map[string]string{
	"svc": "Service", "service": "Service", "services": "Service",
	"deploy": "Deployment", "deployment": "Deployment", "deployments": "Deployment",
	"deployment.apps": "Deployment", "deployments.apps": "Deployment",
}

var docsPortForwardInstancePlaceholder = regexp.MustCompile(`^` + regexp.QuoteMeta(dcv1beta1.InstanceNamespacePrefix) + `<[^<>]+>$`)

// docsPortForward reports a kubectl invocation whose verb is port-forward. Flags may
// come before the verb (`kubectl -n ns port-forward`).
func docsPortForward(words []string) bool {
	if len(words) < 2 || !isKubectl(words[0]) {
		return false
	}
	for _, w := range words[1:] {
		if w == "port-forward" {
			return true
		}
	}
	return false
}

func isKubectl(word string) bool {
	base := path.Base(strings.ReplaceAll(word, `\`, "/"))
	return base == "kubectl" || base == "kubectl.exe"
}

func docsDynamic(w string) bool {
	return isPlaceholder(w) || strings.ContainsAny(w, "$`*?") || strings.Contains(w, substPlaceholder)
}

func (s *docsScan) scanPortForward(words []string, where string) {
	invocation := strings.Join(words, " ")
	notChecked := func(reason string) {
		s.pfSkipped = append(s.pfSkipped, where+": "+invocation+" ("+reason+")")
	}
	finding := func(msg string) {
		s.findings = append(s.findings, docsFinding{where, invocation, msg})
	}

	namespace, namespaceSet := "", false
	var positional []string
	verbSeen := false
	for i := 1; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") || w == "-" {
			if !verbSeen {
				if w != "port-forward" {
					notChecked("unsupported word before port-forward: " + w)
					return
				}
				verbSeen = true
				continue
			}
			positional = append(positional, w)
			continue
		}
		flag, value, inline := strings.Cut(w, "=")
		if !inline && strings.HasPrefix(flag, "-n") && len(flag) > 2 && !strings.HasPrefix(flag, "--") {
			flag, value, inline = "-n", flag[2:], true
		}
		switch flag {
		case "-n", "--namespace", "--address", "--pod-running-timeout":
		default:
			notChecked("unsupported flag: " + flag)
			return
		}
		if !inline {
			if i+1 == len(words) {
				notChecked("missing flag value: " + flag)
				return
			}
			i++
			value = words[i]
		}
		if flag == "-n" || flag == "--namespace" {
			namespace, namespaceSet = value, true
		}
	}
	if len(positional) == 0 {
		finding("kubectl port-forward needs TYPE/NAME and at least one port")
		return
	}
	target, ports := positional[0], positional[1:]

	// The namespace decides whether the instance chart is the authority at all.
	instance := ""
	switch {
	case !namespaceSet:
		notChecked("no namespace: the target depends on the current context")
		return
	case docsPortForwardInstancePlaceholder.MatchString(namespace):
		instance = docsPortForwardFixtureInstance
	case docsDynamic(namespace):
		notChecked("dynamic namespace")
		return
	case !strings.HasPrefix(namespace, dcv1beta1.InstanceNamespacePrefix):
		notChecked("namespace " + namespace + " is not an instance namespace; the instance chart renders nothing there")
		return
	default:
		instance = strings.TrimPrefix(namespace, dcv1beta1.InstanceNamespacePrefix)
		if err := bootstrap.ValidateInstanceName(instance); err != nil {
			finding(fmt.Sprintf("namespace %s is no instance namespace dcctl creates: %v", namespace, err))
			return
		}
		if bootstrap.InstanceNamespace(instance) != namespace {
			finding(fmt.Sprintf("namespace %s is not dcctl's namespace for instance %q (%s)", namespace, instance, bootstrap.InstanceNamespace(instance)))
			return
		}
	}

	kindWord, name, ok := strings.Cut(target, "/")
	if !ok {
		notChecked("pod target: pod names are generated")
		return
	}
	kind, supported := docsPortForwardKinds[strings.ToLower(kindWord)]
	if !supported {
		notChecked("unsupported resource kind: " + kindWord)
		return
	}
	if docsDynamic(name) || name == "" {
		notChecked("placeholder or dynamic object name")
		return
	}
	if len(ports) == 0 {
		finding("kubectl port-forward needs at least one port")
		return
	}
	var remotes []string
	for _, p := range ports {
		local, remote, hasLocal := strings.Cut(p, ":")
		if !hasLocal {
			remote = p
		}
		if docsDynamic(remote) {
			notChecked("placeholder or dynamic remote port: " + p)
			return
		}
		if hasLocal && local != "" && !docsDynamic(local) && !docsValidPort(local) {
			finding(fmt.Sprintf("local port %q is not a port number", local))
			return
		}
		if remote == "" {
			finding(fmt.Sprintf("port %q names no remote port", p))
			return
		}
		remotes = append(remotes, remote)
	}

	key := kind + "/" + name
	if ext, ok := docsPortForwardExternal[key]; ok {
		notChecked(fmt.Sprintf("%s is rendered by %s, not by the instance chart", key, ext.file))
		return
	}
	objs, err := docsInstanceObjects(s.helmRepo, instance)
	if err != nil {
		finding("rendering the instance chart: " + err.Error())
		return
	}
	obj, ok := objs[key]
	if !ok {
		finding(fmt.Sprintf("the instance chart renders no %s %q in %s (looked across every area of the full profile); it renders %s",
			kind, name, namespace, objs.names(kind)))
		return
	}
	var unchecked []string
	for _, remote := range remotes {
		switch kind {
		case "Service":
			sp, ok := obj.findPort(remote)
			if !ok {
				finding(fmt.Sprintf("Service %s has no port %q; it serves %s", name, remote, obj.describePorts()))
				return
			}
			if !strings.EqualFold(sp.protocol, "TCP") {
				finding(fmt.Sprintf("Service %s port %s is %s; kubectl port-forward carries TCP only", name, remote, sp.protocol))
				return
			}
		case "Deployment":
			if _, ok := obj.findPort(remote); ok {
				continue
			}
			if _, err := strconv.Atoi(remote); err != nil {
				finding(fmt.Sprintf("Deployment %s declares no container port named %q; it declares %s", name, remote, obj.describePorts()))
				return
			}
			if !docsValidPort(remote) {
				finding(fmt.Sprintf("remote port %q is not a port number", remote))
				return
			}
			unchecked = append(unchecked, remote)
		}
	}
	if len(unchecked) > 0 {
		notChecked(fmt.Sprintf("Deployment %s exists, but port %s is not a declared container port and kubectl forwards an undeclared pod port without checking it",
			name, strings.Join(unchecked, ", ")))
		return
	}
	s.pfChecked++
}

func docsValidPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == p
}

type docsPort struct {
	name     string
	number   int
	protocol string
}

type docsRenderedObject struct {
	ports []docsPort // Service ports, or a Deployment's container ports
}

func (o docsRenderedObject) findPort(p string) (docsPort, bool) {
	for _, port := range o.ports {
		if port.name == p || strconv.Itoa(port.number) == p {
			return port, true
		}
	}
	return docsPort{}, false
}

func (o docsRenderedObject) describePorts() string {
	var out []string
	for _, p := range o.ports {
		out = append(out, fmt.Sprintf("%s=%d/%s", p.name, p.number, p.protocol))
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}

type docsRenderedObjects map[string]docsRenderedObject

func (m docsRenderedObjects) names(kind string) string {
	var out []string
	for k := range m {
		if n, ok := strings.CutPrefix(k, kind+"/"); ok {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return "none of that kind"
	}
	return strings.Join(out, ", ")
}

var (
	docsInstanceRenderMu sync.Mutex
	docsInstanceRenders  = map[string]docsRenderedObjects{}
)

// docsInstanceObjects renders the chart for one instance id and indexes the Services and
// Deployments it puts in that instance's namespace. Memoized: every tree asks for the
// same one or two ids.
func docsInstanceObjects(repo, instance string) (docsRenderedObjects, error) {
	key := repo + "\x00" + instance
	docsInstanceRenderMu.Lock()
	defer docsInstanceRenderMu.Unlock()
	if objs, ok := docsInstanceRenders[key]; ok {
		return objs, nil
	}
	namespace := bootstrap.InstanceNamespace(instance)
	values := map[string]interface{}{
		"profile": "full",
		// `full` ships mcp, which derives its resource URL from the ingress host.
		"ingress": map[string]interface{}{"enabled": true, "host": "docs.example"},
		"instance": map[string]interface{}{
			"id": instance,
			// ...and an area with its own database login, which needs a Secret named.
			"areaDatabaseSecrets": map[string]interface{}{"automation": "dci-" + instance + "-rdb-automation"},
			"config": map[string]interface{}{"infrastructure": map[string]interface{}{
				"secrets": map[string]interface{}{"rootKey": docsPortForwardRootKey},
				// `full` ships area-bound areas, which the chart refuses without broker logins.
				"nats": map[string]interface{}{"auth": map[string]interface{}{"areaLogins": true}},
			}},
		},
	}
	rendered, err := docsRenderChart(repo, "dc-"+instance, namespace, values)
	if err != nil {
		return nil, err
	}
	objs := docsRenderedObjects{}
	templates := make([]string, 0, len(rendered))
	for t := range rendered {
		templates = append(templates, t)
	}
	sort.Strings(templates)
	for _, t := range templates {
		if filepath.Ext(t) != ".yaml" && filepath.Ext(t) != ".yml" {
			continue
		}
		for _, doc := range releaseutil.SplitManifests(rendered[t]) {
			var obj struct {
				Kind     string `json:"kind"`
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Spec struct {
					Ports []struct {
						Name     string `json:"name"`
						Port     int    `json:"port"`
						Protocol string `json:"protocol"`
					} `json:"ports"`
					Template struct {
						Spec struct {
							Containers []struct {
								Ports []struct {
									Name          string `json:"name"`
									ContainerPort int    `json:"containerPort"`
									Protocol      string `json:"protocol"`
								} `json:"ports"`
							} `json:"containers"`
						} `json:"spec"`
					} `json:"template"`
				} `json:"spec"`
			}
			if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
				return nil, fmt.Errorf("%s: %w", t, err)
			}
			if obj.Metadata.Namespace != namespace {
				continue
			}
			var ro docsRenderedObject
			switch obj.Kind {
			case "Service":
				for _, p := range obj.Spec.Ports {
					ro.ports = append(ro.ports, docsPort{p.Name, p.Port, docsProtocol(p.Protocol)})
				}
			case "Deployment":
				for _, c := range obj.Spec.Template.Spec.Containers {
					for _, p := range c.Ports {
						ro.ports = append(ro.ports, docsPort{p.Name, p.ContainerPort, docsProtocol(p.Protocol)})
					}
				}
			default:
				continue
			}
			objs[obj.Kind+"/"+obj.Metadata.Name] = ro
		}
	}
	docsInstanceRenders[key] = objs
	return objs, nil
}

// docsProtocol applies Kubernetes' default: a port with no protocol is TCP.
func docsProtocol(p string) string {
	if p == "" {
		return "TCP"
	}
	return p
}

// TestDocsPortForwardTargets resolves Service and Deployment targets, named and numeric
// ports and placeholders against the real chart. Each case lands in exactly one of
// checked, not checked or finding.
func TestDocsPortForwardTargets(t *testing.T) {
	const ns = "kubectl -n dci-devicechain port-forward "
	for _, c := range []struct {
		name, command string
		checked       int
		want          string // a substring of the finding or of the not-checked reason
		finding       bool
	}{
		// Checked: the object and every remote port resolve.
		{"service numeric", ns + "svc/event-sources 8081:8081", 1, "", false},
		{"service named", ns + "svc/event-sources 9000:http-ingest", 1, "", false},
		{"service bare and colon ports", ns + "service/event-sources 8081 :graphql", 1, "", false},
		{"namespace after the verb", "kubectl port-forward --namespace=dci-devicechain services/event-sources 8081:8081 &", 1, "", false},
		{"attached -n", "kubectl -ndci-devicechain port-forward svc/event-sources 8081", 1, "", false},
		{"address flag", ns + "--address 0.0.0.0 svc/event-sources 8081:8081", 1, "", false},
		{"instance placeholder namespace", "kubectl -n dci-<instance> port-forward svc/event-sources 8081:8081", 1, "", false},
		{"deployment named", ns + "deploy/device-management 8083:ops", 1, "", false},
		{"deployment declared numeric", ns + "deployment.apps/device-management 9090:8080", 1, "", false},

		// Findings: something resolved and is wrong.
		{"wrong service", ns + "svc/event-source 8081:8081", 0, `renders no Service "event-source"`, true},
		{"wrong deployment", ns + "deploy/device-managment 8083:ops", 0, `renders no Deployment "device-managment"`, true},
		{"wrong service port", ns + "svc/event-sources 8082:8082", 0, `has no port "8082"`, true},
		{"wrong named service port", ns + "svc/event-sources 9000:http", 0, `has no port "http"`, true},
		{"second port wrong", ns + "svc/event-sources 8081:8081 9:9", 0, `has no port "9"`, true},
		{"wrong named container port", ns + "deploy/device-management 1:metrics", 0, `no container port named "metrics"`, true},
		{"udp service port", ns + "svc/lwm2m-ingest 5684", 0, "TCP only", true},
		{"invalid instance namespace", "kubectl -n dci-Bad_Name port-forward svc/event-sources 8081", 0, "no instance namespace dcctl creates", true},
		{"no port", ns + "svc/event-sources", 0, "at least one port", true},
		{"bad local port", ns + "svc/event-sources abc:8081", 0, "not a port number", true},

		// Not checked, with the reason.
		{"undeclared deployment port", "kubectl -n dci-<instance> port-forward deploy/device-management 6060:6060", 0, "6060 is not a declared container port", false},
		{"no namespace", "kubectl port-forward svc/event-sources 8081:8081", 0, "no namespace", false},
		{"cluster namespace", "kubectl -n monitoring port-forward svc/kube-prometheus-stack-grafana 3000:80", 0, "monitoring is not an instance namespace", false},
		{"infrastructure namespace", "kubectl -n dc-system port-forward svc/dc-object-store 9000:9000", 0, "dc-system is not an instance namespace", false},
		{"variable namespace", "kubectl -n $NS port-forward svc/event-sources 8081", 0, "dynamic namespace", false},
		{"partial namespace", "kubectl -n dci-$ID port-forward svc/event-sources 8081", 0, "dynamic namespace", false},
		{"pod", ns + "pod/event-sources-abc 8081", 0, "unsupported resource kind: pod", false},
		{"bare pod name", ns + "event-sources-abc 8081", 0, "pod target", false},
		{"statefulset", ns + "sts/dc-nats 4222", 0, "unsupported resource kind: sts", false},
		{"placeholder name", ns + "svc/<service> 8081", 0, "placeholder or dynamic object name", false},
		{"placeholder port", ns + "svc/event-sources 8081:<port>", 0, "dynamic remote port", false},
		{"unsupported flag", "kubectl --context prod -n dci-devicechain port-forward svc/event-sources 8081", 0, "unsupported flag: --context", false},
		{"other installer's object", "kubectl port-forward -n dci-<instance-id> svc/dc-timescaledb-single 5432:5432", 0, "rendered by deploy/opentofu/instance/main.tf", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := scanOne(t, "```bash\n"+c.command+"\n```\n")
			got := findingTexts(s) + strings.Join(s.pfSkipped, "\n")
			wantSkipped, wantFindings := 0, 0
			if c.finding {
				wantFindings = 1
			} else if c.checked == 0 {
				wantSkipped = 1
			}
			if s.pfChecked != c.checked || len(s.pfSkipped) != wantSkipped || len(s.findings) != wantFindings {
				t.Fatalf("checked/not checked/findings = %d/%d/%d, want %d/%d/%d: %s", s.pfChecked, len(s.pfSkipped), len(s.findings), c.checked, wantSkipped, wantFindings, got)
			}
			if c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("want %q, got %s", c.want, got)
			}
			if got != "" && !strings.Contains(got, "page.md:2") {
				t.Errorf("result lost its location: %s", got)
			}
			if s.uncovered["kubectl"] != 0 {
				t.Errorf("a port-forward was also counted as an uncovered kubectl command")
			}
		})
	}
}

// TestDocsPortForwardExternalObjects holds each exemption to its source: the named file
// must still render the object, and the instance chart must not, or the exemption is
// hiding a check the chart could make.
func TestDocsPortForwardExternalObjects(t *testing.T) {
	objs, err := docsInstanceObjects(repoRoot, docsPortForwardFixtureInstance)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := objs["Service/event-sources"]; !ok {
		t.Fatalf("the instance chart index has no Service/event-sources; it is broken: %v", objs.names("Service"))
	}
	for key, ext := range docsPortForwardExternal {
		b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(ext.file)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), ext.literal) {
			t.Errorf("%s: %s no longer contains %q", key, ext.file, ext.literal)
		}
		if _, ok := objs[key]; ok {
			t.Errorf("%s is rendered by the instance chart; drop the exemption so it is checked", key)
		}
	}
}

// TestDocsPortForwardPublishedPages pins what the gate concludes about each locale's
// port-forwards, so a forward that silently moves from checked to not checked fails.
func TestDocsPortForwardPublishedPages(t *testing.T) {
	for _, tree := range []string{
		"docs/docs",
		"docs/i18n/es/docusaurus-plugin-content-docs/current",
		"docs/i18n/zh-CN/docusaurus-plugin-content-docs/current",
	} {
		for _, c := range []struct {
			page    string
			checked int
			reasons []string
		}{
			{"quickstart/first-device.md", 1, nil},
			{"deployment/observability.md", 0, []string{"monitoring is not an instance namespace", "6060 is not a declared container port"}},
			{"guides/sql-and-bi-access.md", 0, []string{"rendered by deploy/opentofu/instance/main.tf"}},
			{"deployment/bootstrap.md", 0, []string{"dc-system is not an instance namespace"}},
		} {
			page := tree + "/" + c.page
			b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(page)))
			if err != nil {
				t.Fatal(err)
			}
			s := newDocsScan()
			scanDocsText(rootCmd, page, string(b), func(string) bool { return true }, s)
			var pf []string
			for _, f := range s.findings {
				if strings.Contains(f.text, "port-forward") {
					pf = append(pf, f.where+": "+f.msg)
				}
			}
			if len(pf) != 0 || s.pfChecked != c.checked || len(s.pfSkipped) != len(c.reasons) {
				t.Errorf("%s: checked %d (want %d), not checked %v (want %d), findings %v", page, s.pfChecked, c.checked, s.pfSkipped, len(c.reasons), pf)
				continue
			}
			for i, r := range c.reasons {
				if !strings.Contains(s.pfSkipped[i], r) || !strings.Contains(s.pfSkipped[i], page+":") {
					t.Errorf("%s: not-checked entry %d = %q, want it located and to say %q", page, i, s.pfSkipped[i], r)
				}
			}
		}
	}
}
