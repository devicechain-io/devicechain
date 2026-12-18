// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// Instance v1beta1 is deprecated but still served. A dcctl that writes through it makes
// the API server print a deprecation warning on every run, and every cluster a v2 dcctl
// may act on serves v1 (the install preflight refuses one that does not).

// Every dcctl call the declaration's lifecycle makes must address Instance through v1.
func TestInstanceWritesUseV1NotV1beta1(t *testing.T) {
	if instanceGVR.Version != "v1" {
		t.Fatalf("instanceGVR is %s; dcctl must address Instance through v1", instanceGVR.Version)
	}
	fresh := declarationClient()
	if err := writeInstanceCR(t.Context(), fresh, "prod", desiredSpec(), "v2.0.0", dcv1beta1.PhaseBootstrapping); err != nil {
		t.Fatal(err)
	}
	created, err := fresh.Resource(instanceGVR).Get(t.Context(), "prod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := created.GetAPIVersion(); got != "core.devicechain.io/v1" {
		t.Errorf("the declaration was created with apiVersion %q", got)
	}
	dyn := declarationClient(declaredInstance(t, "prod", nil))
	if err := writeInstanceCR(t.Context(), dyn, "prod", desiredSpec(), "v2.0.0", dcv1beta1.PhaseBootstrapping); err != nil {
		t.Fatal(err)
	}
	if err := setInstancePhase(t.Context(), dyn, "prod", dcv1beta1.PhaseReady); err != nil {
		t.Fatal(err)
	}
	if err := updateInstanceMetadata(t.Context(), dyn, "prod", "a test annotation",
		func(context.Context) error { return nil },
		func(inst *dcv1beta1.Instance) (bool, error) {
			if inst.Annotations == nil {
				inst.Annotations = map[string]string{}
			}
			inst.Annotations["test.devicechain.io/x"] = "y"
			return true, nil
		}); err != nil {
		t.Fatal(err)
	}
	raw, err := dyn.Resource(instanceGVR).Get(t.Context(), "prod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.GetAPIVersion(); got != "core.devicechain.io/v1" {
		t.Errorf("the declaration was written with apiVersion %q", got)
	}
	for _, a := range append(fresh.Actions(), dyn.Actions()...) {
		if r := a.GetResource(); r.Resource == "instances" && r.Version != "v1" {
			t.Errorf("%s on instances went through %s", a.GetVerb(), r.Version)
		}
	}
	if len(dyn.Actions()) < 4 {
		t.Fatal("no actions recorded; the check proved nothing")
	}
}

// No dcctl source may spell an Instance resource with v1beta1.
func TestNoDcctlSourceAddressesInstanceThroughV1beta1(t *testing.T) {
	var scanned int
	err := filepath.Walk("..", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, perr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if perr != nil {
			return perr
		}
		scanned++
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			var version, resource string
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, _ := kv.Key.(*ast.Ident)
				val, _ := kv.Value.(*ast.BasicLit)
				if key == nil || val == nil || val.Kind != token.STRING {
					continue
				}
				s, _ := strconv.Unquote(val.Value)
				switch key.Name {
				case "Version":
					version = s
				case "Resource":
					resource = s
				}
			}
			if resource == "instances" && version == "v1beta1" {
				t.Errorf("%s addresses instances through v1beta1", path)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 20 {
		t.Fatalf("scanned only %d sources; the walk is broken", scanned)
	}
}
