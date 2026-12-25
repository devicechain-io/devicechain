// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/operator"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

// An upgrade over a release an earlier run left pending is refused before anything moves; a
// release whose latest revision settled, or no release at all, is not.
func TestUpgradeRefusesAPendingReleaseBeforeWriting(t *testing.T) {
	name := helmReleaseNameFor("i")
	revision := func(version int, status release.Status) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		return rel
	}
	for _, tc := range []struct {
		name    string
		rels    []*release.Release
		refused bool
	}{
		{"no release", nil, false},
		{"deployed", []*release.Release{revision(1, release.StatusDeployed)}, false},
		{"failed then deployed", []*release.Release{revision(1, release.StatusFailed), revision(2, release.StatusDeployed)}, false},
		{"pending upgrade", []*release.Release{revision(1, release.StatusDeployed), revision(2, release.StatusPendingUpgrade)}, true},
		{"pending rollback", []*release.Release{revision(2, release.StatusPendingRollback), revision(1, release.StatusSuperseded)}, true},
		{"pending install", []*release.Release{revision(1, release.StatusPendingInstall)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := inMemoryHelm(t, tc.rels...)
			restore := helmActionConfigFor
			t.Cleanup(func() { helmActionConfigFor = restore })
			helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
			stubKubeContexts(t, "")
			err := precheckPendingRelease(&State{Instance: "i"})
			if !tc.refused {
				if err != nil {
					t.Fatalf("precheck = %v, want no refusal", err)
				}
				return
			}
			// Every pending release gets the forward recovery; see TestPendingReleaseIsAlwaysRecoveredForward.
			if err == nil || !strings.Contains(err.Error(), "Recover forward") || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("precheck over a pending release = %v, want a refusal naming the forward recovery", err)
			}
		})
	}
}

