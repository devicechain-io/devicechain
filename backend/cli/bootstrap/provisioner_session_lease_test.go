// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/tools/portforward"
)

func TestProvisionerSessionStopsOnLeaseTakeover(t *testing.T) {
	for _, tc := range []struct {
		name, boundary string
		wantExecs      int
	}{
		{"during credential read", "converging the database provisioner role", 0},
		{"during PostgreSQL connect", "using the database provisioner session", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			holder := "original-operator"
			lease := &coordinationv1.Lease{
				ObjectMeta: metav1.ObjectMeta{Name: claimLeaseName, Namespace: testClaimNS},
				Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder},
			}
			leases := fake.NewClientset(lease)
			takeover := func() error {
				successor := "replacement-operator"
				next := lease.DeepCopy()
				next.Spec.HolderIdentity = &successor
				_, err := leases.CoordinationV1().Leases(testClaimNS).Update(ctx, next, metav1.UpdateOptions{})
				return err
			}
			checkIO := func(err error) bool {
				if err != nil {
					t.Error(err)
					cancel()
				}
				return err == nil
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/namespaces/db/pods/store-1/portforward" && tc.wantExecs == 1 {
					checkIO(serveProvisionerConnect(w, r, takeover))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/apis/postgresql.cnpg.io/v1/namespaces/db/clusters/store":
					_, err := io.WriteString(w, `{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","status":{"currentPrimary":"store-1"}}`)
					checkIO(err)
				case "/api/v1/namespaces/db/secrets/provisioner":
					if tc.wantExecs == 0 && !checkIO(takeover()) {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					checkIO(json.NewEncoder(w).Encode(corev1.Secret{
						TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
						Data: map[string][]byte{
							secretKeyUsername: []byte(rdbProvisionerUsername),
							secretKeyPassword: []byte("fixture-password"),
						},
					}))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					cancel()
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			config := clientcmdapi.Config{
				Clusters:       map[string]*clientcmdapi.Cluster{"test": {Server: server.URL, InsecureSkipTLSVerify: true}},
				Contexts:       map[string]*clientcmdapi.Context{"test": {Cluster: "test"}},
				CurrentContext: "test",
			}
			kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
			require.NoError(t, clientcmd.WriteToFile(config, kubeconfig))
			t.Setenv("KUBECONFIG", kubeconfig)

			execs := 0
			originalExec := execInPod
			t.Cleanup(func() { execInPod = originalExec })
			execInPod = func(context.Context, *rest.Config, kubernetes.Interface, string, string, string, []string, io.Reader) (string, string, error) {
				execs++
				if tc.wantExecs == 0 {
					cancel()
					return "", "", errors.New("unexpected provisioner role write")
				}
				return "", "", nil
			}
			st := &State{KubeContext: "test", Claim: testClaim(leases, testClaimNS, holder)}
			rdb := ClusterRdb{Namespace: "db", ClusterName: "store", ProvisionerSecret: "provisioner"}
			callbacks := 0
			err := withProvisionerSession(ctx, st, rdb, func(instanceDBQuerier) error {
				callbacks++
				return nil
			})
			assert.ErrorIs(t, err, ErrClaimLost)
			assert.ErrorContains(t, err, tc.boundary)
			assert.Equal(t, tc.wantExecs, execs, "provisioner role execs")
			assert.Zero(t, callbacks, "SQL callbacks after takeover")
		})
	}
}

// serveProvisionerConnect accepts the real port-forward and completes PostgreSQL startup.
// The successor takes the Lease after pgx sends StartupMessage, before Connect can return.
func serveProvisionerConnect(w http.ResponseWriter, r *http.Request, takeover func() error) error {
	if _, err := httpstream.Handshake(r, w, []string{portforward.PortForwardProtocolV1Name}); err != nil {
		return err
	}
	data := make(chan httpstream.Stream, 1)
	conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(stream httpstream.Stream, _ <-chan struct{}) error {
		if stream.Headers().Get(corev1.StreamType) == corev1.StreamTypeData {
			data <- stream
		}
		return nil
	})
	if conn == nil {
		return errors.New("port-forward upgrade failed")
	}
	defer conn.Close()
	select {
	case stream := <-data:
		pg := pgproto3.NewBackend(stream, stream)
		if _, err := pg.ReceiveStartupMessage(); err != nil {
			return err
		}
		if err := takeover(); err != nil {
			return err
		}
		pg.Send(&pgproto3.AuthenticationOk{})
		pg.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if err := pg.Flush(); err != nil {
			return err
		}
		// Keep the connection alive until dcctl stops the port-forward.
		<-conn.CloseChan()
		return nil
	case <-conn.CloseChan():
		return errors.New("port-forward closed before PostgreSQL startup")
	}
}
