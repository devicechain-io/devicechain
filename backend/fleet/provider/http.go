// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/auth"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/version"
)

//go:embed openapi.yaml
var openAPI []byte

const (
	PermissionRead   = "inventory:read"
	PermissionPlan   = "adoption:plan"
	PermissionAccept = "adoption:accept"
	PermissionManage = "management:authorize"
	PermissionUsage  = "usage:read"
	defaultPage      = 50
	maxPage          = 100
	planLifetime     = 15 * time.Minute
)

type Actor struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	// Incarnation is a grant lookup key omitted from the served plan document.
	// Built-in actors derive it from signed "sep" with auth.IdentityIncarnation,
	// so re-creating a sign-in name does not carry its grants forward. External
	// browser actors use the configured client ID under the oidc1. prefix.
	Incarnation string `json:"-"`
	// Sid names the issuer's sign-in for a built-in actor (signed "sid") or a
	// fleet-local session for an external browser actor. Only the built-in SID
	// can be checked for UM standing. The served plan document omits it.
	Sid string `json:"-"`
	// stepUp is when a console session last proved a second factor, in Unix seconds, or 0.
	stepUp int64
	// console is a built-in console session, whose standing was asked for this request.
	console bool
}

// ActorFromIdentity admits a verified identity token as a provider actor. The isolation
// boundary is the verification key: only the provider's own user-management signs what it
// admits. The issuer must be the configured one exactly, and the token must be a person's
// console sign-in, so an agent-origin token (one carrying an audience, an OAuth client, a
// scope or a proposal authority) is refused; a user-management identity token carries none
// of those. It must also carry a subject, a session epoch and a sign-in id: a token without
// an epoch names no incarnation and is refused rather than matched by subject alone, and a
// token without a sign-in id names no sign-in an approval could later be checked against.
//
// Like the admin plane, this verifies the signature only. A token already issued keeps
// its incarnation until it expires (the access-token lifetime), even if the identity is
// deleted, disabled or has its epoch rotated in the meantime.
func ActorFromIdentity(claims *auth.Claims, issuer string) (Actor, error) {
	if claims == nil || claims.Issuer != issuer || auth.IsAgentOrigin(claims) {
		return Actor{}, errors.New("token is not a console identity token of the provider's issuer")
	}
	incarnation := auth.IdentityIncarnation(claims.SessionEpoch)
	if claims.Subject == "" || incarnation == "" {
		return Actor{}, errors.New("token names no identity incarnation")
	}
	if claims.SessionID == "" {
		return Actor{}, errors.New("token names no sign-in")
	}
	return Actor{Issuer: claims.Issuer, Subject: claims.Subject, Incarnation: incarnation, Sid: string(claims.SessionID)}, nil
}

// VerifyToken validates a bearer token for the configured provider audience.
type VerifyToken func(ctx context.Context, token string) (Actor, error)

// Store scopes inventory and adoption to a provider project.
type Store interface {
	Authorized(context.Context, string, Actor, string) (bool, error)
	List(context.Context, string, string, string, int) ([]InventoryRecord, error)
	Get(context.Context, string, string) (InventoryRecord, error)
	AdoptionTarget(context.Context, string, string, string) (InventoryRecord, error)
	RecordPlan(context.Context, InventoryRecord, Actor, ResolveAreas) (adoptionPlan, error)
	AcceptPlan(context.Context, string, Actor, string, ResolveAreas, time.Duration) error
	Management(context.Context, string, string) (Management, error)
	AuthorizeManagement(context.Context, string, string, string, Actor) error
	Usage() UsageReader
	Placements() PlacementStore
}

// ResolveAreas resolves a declaration against the trusted catalog for a particular release.
type ResolveAreas func(release, profile string, extra []string) ([]string, error)

var ErrUnknownRelease = errors.New("release catalog unavailable")

// errUnresolvedDeclaration is a declaration the catalog cannot resolve: the caller's to fix, not
// a failure of the store that issues its plan.
var errUnresolvedDeclaration = errors.New("declaration cannot be resolved")

