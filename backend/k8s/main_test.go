// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/internal/manageropts"
)

type recordingRegistrar struct {
	names []string
	fail  string
}

func TestManagerSchemeRegistersBothInstanceVersions(t *testing.T) {
	for _, obj := range []runtime.Object{&dcv1.Instance{}, &dcv1.InstanceList{}, &dcv1beta1.Instance{}, &dcv1beta1.InstanceList{}} {
		if _, _, err := scheme.ObjectKinds(obj); err != nil {
			t.Errorf("manager scheme cannot resolve %T: %v", obj, err)
		}
	}
}

func TestMainPassesSelectedComponentsToRegistration(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, ok := call.Fun.(*ast.Ident)
			if !ok || name.Name != "registerComponents" {
				return true
			}
			if len(call.Args) != 2 {
				t.Fatal("wrong registration arguments")
			}
			components, ok := call.Args[0].(*ast.Ident)
			if !ok || components.Name != "components" {
				t.Fatal("startup must register the selected components")
			}
			found = true
			return true
		})
	}
	if !found {
		t.Fatal("main never registers components")
	}
}

func (r *recordingRegistrar) Register(name string) error {
	r.names = append(r.names, name)
	if name == r.fail {
		return fmt.Errorf("registration failed: %s", name)
	}
	return nil
}

func TestRegisterComponents(t *testing.T) {
	for _, tc := range []struct {
		mode manageropts.Modes
		want []string
	}{
		{manageropts.Modes{Executor: true}, []string{"executor"}},
		{manageropts.Modes{}, []string{"instance", "snapshot-retention"}},
		{manageropts.Modes{FleetManager: true}, []string{"fleet-manager"}},
	} {
		components, err := tc.mode.Controllers()
		if err != nil {
			t.Fatal(err)
		}
		r := &recordingRegistrar{}
		if err := registerComponents(components, r); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r.names, tc.want) {
			t.Fatalf("mode %v registered %v, want %v", tc.mode, r.names, tc.want)
		}
	}
	r := &recordingRegistrar{fail: "instance"}
	if err := registerComponents([]string{"instance", "snapshot-retention"}, r); err == nil || len(r.names) != 1 {
		t.Fatalf("registration must stop on error: %v, %v", r.names, err)
	}
}
