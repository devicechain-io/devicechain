// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package functionalarea

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// The release image-ref contract, extended past the services.
//
// TestCatalogMatchesPublishedServiceImages (release_contract_test.go) pins the service half:
// backend/services/* == the functional-area catalog. That test says outright that the operator
// and the console "are excluded from both sides by construction" -- which is exactly the gap:
// dcctl pulls `<registry>/operator:<tag>` and the chart pulls `<registry>/frontend:<tag>`, and
// nothing tied either name to what release.yml publishes, or to the list the signature
// verifier checks (hack/verify-release-signatures.sh).
//
// This file closes that. The sets compared are:
//
//	PUBLISHED   release.yml, parsed: the `guard` job's image modules (services via
//	            hack/list-services.sh's rule, plus every module it echoes by hand), the
//	            backend/k8s -> "operator" rename, the console's tag line, all chart OCI paths.
//	EXPECTED    what the deploy side pulls: the catalog's areas, dcctl's operator.ImageName,
//	            the chart's default console image, the edge agent RUNBOOK's image, the
//	            charts' own names.
//	VERIFIED    the RELEASE_IMAGES array in hack/verify-release-signatures.sh. For charts both
//	            sides are RUN, not read: the inventory the guard step writes to GITHUB_OUTPUT,
//	            and the references the verifier prints after checking them.
//
// A rename on one side only fails here, at PR time, instead of as an ImagePullBackOff or a
// signature that was never checked on a tag.

const repoRoot = "../../.."

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("reading %s: %v", rel, err)
	}
	return string(b)
}

func serviceDirsWithMain(t *testing.T) []string {
	t.Helper()
	servicesDir := filepath.Join("..", "..", "services")
	entries, err := os.ReadDir(servicesDir)
	if err != nil {
		t.Fatalf("reading %s: %v", servicesDir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(servicesDir, e.Name(), "main.go")); err == nil {
			out = append(out, e.Name())
		}
	}
	return out
}

// moduleName maps a ko image module path to the image name the release publishes it under.
func moduleName(module string) string {
	switch module {
	case "backend/k8s":
		return "operator"
	case "backend/fleet":
		return "fleet-provider"
	}
	return module[strings.LastIndex(module, "/")+1:]
}

var guardExtraModule = regexp.MustCompile(`(?m)^\s*echo "(backend/[^"]+)"\s*$`)

// releaseWorkflowModules returns the by-hand modules the release `guard` job appends to the
// discovered services (the operator and the edge agent today).
func releaseWorkflowModules(wf string) []string {
	var out []string
	for _, m := range guardExtraModule.FindAllStringSubmatch(wf, -1) {
		out = append(out, m[1])
	}
	return out
}

func verifierArray(t *testing.T, script, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + name + `=\(([^)]*)\)`).FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("hack/verify-release-signatures.sh has no %s array", name)
	}
	var entries []string
	for _, line := range strings.Split(m[1], "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		entries = append(entries, strings.Fields(line)...)
	}
	return entries
}

// requireTools skips on a machine without bash or jq, and fails there in CI, where a skip
// would leave the release contract unchecked.
func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s is required: %v", tool, err)
			}
			t.Skipf("requires %s", tool)
		}
	}
}

// runStep runs one guard step the way the runner does, and returns what it wrote to GITHUB_OUTPUT.
func runStep(t *testing.T, run string, env ...string) (outputs map[string]string, log string, err error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "output")
	cmd := exec.Command("bash", "-e", "-c", run)
	cmd.Dir = filepath.FromSlash(repoRoot)
	cmd.Env = append(append(os.Environ(), "GITHUB_OUTPUT="+filepath.ToSlash(file)), env...)
	out, err := cmd.CombinedOutput()
	outputs = map[string]string{}
	if b, readErr := os.ReadFile(file); readErr == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "="); ok {
				outputs[k] = v
			}
		}
	}
	return outputs, string(out), err
}

// publishedCharts returns the chart repositories in the signing inventory the guard EMITS, so a
// path in a comment or an untaken branch of the step counts for nothing.
func publishedCharts(t *testing.T, inventory string) []string {
	t.Helper()
	outputs, log, err := runStep(t, inventory)
	if err != nil {
		t.Fatalf("the signing inventory step failed: %v\n%s", err, log)
	}
	var charts []string
	for _, output := range []string{"sign", "charts"} {
		var items []struct{ Artifact, Path, Kind string }
		if err := json.Unmarshal([]byte(outputs[output]), &items); err != nil {
			t.Fatalf("guard output %s = %q: %v", output, outputs[output], err)
		}
		var paths []string
		for _, i := range items {
			if i.Kind == "chart" {
				paths = append(paths, i.Path)
			}
		}
		if output == "charts" {
			if msgs := diffSets("sign", charts, "charts", paths); len(msgs) > 0 {
				t.Errorf("the charts pushed and the charts signed differ: %v", msgs)
			}
		}
		charts = paths
	}
	return charts
}

// verifiedCharts returns the chart repositories the verifier reports after checking them.
func verifiedCharts(t *testing.T, script string) []string {
	t.Helper()
	out, err := runVerifier(script, "clean", "v1.18.0", "--image", "svc", "--with-chart")
	if err != nil {
		t.Fatalf("verifier: %v\n%s", err, out)
	}
	var charts []string
	for _, m := range regexp.MustCompile(`(?m)^  oci://ghcr\.io/devicechain-io/(\S+)@sha256:[0-9a-f]{64}\r?$`).FindAllStringSubmatch(out, -1) {
		charts = append(charts, m[1])
	}
	return charts
}

// diffSets reports, in both directions, what one side has that the other lacks.
func diffSets(aName string, a []string, bName string, b []string) []string {
	as, bs := map[string]bool{}, map[string]bool{}
	for _, x := range a {
		as[x] = true
	}
	for _, x := range b {
		bs[x] = true
	}
	var msgs []string
	for x := range as {
		if !bs[x] {
			msgs = append(msgs, "in "+aName+" but not in "+bName+": "+x)
		}
	}
	for x := range bs {
		if !as[x] {
			msgs = append(msgs, "in "+bName+" but not in "+aName+": "+x)
		}
	}
	sort.Strings(msgs)
	return msgs
}