// BuildCatalog exposes the area catalog shipped with this build under its release.
func BuildCatalog(buildRelease string) ResolveAreas {
	return func(release, profile string, extra []string) ([]string, error) {
		if release == "" || release != buildRelease {
			return nil, ErrUnknownRelease
		}
		return functionalarea.ResolveProfileAreas(profile, extra)
	}
}

type handler struct {
	store   Store
	verify  VerifyToken
	browser *BrowserLogin
	ops     *operations // nil without the console's sign-in
	areas   ResolveAreas
	maxAge  time.Duration
	now     func() time.Time
}

// releaseTag is a release tag with a leading v and no leading zeros. It is spelled here
// rather than borrowed from the rollout fence, which the provider does not consume.
var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)

// NewReleaseHandler serves the released fleet-provider binary without a browser login.
func NewReleaseHandler(store Store, validate func(token string) (*auth.Claims, error),
	issuer, release string, maxAge time.Duration) (http.Handler, error) {
	return NewConsoleHandler(store, validate, issuer, release, maxAge, nil)
}

// NewConsoleHandler optionally adds the same-origin console to the provider API.
func NewConsoleHandler(store Store, validate func(token string) (*auth.Claims, error),
	issuer, release string, maxAge time.Duration, browser *BrowserLogin) (http.Handler, error) {
	base, _, prerelease := strings.Cut(release, "-")
	if !prerelease {
		areas, err := StockCatalog(release)
		if err != nil {
			return nil, err
		}
		return newIdentityHandler(store, validate, issuer, areas, maxAge, browser)
	}
	if _, err := version.ParseSemantic(release); err != nil || !releaseTag.MatchString(release) {
		return nil, errors.New("invalid provider prerelease tag")
	}
	if err := checkBuildRelease(base); err != nil {
		return nil, err
	}
	return newIdentityHandler(store, validate, issuer, releaseResolver(release), maxAge, browser)
}

// NewStockHandler admits identity tokens and resolves declarations against StockCatalog
// for the build's stable release.
func NewStockHandler(store Store, validate func(token string) (*auth.Claims, error),
	issuer, release string, maxAge time.Duration) (http.Handler, error) {
	areas, err := StockCatalog(release)
	if err != nil {
		return nil, err
	}
	return newIdentityHandler(store, validate, issuer, areas, maxAge, nil)
}

func newIdentityHandler(store Store, validate func(token string) (*auth.Claims, error),
	issuer string, areas ResolveAreas, maxAge time.Duration, browser *BrowserLogin) (http.Handler, error) {
	if validate == nil || issuer == "" || (browser != nil && browser.issuers[IdentityIssuerBuiltin].issuer != issuer) {
		return nil, errors.New("provider requires a token validator and issuer")
	}
	verify := func(_ context.Context, token string) (Actor, error) {
		claims, err := validate(token)
		if err != nil {
			return Actor{}, errors.New("token is invalid")
		}
		return ActorFromIdentity(claims, issuer)
	}
	return newHandler(store, verify, areas, maxAge, browser)
}

func NewHandler(store Store, verify VerifyToken, areas ResolveAreas, maxAge time.Duration) (http.Handler, error) {
	return newHandler(store, verify, areas, maxAge, nil)
}

func newHandler(store Store, verify VerifyToken, areas ResolveAreas, maxAge time.Duration, browser *BrowserLogin) (http.Handler, error) {
	if store == nil || verify == nil || areas == nil || maxAge <= 0 {
		return nil, errors.New("provider requires a store, token verifier, release catalog and observation lifetime")
	}
	mux := http.NewServeMux()
	h := &handler{store: store, verify: verify, browser: browser, areas: areas, maxAge: maxAge, now: time.Now}
	if browser != nil {
		h.ops = newOperations(store, browser.db, browser.issuers[IdentityIssuerBuiltin].issuer, browser.standing, maxAge)
	}
	h.registerRoutes(mux.HandleFunc)
	if browser != nil {
		return browser.console(mux), nil
	}
	return mux, nil
}

