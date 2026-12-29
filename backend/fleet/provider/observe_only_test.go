// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The API process never writes to a cluster. These two tests pin that from both sides. The route
// table is the whole served surface, so a new route cannot appear without being listed here, and
// without the console's own sign-in every route that could name an action answers 501. The source
// scan proves the only code able to write to a cluster (the requester) is built in one place,
// Delivery, which the binary starts only for a cluster its operator set to operate.

func TestServedRoutesWriteToNoCluster(t *testing.T) {
	var routes []string
	(&handler{}).registerRoutes(func(pattern string, _ func(http.ResponseWriter, *http.Request)) {
		routes = append(routes, pattern)
	})
	const project = "/provider/v1/projects/{project}"
	want := []string{
		"GET /provider/v1/openapi.yaml",
		// The placement directory writes only to the provider database.
		"GET " + project + "/placements",
		"GET " + project + "/placements/{id}",
		"POST " + project + "/placements",
		"POST " + project + "/placements/reserve",
		"POST " + project + "/placements/confirm",
		"POST " + project + "/placements/{id}/abandon",
		"POST " + project + "/placements/{id}/retire",
		"GET " + project + "/instances",
		"GET " + project + "/instances/{id}",
		"GET " + project + "/instances/{id}/capabilities",
		"GET " + project + "/releases/{release}/profiles",
		// Collected usage: reads of the provider's own database.
		"GET " + project + "/usage",
		"GET " + project + "/usage/tenants",
		"GET " + project + "/usage/tenant",
		"GET " + project + "/usage/export",
		// Records a review in the provider's own database; reads the instance, never writes it.
		"POST " + project + "/instance-plans",
		// Records the acceptance and marks inventory observe-only; nothing reaches the cluster.
		"POST " + project + "/instance-adoptions",
		"GET " + project + "/instances/{id}/management",
		// Spends the instance owner's own approval in the provider's database; nothing reaches the cluster.
		"POST " + project + "/instances/{id}/management",
		// Launching exists only to refuse.
		"POST " + project + "/instances",
		// Journal a change and its approvals in the provider's database. Delivery sends it.
		"GET " + project + "/instances/{id}/preflight",
		"GET " + project + "/instances/{id}/operations",
		"GET " + project + "/instances/{id}/operations/{operation}",
		"POST " + project + "/instances/{id}/operations",
		"POST " + project + "/instances/{id}/operations/{operation}/approvals",
		"POST " + project + "/instances/{id}/operations/{operation}/cancel",
		"POST " + project + "/instances/{id}/operations/{operation}/close",
	}
	slices.Sort(routes)
	slices.Sort(want)
	if !slices.Equal(routes, want) {
		t.Fatalf("served routes changed; an added route must be shown to write to no cluster here first\n got: %q\nwant: %q", routes, want)
	}

	h, err := NewHandler(oneInstanceStore{observedInstance(time.Now())}, previewActor, BuildCatalog("v1.14.0"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/instances", "/instances/instance-1/operations", "/instances/instance-1/operations/op/approvals",
		"/instances/instance-1/operations/op/cancel", "/instances/instance-1/operations/op/close"} {
		for _, body := range []any{nil, map[string]string{"action": "Upgrade"}, map[string]string{"action": "adopt"}} {
			previewRequest(t, h, http.MethodPost, path, body, http.StatusNotImplemented)
		}
	}
}

// writeCapable are the controller-runtime client names that can change a cluster, or that hold
// something which can. Served code outside the requester may name none of them.
var writeCapable = map[string]bool{
	"Client": true, "Writer": true, "WithWatch": true, "StatusClient": true, "StatusWriter": true,
	"SubResourceClient": true, "SubResourceWriter": true, "CreateOption": true, "UpdateOption": true,
	"PatchOption": true, "DeleteOption": true, "DeleteAllOfOption": true, "ApplyOption": true,
	"Patch": true, "MergeFrom": true, "Apply": true, "NewWithWatch": true,
}

// writeCapablePackages can build a client that writes to a cluster.
var writeCapablePackages = []string{
	"k8s.io/client-go/kubernetes", "k8s.io/client-go/dynamic", "k8s.io/client-go/rest",
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil",
}

func TestServedProviderHasNoExecutionPath(t *testing.T) {
	starts := 0
	const crClient = "sigs.k8s.io/controller-runtime/pkg/client"
	var scanned int
	for _, dir := range []string{".", filepath.Join("cmd", "fleet-provider"), filepath.Join("..", "usage")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(dir, name)
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			scanned++
			// The requester is the one place allowed to hold a Create-capable client; it is
			// checked below to be constructed by Delivery alone.
			requesterFile := dir == "." && strings.HasPrefix(name, "requester")
			clientName := ""
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				for _, banned := range writeCapablePackages {
					if p == banned || strings.HasPrefix(p, banned+"/") {
						t.Errorf("%s imports %s, which can build a writing cluster client", path, p)
					}
				}
				if p == crClient {
					clientName = "client"
					if imp.Name != nil {
						clientName = imp.Name.Name
					}
					if clientName == "." || clientName == "_" {
						t.Errorf("%s imports the controller-runtime client as %q, which hides what it uses", path, clientName)
					}
				}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					if id, ok := n.Type.(*ast.Ident); ok && id.Name == "requester" && path != "requester_loop.go" {
						t.Errorf("%s constructs a requester; only Delivery may", path)
					}
				case *ast.IfStmt:
					// The one start of Delivery, inside the operator's own switch.
					if sel, ok := n.Cond.(*ast.SelectorExpr); ok && sel.Sel.Name == "Operate" {
						ast.Inspect(n.Body, func(b ast.Node) bool {
							if s, ok := b.(*ast.SelectorExpr); ok && s.Sel.Name == "NewDelivery" {
								starts++
							}
							return true
						})
					}
				case *ast.SelectorExpr:
					if n.Sel.Name == "NewDelivery" {
						starts--
					}
					if x, ok := n.X.(*ast.Ident); ok && clientName != "" && x.Name == clientName &&
						writeCapable[n.Sel.Name] && !requesterFile {
						t.Errorf("%s names %s.%s, which can write to a cluster", path, clientName, n.Sel.Name)
					}
				case *ast.TypeAssertExpr:
					// A client.Reader built by client.New is a full client underneath; asserting
					// it to anything would recover the writer.
					if !requesterFile && n.Type != nil {
						switch n.Type.(type) {
						case *ast.InterfaceType, *ast.SelectorExpr:
							t.Errorf("%s asserts a value to an interface; a reader must stay a reader", path)
						}
					}
				}
				return true
			})
		}
	}
	// Each mention counts down and each guarded one counts up, so an unguarded start is negative.
	if starts != 0 {
		t.Errorf("%d starts of Delivery outside the operate switch", -starts)
	}
	if scanned < 10 {
		t.Fatalf("scanned only %d served files; the scan is not looking where the provider is", scanned)
	}
}
