// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// An extraSecrets entry that would overwrite a copy dcctl staged of the instance configuration
// is refused from the live Secret, before the first write: the chart refuses it too, but only in
// the release, after dcctl has written the credentials and the configuration. An operator Secret
// of the same shape (unlabelled), one not in the cluster, and a name only starting like a copy
// pass; a read the API refuses is an error, never a pass.
func TestRefuseStagedMountCopyWrites(t *testing.T) {
	const instance = "acme"
	ns := InstanceNamespace(instance)
	staged := instanceConfigMountSecretName(instance, strings.Repeat("a", 64))
	operator := instanceConfigMountSecretName(instance, strings.Repeat("b", 64))
	absent := instanceConfigMountSecretName(instance, strings.Repeat("c", 64))
	live := func(name string, labels map[string]string) runtime.Object {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels}}
	}
	vals := func(names ...string) map[string]interface{} {
		var entries []interface{}
		for _, n := range names {
			entries = append(entries, map[string]interface{}{"name": n, "stringData": map[string]interface{}{"k": "v"}})
		}
		return map[string]interface{}{"extraSecrets": entries}
	}
	objects := []runtime.Object{
		live(staged, map[string]string{instanceConfigMountLabel: "true"}),
		live(operator, nil),
		live("dci-acme-config-mount-monitoring", map[string]string{instanceConfigMountLabel: "true"}),
	}
	for _, tc := range []struct {
		name   string
		vals   map[string]interface{}
		refuse string
	}{
		{"a staged copy", vals("operator-credential", staged), "extraSecrets cannot write the reserved Secret " + staged},
		{"an operator Secret of the shape", vals(operator), ""},
		{"not in the cluster", vals(absent), ""},
		{"a name only starting like a copy", vals("dci-acme-config-mount-monitoring"), ""},
		{"no extraSecrets", map[string]interface{}{}, ""},
		{"the root key Secret", vals(rootKeySecretName(instance)), "extraSecrets cannot write the reserved Secret " + rootKeySecretName(instance)},
		{"the instance config Secret", vals(instanceConfigSecretName(instance)), "extraSecrets cannot write the reserved Secret " + instanceConfigSecretName(instance)},
		{"device-management's preflight document", vals("dci-" + instance + "-config-device-management-migrate"),
			"extraSecrets cannot write the reserved Secret dci-" + instance + "-config-device-management-migrate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewSimpleClientset(objects...)
			err := refuseStagedMountCopyWrites(t.Context(), c, instance, tc.vals)
			if tc.refuse == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refuse) || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("want the refusal %q, got %v", tc.refuse, err)
			}
		})
	}
	t.Run("the read fails", func(t *testing.T) {
		c := fake.NewSimpleClientset(objects...)
		c.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("planted failure")
		})
		if err := refuseStagedMountCopyWrites(t.Context(), c, instance, vals(operator)); err == nil || !strings.Contains(err.Error(), "planted failure") {
			t.Fatalf("a failed read was not an error: %v", err)
		}
	})
}

// helmInstall makes that check before its first write to the cluster: before it creates the
// namespace, takes over a chart-written Secret, or writes any credential or configuration
// (applyRelease). A check made after them would refuse with the writes already done.
func TestHelmInstallRefusesStagedCopyWritesBeforeAnyWrite(t *testing.T) {
	raw, err := os.ReadFile("helm.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nfunc helmInstall(")
	if start < 0 {
		t.Fatal("helmInstall not found")
	}
	end := strings.Index(src[start+1:], "\n}\n")
	body := src[start : start+1+end]
	check := strings.Index(body, "refuseStagedMountCopyWrites(ctx, typed, st.Instance, vals)")
	if check < 0 {
		t.Fatal("helmInstall does not call refuseStagedMountCopyWrites")
	}
	for _, write := range []string{"ensureNamespaceForRelease(", "adoptChartWrittenSecret(", "applyRelease("} {
		at := strings.Index(body, write)
		if at < 0 {
			t.Fatalf("helmInstall no longer calls %s: re-check this test's premise", write)
		}
		if at < check {
			t.Errorf("helmInstall calls %s before refuseStagedMountCopyWrites", write)
		}
	}
}