func (h *handler) registerRoutes(handle func(string, func(http.ResponseWriter, *http.Request))) {
	handle("GET /provider/v1/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(openAPI)
	})
	const project = "/provider/v1/projects/{project}"
	handle("GET "+project+"/placements", h.require(PermissionRead, h.listPlacements))
	handle("GET "+project+"/placements/{id}", h.require(PermissionRead, h.getPlacement))
	handle("POST "+project+"/placements", h.require(PermissionPlace, h.registerPlacement))
	handle("POST "+project+"/placements/reserve", h.require(PermissionPlace, h.registerPlacement))
	handle("POST "+project+"/placements/confirm", h.require(PermissionPlace, h.registerPlacement))
	handle("POST "+project+"/placements/{id}/retire", h.require(PermissionPlace, h.retirePlacement))
	handle("POST "+project+"/placements/{id}/abandon", h.require(PermissionPlace, h.retirePlacement))
	handle("GET "+project+"/instances", h.require(PermissionRead, h.list))
	handle("GET "+project+"/instances/{id}", h.require(PermissionRead, h.get))
	handle("GET "+project+"/instances/{id}/capabilities", h.require(PermissionRead, h.capabilities))
	handle("GET "+project+"/instances/{id}/management", h.require(PermissionRead, h.management))
	handle("POST "+project+"/instances/{id}/management", h.require(PermissionManage, h.acting(h.manage)))
	handle("GET "+project+"/releases/{release}/profiles", h.require(PermissionRead, h.profiles))
	handle("GET "+project+"/usage", h.require(PermissionUsage, h.usageMonth))
	handle("GET "+project+"/usage/tenants", h.require(PermissionUsage, h.usageTenants))
	handle("GET "+project+"/usage/tenant", h.require(PermissionUsage, h.usageTenant))
	handle("GET "+project+"/usage/export", h.require(PermissionUsage, h.usageExport))
	handle("POST "+project+"/instance-plans", h.require(PermissionPlan, h.plan))
	handle("POST "+project+"/instance-adoptions", h.require(PermissionAccept, h.accept))
	handle("POST "+project+"/instances", h.require(PermissionPlan, unavailable))
	const operation = project + "/instances/{id}/operations"
	handle("GET "+project+"/instances/{id}/preflight", h.require(PermissionRead, h.operating(h.preflightOperation)))
	handle("GET "+operation, h.require(PermissionRead, h.operating(h.listOperations)))
	handle("GET "+operation+"/{operation}", h.require(PermissionRead, h.operating(h.getOperation)))
	handle("POST "+operation, h.require(PermissionRequest, h.acting(h.requestOperation)))
	handle("POST "+operation+"/{operation}/approvals", h.require(PermissionApprove, h.acting(h.approveOperation)))
	handle("POST "+operation+"/{operation}/cancel", h.require(PermissionRequest, h.acting(h.endOperation(false))))
	handle("POST "+operation+"/{operation}/close", h.require(PermissionApprove, h.acting(h.endOperation(true))))
}

type projectHandler func(http.ResponseWriter, *http.Request, string, Actor)

func (h *handler) require(permission string, next projectHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var actor Actor
		var err error
		if h.browser != nil && (len(r.CookiesNamed(sessionCookie)) != 0 || len(r.Header.Values("X-Fleet-Session")) != 0) {
			actor, err = h.browser.actor(w, r)
			if errors.Is(err, errStandingUnavailable) {
				fail(w, http.StatusServiceUnavailable, "StandingUnavailable")
				return
			}
		} else if token, ok := auth.BearerToken(r.Header); ok {
			actor, err = h.verify(r.Context(), token)
		}
		if err != nil || actor.Issuer == "" || actor.Subject == "" || actor.Incarnation == "" || actor.Sid == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(w, http.StatusUnauthorized, CodeUnauthorized)
			return
		}
		project := r.PathValue("project")
		allowed, err := h.store.Authorized(r.Context(), project, actor, permission)
		if err != nil {
			fail(w, http.StatusServiceUnavailable, CodeInventoryUnavailable)
			return
		}
		if !allowed {
			fail(w, http.StatusNotFound, CodeNotFound)
			return
		}
		next(w, r, project, actor)
	}
}

type instancePage struct {
	Items     []Instance `json:"items"`
	NextAfter string     `json:"nextAfter,omitempty"`
}