// The precheck is the first thing Upgrade asks once the instance is read, ahead of every step
// that can write (area removal, the infrastructure plan and its local state, the v2 entry gate
// and the lock), and it is asked again under the lock.
func TestUpgradeAsksForAPendingReleaseBeforeAnyWrite(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nfunc Upgrade(")
	if start < 0 {
		t.Fatal("Upgrade not found")
	}
	body := src[start:]
	if end := strings.Index(body[1:], "\nfunc "); end > 0 {
		body = body[:end+1]
	}
	const call = "if err := precheckPendingRelease(st); err != nil {"
	check := strings.Index(body, "\n\t"+call)
	hydrate := strings.Index(body, "upgradeHydrateState(")
	if check < 0 || hydrate < 0 || check < hydrate {
		t.Fatalf("precheckPendingRelease is not asked at the top level of Upgrade after hydration (at %d, hydration at %d)", check, hydrate)
	}
	for _, later := range []string{"precheckV2Upgrade(", "beginAreaRemoval(", "precheckAreaChange(", "planUpgradeInfra(", "takeUpgradeClaim("} {
		at := strings.Index(body, later)
		if at < 0 {
			t.Fatalf("%s not found in Upgrade; this test's map of its writes is out of date", later)
		}
		if at < check {
			t.Errorf("%s comes before the pending-release check", later)
		}
	}
	claim := strings.Index(body, "takeUpgradeClaim(")
	if strings.Index(body, "planUpgradeInfra(") < claim {
		t.Error("infrastructure planning precedes the claim")
	}
	if again := strings.Index(body[claim:], call); again < 0 || strings.Index(body[claim:], "})") < again {
		t.Error("the pending-release check is not asked again inside the lock's recheck")
	}
}

// By behaviour: a pending release refuses the upgrade before the run touches the cluster or the
// disk. The v2 entry gate that would otherwise run first reads the cluster, so ANY action on the
// fakes, or any file under the state home, means the refusal came too late.
func TestAPendingReleaseRefusesTheUpgradeBeforeItTouchesAnything(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		t.Run(map[bool]string{true: "rehearsal", false: "apply"}[dryRun], func(t *testing.T) {
			name := helmReleaseNameFor("i")
			revision := func(version int, status release.Status) *release.Release {
				rel := deviceChainRelease(name, "i")
				rel.Version = version
				rel.Info = &release.Info{Status: status}
				return rel
			}
			cfg, _ := inMemoryHelm(t, revision(1, release.StatusDeployed), revision(2, release.StatusPendingUpgrade))
			restore := helmActionConfigFor
			t.Cleanup(func() { helmActionConfigFor = restore })
			helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
			typed := kubefake.NewSimpleClientset()
			dyn := dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme())
			st := &State{Instance: "i", ImageVersion: "v2.0.0", ImageRegistry: DefaultImageRegistry, Values: map[string]string{}}
			runBridgeUpgradeToEntry(t, dyn, typed, st)
			home := os.Getenv("HOME")
			before := filesUnder(t, home)
			err := Upgrade(t.Context(), localProvider{}, UpgradeOptions{
				Options:      Options{Instance: "i", KubeContext: testKubeContext, DryRun: dryRun},
				DcctlVersion: "2.0.0",
			})
			if err == nil || !strings.Contains(err.Error(), "Recover forward") {
				t.Fatalf("upgrade over a pending release = %v, want the forward-recovery refusal", err)
			}
			if a := typed.Actions(); len(a) != 0 {
				t.Errorf("the refused upgrade made %d typed-client calls first, e.g. %s %s", len(a), a[0].GetVerb(), a[0].GetResource().Resource)
			}
			// Looking for an unfinished v2 pause reads the Instance.
			if a := dyn.Actions(); len(a) != 1 || !a[0].Matches("get", "instances") {
				t.Errorf("the refused upgrade made other dynamic-client calls first: %v", a)
			}
			if after := filesUnder(t, home); !reflect.DeepEqual(before, after) {
				t.Errorf("the refused upgrade wrote under the state home:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// filesUnder is every path under root with what it holds (a directory holds ""), so a run that
// REWRITES a file in place is seen as surely as one that adds or removes one.
func filesUnder(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if root == "" {
		t.Fatal("no HOME to watch")
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[path] = ""
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A run that lost the cluster lock while it wrote the release's credentials and configuration
// does not submit the release.
func TestApplyReleaseAsksTheLockBeforeSubmitting(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	c := uidAssigningClientset()
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ensureAreaDatabaseSecrets(ctx, c, st, need.Areas); err != nil {
		t.Fatal(err)
	}
	mintPurgeSecret(t, c, st)
	vals, doc, err := releaseValues(ctx, shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the earlier credential creation fence out of this submission test.
	if err := ensureAreaMintSecrets(ctx, c, st); err != nil {
		t.Fatal(err)
	}
	st.Claim = lostClaim(t)
	submitted := false
	err = applyRelease(ctx, c, st, nil, nil, set, vals, func(context.Context, map[string]interface{}) error {
		submitted = true
		return nil
	})
	if submitted || err == nil || !strings.Contains(err.Error(), "stopping before submitting the release") {
		t.Fatalf("a run without the lock: submitted=%v, err=%v", submitted, err)
	}
}

// stubKubeContexts stands in for the kubeconfig's current context, so no test reads the developer's.
func stubKubeContexts(t *testing.T, current string) {
	t.Helper()
	restore := kubeContextsFor
	t.Cleanup(func() { kubeContextsFor = restore })
	kubeContextsFor = func() ([]string, string, error) { return []string{current}, current, nil }
}

// Every pending release is recovered FORWARD, whatever its history says: a rollback across v1.17
// brings back the old notification-management rollout settings while the database may already have
// moved, and the release notes forbid both `helm rollback` and `--atomic` for a stalled upgrade.
// No history, however old its endpoints look, earns rollback advice — a revision does not reliably
// say which release it runs, so there is nothing to compare.
//
// The revisions are shaped as dcctl writes them: the EMBEDDED chart (appVersion "0.0.1") with the
// release in the image.tag value, plus a packaged chart stamped with --app-version and an area
// running an image of its own.
func TestPendingReleaseIsAlwaysRecoveredForward(t *testing.T) {
	name := helmReleaseNameFor("i")
	dcctl := func(version int, status release.Status, tag string) *release.Release {
		ch, err := loadEmbeddedChart()
		if err != nil {
			t.Fatal(err)
		}
		cfg := map[string]interface{}{"instance": map[string]interface{}{"id": "i"}}
		if tag != "" {
			cfg["image"] = map[string]interface{}{"registry": DefaultImageRegistry, "tag": tag}
		}
		return &release.Release{Name: name, Version: version, Namespace: helmReleaseNamespace,
			Info: &release.Info{Status: status}, Chart: ch, Config: cfg}
	}
	packaged := func(version int, status release.Status, app string) *release.Release {
		rel := dcctl(version, status, "")
		rel.Chart.Metadata.AppVersion = app
		return rel
	}
	ownImage := func(rel *release.Release, image string) *release.Release {
		rel.Config["functionalAreas"] = map[string]interface{}{"notification-management": map[string]interface{}{"image": image}}
		return rel
	}
	const (
		deployed   = release.StatusDeployed
		superseded = release.StatusSuperseded
		failed     = release.StatusFailed
		pending    = release.StatusPendingUpgrade
	)
	for _, tc := range []struct {
		name string
		rels []*release.Release
	}{
		{"dcctl v1.16 to v1.17", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, pending, "v1.17.0")}},
		{"dcctl v1.16 to a v1.17 rc", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, pending, "v1.17.0-rc.1")}},
		{"a failed v1.17 try, then a pending retry", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0"), dcctl(3, pending, "v1.17.0")}},
		{"pre-v1.17 endpoints around a failed v1.17 try", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0"), dcctl(3, pending, "v1.16.4")}},
		{"an area on an image of its own", []*release.Release{dcctl(1, deployed, "v1.16.3"), ownImage(dcctl(2, pending, "v1.16.3"), DefaultImageRegistry+"/notification-management:v1.17.0-rc.1")}},
		{"an area pinned by digest only", []*release.Release{dcctl(1, deployed, "v1.16.3"), ownImage(dcctl(2, pending, "v1.16.3"), DefaultImageRegistry+"/notification-management@sha256:0123")}},
		{"a pending rollback over a failed v1.17 try", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0-rc.1"), dcctl(3, release.StatusPendingRollback, "v1.16.3")}},
		{"v1.17 to v1.17", []*release.Release{dcctl(1, superseded, "v1.16.3"), dcctl(2, deployed, "v1.17.0"), dcctl(3, pending, "v1.17.1")}},
		{"v1.17 to v2", []*release.Release{dcctl(1, deployed, "v1.17.0"), dcctl(2, pending, "v2.0.0")}},
		{"dcctl v1.15 to v1.16", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "v1.16.0")}},
		{"a digest-pinned tag", []*release.Release{dcctl(1, deployed, "v1.15.0@sha256:0123"), dcctl(2, pending, "v1.16.0@sha256:4567")}},
		{"versions not recorded", []*release.Release{dcctl(1, deployed, ""), dcctl(2, pending, "")}},
		{"a local build's tag", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "dev")}},
		{"no settled predecessor", []*release.Release{dcctl(1, failed, "v1.15.0"), dcctl(2, pending, "v1.16.0")}},
		{"packaged v1.15 to v1.16", []*release.Release{packaged(1, superseded, "v1.14.0"), packaged(2, deployed, "v1.15.0"), packaged(3, pending, "v1.16.0")}},
		{"packaged v1.16 to v1.17", []*release.Release{packaged(1, deployed, "v1.16.3"), packaged(2, pending, "v1.17.0")}},
		{"a first install", []*release.Release{dcctl(1, release.StatusPendingInstall, "v1.16.0")}},
		{"a pending rollback", []*release.Release{dcctl(1, superseded, "v1.15.0"), dcctl(2, deployed, "v1.16.0"), dcctl(3, release.StatusPendingRollback, "v1.15.0")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := inMemoryHelm(t, tc.rels...)
			restore := helmActionConfigFor
			t.Cleanup(func() { helmActionConfigFor = restore })
			helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
			stubKubeContexts(t, "the-operators-current-context")
			err := precheckPendingRelease(&State{Instance: "i", KubeContext: "kind-i"})
			if err == nil {
				t.Fatal("a pending release was not refused")
			}
			msg := err.Error()
			stuck := tc.rels[len(tc.rels)-1].Version
			for _, want := range []string{
				fmt.Sprintf("at revision %d", stuck),
				"Recover forward",
				"Make sure no other dcctl run is applying it",
				fmt.Sprintf("`kubectl --context=kind-i -n default delete secret sh.helm.release.v1.%s.v%d`", name, stuck),
				"rerun the dcctl command you ran (upgrade, enable-area or disable-area) with the same arguments and flags",
				"Nothing has been changed",
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal lacks %q: %s", want, msg)
				}
			}
			// It may NAME the two commands only to forbid them: every mention is the prohibition itself.
			if strings.Count(msg, "helm rollback") != 1 || strings.Count(msg, "Do NOT run `helm rollback`") != 1 {
				t.Errorf("refusal mentions `helm rollback` other than to forbid it: %s", msg)
			}
			if strings.Count(msg, "--atomic") != 1 || strings.Count(msg, "do not use `--atomic`") != 1 {
				t.Errorf("refusal mentions `--atomic` other than to forbid it: %s", msg)
			}
			if strings.Contains(msg, "roll it back") || strings.Contains(msg, "--kube-context") {
				t.Errorf("refusal advises a rollback: %s", msg)
			}
		})
	}
}

// With no --kube-context the printed command still names the cluster dcctl read: the kubeconfig's
// current context at the time it read the history, not whatever the operator's shell points at
// later. A context that cannot be named, or is not paste-safe, prints NO command at all: an
// instruction in words, never a bare command and never a quoted one.
func TestPendingRecoveryNamesTheContextItReadTheReleaseThrough(t *testing.T) {
	name := helmReleaseNameFor("i")
	secret := fmt.Sprintf("sh.helm.release.v1.%s.v2", name)
	revision := func(version int, status release.Status) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		return rel
	}
	cfg, _ := inMemoryHelm(t, revision(1, release.StatusDeployed), revision(2, release.StatusPendingUpgrade))
	restore := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = restore })
	restoreContexts := kubeContextsFor
	t.Cleanup(func() { kubeContextsFor = restoreContexts })
	command := func(ctx string) string {
		return "`kubectl --context=" + ctx + " -n default delete secret " + secret + "`"
	}
	const noCommand = ""
	for _, tc := range []struct {
		name, given, current string
		lookupErr            error
		want                 string // the command printed; noCommand when none may be
	}{
		{"the current context", "", "ctx-a", nil, command("ctx-a")},
		{"the given context wins", "kind-i", "ctx-a", nil, command("kind-i")},
		{"an AKS-style context", "aks:prod-1", "", nil, command("aks:prod-1")},
		{"an EKS ARN, which Git bash may rewrite", "arn:aws:eks:us-east-1:1:cluster/prod", "", nil, noCommand},
		{"an OpenShift context, which Git bash may rewrite", "default/api-c-example-com:6443/kube:admin", "", nil, noCommand},
		{"a leading slash Git bash turns into a path", "/prod", "", nil, noCommand},
		{"a user@cluster context", "admin@kubernetes", "", nil, command("admin@kubernetes")},
		{"a name that looks like a flag", "--server", "", nil, command("--server")},
		{"a name with a space", "my cluster", "", nil, noCommand},
		{"a command in the name", "x;rm -rf ~ $(id) `id`", "", nil, noCommand},
		{"a name with an equals sign", "--server=https://elsewhere", "", nil, noCommand},
		{"PowerShell's array and splat characters", "@a,b", "", nil, noCommand},
		{"a double quote PowerShell 5.1 strips", "p\"rod\"", "", nil, noCommand},
		{"a single quote", "it's", "", nil, noCommand},
		{"a typographic quote", "it\u2019s", "", nil, noCommand},
		{"a low single quote PowerShell reads as a quote", "a\u201a;Write-Output x;#", "", nil, noCommand},
		{"a newline", "ctx\nrm -rf ~", "", nil, noCommand},
		{"an escape sequence", "ctx\x1b[2J", "", nil, noCommand},
		{"no current context", "", "", nil, noCommand},
		{"an unreadable kubeconfig", "", "ctx-a", errors.New("unreadable"), noCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.current
			kubeContextsFor = func() ([]string, string, error) { return nil, current, tc.lookupErr }
			var readThrough []string
			helmActionConfigFor = func(kubeContext string) (*action.Configuration, error) {
				readThrough = append(readThrough, kubeContext)
				// The current context moves while the history is read: the printed command must
				// still name the one the history was read through.
				current = "moved-meanwhile"
				return cfg, nil
			}
			err := precheckPendingRelease(&State{Instance: "i", KubeContext: tc.given})
			if err == nil {
				t.Fatal("a pending release was not refused")
			}
			msg := err.Error()
			wantRead := tc.given
			if wantRead == "" && tc.lookupErr == nil {
				wantRead = tc.current
			}
			if !reflect.DeepEqual(readThrough, []string{wantRead}) {
				t.Errorf("history read through %q, want once through %q", readThrough, wantRead)
			}
			if strings.Contains(msg, "moved-meanwhile") {
				t.Errorf("refusal names the context the kubeconfig moved to after the read: %s", msg)
			}
			if tc.want != noCommand {
				if !strings.Contains(msg, tc.want) {
					t.Errorf("refusal lacks %q: %s", tc.want, msg)
				}
				return
			}
			if strings.Contains(msg, "`kubectl") {
				t.Errorf("refusal prints a kubectl command for a context it cannot print safely: %s", msg)
			}
			if !strings.Contains(msg, "so no command is printed") || !strings.Contains(msg, strconv.Quote(secret)) {
				t.Errorf("refusal does not say in words what to delete: %s", msg)
			}
		})
	}
}