func TestReleaseImageSetMatchesDeployAndVerifier(t *testing.T) {
	wf := readRepoFile(t, ".github/workflows/release.yml")

	// PUBLISHED: services + by-hand modules (mapped) + the console.
	published := serviceDirsWithMain(t)
	modules := releaseWorkflowModules(wf)
	if len(modules) == 0 {
		t.Fatal("found no by-hand image modules in release.yml's guard job -- the pattern or the file layout changed")
	}
	sawOperator := false
	for _, m := range modules {
		published = append(published, moduleName(m))
		if m == "backend/k8s" {
			sawOperator = true
		}
	}
	if !sawOperator {
		t.Error("release.yml's guard job no longer builds backend/k8s (the operator image)")
	}
	published = append(published, "frontend")

	// The release publishes the operator at ".../operator" and the console at ".../frontend";
	// assert the workflow text still says so, rather than trusting the constants above.
	for _, want := range []string{
		`repo=${REGISTRY}/${name}`,                  // ko repo is derived from the name below
		`name=operator`,                             // backend/k8s -> operator
		`tags="${REGISTRY}/frontend:${VERSION}"`,    // the console image name
		`push-chart.sh "${REGISTRY}/${CHART_PATH}"`, // the chart's OCI namespace, from its path below
		`then "operator" else`,                      // the sign matrix applies the same rename
		`{artifact: "frontend", path: "frontend"`,
		`{artifact: "chart", path: "charts/devicechain"`,
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("release.yml no longer contains %q -- the image-name contract moved; update this test, the verifier and dcctl together", want)
		}
	}

	// EXPECTED: what the deploy side pulls.
	var expected []string
	for area := range catalog {
		expected = append(expected, string(area))
	}
	opSrc := readRepoFile(t, "backend/cli/operator/operator.go")
	m := regexp.MustCompile(`(?m)^const ImageName = "([^"]+)"`).FindStringSubmatch(opSrc)
	if m == nil {
		t.Fatal("backend/cli/operator/operator.go has no `const ImageName = \"...\"`")
	}
	expected = append(expected, m[1]) // what dcctl pulls for the controller
	helpers := readRepoFile(t, "deploy/helm/devicechain/templates/_helpers.tpl")
	if !strings.Contains(helpers, `(printf "%s/frontend" .Values.image.registry)`) {
		t.Error("the chart's default console image is no longer {registry}/frontend -- update the release and this test together")
	}
	expected = append(expected, "frontend")
	provider := readRepoFile(t, "deploy/helm/devicechain-fleet/templates/provider.yaml")
	if !strings.Contains(provider, `printf "%s/fleet-provider:%s@%s" .Values.image.registry`) {
		t.Error("the fleet chart no longer pulls the released fleet-provider image by digest")
	}
	expected = append(expected, "fleet-provider")
	// The edge agent is a standalone image no chart area renders. What an operator pulls is
	// the image its RUNBOOK tells them to run, so each by-hand module other than the operator
	// joins the expected side from its RUNBOOK's `ghcr.io/devicechain-io/<name>:<version>`
	// line -- not from the release's own module name, which would compare the release to itself.
	runbookImage := regexp.MustCompile(`ghcr\.io/devicechain-io/([a-z0-9-]+):<version>`)
	for _, mod := range modules {
		if mod == "backend/k8s" || mod == "backend/fleet" {
			continue
		}
		if mod == "backend/admin/dc-broker-admin" {
			// Not an image anyone runs by hand: the chart's pre-install/pre-upgrade hook Job
			// pulls it, so what is expected is the name the chart's helper builds.
			if !strings.Contains(helpers, `"%s/dc-broker-admin:%s" .Values.image.registry`) {
				t.Error("the chart's broker administrator image is no longer {registry}/dc-broker-admin:{tag} -- update the release, the verifier and the chart together")
			}
			// ...and the local image build, which the upgrade drill and every registry bring-up
			// populate the registry with, builds it too: a hook whose image is missing fails the
			// install or upgrade on ImagePullBackOff before any service rolls.
			if build := readRepoFile(t, "deploy/local/build-images.sh"); !strings.Contains(build, `build_one "$ROOT/backend/admin/dc-broker-admin" "$REGISTRY/dc-broker-admin"`) {
				t.Error("deploy/local/build-images.sh does not build the broker administrator's image ({registry}/dc-broker-admin), which the chart's hook pulls")
			}
			expected = append(expected, "dc-broker-admin")
			continue
		}
		if mod == "backend/broker/dc-nats-server" {
			// Not a chart image either: the OpenTofu nats module pulls it, at the repository dcctl
			// passes as nats_server_image_repository ({registry}/dc-nats-server) and the module
			// defaults to. Expected is that name, read from both, not the release's own.
			tofu := readRepoFile(t, "deploy/opentofu/modules/nats/main.tf")
			if !strings.Contains(tofu, `default     = "ghcr.io/devicechain-io/dc-nats-server"`) {
				t.Error("the nats module's server_image_repository no longer defaults to ghcr.io/devicechain-io/dc-nats-server -- update the release, the verifier and the module together")
			}
			if cli := readRepoFile(t, "backend/cli/bootstrap/brokerimage.go"); !strings.Contains(cli, `brokerImageName = "dc-nats-server"`) {
				t.Error("dcctl no longer passes the broker image as {registry}/dc-nats-server")
			}
			if build := readRepoFile(t, "deploy/local/build-images.sh"); !strings.Contains(build, `build_one "$ROOT/backend/broker/dc-nats-server" "$REGISTRY/dc-nats-server"`) {
				t.Error("deploy/local/build-images.sh does not build the broker image ({registry}/dc-nats-server), which the infrastructure apply pulls")
			}
			expected = append(expected, "dc-nats-server")
			continue
		}
		names := map[string]bool{}
		for _, m := range runbookImage.FindAllStringSubmatch(readRepoFile(t, mod+"/RUNBOOK.md"), -1) {
			names[m[1]] = true
		}
		if len(names) != 1 {
			t.Errorf("%s/RUNBOOK.md should name exactly one ghcr.io/devicechain-io/<name>:<version> image, found %v", mod, names)
		}
		for n := range names {
			expected = append(expected, n)
		}
	}

	if msgs := diffSets("release.yml", published, "dcctl/chart", expected); len(msgs) > 0 {
		t.Errorf("release.yml's image set and what dcctl / the chart pull disagree:\n  %s", strings.Join(msgs, "\n  "))
	}

	// VERIFIED: the signature verifier walks the same image set.
	vscript := readRepoFile(t, "hack/verify-release-signatures.sh")
	vimages := verifierArray(t, vscript, "RELEASE_IMAGES")
	if msgs := diffSets("release.yml", published, "hack/verify-release-signatures.sh", vimages); len(msgs) > 0 {
		t.Errorf("an image is released without being verified (or verified without being released):\n  %s", strings.Join(msgs, "\n  "))
	}
}

func TestFleetProviderReleaseInventory(t *testing.T) {
	requireTools(t)
	inventory := guardStep(t, "smoke")
	verifier := readRepoFile(t, "hack/verify-release-signatures.sh")
	for _, tc := range []struct {
		tag  string
		want bool
	}{
		{"v1.18.0", false},
		{"v2.0.0-rc.1", true},
		{"v2.0.0", true},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			outputs, log, err := runStep(t, inventory, "GITHUB_REF_NAME="+tc.tag)
			if err != nil {
				t.Fatalf("the signing inventory step failed: %v\n%s", err, log)
			}
			var modules []string
			if err := json.Unmarshal([]byte(outputs["smoke"]), &modules); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(modules, "backend/fleet") != tc.want {
				t.Errorf("fleet build entry for %s = %v, want present = %v", tc.tag, modules, tc.want)
			}
			type item struct{ Artifact, Path, Kind string }
			var sign []item
			if err := json.Unmarshal([]byte(outputs["sign"]), &sign); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(sign, item{"fleet-provider", "fleet-provider", "image"}) != tc.want {
				t.Errorf("provider signing entry for %s = %v, want present = %v", tc.tag, sign, tc.want)
			}
			cmd := exec.Command("bash", "-s", "--", "--list-images", tc.tag)
			cmd.Stdin = strings.NewReader(verifier)
			listed, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("listing verified images: %v\n%s", err, listed)
			}
			if slices.Contains(strings.Fields(string(listed)), "fleet-provider") != tc.want {
				t.Errorf("verifier's image list for %s = %s, want provider present = %v", tc.tag, listed, tc.want)
			}
		})
	}
}