// pageLimit reads the page size, or answers the request with a refusal.
func pageLimit(w http.ResponseWriter, query url.Values) (int, bool) {
	s := query.Get("limit")
	if s == "" {
		return defaultPage, true
	}
	limit, err := strconv.Atoi(s)
	if err != nil || limit < 1 || limit > maxPage {
		fail(w, http.StatusBadRequest, "InvalidLimit")
		return 0, false
	}
	return limit, true
}

func (h *handler) list(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	query := r.URL.Query()
	limit, ok := pageLimit(w, query)
	if !ok {
		return
	}
	health := metav1.ConditionStatus(query.Get("ready"))
	switch health {
	case "", metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionUnknown:
	default:
		fail(w, http.StatusBadRequest, "InvalidReadyFilter")
		return
	}
	// Sized by the constant ceiling, not the request: limit is already refused above maxPage.
	page := instancePage{Items: make([]Instance, 0, maxPage)}
	now := h.now()
	after, cluster := query.Get("after"), query.Get("cluster")
	// A full page of matching verdicts may span several pages of stored observations.
	for {
		records, err := h.store.List(r.Context(), project, cluster, after, maxPage)
		if err != nil {
			storeError(w, err)
			return
		}
		for _, record := range records {
			after = record.ID
			view, err := inventoryFor(project, record, now, h.maxAge)
			if err != nil || (health != "" && view.Ready != health) {
				continue
			}
			if len(page.Items) == limit {
				page.NextAfter = page.Items[limit-1].ID
				writeJSON(w, http.StatusOK, page)
				return
			}
			page.Items = append(page.Items, view)
		}
		if len(records) < maxPage {
			writeJSON(w, http.StatusOK, page)
			return
		}
	}
}

func (h *handler) lookup(r *http.Request, project string) (Instance, error) {
	record, err := h.store.Get(r.Context(), project, r.PathValue("id"))
	if err != nil {
		return Instance{}, err
	}
	return inventoryFor(project, record, h.now(), h.maxAge)
}

func (h *handler) get(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	view, err := h.lookup(r, project)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type capabilities struct {
	Mode              string   `json:"mode"`
	ExecutableActions []string `json:"executableActions"`
	Reason            string   `json:"reason"`
}

func (h *handler) capabilities(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	view, err := h.lookup(r, project)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, capabilities{
		Mode: view.Mode, ExecutableActions: []string{}, Reason: CodeNotExecutableInThisBuild,
	})
}

func (h *handler) profiles(w http.ResponseWriter, r *http.Request, _ string, _ Actor) {
	profiles := make(map[string][]string, 4)
	for _, name := range []string{"default", "full", "telemetry", "ingest-only"} {
		areas, err := h.areas(r.PathValue("release"), name, nil)
		if err != nil {
			if errors.Is(err, ErrUnknownRelease) {
				fail(w, http.StatusNotFound, "ReleaseCatalogUnavailable")
			} else {
				fail(w, http.StatusServiceUnavailable, "ReleaseCatalogUnavailable")
			}
			return
		}
		profiles[name] = areas
	}
	writeJSON(w, http.StatusOK, profiles)
}

type planRequest struct {
	Action  string  `json:"action"`
	Binding Binding `json:"binding"`
}

type adoptionPlan struct {
	Action             string    `json:"action"`
	Project            string    `json:"project"`
	Actor              Actor     `json:"actor"`
	Binding            Binding   `json:"binding"`
	ExpectedGeneration int64     `json:"expectedGeneration"`
	Release            string    `json:"release"`
	ResolvedAreas      []string  `json:"resolvedAreas"`
	AreaDiff           *areaDiff `json:"areaDiff,omitempty"`
	Mode               string    `json:"mode"`
	ExpiresAt          time.Time `json:"expiresAt"`
	Digest             string    `json:"digest,omitempty"`
}

type areaDiff struct {
	Missing    []string `json:"missing"`
	Additional []string `json:"additional"`
}

type releaseCatalogRefusal struct {
	Reason  string `json:"reason,omitempty"`
	Code    string `json:"code"`
	Release string `json:"release"`
}

