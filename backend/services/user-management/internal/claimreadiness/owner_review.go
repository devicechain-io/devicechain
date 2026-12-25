// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

// podName keeps a caller's text from naming another API path.
var podName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

var (
	errReview         = errors.New("owner enrolment: projection or live workload refused")
	errReviewNotFound = fmt.Errorf("%w: not found", errReview)
)

// Use the census credential and catalogue. Neither the account nor the API
// endpoint, namespace or image pin comes from the caller.
type ownerReviewer struct {
	client                            *http.Client
	base, namespace, bearer, instance string
	accounts                          map[string]string
	catalogue                         *releasecatalogue.Catalogue
}

// clusterReview keeps one Kubernetes client, so reviews share its connections, and the
// catalogue, whose content the mounted ConfigMap's name fixes. A new CA makes a new client.
type clusterReview struct {
	mu        sync.Mutex
	ca        []byte
	client    *http.Client
	catalogue *releasecatalogue.Catalogue
}

func (c *clusterReview) open(dir string, ca []byte) (*http.Client, *releasecatalogue.Catalogue, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil || !bytes.Equal(ca, c.ca) {
		client, err := clusterClient(ca)
		if err != nil {
			return nil, nil, err
		}
		if c.client != nil {
			c.client.CloseIdleConnections()
		}
		c.client, c.ca = client, ca
	}
	if c.catalogue == nil {
		c.catalogue = loadCatalogue(dir)
	}
	return c.client, c.catalogue, nil
}

// inClusterReview returns the check that needs only the mounts, and the full review.
func inClusterReview(instance, dir string) (checkOwner, reviewOwner, reviewPublisher) {
	open, accounts := inClusterOwnerReviewer(instance, dir)
	check := func(token string, q cj.OwnerHello) error {
		access, err := readCluster(dir)
		if err != nil {
			return errReview
		}
		_, err = ownerReviewer{namespace: access.namespace, accounts: accounts}.claims(token, q)
		return err
	}
	return check, func(ctx context.Context, token string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
			r, err := open()
			if err != nil {
				return cj.OwnerBoot{}, time.Time{}, err
			}
			return r.review(ctx, token, q)
		}, func(ctx context.Context, token string, q cj.OwnerHello) (cj.PublisherChallenge, time.Time, error) {
			r, err := open()
			if err != nil {
				return cj.PublisherChallenge{}, time.Time{}, err
			}
			return r.publisher(ctx, token, q)
		}
}

func inClusterOwnerReviewer(instance, dir string) (func() (ownerReviewer, error), map[string]string) {
	var shared clusterReview
	accounts := map[string]string{cj.DeviceManagement: os.Getenv("DC_OWNER_DM_ACCOUNT"), cj.CommandDelivery: os.Getenv("DC_OWNER_CD_ACCOUNT")}
	return func() (ownerReviewer, error) {
		access, err := readCluster(dir)
		if err != nil {
			return ownerReviewer{}, errReview
		}
		client, catalogue, err := shared.open(dir, access.ca)
		if err != nil {
			return ownerReviewer{}, errReview
		}
		return ownerReviewer{client, access.base, access.namespace, access.token, instance, accounts, catalogue}, nil
	}, accounts
}

func (r ownerReviewer) api(ctx context.Context, path string, post []byte, out any) error {
	method := http.MethodGet
	if post != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, r.base+path, bytes.NewReader(post))
	if err != nil {
		return errReview
	}
	req.Header.Set("Authorization", "Bearer "+r.bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return errReview
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errReviewNotFound
	}
	if resp.StatusCode != http.StatusOK && !(post != nil && resp.StatusCode == http.StatusCreated) {
		return errReview
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || len(data) == 2<<20 || json.Unmarshal(data, out) != nil {
		return errReview
	}
	return nil
}

type reviewResponse struct {
	Status struct {
		Authenticated bool
		Error         string
		Audiences     []string
		User          struct {
			Username, UID string
			Extra         map[string][]string
		}
	}
}

// claims reads the token without trusting its signature. It only spares the registry and
// Kubernetes a request that could not pass: the TokenReview vouches for these exact bytes.
// An area with no account, and an empty pod name or UID, never match. A TokenReview's
// audiences are an intersection, so the full signed audience is checked here.
func (r ownerReviewer) claims(token string, q cj.OwnerHello) (workload.Projection, error) {
	var c workload.Projection
	if !podName.MatchString(q.PodName) {
		return c, errReview
	}
	if _, _, err := jwt.NewParser().ParseUnverified(token, &c); err != nil ||
		!c.Matches(r.namespace, r.accounts[q.Area], c.Kubernetes.Account.UID, q.PodName, q.PodUID, cj.OwnerAudience, time.Now()) {
		return c, errReview
	}
	return c, nil
}

func (r ownerReviewer) review(ctx context.Context, token string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
	return r.reviewWorkload(ctx, token, q, nil)
}

func (r ownerReviewer) publisher(ctx context.Context, token string, q cj.OwnerHello) (cj.PublisherChallenge, time.Time, error) {
	var c cj.PublisherChallenge
	if q.Area != cj.CommandDelivery {
		return c, time.Time{}, errReview
	}
	boot, until, err := r.reviewWorkload(ctx, token, q, &c)
	c.Boot = boot
	return c, until, err
}