// Both chart builds come from the signing inventory. Check the actual sign job
// steps, since a conditional on either step can silently omit one chart.
func TestReleaseChartPipeline(t *testing.T) {
	workflow := readRepoFile(t, ".github/workflows/release.yml")
	type step struct {
		ID, Name, If, Uses, Run string
		Env, With               map[string]string
	}
	var wf struct {
		Jobs map[string]struct {
			// A string or a list, a string or a map: GitHub takes either.
			Needs, Permissions any

			Outputs  map[string]string
			Strategy struct{ Matrix map[string]any }
			Steps    []step
		}
	}
	if err := yaml.Unmarshal([]byte(workflow), &wf); err != nil {
		t.Fatal(err)
	}

	guard := wf.Jobs["guard"]
	var inventory string
	for _, s := range guard.Steps {
		if s.ID == "smoke" {
			inventory = s.Run
		}
	}
	for artifact, name := range map[string]string{"chart": "devicechain", "fleet-chart": "devicechain-fleet"} {
		entry := `{artifact: "` + artifact + `", path: "charts/` + name + `", kind: "chart"}`
		if strings.Count(inventory, entry) != 1 {
			t.Errorf("signing inventory must include exactly one %s", entry)
		}
		chart := readRepoFile(t, "deploy/helm/"+name+"/Chart.yaml")
		if !strings.Contains(chart, "\nname: "+name+"\n") || !strings.Contains(chart, "\nannotations:\n") {
			t.Errorf("%s must declare its OCI name and support prerelease stamping", name)
		}
	}
	if guard.Outputs["charts"] != "${{ steps.smoke.outputs.charts }}" ||
		!strings.Contains(inventory, `charts="$(jq -ce '[.[] | select(.kind == "chart")] | select(length == 2)' <<<"$sign")"`) ||
		wf.Jobs["chart-package"].Strategy.Matrix["item"] != "${{ fromJson(needs.guard.outputs.charts) }}" ||
		wf.Jobs["chart"].Strategy.Matrix["item"] != "${{ fromJson(needs.guard.outputs.charts) }}" {
		t.Error("both chart jobs must cover every chart of the signing inventory")
	}

	// Packaging is a job of its own, with no way to write to the registry: re-running a failed push
	// must push the package that was kept, never a second one.
	var pack, keep, fetch, push, upload, download, resolve, sign, attest step
	for _, s := range wf.Jobs["chart-package"].Steps {
		switch {
		case strings.Contains(s.Run, "helm package"):
			pack = s
		case strings.HasPrefix(s.Uses, "actions/upload-artifact@"):
			keep = s
		}
	}
	for _, s := range wf.Jobs["chart"].Steps {
		switch {
		case strings.Contains(s.Run, "helm package"):
			t.Error("the chart job must push the kept package, not make another")
		case strings.HasPrefix(s.Uses, "actions/download-artifact@"):
			fetch = s
		case strings.Contains(s.Run, "hack/push-chart.sh"):
			push = s
		case strings.HasPrefix(s.Uses, "actions/upload-artifact@"):
			upload = s
		}
	}
	const kept = "chart-package-${{ matrix.item.artifact }}"
	if !strings.Contains(fmt.Sprint(wf.Jobs["chart"].Needs), "chart-package") ||
		fmt.Sprint(wf.Jobs["chart-package"].Permissions) != "map[contents:read]" ||
		keep.If != "" || keep.With["name"] != kept || keep.With["path"] != "${{ runner.temp }}/chart" ||
		fetch.If != "" || fetch.With["name"] != kept || fetch.With["path"] != "${{ runner.temp }}/chart" {
		t.Error("the chart job must push the package chart-package kept")
	}
	for _, want := range []string{
		`chart_version="${VERSION#v}"`, `chart="${CHART_PATH#charts/}"`,
		`hack/stamp-chart-prerelease.sh "deploy/helm/$chart/Chart.yaml" "$chart_version"`,
		`helm package "deploy/helm/$chart"`, `--version "$chart_version"`, `--app-version "$VERSION"`,
		`--destination "$RUNNER_TEMP/chart"`,
	} {
		if !strings.Contains(pack.Run, want) {
			t.Errorf("shared chart packaging missing %q", want)
		}
	}
	for _, want := range []string{
		`hack/push-chart.sh "${REGISTRY}/${CHART_PATH}" "$chart_version"`, `"$RUNNER_TEMP/chart/${chart}-${chart_version}.tgz"`,
		`"${REGISTRY}/${CHART_PATH}@${digest}" > "$RUNNER_TEMP/ref/ref.txt"`,
	} {
		if !strings.Contains(push.Run, want) {
			t.Errorf("shared chart publication missing %q", want)
		}
	}
	const ref = "ref-${{ matrix.item.artifact }}"
	for _, s := range []step{pack, push} {
		if s.If != "" || s.Env["CHART_PATH"] != "${{ matrix.item.path }}" || s.Env["VERSION"] != "${{ needs.guard.outputs.version }}" {
			t.Errorf("%q must run for every chart, at the release's version", s.Name)
		}
	}
	if upload.If != "" || upload.With["name"] != ref || upload.With["path"] != "${{ runner.temp }}/ref/ref.txt" {
		t.Error("each packaged chart must upload its own digest as ref-chart or ref-fleet-chart")
	}

	job := wf.Jobs["sign"]
	if guard.Outputs["sign"] != "${{ steps.smoke.outputs.sign }}" || len(job.Strategy.Matrix) != 1 ||
		job.Strategy.Matrix["item"] != "${{ fromJson(needs.guard.outputs.sign) }}" {
		t.Error("sign job must consume the full signing inventory")
	}
	for _, s := range job.Steps {
		switch {
		case strings.HasPrefix(s.Uses, "actions/download-artifact@"):
			download = s
		case s.ID == "ref":
			resolve = s
		case strings.Contains(s.Run, "hack/sign-release-image.sh"):
			sign = s
		case strings.HasPrefix(s.Uses, "actions/attest-build-provenance@"):
			attest = s
		}
	}
	if download.If != "" || download.With["name"] != ref || resolve.If != "" || resolve.Env["WANT"] != "${{ env.REGISTRY }}/${{ matrix.item.path }}" {
		t.Error("sign job must resolve each artifact against its own repository")
	}
	if sign.If != "" || sign.Env["REF"] != "${{ steps.ref.outputs.ref }}" || sign.Env["KIND"] != "${{ matrix.item.kind }}" ||
		strings.TrimSpace(sign.Run) != `flags=()
[ "$KIND" = "image" ] || flags+=(--no-sbom)
hack/sign-release-image.sh "$REF" "${flags[@]}"` {
		t.Error("cosign must sign every resolved digest, skipping only chart SBOMs")
	}
	if attest.If != "" || attest.With["subject-name"] != "${{ steps.ref.outputs.name }}" ||
		attest.With["subject-digest"] != "${{ steps.ref.outputs.digest }}" || attest.With["push-to-registry"] != "true" {
		t.Error("provenance must be pushed for every signed repository and digest")
	}
}

// Every chart the release publishes is a chart the verifier checks, and the other way round. Both
// sides are executed. The mutations show that a chart on one side only is reported, and that text
// which does not run is not.
func TestPublishedChartsAreVerified(t *testing.T) {
	requireTools(t)
	inventory := guardStep(t, "smoke")
	script := readRepoFile(t, "hack/verify-release-signatures.sh")
	compare := func(inventory, script string) []string {
		return diffSets("release.yml", publishedCharts(t, inventory), "verifier", verifiedCharts(t, script))
	}
	if msgs := compare(inventory, script); len(msgs) > 0 {
		t.Fatalf("published and verified charts differ: %v", msgs)
	}

	mutate := func(s string, oldNew ...string) string {
		t.Helper()
		for i := 0; i < len(oldNew); i += 2 {
			if strings.Count(s, oldNew[i]) != 1 {
				t.Fatalf("want exactly one %q to mutate", oldNew[i])
			}
			s = strings.Replace(s, oldNew[i], oldNew[i+1], 1)
		}
		return s
	}
	const (
		instance = `{artifact: "chart", path: "charts/devicechain", kind: "chart"},`
		fleet    = `{artifact: "fleet-chart", path: "charts/devicechain-fleet", kind: "chart"}`
		third    = `{artifact: "third", path: "charts/third", kind: "chart"},`
		array    = `RELEASE_CHARTS=(charts/devicechain charts/devicechain-fleet)`
	)
	for _, tc := range []struct{ name, inventory, script, want string }{
		{"a third chart is published",
			mutate(inventory, instance, instance+"\n"+third, "length == 2", "length == 3"), script,
			"in release.yml but not in verifier: charts/third"},
		{"the verifier drops a chart and keeps its name in a comment",
			inventory, mutate(script, array, "RELEASE_CHARTS=(charts/devicechain) # charts/devicechain-fleet"),
			"in release.yml but not in verifier: charts/devicechain-fleet"},
		{"the release stops publishing a chart and keeps its entry in a comment",
			mutate(inventory, instance, strings.Replace(instance, "},", "} ]", 1), fleet+" ]", "# "+fleet, "length == 2", "length == 1"), script,
			"in verifier but not in release.yml: charts/devicechain-fleet"},
	} {
		if msgs := compare(tc.inventory, tc.script); len(msgs) != 1 || msgs[0] != tc.want {
			t.Errorf("%s: want %q, got %v", tc.name, tc.want, msgs)
		}
	}
}

func guardStep(t *testing.T, id string) string { return jobStep(t, "guard", id) }

// jobStep returns the run script of the step with this id in the named release.yml job.
func jobStep(t *testing.T, job, id string) string {
	t.Helper()
	var wf struct {
		Jobs map[string]struct{ Steps []struct{ ID, Run string } }
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/release.yml")), &wf); err != nil {
		t.Fatal(err)
	}
	for _, s := range wf.Jobs[job].Steps {
		if s.ID == id && s.Run != "" {
			return s.Run
		}
	}
	t.Fatalf("release.yml's %s job has no step %q", job, id)
	return ""
}