// pasteSafeArg is an ALLOWLIST: every ASCII printable character and a sample of Unicode is
// judged, and only letters, digits and - _ . : / @ pass. Everything a shell quotes, expands,
// splits, comments or redirects on (quotes of every kind included) fails it.
func TestPasteSafeArgIsAnAllowlist(t *testing.T) {
	allowed := "-_.:@"
	for r := rune(0); r < 0x80; r++ {
		want := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(allowed, r)
		if got := pasteSafeArg("a" + string(r) + "b"); got != want {
			t.Errorf("pasteSafeArg(%q) = %v, want %v", "a"+string(r)+"b", got, want)
		}
	}
	for _, s := range []string{"/", "\"", "'", "`", "$", ";", "&", "|", "\n", "\r", "\t", " ", ",", "#", "%", "<", ">", "(", "{", "~", "*", "?", "!", "=", "+", "\\",
		"\u2018", "\u2019", "\u201a", "\u201b", "\u201c", "\u201d", "\u201e", "\u00a0", "\u2028", "\u202e", "\u0430", "\u3000", "\u00e9"} {
		if pasteSafeArg("ctx" + s + "x") {
			t.Errorf("pasteSafeArg accepts %q", s)
		}
	}
	if pasteSafeArg("") {
		t.Error("pasteSafeArg accepts the empty string")
	}
	for _, s := range []string{"-n", "@x", ".x", "/x", ":x", "_x", ""} {
		if pasteSafeWord(s) {
			t.Errorf("pasteSafeWord accepts %q, which does not start with a letter or digit", s)
		}
	}
	if !pasteSafeWord("default") || !pasteSafeWord("sh.helm.release.v1.dc-i.v2") {
		t.Error("pasteSafeWord refuses dcctl's own namespace or secret name")
	}
}

