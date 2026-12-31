// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/clientcmd"
	api "k8s.io/client-go/tools/clientcmd/api"
	certutil "k8s.io/client-go/util/cert"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/json"
)

// readAttempts bounds how often one poll re-reads a cluster whose enrollment moves under it.
const readAttempts = 2

// ReadEnrolled runs read between two reads of the cluster's enrollment. A pinned UID must match
// before every read, or read does not run and the other enrollment is returned with false. It
// reports true only when
// the enrollment is the same object at the same resourceVersion on both sides, so that what read
// saw is known to come from the cluster enrolled as that object. If it moved, all of it is
// retried; if it keeps moving, the latest enrollment is returned with false. A failed read
// returns the enrollment read before it, and an unreadable enrollment returns nil.
func ReadEnrolled(ctx context.Context, reader client.Reader, pinned string, read func() error) (*dcv1beta1.ExecutorEnrollment, bool) {
	var enrollment *dcv1beta1.ExecutorEnrollment
	for range readAttempts {
		before := &dcv1beta1.ExecutorEnrollment{}
		if err := reader.Get(ctx, client.ObjectKey{Name: "cluster"}, before); err != nil {
			return nil, false
		}
		if pinned != "" && string(before.UID) != pinned {
			return before, false
		}
		if err := read(); err != nil {
			return before, false
		}
		after := &dcv1beta1.ExecutorEnrollment{}
		if err := reader.Get(ctx, client.ObjectKey{Name: "cluster"}, after); err != nil {
			return nil, false
		}
		if before.UID == after.UID && before.ResourceVersion != "" && before.ResourceVersion == after.ResourceVersion {
			return after, true
		}
		enrollment = after
	}
	return enrollment, false
}

// VerifiedRead is ReadEnrolled for a reader of anything else on the cluster: it returns the
// enrollment's UID if read ran under it and it is verified, and otherwise an empty one.
func VerifiedRead(ctx context.Context, reader client.Reader, read func() error) string {
	enrollment, held := ReadEnrolled(ctx, reader, "", read)
	if uid, verified := enrollmentIdentity(enrollment); held && verified {
		return uid
	}
	return ""
}

// ReadCluster reads a cluster's enrollment and its Instances for one observation. Instances that
// cannot be listed, or that were not listed under one unmoved enrollment, are left out: Observe
// records that as a disconnected observation rather than stamping Instances with an enrollment
// they were not listed under.
func ReadCluster(ctx context.Context, reader client.Reader) (*dcv1beta1.ExecutorEnrollment, *dcv1beta1.InstanceList) {
	return ReadPinnedCluster(ctx, reader, "")
}

// ReadPinnedCluster is ReadCluster for a credential that belongs to one enrollment. It lists no
// Instances under any other.
func ReadPinnedCluster(ctx context.Context, reader client.Reader, uid string) (*dcv1beta1.ExecutorEnrollment, *dcv1beta1.InstanceList) {
	var instances *dcv1beta1.InstanceList
	enrollment, held := ReadEnrolled(ctx, reader, uid, func() error {
		instances = &dcv1beta1.InstanceList{}
		return reader.List(ctx, instances)
	})
	if !held {
		return enrollment, nil
	}
	return enrollment, instances
}

var errCredential = errors.New("invalid inventory credential")

// ReaderAuthority accepts a bare HTTPS authority and returns its certificates alone.
// The admin config they come from may also contain credentials and key material.
func ReaderAuthority(server string, data []byte) ([]byte, error) {
	host, err := url.Parse(server)
	if err != nil || host.Hostname() == "" || server != "https://"+host.Host {
		return nil, errCredential
	}
	certs, err := certutil.ParseCertsPEM(data)
	if err != nil {
		return nil, errCredential
	}
	return certutil.EncodeCertificates(certs...)
}

// ReaderConfig is the shared on-disk format issued by bootstrap.
func ReaderConfig(host string, ca []byte, token string) api.Config {
	return api.Config{
		Clusters:       map[string]*api.Cluster{"remote": {Server: host, CertificateAuthorityData: ca}},
		AuthInfos:      map[string]*api.AuthInfo{"reader": {Token: token}},
		Contexts:       map[string]*api.Context{"reader": {Cluster: "remote", AuthInfo: "reader"}},
		CurrentContext: "reader",
	}
}

// Only accept the canonical generated document, before client-go can resolve
// files or plugins. Re-encode certificates alone, never trailing key material.
func InventoryReader(data []byte) (client.Reader, error) {
	raw, err := clientcmd.Load(data)
	if err != nil || raw.AuthInfos["reader"] == nil || raw.Clusters["remote"] == nil {
		return nil, errCredential
	}
	c, token := raw.Clusters["remote"], raw.AuthInfos["reader"].Token
	ca, err := ReaderAuthority(c.Server, c.CertificateAuthorityData)
	if err != nil || token == "" {
		return nil, errCredential
	}
	expected, err := clientcmd.Write(ReaderConfig(c.Server, ca, token))
	if err != nil || !bytes.Equal(data, expected) {
		return nil, errCredential
	}
	cfg, err := clientcmd.RESTConfigFromKubeConfig(data)
	if err != nil {
		return nil, errCredential
	}
	cfg.WarningHandler = ignoreWarnings{}
	// The credential goes to the pinned server alone: not to a proxy named in the
	// environment, and not to an address the server redirects to.
	cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	cfg.Wrap(func(next http.RoundTripper) http.RoundTripper { return pinnedTransport{next} })
	scheme := runtime.NewScheme()
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{dcv1beta1.GroupVersion})
	for _, kind := range []string{"ExecutorEnrollment", "Instance"} {
		mapper.Add(dcv1beta1.GroupVersion.WithKind(kind), meta.RESTScopeRoot)
	}
	if dcv1beta1.AddToScheme(scheme) != nil {
		return nil, errCredential
	}
	reader, err := client.New(cfg, client.Options{Scheme: scheme, Mapper: mapper})
	if err != nil {
		return nil, errCredential
	}
	return reader, nil
}

// maxReaderResponse bounds one answer, because all clusters share the memory of
// one reader. It holds several hundred Instances.
const maxReaderResponse = 2 << 20

var errRedirect = errors.New("the cluster answered with a redirect")

// pinnedTransport fails a redirect here, below client-go's bearer wrapper, which
// would add the token to the next request whatever its address.
type pinnedTransport struct{ next http.RoundTripper }

func (t pinnedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, errRedirect
	}
	resp.Body = http.MaxBytesReader(nil, resp.Body, maxReaderResponse)
	return resp, nil
}

// ReaderCredential is one published bundle entry. Generation is the
// registration's own opaque value and is only ever compared for equality.
type ReaderCredential struct {
	Project, ID, UID, Intent, Generation string
	Expires                              time.Time
	Kubeconfig                           []byte
	Reader                               client.Reader `json:"-"`
}

// DecodeReader reads the bundle entry published under name. The publisher runs
// it on what it is about to write, so neither side can drift from the other.
func DecodeReader(name string, data []byte) (ReaderCredential, error) {
	var e ReaderCredential
	issues, err := json.UnmarshalStrict(data, &e)
	if err != nil || len(issues) != 0 || e.ID != name || e.Project == "" || e.UID == "" ||
		e.Intent == "" || e.Generation == "" || e.Expires.IsZero() {
		return ReaderCredential{}, errCredential
	}
	e.Reader, err = InventoryReader(e.Kubeconfig)
	return e, err
}

type ignoreWarnings struct{}

func (ignoreWarnings) HandleWarningHeader(int, string, string) {}