// The guard and the verifier accept the same tags, and the guard refuses the lines whose releases
// have no fleet chart: the verifier exempts those, so publishing one there would go unchecked.
func TestReleaseTagGrammar(t *testing.T) {
	requireTools(t)
	guard := jobStep(t, "release-tag", "route")
	script := readRepoFile(t, "hack/verify-release-signatures.sh")
	for _, tc := range []struct {
		tag           string
		valid, guards bool
	}{
		{"v1.18.0", true, true}, {"v1.18.0-rc.1", true, true}, {"v1.18.10", true, true}, {"v1.100.0", true, true},
		{"v2.0.0-rc.1", true, true}, {"v10.0.0", true, true}, {"v1.18.0-0a.x-y", true, true},
		{"v1.17.0", true, false}, {"v1.17.1-rc.1", true, false}, {"v1.9.0", true, false}, {"v0.25.0", true, false},
		{"v1.17.01", false, false}, {"v1.18.01", false, false}, {"v1.018.0", false, false}, {"v01.18.0", false, false},
		{"v1.18.0-rc..1", false, false}, {"v1.18.0-rc.01", false, false}, {"v1.18.0-rc.", false, false},
		{"v1.18.0-", false, false}, {"v1.18", false, false}, {"1.18.0", false, false}, {"v1.18.0+b1", false, false},
	} {
		outputs, log, err := runStep(t, guard, "GITHUB_REF_NAME="+tc.tag)
		if (err == nil) != tc.guards || (outputs["version"] == tc.tag) != tc.guards {
			t.Errorf("guard accepts %s = %t, want %t\n%s", tc.tag, err == nil, tc.guards, log)
		}
		if want := map[bool]string{true: "older than v1.18", false: "not a valid semver"}[tc.valid]; !tc.guards && !strings.Contains(log, want) {
			t.Errorf("guard refused %s without saying %q\n%s", tc.tag, want, log)
		}
		out, err := runVerifier(script, "clean", tc.tag, "--image", "svc", "--with-chart")
		if (err == nil) != tc.valid || strings.Contains(out, "is not a release tag") == tc.valid {
			t.Errorf("verifier accepts %s = %t, want %t\n%s", tc.tag, err == nil, tc.valid, out)
		}
	}
}

// verifierFixtures stands in for the registry, cosign and gh. jq and sha256sum are the real ones, so
// the verifier reads real manifests, configs and attestation results. $CASE plants one defect.
const verifierFixtures = `
version="${VERSION#v}"
sha() { printf 'sha256:%s' "$(printf %s "$1" | sha256sum | cut -d' ' -f1)"; }
config() {
  local name="$1" v="$version" app="$VERSION"
  case "$CASE:$1" in
    config-name:devicechain-fleet) name=devicechain ;;
    config-version:devicechain-fleet) v=1.2.3 ;;
    config-app:devicechain-fleet) app=v1.2.3 ;;
  esac
  [[ "$CASE:$1" != config-garbled:devicechain-fleet ]] || { printf '{"name":'; return; }
  printf '{"name":"%s","version":"%s","appVersion":"%s"}' "$name" "$v" "$app"
}
manifest() {
  printf '{"config":{"mediaType":"application/vnd.cncf.helm.config.v1+json","digest":"%s"},"layers":[{"mediaType":"application/vnd.cncf.helm.chart.content.v1.tar+gzip","digest":"%s"}],"annotations":{"org.opencontainers.image.title":"%s","org.opencontainers.image.version":"%s"}}' \
    "$(sha "$(config "$1")")" "$(sha "archive of $1")" "$1" "$version"
}
oras() {
  local ref="${!#}" chart
  chart="${ref##*/charts/}"; chart="${chart%%[:@]*}"
  case "$1:$ref" in
    manifest:*:"$VERSION")
      [[ "$CASE" != image-gone ]] || { echo "Error response from registry: not found" >&2; return 1; }
      printf image
      [[ "$CASE" != image-moved ]] || printf ' replaced' ;;
    manifest:*/charts/*":$version")
      [[ "$chart" == devicechain || "$CASE" != missing && "$CASE" != legacy ]] || return 1
      manifest "$chart"
      if [[ -e "$work/moved" && "$chart" == devicechain-fleet ]]; then
        [[ "$CASE" != gone ]] || return 1
        echo
      fi ;;
    blob:*"@$(sha "$(config "$chart")")")
      [[ "$CASE:$chart" != config-missing:devicechain-fleet ]] || return 1
      config "$chart"
      [[ "$CASE:$chart" != config-altered:devicechain-fleet ]] || printf ' ' ;;
    blob:*"@$(sha "archive of $chart")")
      printf 'archive of %s' "$chart"
      [[ "$CASE:$chart" != altered:devicechain-fleet ]] || printf ' altered'
      [[ "$CASE:$chart" != moved:devicechain-fleet && "$CASE:$chart" != gone:devicechain-fleet ]] || : >"$work/moved" ;;
    *) return 1 ;;
  esac
}
signed() { printf '[{"critical":{"image":{"docker-manifest-digest":"%s"}}}]' "$1"; }
cosign() {
  local ref="${!#}" identity="https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$VERSION" chart
  if [[ "$1" == verify-attestation ]]; then
    # The SBOM is checked for the digest that was verified, never for a tag read again.
    [[ "$ref" == *@sha256:* ]] || { echo "Error: the SBOM was asked for by tag" >&2; return 1; }
    return 0
  fi
  if [[ "$CASE:$ref" == unsigned-extra:*/charts/extra@* ]]; then echo "no signatures found" >&2; return 1; fi
  if [[ "$ref" == *operator@sha256:c3106468* ]]; then echo "Error: no signatures found" >&2; return 1; fi
  if [[ "$3" == *not-the-devicechain-repo* ]]; then
    # The tag has been moved to an unsigned image since it was verified; the digest has not.
    if [[ "$ref" != *@sha256:* || "$CASE" == control-a ]]; then echo "Error: no signatures found" >&2; return 1; fi
    echo "Error: no matching attestations: failed to verify certificate identity: expected SAN value to match regex" >&2
    return 1
  fi
  case "$ref" in
    */charts/*@*)
      chart="${ref##*/charts/}"; chart="${chart%%@*}"
      [[ "$ref" == "ghcr.io/devicechain-io/charts/$chart@$(sha "$(manifest "$chart")")" ]] || return 1
      if [[ "$chart" == devicechain-fleet ]]; then
        if [[ "$CASE" == sig-down ]]; then echo "Error: getting Rekor public keys: 503 Service Unavailable" >&2; return 1; fi
        if [[ "$CASE" == sig-digest ]]; then signed "$(sha other)"; return 0; fi
        if [[ "$CASE" == unsigned ]]; then echo "no signatures found" >&2; return 1; fi
        if [[ "$CASE" == other ]]; then identity="${identity%/*}/v1.18.1"; fi
      fi
      if ! [[ "$identity" =~ $3 ]]; then echo "certificate identity mismatch" >&2; return 1; fi
      signed "${ref##*@}" ;;
    */charts/*) return 1 ;;
    *) signed "$(sha image)" ;;
  esac
}
gh() {
  local ref="${3#oci://}" source="" commit="" arg previous="" name digest zero
  for arg in "$@"; do
    case "$previous" in --source-ref) source="$arg" ;; --source-digest) commit="$arg" ;; esac
    previous="$arg"
  done
  [[ "$source" == "refs/tags/$VERSION" && "$*" == *"--format json"* ]] || return 1
  name="${ref%@*}" digest="${ref#*@sha256:}" zero="$(printf '%064d' 0)"
  if [[ "$CASE:$name" == unattested-extra:*/charts/extra ]]; then echo "no attestations found" >&2; return 1; fi
  if [[ "$name" == */charts/devicechain-fleet ]]; then
    case "$CASE" in
      unattested) echo "Error: HTTP 404: Not Found (https://api.github.com/repos/devicechain-io/devicechain/attestations/sha256:$digest?per_page=30)" >&2; return 1 ;;
      prov-down) echo "Error: HTTP 503: Service Unavailable (https://api.github.com/repos/devicechain-io/devicechain/attestations/sha256:$digest?per_page=30)" >&2; return 1 ;;
      old-commit)
        if [[ -n "$commit" ]]; then echo "Error: expected SourceRepositoryDigest to be $commit, got 00000" >&2; return 1; fi ;;
      prov-garbled) echo '[{"verificationResult":'; return 0 ;;
      prov-empty) return 0 ;;
      misnamed) name="${name%-fleet}" ;;
      split) printf '[{"verificationResult":{"statement":{"subject":[{"name":"%s","digest":{"sha256":"%s"}},{"name":"other","digest":{"sha256":"%s"}}]}}}]' "$name" "$zero" "$digest"; return 0 ;;
    esac
  fi
  printf '[{"verificationResult":{"statement":{"subject":[{"name":"other","digest":{"sha256":"%s"}},{"name":"%s","digest":{"sha256":"%s"}}]}}}]' "$zero" "$name" "$digest"
}
case "$CASE" in
  no-*) command() { if [[ "$1" == -v && "$2" == "${CASE#no-}" ]]; then return 1; fi; builtin command "$@"; } ;;
esac
`