// argvEchoEnv makes this package's test binary print each argument it was started with, one per
// line, and exit (see TestMain): a NATIVE program, which is what kubectl is to a shell, so the
// round trip below sees every rewrite a shell makes on the way to one.
const argvEchoEnv = "DC_TEST_ARGV_ECHO"

// The printed command, pasted into a real shell, reaches a native program as exactly the
// arguments it names: a POSIX shell always (CI has one; on Windows it is Git for Windows' bash,
// with its path conversion ON, as an operator has it), and PowerShell (Windows PowerShell 5.1 or
// pwsh) where it is installed. 5.1 strips quotes; Git's bash rewrites what looks like a path.
func TestPrintedRecoveryCommandSurvivesARealShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("no POSIX shell to paste into: %v", err)
		}
		t.Skip("no sh on this Windows box")
	}
	echoBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Ordinary shell settings: nothing that turns a shell's own argument rewriting off.
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "MSYS2_ARG_CONV_EXCL=") && !strings.HasPrefix(kv, "MSYS_NO_PATHCONV=") {
			env = append(env, kv)
		}
	}
	env = append(env, argvEchoEnv+"=1", "DC_ECHO_BIN="+echoBin)
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = env
		got, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return strings.ReplaceAll(string(got), "\r\n", "\n")
	}
	// The shell reads the pasted line itself, as it reads a paste, and starts the program.
	viaSh := func(args string) string { return run(sh, "-c", `"$DC_ECHO_BIN" `+args) }
	var powershell string
	for _, ps := range []string{"powershell.exe", "pwsh"} {
		if p, err := exec.LookPath(ps); err == nil {
			powershell = p
			break
		}
	}
	viaPowerShell := func(args string) string {
		return run(powershell, "-NoProfile", "-NonInteractive", "-Command", "& $env:DC_ECHO_BIN "+args)
	}

	// The harness can see a rewrite: on Windows, Git's bash turns a leading slash into a path.
	if runtime.GOOS == "windows" {
		if got := viaSh("--context=/prod"); got == "[--context=/prod]\n" {
			t.Fatalf("this sh passed --context=/prod through untouched, so it cannot show Git bash's path conversion: %q", got)
		}
	}

	name := helmReleaseNameFor("i")
	secret := fmt.Sprintf("sh.helm.release.v1.%s.v2", name)
	rel := deviceChainRelease(name, "i")
	rel.Version, rel.Info = 2, &release.Info{Status: release.StatusPendingUpgrade}
	cfg, _ := inMemoryHelm(t, rel)
	restore := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = restore })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	stubKubeContexts(t, "")
	for _, ctx := range []string{"kind-i", "admin@kubernetes", "--server", "gke_p_us-central1-a_c", "aks:prod-1",
		"a@b:c", "C:x", "1e5", "a.b"} {
		t.Run(ctx, func(t *testing.T) {
			err := precheckPendingRelease(&State{Instance: "i", KubeContext: ctx})
			if err == nil {
				t.Fatal("a pending release was not refused")
			}
			msg := err.Error()
			start := strings.Index(msg, "`kubectl ")
			if start < 0 {
				t.Fatalf("no command printed for %q: %s", ctx, msg)
			}
			end := strings.Index(msg[start+1:], "`")
			args := strings.TrimPrefix(msg[start+1:start+1+end], "kubectl ")
			want := fmt.Sprintf("[--context=%s]\n[-n]\n[default]\n[delete]\n[secret]\n[%s]\n", ctx, secret)
			if got := viaSh(args); got != want {
				t.Errorf("pasted into %s, %q arrives as\n%s\nwant\n%s", sh, args, got, want)
			}
			if powershell == "" {
				return
			}
			if got := viaPowerShell(args); got != want {
				t.Errorf("pasted into %s, %q arrives as\n%s\nwant\n%s", powershell, args, got, want)
			}
		})
	}
}

