// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	executor "github.com/devicechain-io/dc-k8s/executor"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// scriptedReader answers each enrollment Get from a script, one entry per call, and calls
// onList when the Instances are listed.
type scriptedReader struct {
	gets    []struct{ uid, rv string }
	calls   int
	lists   int
	listErr error
}

func (r *scriptedReader) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if r.calls >= len(r.gets) {
		return errors.New("unscripted read")
	}
	next := r.gets[r.calls]
	r.calls++
	e := obj.(*dcv1beta1.ExecutorEnrollment)
	e.UID, e.ResourceVersion = types.UID(next.uid), next.rv
	return nil
}

func (r *scriptedReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	r.lists++
	if r.listErr != nil {
		return r.listErr
	}
	list.(*dcv1beta1.InstanceList).Items = []dcv1beta1.Instance{{}}
	return nil
}

func steps(pairs ...string) []struct{ uid, rv string } {
	out := make([]struct{ uid, rv string }, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, struct{ uid, rv string }{pairs[i], pairs[i+1]})
	}
	return out
}

func TestVerifiedReadNamesOnlyAVerifiedEnrollmentThatStayed(t *testing.T) {
	enrollment := verifiedEnrollment("a")
	enrollment.ResourceVersion = "1"
	replace := ""
	reader := getFunc(func(obj client.Object) error {
		if enrollment == nil {
			return errors.New("dial timeout")
		}
		enrollment.DeepCopyInto(obj.(*dcv1beta1.ExecutorEnrollment))
		return nil
	})
	read := func() string {
		return VerifiedRead(t.Context(), reader, func() error {
			if replace != "" {
				enrollment.UID, enrollment.ResourceVersion = types.UID(replace), enrollment.ResourceVersion+"1"
			}
			return nil
		})
	}
	if got := read(); got != "a" {
		t.Fatalf("a steady verified enrollment = %q", got)
	}
	replace = "b"
	if got := read(); got != "" {
		t.Fatalf("an enrollment that keeps moving = %q", got)
	}
	replace, enrollment.Generation = "", enrollment.Generation+1
	if got := read(); got != "" {
		t.Fatalf("an unverified enrollment = %q", got)
	}
	enrollment = nil
	if got := read(); got != "" {
		t.Fatalf("an unreadable enrollment = %q", got)
	}
}

func verifiedEnrollment(uid types.UID) *dcv1beta1.ExecutorEnrollment {
	return &dcv1beta1.ExecutorEnrollment{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: uid, Generation: 1},
		Spec: dcv1beta1.ExecutorEnrollmentSpec{
			ExecutorImage: "executor", ProtocolVersion: executor.CompiledProtocolVersion,
		},
		Status: dcv1beta1.ExecutorEnrollmentStatus{
			ObservedImage: "executor", ObservedImageID: "image-id", ObservedGeneration: 1,
			Capability: &dcv1beta1.ExecutorCapability{ProtocolVersion: executor.CompiledProtocolVersion},
			Conditions: []metav1.Condition{{
				Type: dcv1beta1.ExecutorConditionReady, Status: metav1.ConditionTrue,
				Reason: dcv1beta1.ExecutorReasonEnrolled, ObservedGeneration: 1,
			}},
		},
	}
}

type getFunc func(client.Object) error

func (f getFunc) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	return f(obj)
}
func (getFunc) List(context.Context, client.ObjectList, ...client.ListOption) error { return nil }

func TestReadClusterBindsInstancesOnlyToAnUnmovedEnrollment(t *testing.T) {
	for _, tc := range []struct {
		name      string
		gets      []struct{ uid, rv string }
		wantUID   string
		instances bool
	}{
		{"steady", steps("a", "1", "a", "1"), "a", true},
		{"replaced during the list, then steady", steps("a", "1", "b", "1", "b", "1", "b", "1"), "b", true},
		{"updated during the list, then steady", steps("a", "1", "a", "2", "a", "2", "a", "2"), "a", true},
		{"keeps moving", steps("a", "1", "b", "2", "b", "2", "c", "3"), "c", false},
		{"updated on every read", steps("a", "1", "a", "2", "a", "3", "a", "4"), "a", false},
		{"no resourceVersion", steps("a", "", "a", "", "a", "", "a", ""), "a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &scriptedReader{gets: tc.gets}
			enrollment, instances := ReadCluster(t.Context(), reader)
			if enrollment == nil || string(enrollment.UID) != tc.wantUID || (instances != nil) != tc.instances {
				t.Fatalf("ReadCluster = %v, %v; want enrollment %s, instances %v", enrollment, instances, tc.wantUID, tc.instances)
			}
		})
	}
	reader := &scriptedReader{gets: steps("a", "1"), listErr: errors.New("forbidden")}
	if enrollment, instances := ReadCluster(t.Context(), reader); enrollment == nil || instances != nil {
		t.Fatalf("a failed list = %v, %v; want the enrollment alone", enrollment, instances)
	}
	if enrollment, instances := ReadCluster(t.Context(), &scriptedReader{}); enrollment != nil || instances != nil {
		t.Fatal("an unreadable enrollment returned an observation")
	}
}