func runVerifier(script, defect, tag string, args ...string) (string, error) {
	cmd := exec.Command("bash", append([]string{"-s", "--", tag}, args...)...)
	cmd.Stdin = strings.NewReader(verifierFixtures + script)
	cmd.Env = append(os.Environ(), "CASE="+defect, "VERSION="+tag)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Run the actual CLI and check its verdict, including the failure count: each defect fails for its
// own reason and for nothing else. The signing dry run repeats this on real registries and evidence.
func TestReleaseChartVerification(t *testing.T) {
	requireTools(t)
	script := readRepoFile(t, "hack/verify-release-signatures.sh")
	const fleet = "FAIL  charts/devicechain-fleet  "
	for _, tc := range []struct {
		name, tag, want string
		status          int
	}{
		{"release", "v1.18.0", "Charts verified: 2\n", 0},
		{"rc", "v1.18.0-rc.1", "Charts verified: 2\n", 0},
		{"future", "v2.0.0", "Charts verified: 2\n", 0},
		{"legacy", "v1.17.9", "skip  charts/devicechain-fleet is not part of v1.17.9\n", 0},
		{"missing", "v1.18.0", fleet + "manifest", 1},
		{"unsigned", "v1.18.0", fleet + "signature rejected", 1},
		{"other", "v1.18.0", fleet + "signature rejected", 1},
		{"sig-down", "v1.18.0", fleet + "signature check failed", 1},
		{"sig-digest", "v1.18.0", fleet + "signature digest mismatch", 1},
		{"unattested", "v1.18.0", fleet + "provenance rejected", 1},
		{"prov-down", "v1.18.0", fleet + "provenance check failed", 1},
		{"prov-garbled", "v1.18.0", fleet + "provenance check failed", 1},
		{"prov-empty", "v1.18.0", fleet + "provenance check failed", 1},
		{"old-commit", "v1.18.0", fleet + "provenance rejected", 1},
		{"control-a", "v1.18.0", "CONTROL A INCONCLUSIVE", 1},
		{"misnamed", "v1.18.0", "no verified attestation has a subject named ghcr.io/devicechain-io/charts/devicechain-fleet", 1},
		{"split", "v1.18.0", "no verified attestation has a subject named ghcr.io/devicechain-io/charts/devicechain-fleet", 1},
		{"config-missing", "v1.18.0", fleet + "config fetch", 1},
		{"config-altered", "v1.18.0", fleet + "config digest mismatch", 1},
		{"config-name", "v1.18.0", fleet + "config is not devicechain-fleet 1.18.0", 1},
		{"config-version", "v1.18.0", fleet + "config is not devicechain-fleet 1.18.0", 1},
		{"config-garbled", "v1.18.0", fleet + "config is not readable", 1},
		{"config-app", "v1.18.0", fleet + "config is not devicechain-fleet 1.18.0", 1},
		{"altered", "v1.18.0", fleet + "layer digest mismatch", 1},
		{"moved", "v1.18.0", fleet + "tag moved during verification", 1},
		{"gone", "v1.18.0", fleet + "tag re-check", 1},
		{"image-moved", "v1.18.0", "FAIL  svc  tag moved during verification", 1},
		{"image-gone", "v1.18.0", "FAIL  svc  tag re-check", 1},
		{"no-oras", "v1.18.0", "error: oras is required", 2},
		{"no-sha256sum", "v1.17.0", "error: sha256sum is required", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			if tc.name != "release" {
				args = []string{"--image", "svc", "--with-chart", "--source-digest", strings.Repeat("a", 40)}
			}
			out, err := runVerifier(script, tc.name, tc.tag, args...)
			status := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				status = exit.ExitCode()
			}
			if status != tc.status || !strings.Contains(out, tc.want) ||
				(status == 1 && !strings.Contains(out, " 1 check(s) FAILED")) ||
				(status != 0 && strings.Contains(out, "  oci://")) {
				t.Errorf("want status %d and %q, got %d\n%s", tc.status, tc.want, status, out)
			}
			if tc.name == "legacy" && !strings.Contains(out, "Charts verified: 1\n  oci://ghcr.io/devicechain-io/charts/devicechain@sha256:") {
				t.Errorf("a v1.17 release must still have its instance chart verified\n%s", out)
			}
		})
	}
	// A pass claims digests, never tags.
	out, err := runVerifier(script, "clean", "v1.18.0", "--image", "svc", "--with-chart")
	if _, claim, _ := strings.Cut(out, "including both negative controls.\n"); err != nil ||
		!regexp.MustCompile(`^This vouches for the digests below, not for the tags: a tag can move at any time\.\n`+
			`Images verified: 1\n  ghcr\.io/devicechain-io/svc@sha256:[0-9a-f]{64}\n`+
			`Charts verified: 2\n(  oci://ghcr\.io/devicechain-io/charts/[a-z-]+@sha256:[0-9a-f]{64}\n){2}$`).MatchString(claim) {
		t.Errorf("the verdict must name every artifact by digest: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		script, want string
		args         []string
	}{
		{script, "cannot be combined", []string{"--with-chart", "--skip-chart"}},
		{script, "not a full commit", []string{"--source-digest", "abc123"}},
		{strings.Replace(script, "RELEASE_CHARTS=(charts/devicechain charts/devicechain-fleet)", "RELEASE_CHARTS=()", 1),
			"no chart to verify", nil},
		// A loop that looks at a chart and reports neither a pass nor a failure.
		{strings.Replace(script, `  VERIFIED_CHARTS+=("$path $digest")`, "  :", 1), "0 of 2 charts verified", nil},
	} {
		if out, err := runVerifier(tc.script, "clean", "v1.18.0", tc.args...); err == nil || !strings.Contains(out, tc.want) {
			t.Errorf("%v: want a failure saying %q, got %v\n%s", tc.args, tc.want, err, out)
		}
	}
}

func TestReleaseSignatureSelfTest(t *testing.T) {
	requireTools(t)
	cmd := exec.Command("bash", "-s", "--", "--self-test")
	cmd.Stdin = strings.NewReader(readRepoFile(t, "hack/verify-release-signatures.sh"))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "control A: a signed image is REJECTED") ||
		!strings.Contains(string(out), "control B: a foreign / unsigned image") ||
		!strings.Contains(string(out), "control C: an unsigned fleet chart is REJECTED") {
		t.Fatalf("self-test must exercise controls A, B and C: %v\n%s", err, out)
	}
}