// 🔴 A RELEASE THAT GOES PENDING WHILE THE LOCK IS BEING TAKEN is caught under the lock, on both
// paths that take one: the upgrade's own claim and the settled disable-area's separate claim,
// which never reaches the upgrade's. The deployed->pending transition is planted INSIDE the lock
// acquisition, after Upgrade's first check passed, so only the under-lock recheck can see it; the
// lock is given back and nothing but the Lease is written.
func TestAReleaseThatGoesPendingDuringTheLockIsCaughtUnderIt(t *testing.T) {
	plantPendingOnAcquire := func(t *testing.T, typed kubernetes.Interface, ns string, store *action.Configuration, from int) {
		t.Helper()
		oldClients, oldAcquire, oldRequire := claimClientsFor, acquireClaimFor, requireOperatorFor
		t.Cleanup(func() { claimClientsFor, acquireClaimFor, requireOperatorFor = oldClients, oldAcquire, oldRequire })
		requireOperatorFor = func(context.Context, string, string, string) error { return nil }
		claimClientsFor = func(string) (string, kubernetes.Interface, error) { return ns, typed, nil }
		acquireClaimFor = func(ctx context.Context, kube kubernetes.Interface, ns, name, kubeContext string) (*Claim, error) {
			claim, err := AcquireClaim(ctx, kube, ns, name, kubeContext)
			if err != nil {
				return nil, err
			}
			rel := deviceChainRelease(helmReleaseNameFor("i"), "i")
			rel.Version, rel.Info = from+1, &release.Info{Status: release.StatusPendingUpgrade}
			if err := store.Releases.Create(rel); err != nil {
				t.Fatal(err)
			}
			return claim, nil
		}
	}
	assertOnlyTheLease := func(t *testing.T, typed *kubefake.Clientset, ns string) {
		t.Helper()
		for _, a := range typed.Actions() {
			if v := a.GetVerb(); v != "get" && v != "list" && a.GetResource().Resource != "leases" {
				t.Errorf("the refused run performed %s on %s", v, a.GetResource().Resource)
			}
		}
		if _, err := typed.CoordinationV1().Leases(ns).Get(t.Context(), claimLeaseName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("the refused run did not give the cluster lock back: %v", err)
		}
	}

	for _, planned := range []bool{false, true} {
		t.Run(map[bool]string{false: "skip infrastructure", true: "with infrastructure"}[planned], func(t *testing.T) {
			testPendingDuringTheUpgradeLock(t, planned, plantPendingOnAcquire, assertOnlyTheLease)
		})
	}

	t.Run("settled disable-area", func(t *testing.T) {
		const ns = "devicechain-system"
		typed := kubefake.NewSimpleClientset()
		cfg, _ := inMemoryHelm(t, func() *release.Release {
			rel := deviceChainRelease(helmReleaseNameFor("i"), "i")
			rel.Version, rel.Info = 3, &release.Info{Status: release.StatusDeployed}
			return rel
		}())
		restore := helmActionConfigFor
		t.Cleanup(func() { helmActionConfigFor = restore })
		helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
		st := &State{Instance: "i", KubeContext: testKubeContext, AreaChange: &AreaChange{Removed: "automation", Settled: true}}
		// Upgrade's first check, before the lock: the release is deployed, so it passes.
		if err := precheckPendingRelease(st); err != nil {
			t.Fatalf("the first check refused a deployed release: %v", err)
		}
		plantPendingOnAcquire(t, typed, ns, cfg, 3)
		finished, err := runSettledAreaRemoval(t.Context(), st, typed,
			func(ctx context.Context) (*Claim, error) {
				return takeSettledRemovalClaim(ctx, testKubeContext, st, localProvider{}, ClusterBinding{KubeContext: testKubeContext})
			},
			func(context.Context) (*v1beta1.Instance, error) {
				t.Fatal("the settled removal went on to read the declaration under a lock it should have given back")
				return nil, nil
			})
		if !finished || err == nil || !strings.Contains(err.Error(), "Recover forward") || !strings.Contains(err.Error(), "at revision 4") {
			t.Fatalf("settled removal over a release that went pending during the lock = %v, %v; want the forward-recovery refusal", finished, err)
		}
		assertOnlyTheLease(t, typed, ns)
	})
}