func TestReadPinnedClusterListsOnlyItsEnrollment(t *testing.T) {
	for _, tc := range []struct {
		name  string
		gets  []struct{ uid, rv string }
		uid   string
		lists int
	}{
		{"its own", steps("a", "1", "a", "1"), "a", 1},
		{"replaced before the list", steps("b", "1", "b", "1"), "b", 0},
		{"replaced during the list", steps("a", "1", "b", "1", "b", "1", "b", "1"), "b", 1},
	} {
		reader := &scriptedReader{gets: tc.gets}
		enrollment, instances := ReadPinnedCluster(t.Context(), reader, "a")
		require.EqualValues(t, tc.uid, enrollment.UID, tc.name)
		require.Equal(t, tc.lists, reader.lists, tc.name)
		require.Equal(t, tc.uid == "a", instances != nil, tc.name)
	}
}

func TestInventoryNoDiscovery(t *testing.T) {
	var paths []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/core.devicechain.io/v1beta1/instances" {
			w.Write([]byte(`{"items":[]}`))
			return
		}
		w.Write([]byte(`{"metadata":{"name":"cluster","uid":"uid","resourceVersion":"1"}}`))
	}))
	defer server.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	data, err := clientcmd.Write(ReaderConfig(server.URL, ca, t.Name()))
	require.NoError(t, err)
	reader, err := InventoryReader(data)
	require.NoError(t, err)
	_, list := ReadCluster(t.Context(), reader)
	const get = "GET /apis/core.devicechain.io/v1beta1/executorenrollments/cluster"
	require.Equal(t, []string{get, "GET /apis/core.devicechain.io/v1beta1/instances", get}, paths)
	require.NotNil(t, list)
}

func pinnedReader(t *testing.T, server string, ca []byte) client.Reader {
	t.Helper()
	data, err := clientcmd.Write(ReaderConfig(server, ca, t.Name()))
	require.NoError(t, err)
	reader, err := InventoryReader(data)
	require.NoError(t, err)
	return reader
}

func serverCA(server *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}

func TestInventoryReaderRefusesRedirects(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		var second atomic.Int32
		var token atomic.Value
		other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			second.Add(1)
			token.Store(r.Header.Get("Authorization"))
		}))
		var first atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			first.Add(1)
			http.Redirect(w, r, other.URL+r.URL.Path, code)
		}))
		enrollment, instances := ReadCluster(t.Context(), pinnedReader(t, server.URL, serverCA(server)))
		server.Close()
		other.Close()
		if first.Load() == 0 {
			t.Fatalf("%d: the pinned server was never asked", code)
		}
		if second.Load() != 0 {
			t.Errorf("%d: the redirect was followed, token sent: %t", code, token.Load() != "")
		}
		if enrollment != nil || instances != nil {
			t.Errorf("%d: a redirect returned an observation", code)
		}
	}
}

func TestInventoryReaderCapsResponses(t *testing.T) {
	for _, size := range []int{1 << 20, maxReaderResponse + 1} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.HasSuffix(r.URL.Path, "/instances") {
				w.Write([]byte(`{"items":[]}` + strings.Repeat(" ", size)))
				return
			}
			w.Write([]byte(`{"metadata":{"name":"cluster","uid":"uid","resourceVersion":"1"}}`))
		}))
		_, instances := ReadCluster(t.Context(), pinnedReader(t, server.URL, serverCA(server)))
		server.Close()
		if want := size < maxReaderResponse; (instances != nil) != want {
			t.Errorf("a %d byte list accepted = %t, want %t", size, instances != nil, want)
		}
	}
}

// net/http reads the proxy variables once per process and never proxies a
// loopback address, so a child process asks for a name that cannot resolve.
func TestInventoryReaderIgnoresProxy(t *testing.T) {
	const child = "DC_TEST_READER_PROXY_CHILD"
	if os.Getenv(child) != "" {
		server := httptest.NewTLSServer(http.NotFoundHandler())
		defer server.Close()
		ReadCluster(t.Context(), pinnedReader(t, "https://cluster.invalid", serverCA(server)))
		return
	}
	var asked atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInventoryReaderIgnoresProxy$")
	cmd.Env = append(os.Environ(), child+"=1", "HTTPS_PROXY="+proxy.URL, "NO_PROXY=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if asked.Load() != 0 {
		t.Fatal("the reader used the proxy from the environment")
	}
}