// fakeTools writes each script as an executable on a directory for the front of PATH, so a script
// under test can run it through timeout, which starts programs and cannot call a shell function.
func fakeTools(t *testing.T, tools map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range tools {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/usr/bin/env bash\nset -euo pipefail\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.ToSlash(dir)
}

// A chart is published under its version tag once. The expected digest comes from the package, a
// tag that names anything else is refused before and after the push, and the one complete error
// ghcr's read delay causes is recovered from, inside the time budget.
func TestChartPushCreatesTheTagOrFindsTheSameBytes(t *testing.T) {
	requireTools(t)
	digest, other := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	dir := fakeTools(t, map[string]string{
		"docker": `case "$1" in run) echo staging ;; port) echo 127.0.0.1:5999 ;; esac`,
		"curl":   `exit 0`,
		"helm": `case "$1" in
  show) name=fleet version=1.18.0
    case "$CASE" in wrong-name) name=devicechain ;; wrong-version) version=1.17.0 ;; esac
    printf 'apiVersion: v2\ndependencies:\n  - name: x\n    version: 9.9.9\nname: %s\nversion: %s\n' "$name" "$version"; exit ;;
  env) echo helm-login.json; exit ;;
esac
if [[ "$3" == oci://127.0.0.1:5999/staging ]]; then echo "Digest: $DIGEST"; exit; fi
echo "push $*" >>"$STATE/calls"
delay() { echo "Error: failed to perform \"Tag\" on destination: $1: not found" >&2; }
case "$CASE" in
  denied) echo "Error: denied" >&2; exit 1 ;;
  mixed) delay "$DIGEST"; echo "Error: denied" >&2; exit 1 ;;
  unrelated) delay "$OTHER"; exit 1 ;;
  swapped) echo "Digest: $OTHER"; exit ;;
  delay | never | late | tag-denied) delay "$DIGEST"; exit 1 ;;
  taken-meanwhile) echo "$OTHER" >"$STATE/tag"; delay "$DIGEST"; exit 1 ;;
esac
echo "$DIGEST" >"$STATE/tag"; echo "Digest: $DIGEST"
`,
		"oras": `echo "$*" >>"$STATE/calls"
[[ "$2 $3" == "--registry-config helm-login.json" ]]
case "$1" in
  resolve)
    if [[ "$CASE" == unreadable ]]; then echo "Error response from registry: denied" >&2; exit 1; fi
    if [[ "$CASE" == occupied ]]; then echo "$OTHER"; exit; fi
    if [[ "$CASE" == same ]]; then echo "$DIGEST"; exit; fi
    cat "$STATE/tag" 2>/dev/null && exit
    echo "Error response from registry: failed to resolve digest: $4: not found" >&2; exit 1 ;;
  tag)
    if [[ "$CASE" == late ]]; then sleep 12; echo "$DIGEST" >"$STATE/tag"; exit; fi
    if [[ "$CASE" == tag-denied ]]; then echo "Error response from registry: denied" >&2; exit 1; fi
    if [[ "$CASE" == never || "$(grep -c ^tag "$STATE/calls")" -lt 3 ]]; then
      echo "Error response from registry: $4: not found" >&2; exit 1
    fi
    echo "${4#*@}" >"$STATE/tag" ;;
esac
`,
	})
	script := readRepoFile(t, "hack/push-chart.sh")
	tgz := chartArchive(t)
	// A refusal sends the reader to a section that exists.
	if !strings.Contains(readRepoFile(t, "CONTRIBUTING.md"), "\n## Re-running a release whose chart is already published\n") {
		t.Error("CONTRIBUTING.md has no section for the refusal hack/push-chart.sh points at")
	}
	refused := "already names " + other + "; refusing to replace it with " + digest +
		`. See CONTRIBUTING.md, "Re-running a release whose chart is already published"`
	for _, tc := range []struct {
		name, says   string
		ok           bool
		pushes, tags int
	}{
		{"clean", "Digest: " + digest, true, 1, 0},
		{"same", "already names these bytes", true, 0, 0},
		{"delay", "Digest: " + digest, true, 1, 3},
		{"occupied", refused, false, 0, 0},
		{"taken-meanwhile", refused, false, 1, 0},
		{"unreadable", "cannot read what", false, 0, 0},
		{"wrong-name", "is chart 'devicechain', not 'fleet'", false, 0, 0},
		{"wrong-version", "is version '1.17.0', not '1.18.0'", false, 0, 0},
		{"denied", "Error: denied", false, 1, 0},
		{"mixed", "Error: denied", false, 1, 0},
		{"unrelated", "Tag", false, 1, 0},
		{"swapped", "something other than", false, 1, 0},
		{"tag-denied", "cannot tag", false, 1, 1},
		{"never", "out of time", false, 1, -1},
		// The tag would succeed after 12 s; a call must not outlive the budget of 8.
		{"late", "out of time: oras tag", false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.ToSlash(t.TempDir())
			budget, interval := "60", "0"
			if tc.name == "never" || tc.name == "late" {
				budget, interval = "8", "1"
			}
			cmd := exec.Command("bash", "-c", `PATH="$(cd "$FAKES" && pwd):$PATH"; eval "$SCRIPT"`, "push-chart.sh",
				"ghcr.io/x/charts/fleet", "1.18.0", tgz)
			cmd.Env = append(os.Environ(), "FAKES="+dir, "SCRIPT="+script, "CASE="+tc.name, "DIGEST="+digest, "OTHER="+other,
				"STATE="+state, "DC_CHART_PUSH_BUDGET="+budget, "DC_CHART_TAG_INTERVAL="+interval)
			out, err := cmd.CombinedOutput()
			raw, _ := os.ReadFile(state + "/calls")
			calls := "\n" + string(raw)
			pushes, tags := len(regexp.MustCompile(`(?m)^push push \S+/fleet\.tgz oci://ghcr\.io/x/charts$`).FindAllString(calls, -1)),
				strings.Count(calls, "\ntag --registry-config helm-login.json ghcr.io/x/charts/fleet@"+digest+" 1.18.0\n")
			if (err == nil) != tc.ok || !strings.Contains(string(out), tc.says) || pushes != tc.pushes || (tc.tags >= 0 && tags != tc.tags) {
				t.Errorf("%v, %d push(es), %d tag(s)\n%s\ncalls:%s", err, pushes, tags, out, calls)
			}
		})
	}
}