// The namespace and the stuck revision come from what dcctl controls and from the revision NUMBERS,
// never from the record's own fields or the order the driver returns them in: a record carrying
// another namespace, or none, still prints dcctl's release namespace, and the highest revision is
// the stuck one wherever it sits in the history.
func TestPendingRecoveryNamesDcctlsNamespaceAndTheHighestRevision(t *testing.T) {
	name := helmReleaseNameFor("i")
	revision := func(version int, status release.Status, namespace string) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		rel.Namespace = namespace
		return rel
	}
	for _, tc := range []struct {
		name string
		rels []*release.Release
		want string
	}{
		{"a record carrying another namespace", []*release.Release{revision(1, release.StatusDeployed, helmReleaseNamespace), revision(2, release.StatusPendingUpgrade, "elsewhere; rm -rf ~")},
			fmt.Sprintf("`kubectl --context=kind-i -n default delete secret sh.helm.release.v1.%s.v2`", name)},
		{"a record carrying no namespace", []*release.Release{revision(1, release.StatusDeployed, helmReleaseNamespace), revision(2, release.StatusPendingUpgrade, "")},
			fmt.Sprintf("`kubectl --context=kind-i -n default delete secret sh.helm.release.v1.%s.v2`", name)},
		{"the stuck revision stored first", []*release.Release{revision(12, release.StatusPendingUpgrade, helmReleaseNamespace), revision(3, release.StatusSuperseded, helmReleaseNamespace), revision(11, release.StatusDeployed, helmReleaseNamespace)},
			fmt.Sprintf("`kubectl --context=kind-i -n default delete secret sh.helm.release.v1.%s.v12`", name)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := inMemoryHelm(t, tc.rels...)
			restore := helmActionConfigFor
			t.Cleanup(func() { helmActionConfigFor = restore })
			helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
			stubKubeContexts(t, "")
			err := precheckPendingRelease(&State{Instance: "i", KubeContext: "kind-i"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal lacks %q: %v", tc.want, err)
			}
			if err != nil && strings.Contains(err.Error(), "elsewhere") {
				t.Errorf("refusal printed the record's own namespace: %v", err)
			}
		})
	}
}