func (r ownerReviewer) reviewWorkload(ctx context.Context, token string, q cj.OwnerHello, start *cj.PublisherChallenge) (cj.OwnerBoot, time.Time, error) {
	var zero cj.OwnerBoot
	account := r.accounts[q.Area]
	if r.catalogue == nil || r.instance == "" {
		return zero, time.Time{}, errReview
	}
	claims, err := r.claims(token, q)
	if err != nil {
		return zero, time.Time{}, err
	}
	body, err := json.Marshal(map[string]any{"apiVersion": "authentication.k8s.io/v1", "kind": "TokenReview", "spec": map[string]any{"token": token, "audiences": []string{cj.OwnerAudience}}})
	var result reviewResponse
	if err != nil || r.api(ctx, "/apis/authentication.k8s.io/v1/tokenreviews", body, &result) != nil {
		return zero, time.Time{}, errReview
	}
	s := result.Status
	names := s.User.Extra["authentication.kubernetes.io/pod-name"]
	uids := s.User.Extra["authentication.kubernetes.io/pod-uid"]
	if !s.Authenticated || s.Error != "" || len(s.Audiences) != 1 || s.Audiences[0] != cj.OwnerAudience ||
		s.User.Username != "system:serviceaccount:"+r.namespace+":"+account || s.User.UID != claims.Kubernetes.Account.UID ||
		len(names) != 1 || names[0] != q.PodName || len(uids) != 1 || uids[0] != q.PodUID {
		return zero, time.Time{}, errReview
	}
	boot, p, err := r.podBoot(ctx, q.Area, q.PodName, q.PodUID, s.User.UID, start == nil)
	if err != nil {
		return zero, time.Time{}, err
	}
	if start != nil {
		// A pod-bound projection names the node UID too. A recreated node
		// with the same name must never become this process's original node.
		nodes := s.User.Extra["authentication.kubernetes.io/node-name"]
		ids := s.User.Extra["authentication.kubernetes.io/node-uid"]
		status := p.Status.ContainerStatuses[0]
		if len(nodes) != 1 || nodes[0] != p.Spec.NodeName || len(ids) != 1 || status.State.Terminated != nil || status.State.Waiting != nil ||
			r.readyNode(ctx, p.Spec.NodeName, ids[0]) != nil {
			return zero, time.Time{}, errReview
		}
		start.NodeName, start.NodeUID, start.PreviousKeyID = p.Spec.NodeName, ids[0], status.ended().Message
	}
	boot.KeyID = cj.ActivationKeyID(q.PublicKey)
	return boot, claims.ExpiresAt.Time.UTC(), nil
}

// podBoot gets the coordinates shared by token review and independent RPC discovery.
func (r ownerReviewer) podBoot(ctx context.Context, area, name, uid, accountUID string, requireReady bool) (cj.OwnerBoot, pod, error) {
	var p pod
	var zero cj.OwnerBoot
	account := r.accounts[area]
	if account == "" || uid == "" || !podName.MatchString(name) || r.catalogue == nil || r.instance == "" {
		return zero, p, errReview
	}
	base := "/api/v1/namespaces/" + url.PathEscape(r.namespace)
	if r.api(ctx, base+"/pods/"+url.PathEscape(name), nil, &p) != nil ||
		p.Metadata.Namespace != r.namespace || p.Metadata.Name != name || p.Metadata.UID != uid ||
		p.Spec.ServiceAccountName != account || p.Metadata.Labels["devicechain.io/instance"] != r.instance ||
		p.Metadata.Labels["devicechain.io/functional-area"] != area || len(p.Spec.Containers) != 1 ||
		p.Spec.Containers[0].Name != area || len(p.Spec.EphemeralContainers) != 0 || len(p.Spec.InitContainers) != 0 {
		return zero, p, errReview
	}
	if _, ok := attestContainers(r.catalogue, p, requireReady); !ok {
		return zero, p, errReview
	}
	status := p.Status.ContainerStatuses[0]
	image, ok := runningImage(r.catalogue, status.ImageID)
	if !ok || image != area || status.ContainerID == "" || status.State.Running.StartedAt.IsZero() {
		return zero, p, errReview
	}
	if accountUID == "" {
		var sa struct {
			Metadata struct{ Namespace, Name, UID string }
		}
		if r.api(ctx, base+"/serviceaccounts/"+url.PathEscape(account), nil, &sa) != nil ||
			sa.Metadata.Namespace != r.namespace || sa.Metadata.Name != account || sa.Metadata.UID == "" {
			return zero, p, errReview
		}
		accountUID = sa.Metadata.UID
	}
	_, digest := splitRef(status.ImageID)
	return cj.OwnerBoot{Instance: r.instance, Namespace: r.namespace, ServiceAccount: account, AccountUID: accountUID, PodName: name, PodUID: uid,
		Area: area, Release: r.catalogue.Release, ImageDigest: digest, ContainerID: status.ContainerID, StartedAt: status.State.Running.StartedAt.UTC()}, p, nil
}