// chartArchive writes fleet.tgz, a package whose entries record 2026-01-02 03:04:05 UTC.
func chartArchive(t *testing.T) string {
	t.Helper()
	dir := filepath.ToSlash(t.TempDir())
	cmd := exec.Command("bash", "-ec", `cd "$DIR"; mkdir fleet; echo 'name: fleet' >fleet/Chart.yaml
tar --mtime='2026-01-02 03:04:05 UTC' -czf fleet.tgz fleet/Chart.yaml`)
	cmd.Env = append(os.Environ(), "DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return dir + "/fleet.tgz"
}

// A release's chart job that fails right after its push, before the digest is recorded, must finish
// when it is re-run: the same package, downloaded again with another modification time, has the same
// digest, and the job records it. The stand-in helm derives the digest as the pinned one does, from
// the file's bytes and its modification time.
func TestAFailedChartJobFinishesOnARerun(t *testing.T) {
	requireTools(t)
	var wf struct {
		Jobs map[string]struct {
			Steps []struct{ Run string }
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/release.yml")), &wf); err != nil {
		t.Fatal(err)
	}
	var push string
	for _, s := range wf.Jobs["chart"].Steps {
		if strings.Contains(s.Run, "hack/push-chart.sh") {
			push = s.Run
		}
	}
	dir := fakeTools(t, map[string]string{
		"docker": `case "$1" in run) echo staging ;; port) echo 127.0.0.1:5999 ;; esac`,
		"curl":   `exit 0`,
		"helm": `case "$1" in
  show) printf 'name: fleet\nversion: 1.18.0\n'; exit ;;
  env) echo helm-login.json; exit ;;
esac
digest="sha256:$({ cat "$2"; stat -c %Y "$2"; } | sha256sum | cut -d' ' -f1)"
if [[ "$3" != oci://127.0.0.1:5999/staging ]]; then echo "$digest" >>"$STATE/tag"; fi
echo "Digest: $digest"
`,
		"oras": `[[ "$1" == resolve ]]
cat "$STATE/tag" 2>/dev/null || { echo "Error response from registry: failed to resolve digest: $4: not found" >&2; exit 1; }
`,
	})
	state, tgz := filepath.ToSlash(t.TempDir()), chartArchive(t)
	attempt := func(downloaded string) string {
		t.Helper()
		temp := filepath.ToSlash(t.TempDir())
		cmd := exec.Command("bash", "-ec", `PATH="$(cd "$FAKES" && pwd):$PATH"
mkdir "$RUNNER_TEMP/chart" "$RUNNER_TEMP/hack"; cd "$RUNNER_TEMP"
cp "$TGZ" chart/fleet-1.18.0.tgz; touch -d "$DOWNLOADED" chart/fleet-1.18.0.tgz
printf '#!/usr/bin/env bash\n%s' "$SCRIPT" >hack/push-chart.sh; chmod +x hack/push-chart.sh
eval "$PUSH"`)
		cmd.Env = append(os.Environ(), "FAKES="+dir, "STATE="+state, "TGZ="+tgz, "RUNNER_TEMP="+temp, "DOWNLOADED="+downloaded,
			"SCRIPT="+readRepoFile(t, "hack/push-chart.sh"), "PUSH="+push, "REGISTRY=ghcr.io/x", "CHART_PATH=charts/fleet", "VERSION=v1.18.0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		ref, err := os.ReadFile(temp + "/ref/ref.txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(ref)
	}
	// The first attempt's reference is lost with its runner: the upload of it is what failed.
	first := attempt("2026-01-05 10:00:00 UTC")
	again := attempt("2026-01-05 11:30:00 UTC")
	if !regexp.MustCompile(`^ghcr\.io/x/charts/fleet@sha256:[0-9a-f]{64}\n$`).MatchString(first) || again != first {
		t.Errorf("the re-run recorded %q, the first attempt pushed %q", again, first)
	}
	if tags, _ := os.ReadFile(state + "/tag"); strings.Count(string(tags), "\n") != 1 {
		t.Errorf("the chart must be pushed once, got\n%s", tags)
	}
}

// Nothing outlives the time budget by waiting: a sleep is cut to what is left of it, and a daemon
// that never answers does not hold the job in the cleanup.
func TestChartPushWaitsAreBounded(t *testing.T) {
	requireTools(t)
	digest, state := "sha256:"+strings.Repeat("d", 64), filepath.ToSlash(t.TempDir())
	dir := fakeTools(t, map[string]string{
		"docker": `case "$1" in
  run) echo staging ;;
  port) echo 127.0.0.1:5999 ;;
  rm) echo removing >>"$STATE/cleanup"; sleep 600; echo removed >>"$STATE/cleanup" ;;
esac`,
		"curl": `exit 0`,
		"helm": `case "$1" in
  show) printf 'name: fleet\nversion: 1.18.0\n'; exit ;;
  env) echo helm-login.json; exit ;;
esac
if [[ "$3" == oci://127.0.0.1:5999/staging ]]; then echo "Digest: $DIGEST"; exit; fi
echo "Error: failed to perform \"Tag\" on destination: $DIGEST: not found" >&2; exit 1`,
		"oras": `case "$1" in
  resolve) echo "Error response from registry: failed to resolve digest: $4: not found" >&2 ;;
  tag) echo "Error response from registry: $4: not found" >&2 ;;
esac
exit 1`,
		// The script's own waits: each is recorded, and takes a second whatever was asked for.
		"sleep": `if [[ "$1" == 600 ]]; then exec /usr/bin/sleep 600; fi
echo "$1" >>"$STATE/sleeps"; exec /usr/bin/sleep 1`,
	})
	const budget = 15
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", `PATH="$(cd "$FAKES" && pwd):$PATH"; eval "$SCRIPT"`, "push-chart.sh",
		"ghcr.io/x/charts/fleet", "1.18.0", chartArchive(t))
	cmd.WaitDelay = 5 * time.Second // an unbounded cleanup would keep the output pipe open
	cmd.Env = append(os.Environ(), "FAKES="+dir, "SCRIPT="+readRepoFile(t, "hack/push-chart.sh"), "DIGEST="+digest,
		"STATE="+state, fmt.Sprintf("DC_CHART_PUSH_BUDGET=%d", budget), "DC_CHART_TAG_INTERVAL=1000")
	out, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(out), "out of time") {
		t.Errorf("want the budget to end the push, got %v\n%s", err, out)
	}
	raw, _ := os.ReadFile(state + "/sleeps")
	sleeps := strings.Fields(string(raw))
	if len(sleeps) == 0 {
		t.Error("the push never waited, so this shows nothing")
	}
	for _, s := range sleeps {
		if n, err := strconv.Atoi(s); err != nil || n < 1 || n > budget {
			t.Errorf("asked to sleep %s s of a %d s budget", s, budget)
		}
	}
	if raw, _ := os.ReadFile(state + "/cleanup"); string(raw) != "removing\n" {
		t.Errorf("the throwaway registry's removal must be tried, and given up on: %q", raw)
	}
}

// --expect-refs: the verdict holds only for the digests this run pushed. An older artifact of the
// same tag is signed and attested too, so nothing else tells it apart.
func TestVerifierBindsToThePushedArtifacts(t *testing.T) {
	requireTools(t)
	script := readRepoFile(t, "hack/verify-release-signatures.sh")
	args := []string{"--image", "svc", "--with-chart"}
	clean, err := runVerifier(script, "clean", "v1.18.0", args...)
	if err != nil {
		t.Fatalf("verifier: %v\n%s", err, clean)
	}
	var refs []string
	for _, m := range regexp.MustCompile(`(?m)^  ok    (\S+)  signature  (sha256:[0-9a-f]{64})`).FindAllStringSubmatch(clean, -1) {
		refs = append(refs, "ghcr.io/devicechain-io/"+m[1]+"@"+m[2])
	}
	if len(refs) != 3 {
		t.Fatalf("want svc and two charts, got %v", refs)
	}
	cmd := exec.Command("bash", "-c", verifierFixtures+`printf '%s' "$(sha "$(manifest extra)")"`)
	cmd.Env = append(os.Environ(), "CASE=clean", "VERSION=v1.18.0")
	digest, err := cmd.Output()
	if err != nil || !strings.HasPrefix(string(digest), "sha256:") {
		t.Fatalf("extra chart fixture: %v, digest %q", err, digest)
	}
	withExtra := append(slices.Clone(refs), "ghcr.io/devicechain-io/charts/extra@"+string(digest))
	older := func(ref string) string { return ref[:strings.Index(ref, "@")] + "@sha256:" + strings.Repeat("0", 64) }
	for _, tc := range []struct {
		name, want, defect string
		refs               []string
	}{
		{"exact", "Charts verified: 2\n", "clean", refs},
		{"older fleet chart", "FAIL  charts/devicechain-fleet  is not the artifact that was pushed", "clean", []string{refs[0], refs[1], older(refs[2])}},
		{"older image", "FAIL  svc  is not the artifact that was pushed", "clean", []string{older(refs[0]), refs[1], refs[2]}},
		{"a pushed image nobody checked", "FAIL  another-image  was pushed and not checked", "clean", append([]string{"ghcr.io/devicechain-io/another-image@sha256:" + strings.Repeat("1", 64)}, refs...)},
		{"a verified artifact nobody pushed", "FAIL  charts/devicechain-fleet  is not in the list of pushed artifacts", "clean", refs[:2]},
		{"two digests for one artifact", "names charts/devicechain-fleet twice", "clean", append([]string{older(refs[2])}, refs...)},
		{"another registry", "not a reference in", "clean", []string{"evil.io/svc@sha256:" + strings.Repeat("1", 64)}},
		{"empty", "names no artifact", "clean", nil},
		{"extra chart", "Charts verified: 3\n", "clean", withExtra},
		{"extra chart without a signature", "FAIL  charts/extra  signature rejected", "unsigned-extra", withExtra},
		{"extra chart without provenance", "FAIL  charts/extra  provenance rejected", "unattested-extra", withExtra},
	} {
		file := filepath.Join(t.TempDir(), "refs.txt")
		if err := os.WriteFile(file, []byte(strings.Join(append(tc.refs, ""), "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runVerifier(script, tc.defect, "v1.18.0", append(args, "--expect-refs", filepath.ToSlash(file))...)
		wantSuccess := strings.HasPrefix(tc.want, "Charts verified:")
		if (err == nil) != wantSuccess || !strings.Contains(out, tc.want) ||
			(strings.HasPrefix(tc.want, "FAIL") && !strings.Contains(out, " 1 check(s) FAILED")) {
			t.Errorf("%s: want %q, got %v\n%s", tc.name, tc.want, err, out)
		}
		if tc.name == "extra chart" && !strings.Contains(out, "  oci://"+withExtra[3]+"\n") {
			t.Errorf("the verdict must include the extra chart by digest\n%s", out)
		}
	}
}

// The release hands the verifier every reference its build jobs recorded, and the commit being
// released. The step is run against a stand-in verifier that prints what it was given.
func TestReleaseVerifiesWhatThisRunPushed(t *testing.T) {
	requireTools(t)
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				ID, If, Uses, Run string
				With              map[string]string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/release.yml")), &wf); err != nil {
		t.Fatal(err)
	}
	var run, into string
	for _, s := range wf.Jobs["verify-signatures"].Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.With["pattern"] == "ref-*" && s.With["merge-multiple"] == "" && s.If == "" {
			into = s.With["path"]
		}
		if s.ID == "verify" {
			run = s.Run
		}
	}
	const prefix = "${{ runner.temp }}/"
	if !strings.HasPrefix(into, prefix) || run == "" {
		t.Fatalf("verify-signatures must download every ref-* artifact under runner.temp before it verifies (path %q)", into)
	}
	stub := "#!/usr/bin/env bash\necho \"args: $*\"\nwhile [ $# -gt 0 ]; do if [ \"$1\" = --expect-refs ]; then cat \"$2\"; fi; shift; done\n"
	for _, downloaded := range []bool{true, false} {
		dir, temp := t.TempDir(), t.TempDir()
		write := func(path, body string) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write(filepath.Join(dir, "hack", "verify-release-signatures.sh"), stub)
		if downloaded {
			for _, name := range []string{"operator", "chart", "fleet-chart"} {
				write(filepath.Join(temp, strings.TrimPrefix(into, prefix), "ref-"+name, "ref.txt"), "reference of "+name+"\n")
			}
		}
		commit := strings.Repeat("c", 40)
		cmd := exec.Command("bash", "-e", "-c", run)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TAG=v1.18.0", "GITHUB_SHA="+commit, "RUNNER_TEMP="+filepath.ToSlash(temp))
		out, err := cmd.CombinedOutput()
		if !downloaded {
			if err == nil {
				t.Errorf("the step passed with no recorded reference\n%s", out)
			}
			continue
		}
		for _, want := range []string{"args: v1.18.0 ", "--source-digest " + commit, "reference of operator\n", "reference of chart\n", "reference of fleet-chart\n"} {
			if err != nil || !strings.Contains(string(out), want) {
				t.Errorf("the verifier was not given %q: %v\n%s", want, err, out)
			}
		}
	}
}

// The evidence pack of an older release: the tag's checkout supplies the image list and the commit,
// and this revision's verifier judges them. The release here is v1.10.0 as it shipped: its own
// script, which lists 20 images (no automation) and knows none of the options passed. The two
// checkouts are at different commits, so reading either thing from the wrong one shows.
func TestEvidencePackVerifiesAnOlderRelease(t *testing.T) {
	requireTools(t)
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				ID, Uses, Run, Shell string
				With                 map[string]string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/evidence-pack.yml")), &wf); err != nil {
		t.Fatal(err)
	}
	var run string
	checkouts := map[string]string{} // path -> ref
	for _, s := range wf.Jobs["pack"].Steps {
		if strings.HasPrefix(s.Uses, "actions/checkout@") {
			checkouts[s.With["path"]] = s.With["ref"]
		}
		if s.ID == "verify" && s.Shell == "bash" {
			run = s.Run
		}
	}
	const tools = "workflow-revision"
	if run == "" || !maps.Equal(checkouts, map[string]string{"": "${{ inputs.tag }}", tools: "${{ github.workflow_sha }}"}) {
		t.Fatalf("the pack must check out the tag, with its own revision beside it, and verify in a bash step; got %v", checkouts)
	}
	released := readRepoFile(t, "backend/k8s/functionalarea/testdata/verify-release-signatures-v1.10.0.sh.txt")
	list := exec.Command("bash", "-s", "--", "--list-images")
	list.Stdin = strings.NewReader(released)
	listed, err := list.Output()
	images := strings.Fields(string(listed))
	if err != nil || len(images) != 20 || slices.Contains(images, "automation") {
		t.Fatalf("the fixture is not v1.10.0's inventory: %v %v", err, images)
	}
	// An image that moved needs no full inventory to be refused.
	short := "#!/usr/bin/env bash\necho svc\n"
	fake := strings.Replace(verifierFixtures, "gh() {", `gh() { echo "$*" >>"$GH_CALLS"; gh_result "$@"; }
gh_result() {`, 1)
	for _, tc := range []struct {
		defect, tagged string
		ok             bool
	}{{"legacy", released, true}, {"image-moved", short, false}} {
		dir := t.TempDir()
		commits := map[string]string{}
		for _, checkout := range []struct{ path, script string }{
			{"", tc.tagged},
			{tools, "#!/usr/bin/env bash\n" + fake + readRepoFile(t, "hack/verify-release-signatures.sh")},
		} {
			root := filepath.Join(dir, checkout.path)
			if err := os.MkdirAll(filepath.Join(root, "hack"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "hack", "verify-release-signatures.sh"), []byte(checkout.script), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "-ec", `git init -q; git add hack
git -c user.name=test -c user.email=test@example.com -c commit.gpgsign=false commit -qm "$WHAT" >&2; git rev-parse HEAD`)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "WHAT=checkout "+checkout.path)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("git: %v", err)
			}
			commits[checkout.path] = strings.TrimSpace(string(out))
		}
		if commits[""] == commits[tools] {
			t.Fatal("the two checkouts must be at different commits")
		}
		calls := filepath.ToSlash(filepath.Join(dir, "gh-calls"))
		cmd := exec.Command("bash", "-eo", "pipefail", "-c", run)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TAG=v1.10.0", "VERSION=v1.10.0", "CASE="+tc.defect, "GH_CALLS="+calls)
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.ok {
			t.Fatalf("%s: %v\n%s", tc.defect, err, out)
		}
		if !tc.ok {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join(dir, "work", "attach", "release-signature-verification.txt"))
		asked, _ := os.ReadFile(calls)
		kept := string(raw)
		if !strings.Contains(kept, "skip  charts/devicechain-fleet is not part of v1.10.0\n") {
			t.Errorf("the kept verdict must say the fleet chart was not part of the release\n%s", kept)
		}
		_, verdict, _ := strings.Cut(kept, "Images verified: ")
		var got []string
		for _, m := range regexp.MustCompile(`(?m)^  (?:oci://)?ghcr\.io/devicechain-io/(\S+)@sha256:`).FindAllStringSubmatch(verdict, -1) {
			got = append(got, m[1])
		}
		if msgs := diffSets("v1.10.0", append(images, "charts/devicechain"), "the kept verdict", got); len(msgs) > 0 {
			t.Errorf("the pack must verify exactly what the release shipped: %v", msgs)
		}
		if n, all := strings.Count(string(asked), "--source-digest "+commits[""]), strings.Count(string(asked), "--source-digest "); n != 21 || all != 21 {
			t.Errorf("provenance must name the tag's commit for each of 20 images and the chart, got %d of %d\n%s", n, all, asked)
		}
	}
}