// testPendingDuringTheUpgradeLock runs Upgrade with a release that goes pending inside the lock
// acquisition. Even with infrastructure enabled the refusal must precede local writes.
func testPendingDuringTheUpgradeLock(t *testing.T, planned bool,
	plantPendingOnAcquire func(*testing.T, kubernetes.Interface, string, *action.Configuration, int),
	assertOnlyTheLease func(*testing.T, *kubefake.Clientset, string),
) {
	dyn, typed, st, ns, _ := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD())
	st.Values = compactState(true).Values
	st.Compact, st.NoTLS, st.NoMonitoring, st.SkipInfrastructure = true, true, true, !planned
	st.LiveVolumes.JetStream = "100Gi"
	rec := aCompleteInstall()
	rec.Outputs.Rdb.MaxConnections = 1000
	if err := writeInstalled(t.Context(), typed, rec, installClock); err != nil {
		t.Fatal(err)
	}
	st.ClusterUID = testClusterUID
	var err error
	if st.Install, err = readInstallRecord(t.Context(), typed, testClusterUID); err != nil {
		t.Fatal(err)
	}
	runBridgeUpgradeToEntry(t, dyn, typed, st)
	stubMajorPauseProbe(t, nil)
	store, err := helmActionConfigFor("")
	if err != nil {
		t.Fatal(err)
	}
	plantPendingOnAcquire(t, typed, ns, store, 7)
	home := os.Getenv("HOME")
	before := filesUnder(t, home)
	rootdir := filepath.Join(home, "planned-infra-root")
	plannedCalls := 0
	oldPlan := planUpgradeInfra
	t.Cleanup(func() { planUpgradeInfra = oldPlan })
	planUpgradeInfra = func(_ context.Context, st *State) (*upgradeInfraPlan, error) {
		plannedCalls++
		if err := os.MkdirAll(rootdir, 0o700); err != nil {
			return nil, err
		}
		planPath := filepath.Join(rootdir, "upgrade.tfplan")
		if err := os.WriteFile(planPath, []byte("plan"), 0o600); err != nil {
			return nil, err
		}
		return &upgradeInfraPlan{rootdir: rootdir, planPath: planPath, instance: st.Instance}, nil
	}
	typed.ClearActions()
	err = Upgrade(t.Context(), localProvider{}, UpgradeOptions{
		Options:      Options{Instance: st.Instance, KubeContext: testKubeContext, ImageVersion: st.ImageVersion},
		DcctlVersion: "2.0.0", AllowSkippedMinor: true, SkipInfrastructure: !planned, AcceptMajorPause: true,
	})
	if err == nil || !strings.Contains(err.Error(), "Recover forward") || !strings.Contains(err.Error(), "at revision 8") {
		t.Fatalf("upgrade over a release that went pending during the lock = %v, want the forward-recovery refusal", err)
	}
	assertV2EntryReadOnly(t, dyn.Actions())
	assertOnlyTheLease(t, typed, ns)
	if plannedCalls != 0 {
		t.Errorf("planned infrastructure %d times before the lock recheck passed", plannedCalls)
	}
	if !strings.Contains(err.Error(), "Nothing has been changed") {
		t.Errorf("refusal before planning: %v", err)
	}
	if after := filesUnder(t, home); !reflect.DeepEqual(before, after) {
		t.Error("the refused upgrade wrote under the state home")
	}
}