// Upgrade judges what the release carries forward before ITS first write: the cluster lock, the
// declaration's version, the infrastructure. A dry run judges it too, so the check is not behind
// the dry-run branch.
func TestUpgradeJudgesTheCarriedReleaseBeforeAnyWrite(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nfunc Upgrade(")
	if start < 0 {
		t.Fatal("Upgrade not found")
	}
	end := strings.Index(src[start+1:], "\n}\n")
	body := src[start : start+1+end]
	// At the top level of Upgrade's body (one tab), so no condition (a dry run, an option)
	// can leave it out.
	const call = "\n\tif err := precheckCarriedRelease(ctx, typed, st); err != nil {"
	check := strings.Index(body, call)
	if check < 0 {
		t.Fatal("Upgrade does not call precheckCarriedRelease unconditionally, at the top level of its body")
	}
	if dry := strings.Index(body, "if !opts.DryRun {"); dry >= 0 && dry < check {
		t.Error("precheckCarriedRelease runs after the dry-run branch opens")
	}
	// Being at the top level is not enough: a statement before it can still leave Upgrade
	// without an error and so skip it. Source order cannot prove control flow, so this pins
	// the shape instead: before the call nothing reads DryRun, nothing jumps, and the only
	// returns that are not an error are the ones known to finish a run that writes nothing.
	if stray := upgradeExitsBeforeCarriedPrecheck(t); len(stray) > 0 {
		t.Errorf("Upgrade can leave before precheckCarriedRelease: %s; re-check that such a run writes nothing, then update this test", strings.Join(stray, "; "))
	}
	for _, write := range []string{"takeUpgradeClaim(", "recordUpgradedVersion(ctx", "renewBrokerCertificate(ctx"} {
		at := strings.Index(body, write)
		if at < 0 {
			t.Fatalf("Upgrade no longer calls %s: re-check this test's premise", write)
		}
		if at < check {
			t.Errorf("Upgrade calls %s before precheckCarriedRelease", write)
		}
	}
}

// upgradeExitsBeforeCarriedPrecheck names every way out of Upgrade, before its top-level
// precheckCarriedRelease statement, that is not a refusal: a DryRun read, a goto, or a return
// that may return nil. A refusal returns an error built there (fmt.Errorf, errors.New), or returns X directly
// under `if X != nil`. Two such exits are known and are not named: the settled area change
// (`return nil`, nothing to do and nothing written) and the finished area removal
// (`if finished || err != nil { return err }`, its own flow, which renders no carried release).
func upgradeExitsBeforeCarriedPrecheck(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "upgrade.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var fn *ast.FuncDecl
	for _, d := range file.Decls {
		if f, ok := d.(*ast.FuncDecl); ok && f.Recv == nil && f.Name.Name == "Upgrade" {
			fn = f
		}
	}
	if fn == nil {
		t.Fatal("Upgrade not found")
	}
	calls := func(s ast.Stmt, name string) bool {
		is, ok := s.(*ast.IfStmt)
		if !ok {
			return false
		}
		as, ok := is.Init.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 {
			return false
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			return false
		}
		id, ok := call.Fun.(*ast.Ident)
		return ok && id.Name == name
	}
	// The returns that hand back X directly under `if X != nil`.
	guarded := map[*ast.ReturnStmt]bool{}
	known := map[string]int{"return nil": 1, "return err": 1}
	var stray []string
	for _, stmt := range fn.Body.List {
		if calls(stmt, "precheckCarriedRelease") {
			for key, left := range known {
				if left != 0 {
					stray = append(stray, fmt.Sprintf("%d fewer %q than this test knows of", left, key))
				}
			}
			return stray
		}
		// A pause resume takes its own claim. It checks carried values before
		// handing off, since the fresh-upgrade preflight assumes running pods.
		if branch, ok := stmt.(*ast.IfStmt); ok && branch.Init == nil && branch.Else == nil &&
			len(branch.Body.List) == 2 && calls(branch.Body.List[0], "precheckCarriedRelease") {
			if guard := branch.Body.List[0].(*ast.IfStmt); len(guard.Body.List) == 1 &&
				returnsCall(branch.Body.List[1], "resumeUpgradePauseAdmission") {
				continue
			}
		}
		ast.Inspect(stmt, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false // its returns leave the closure, not Upgrade
			case *ast.IfStmt:
				bin, ok := n.Cond.(*ast.BinaryExpr)
				if !ok || bin.Op != token.NEQ {
					break
				}
				x, okX := bin.X.(*ast.Ident)
				y, okY := bin.Y.(*ast.Ident)
				if !okX || !okY || y.Name != "nil" {
					break
				}
				for _, s := range n.Body.List {
					if r, ok := s.(*ast.ReturnStmt); ok && len(r.Results) == 1 {
						if id, ok := r.Results[0].(*ast.Ident); ok && id.Name == x.Name {
							guarded[r] = true
						}
					}
				}
			case *ast.SelectorExpr:
				if n.Sel.Name == "DryRun" {
					stray = append(stray, "reads DryRun at "+fset.Position(n.Pos()).String())
				}
			case *ast.BranchStmt:
				if n.Tok == token.GOTO {
					stray = append(stray, "a goto at "+fset.Position(n.Pos()).String())
				}
			case *ast.ReturnStmt:
				if guarded[n] {
					break
				}
				if len(n.Results) == 1 && constructsError(n.Results[0]) {
					break // an error built here: a refusal
				}
				key := "a bare return"
				if len(n.Results) == 1 {
					if id, ok := n.Results[0].(*ast.Ident); ok {
						key = "return " + id.Name
					}
				}
				if known[key] > 0 {
					known[key]--
				} else {
					stray = append(stray, key+" at "+fset.Position(n.Pos()).String())
				}
			}
			return true
		})
	}
	t.Fatal("Upgrade has no top-level precheckCarriedRelease statement")
	return nil
}

func returnsCall(s ast.Stmt, name string) bool {
	ret, ok := s.(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == name
}

// constructsError reports whether e builds a new error (fmt.Errorf, errors.New): a value
// that is never nil. Any other call (a precheck's own result, say) may return nil.
func constructsError(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && (pkg.Name == "fmt" && sel.Sel.Name == "Errorf" || pkg.Name == "errors" && sel.Sel.Name == "New")
}

// The preflight judges a key-free area by the chart's list of the areas that use the root key;
// the two lists must not drift.
func TestAreasUsingRootKeyMatchesTheChart(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/helm/devicechain/templates/_helpers.tpl")
	if err != nil {
		t.Fatal(err)
	}
	const define = `{{- define "devicechain.areasUsingRootKey" -}}`
	src := string(raw)
	at := strings.Index(src, define)
	if at < 0 {
		t.Fatal("the chart no longer defines devicechain.areasUsingRootKey")
	}
	body := strings.TrimSpace(strings.SplitN(src[at+len(define):], "{{", 2)[0])
	chart := strings.Split(body, ",")
	if !slices.Equal(chart, areasUsingRootKey) {
		t.Fatalf("areasUsingRootKey = %v, the chart says %v", areasUsingRootKey, chart)
	}
}
