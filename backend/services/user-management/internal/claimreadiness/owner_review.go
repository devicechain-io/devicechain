// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"

	"github.com/golang-jwt/jwt/v5"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

// podName keeps a caller's text from naming another API path.
var podName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

var errReview = errors.New("owner enrolment: projection or live workload refused")

// Use the census credential and catalogue. Neither the account nor the API
// endpoint, namespace or image pin comes from the caller.
type ownerReviewer struct {
	client                            *http.Client
	base, namespace, bearer, instance string
	accounts                          map[string]string
	catalogue                         *releasecatalogue.Catalogue
}

func inClusterReview(instance string) reviewOwner {
	return func(ctx context.Context, token string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
		client, base, namespace, bearer, err := clusterClient()
		if err != nil {
			return cj.OwnerBoot{}, time.Time{}, errReview
		}
		defer client.CloseIdleConnections()
		r := ownerReviewer{client, base, namespace, bearer, instance, map[string]string{
			cj.DeviceManagement: os.Getenv("DC_OWNER_DM_ACCOUNT"), cj.CommandDelivery: os.Getenv("DC_OWNER_CD_ACCOUNT"),
		}, loadCatalogue(censusMount)}
		return r.review(ctx, token, q)
	}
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

func (r ownerReviewer) review(ctx context.Context, token string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
	var zero cj.OwnerBoot
	account := r.accounts[q.Area]
	if r.catalogue == nil || r.instance == "" || r.namespace == "" || account == "" || token == "" ||
		q.PodUID == "" || !podName.MatchString(q.PodName) {
		return zero, time.Time{}, errReview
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
		s.User.Username != "system:serviceaccount:"+r.namespace+":"+account || s.User.UID == "" ||
		len(names) != 1 || names[0] != q.PodName || len(uids) != 1 || uids[0] != q.PodUID {
		return zero, time.Time{}, errReview
	}
	// TokenReview authenticated these exact bytes. Its audiences are an
	// intersection, so also check the full signed audience and expiry.
	var claims workload.Projection
	if _, _, err := jwt.NewParser().ParseUnverified(token, &claims); err != nil ||
		!claims.Matches(r.namespace, account, s.User.UID, q.PodName, q.PodUID, cj.OwnerAudience, time.Now()) {
		return zero, time.Time{}, errReview
	}

	var p pod
	if r.api(ctx, "/api/v1/namespaces/"+url.PathEscape(r.namespace)+"/pods/"+url.PathEscape(q.PodName), nil, &p) != nil ||
		p.Metadata.Namespace != r.namespace || p.Metadata.Name != q.PodName || p.Metadata.UID != q.PodUID ||
		p.Spec.ServiceAccountName != account || p.Metadata.Labels["devicechain.io/instance"] != r.instance ||
		p.Metadata.Labels["devicechain.io/functional-area"] != q.Area || len(p.Spec.Containers) != 1 ||
		p.Spec.Containers[0].Name != q.Area || len(p.Spec.EphemeralContainers) != 0 || len(p.Spec.InitContainers) != 0 {
		return zero, time.Time{}, errReview
	}
	if _, ok := attestPod(r.catalogue, p); !ok {
		return zero, time.Time{}, errReview
	}
	status := p.Status.ContainerStatuses[0]
	image, ok := runningImage(r.catalogue, status.ImageID)
	if !ok || image != q.Area || status.ContainerID == "" || status.State.Running.StartedAt.IsZero() {
		return zero, time.Time{}, errReview
	}
	_, digest := splitRef(status.ImageID)
	return cj.OwnerBoot{Instance: r.instance, Namespace: r.namespace, ServiceAccount: account, AccountUID: s.User.UID, PodName: q.PodName, PodUID: q.PodUID,
		Area: q.Area, Release: r.catalogue.Release, ImageDigest: digest, ContainerID: status.ContainerID, StartedAt: status.State.Running.StartedAt.UTC(), KeyID: cj.ActivationKeyID(q.PublicKey)}, claims.ExpiresAt.Time.UTC(), nil
}