func TestInstallRefusesPendingDeviceChainRelease(t *testing.T) {
	withLocalClusterState(t, testClusterUID)
	stubIdentifyCluster(t, testClusterUID, nil)
	dyn, typed := installedCluster(t)
	stubInstallClients(t, dyn, typed)
	store := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(helmReleaseNamespace)))
	add := func(rel *release.Release, version int, status release.Status) {
		t.Helper()
		rel.Version, rel.Info.Status = version, status
		if err := store.Create(rel); err != nil {
			t.Fatal(err)
		}
	}
	foreign := deviceChainRelease("dc-other", "other")
	foreign.Chart = chartNamed("another-chart")
	add(foreign, 1, release.StatusPendingInstall)
	add(deviceChainRelease("dc-old", "old"), 1, release.StatusPendingInstall)
	add(deviceChainRelease("dc-old", "old"), 2, release.StatusDeployed)
	if _, err := dryRunInstall(t, InstallOptions{}); err != nil {
		t.Fatalf("an unrelated chart or old revision blocked install: %v", err)
	}
	add(deviceChainRelease("dc-prod", "prod"), 1, release.StatusPendingInstall)
	typed.ClearActions()
	dyn.ClearActions()
	st, settings := reinstallState()
	st.KubeContext = "dead"
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	st.OperatorNamespace = ns
	_, _, applyErr := connectAndRefuse(t.Context(), st, settings, localClusterStateExists)
	if applyErr == nil || !strings.Contains(applyErr.Error(), "Recover forward") {
		t.Errorf("install accepted a pending first revision: %v", applyErr)
	}
	out, err := dryRunInstall(t, InstallOptions{})
	if err == nil || strings.Contains(out, wouldInstallOperator) {
		t.Fatalf("install rehearsed over a pending first revision: %v\n%s", err, out)
	}
	for _, want := range []string{"pending-install", "Recover forward", "Do NOT run `helm rollback`", "do not use `--atomic`", "dcctl install",
		"kubectl --context=dead -n default delete secret sh.helm.release.v1.dc-prod.v1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	if writes := writesOn(actionsOf(typed, dyn)); len(writes) != 0 {
		t.Errorf("install wrote before refusing: %v", writes)
	}
	assertNoClusterRecord(t, testClusterUID)
}

func TestOperatorOutputKeepsContextOnOneLine(t *testing.T) {
	const ctx = "prod\nFORGED\r\x1b[31m"
	for _, source := range []BindingSource{BindingFromFlag, BindingFromRecord, BindingConflict, BindingGuessed} {
		for _, cluster := range []string{"", "prod"} {
			got := captureOutput(t, func() {
				announceBinding(ClusterBinding{Cluster: cluster, KubeContext: ctx}, source, "i")
			})
			if strings.Contains(got, ctx) || !strings.Contains(got, strconv.Quote(ctx)) {
				t.Errorf("binding %v on %q: %q", source, cluster, got)
			}
		}
	}
	got := captureOutput(t, func() { announceUpgradeContext(ctx) })
	if strings.Contains(got, ctx) || !strings.Contains(got, strconv.Quote(ctx)) {
		t.Errorf("upgrade context: %q", got)
	}
	msg := (&ClaimHeldError{KubeContext: ctx, LooksStale: true}).Error()
	if strings.Contains(msg, ctx) || !strings.Contains(msg, strconv.Quote(ctx)) || strings.Contains(msg, "reclaim --kube-context ") {
		t.Errorf("unsafe reclaim advice: %q", msg)
	}
}