func diffObservedAreas(record InventoryRecord, resolved []string) *areaDiff {
	if record.Status.ObservedGeneration != record.Generation || len(record.Status.Areas) == 0 {
		return nil
	}
	diff := &areaDiff{Missing: []string{}, Additional: []string{}}
	visible := make(map[string]bool, len(record.Status.Areas))
	for _, area := range record.Status.Areas {
		if area.Present != nil {
			visible[area.Name] = *area.Present
		}
	}
	for _, area := range resolved {
		if present, observed := visible[area]; observed && !present {
			diff.Missing = append(diff.Missing, area)
		}
	}
	for area, present := range visible {
		if present && !slices.Contains(resolved, area) {
			diff.Additional = append(diff.Additional, area)
		}
	}
	slices.Sort(diff.Additional)
	return diff
}

func (h *handler) plan(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request planRequest
	if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF ||
		request.Binding.ClusterID == "" || request.Binding.InstanceName == "" ||
		request.Binding.InstanceUID == "" || request.Binding.EnrollmentUID == "" {
		fail(w, http.StatusBadRequest, "InvalidPlanRequest")
		return
	}
	if request.Action != "adopt" {
		unavailable(w, r, project, actor)
		return
	}
	record, err := h.store.AdoptionTarget(r.Context(), project, request.Binding.ClusterID, request.Binding.InstanceName)
	if err != nil {
		storeError(w, err)
		return
	}
	if err := checkAdoption(project, request.Binding, record, h.now(), h.maxAge); err != nil {
		storeError(w, err)
		return
	}
	plan, err := h.store.RecordPlan(r.Context(), record, actor, h.areas)
	if errors.Is(err, ErrUnknownRelease) {
		refusal := releaseCatalogRefusal{Code: "ReleaseCatalogUnavailable", Release: record.Spec.ImageVersion}
		if errors.Is(err, errCandidateMismatch) {
			refusal.Reason = "PrereleaseCatalogMismatch"
		}
		writeJSON(w, http.StatusUnprocessableEntity, refusal)
		return
	}
	if errors.Is(err, errUnresolvedDeclaration) {
		fail(w, http.StatusUnprocessableEntity, "DeclarationCannotBeResolved")
		return
	}
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func buildPlan(record InventoryRecord, actor Actor, expires time.Time, areas ResolveAreas) (adoptionPlan, error) {
	release := record.Spec.ImageVersion
	resolved, err := areas(release, record.Spec.Profile, record.Spec.ExtraFunctionalAreas)
	if err != nil {
		return adoptionPlan{}, fmt.Errorf("%w: %w", errUnresolvedDeclaration, err)
	}
	plan := adoptionPlan{
		Action: "adopt", Project: record.Project, Actor: actor, Binding: record.Binding,
		ExpectedGeneration: record.Generation, Release: release, ResolvedAreas: resolved,
		AreaDiff: diffObservedAreas(record, resolved), Mode: "observeOnly", ExpiresAt: expires.UTC(),
	}
	body, err := json.Marshal(plan)
	if err != nil {
		return adoptionPlan{}, err
	}
	digest := sha256.Sum256(body)
	plan.Digest = hex.EncodeToString(digest[:])
	return plan, nil
}

// planDigest reads a request naming one accepted or issued plan, or answers that it does not.
func planDigest(w http.ResponseWriter, r *http.Request) (string, bool) {
	var request struct {
		Digest string `json:"digest"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) == nil && decoder.Decode(new(any)) == io.EOF {
		raw, err := hex.DecodeString(request.Digest)
		if err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == request.Digest {
			return request.Digest, true
		}
	}
	fail(w, http.StatusBadRequest, "InvalidPlanDigest")
	return "", false
}

func (h *handler) accept(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	digest, ok := planDigest(w, r)
	if !ok {
		return
	}
	if err := h.store.AcceptPlan(r.Context(), project, actor, digest, h.areas, h.maxAge); err != nil {
		storeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func unavailable(w http.ResponseWriter, _ *http.Request, _ string, _ Actor) {
	fail(w, http.StatusNotImplemented, CodeNotExecutableInThisBuild)
}

func storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, ErrStaleBinding):
		fail(w, http.StatusConflict, "StaleBinding")
	default:
		fail(w, http.StatusServiceUnavailable, CodeInventoryUnavailable)
	}
}

func fail(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