func TestReleaseIndexFetchSelectsOnlyImages(t *testing.T) {
	fetch := readRepoFile(t, "hack/fetch-release-indexes.sh")
	if !strings.Contains(fetch, `images="$(jq -er '.[] | select(.kind == "image") | .artifact' <<<"$SIGN")"`) ||
		!strings.Contains(fetch, `grep -Fxq -- "$artifact" <<<"$images" || continue`) {
		t.Error("fetch-release-indexes.sh must fetch only image entries from the signing inventory")
	}
}

// TestImageSetDiffCanFail is the contract test's negative control: a comparison that cannot
// report a difference passes forever. Each mutation must produce at least one message.
func TestImageSetDiffCanFail(t *testing.T) {
	base := []string{"a", "b", "operator", "frontend"}
	if msgs := diffSets("x", base, "y", append([]string(nil), base...)); len(msgs) != 0 {
		t.Fatalf("identical sets reported differences: %v", msgs)
	}
	for name, mutated := range map[string][]string{
		"missing":  {"a", "b", "operator"},
		"extra":    {"a", "b", "operator", "frontend", "ghost"},
		"renamed":  {"a", "b", "k8s", "frontend"},
		"emptied":  nil,
		"misspelt": {"a", "b", "operator", "frontned"},
	} {
		if msgs := diffSets("x", base, "y", mutated); len(msgs) == 0 {
			t.Errorf("%s: a changed set reported no difference", name)
		}
	}
	// The parsers must find what they claim to, or the comparison above compares nothing.
	if got := releaseWorkflowModules("      echo \"backend/k8s\"\n      echo \"backend/edge/dc-edge-agent\"\n"); len(got) != 2 {
		t.Errorf("guard-module parser found %v", got)
	}
	if got := moduleName("backend/edge/dc-edge-agent"); got != "dc-edge-agent" {
		t.Errorf("moduleName = %q", got)
	}
}
