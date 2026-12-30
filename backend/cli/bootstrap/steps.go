// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/secretenv"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/fatih/color"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// natsAuthorityClient builds the client a bootstrap reads the broker's existing authority with. A
// variable so a test that has no cluster can hand it a fake; nothing else replaces it.
var natsAuthorityClient = func(kubeContext string) (kubernetes.Interface, error) {
	_, _, t, err := kubeClients(kubeContext)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// defaultProfile is used when the user does not specify one: the standard system —
// the whole device/telemetry/automation platform, and the right default for a
// complete instance. It deliberately is NOT "full": full additionally ships the areas
// that reach outside the instance (AI inference, outbound connectors, MCP), each of
// which carries a decision an operator should make rather than inherit — a paid
// provider key, an egress surface, an agent-facing API. Pass --profile full to get
// everything. (The chart schema accepts: default, full, telemetry, ingest-only.)
const defaultProfile = "default"

// Local developer build-path conventions (mirrors deploy/local). The registry
// is reachable from the host as ImageRegistry (localhost:<port>) and from the
// cluster nodes via the same name on the kind docker network.
const (
	registryContainerName = "kind-registry"
	kindNetwork           = "kind"
	// 🔴 PINNED BY DIGEST, with the tag kept beside it so a reader can see the
	// version. `registry:3` is not a version — it is a name Docker Hub can
	// repoint, so an unpinned tag is a third-party dependency that moves under a
	// build with no commit here to show for it, pulled anonymously and therefore
	// subject to that registry's rate limits and outages.
	//
	// dcctl and the upgrade, sharelink and harborpulse rigs share kind-registry.
	// dcctl can also restart a stopped registry. Keep the pins in sync so
	// the same image is used regardless of which caller creates it first.
	//
	// hack/check-image-pins.sh enforces the shape for the shell sites; this
	// one is pinned by TestLocalRegistryImageIsDigestPinned, because teaching a
	// shell tokenizer to read Go would trade a rule that is right for one that is
	// nearly right. To move the pin: `crane digest registry:<version>`.
	localRegistryImage = "registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2"
)

// doing prints a white "doing…" progress line (house style) on the process's own
// stdout. Code an install engine runs prints through out(ctx) instead; see console.
func doing(msg string) { stdConsole.doing(msg) }

// done prints a green "done." after a doing() line.
func done() { stdConsole.done() }

// fail prints a red "failed." after a doing() line and wraps the error.
func fail(what string, err error) error { return stdConsole.fail(what, err) }

// wouldDo prints what a step WOULD do under --dry-run.
func wouldDo(msg string) { stdConsole.wouldDo(msg) }

// stepRenderConfig generates per-instance values into State. This step actually
// populates state (namespace, generated DB password, resolved profile) so later
// steps and the report have something concrete to consume.
func stepRenderConfig(ctx context.Context, st *State) error {
	if st.Values == nil {
		st.Values = map[string]string{}
	}

	// Default the profile when empty so downstream config is deterministic.
	if st.Profile == "" {
		st.Profile = defaultProfile
	}

	// The chart deploys every per-instance workload into the instance's own namespace
	// (templates/namespace.yaml derives it from .Values.instance.id), so the readiness
	// gate and the report must target exactly that. What it is called is InstanceNamespace's
	// to decide, and the chart has to agree with it — this value travels no further than
	// st.Values["namespace"], which is where the gate and the report read it from.
	namespace := InstanceNamespace(st.Instance)

	out(ctx).doing(fmt.Sprintf("rendering config for instance %q (profile %q)", st.Instance, st.Profile))

	// Collected and printed once the step's progress line is closed. See done() below.
	var notes []string

	// ASK THE CLUSTER WHAT THIS INSTANCE IS ALREADY RUNNING, ONCE, BEFORE MINTING
	// ANYTHING.
	//
	// Every credential below is generated, and a re-run that generates a fresh one
	// does not "update" a live instance — it rotates a secret out from under it. So
	// the one question that governs all of them is asked here, in one place: is there
	// an instance, and what is it holding? A credential added to this step later
	// should reuse `deployed` the same way, which is the point of hoisting it.
	//
	// Skipped under --dry-run, which deploys nothing and so cannot damage anything;
	// it mints throwaway values purely so the rendered plan is complete.
	//
	// Note this is a lookup, not a guard: a nil result means "fresh install, mint
	// everything", and an ERROR means we could not tell — which fails the run rather
	// than guessing, because guessing wrong is the destructive direction. See
	// DeployedInstanceConfig.
	var (
		deployed *config.InstanceConfiguration
		err      error
	)
	if !st.DryRun {
		deployed, err = lookupDeployedInstance(ctx, st.KubeContext, st.Instance)
		if err != nil {
			return out(ctx).fail("checking for an existing instance", err)
		}
	}

	// SETTLE THE ARCHIVE PATH THE EVENT STORE OWNS, FROM WHAT IT IS ALREADY ARCHIVING
	// UNDER — not from this run's flags (ADR-020 A2.5 / ADR-028).
	//
	// Same shape, same reason as the credentials above: the path is permanent
	// configuration and --restore-* is a one-shot flag, so deriving it from the flag
	// would let an ordinary flagless re-run retarget a LIVE cluster's WAL archive at
	// a path holding no base backup — silently, on a green run. See
	// resolveArchivePaths.
	//
	// 🔴 DONE UNDER --dry-run TOO, unlike the credential lookup above. That one is
	// skipped because a dry run mints throwaway values it will never deploy; this
	// one is a READ, and a dry run that skips it predicts the OPPOSITE of what the
	// real run does. Both consumers were wrong without it: the "this restore will
	// not run" warning — the single most valuable thing a rehearsal could surface —
	// never fired, and a flagless dry run against an already-restored instance
	// showed its archive path being REMOVED, a plan alarming enough to invite an
	// operator to "fix" it.
	//
	// Best-effort here and fail-closed on a real run, which is the one asymmetry
	// that is right: a dry run is often aimed at a cluster that does not exist yet,
	// and failing it on an unreachable API server would break the rehearsal for the
	// case it serves best. Acting on a wrong answer costs nothing when nothing is
	// applied.
	var live clusterArchiveState
	live, err = readLiveArchiveState(ctx, st.KubeContext, st.Instance)
	switch {
	case err != nil && !st.DryRun:
		return out(ctx).fail("reading the database archive state", err)
	case err != nil:
		live = clusterArchiveState{}
		notes = append(notes, fmt.Sprintf(
			"could not read the database archive state (%v); the plan below assumes a fresh cluster", err))
	}
	// SETTLE EVERY CREDENTIAL THIS RUN NEEDS, BEFORE ANYTHING IS APPLIED.
	//
	// 🔴 THE ORDER IS THE WHOLE POINT, AND IT IS NOT THE OBVIOUS ONE. These values
	// used to be OpenTofu's: the two databases got theirs from a variable whose
	// default was a literal in this repository, and the broker's authority was an
	// OUTPUT of the apply that the Helm step consumed afterwards. CloudNativePG
	// builds the owner role when it CREATES the Cluster, so a credential settled
	// after the apply is one the role never hears about — and a CA that only exists
	// after the apply cannot be in the document the apply's own release mounts.
	// Settling here reverses both arrows: the apply RECEIVES these, and the private
	// half of the authority never reaches its state at all.
	//
	// resolveCredentials decides which of them a live instance keeps; see the reuse
	// policy there for why that answer differs per credential.
	st.Credentials, err = settleCredentials(ctx, st, liveArchiveState{Tsdb: live})
	if err != nil {
		return out(ctx).fail("settling this instance's credentials", err)
	}

	// The broker's authority and leaf. The LEAF is issued on every run (renewal of an aging leaf
	// belongs to `dcctl upgrade`), but the AUTHORITY is kept when the instance already has one:
	// devices pin it, so a re-run must not rotate it. See settleNATSTLS.
	var authorityReader kubernetes.Interface
	if !st.DryRun {
		t, kerr := natsAuthorityClient(st.KubeContext)
		if kerr != nil {
			return out(ctx).fail("reaching the cluster to look for the broker's existing authority", kerr)
		}
		authorityReader = t
	}
	st.NATSTLS, err = settleNATSTLS(ctx, authorityReader, st, time.Now().UTC())
	if err != nil {
		return out(ctx).fail("settling the broker's certificate authority", err)
	}
	st.Values["natsCA"] = st.NATSTLS.CACertPEM

	paths := resolveArchivePaths(live, st.Restore, freshTsdbArchivePath(st.Instance, st.InstanceUID), time.Now().UTC())
	st.Values["backupServerNameTsdb"] = paths.Tsdb
	if st.Restore.RestoresEventStore() {
		notes = append(notes, eventStoreRestoreNote(st.Restore, paths.Tsdb))
		if backupSnapshotClass(st) != "" {
			notes = append(notes, snapshotRestoreNote("event store"))
		}
	}
	// 🔴 A restore aimed at a store that already exists does NOTHING — CloudNativePG
	// reads `spec.bootstrap` when it CREATES a Cluster. The apply is green, the
	// operator is told a restore was requested, and no data moves. Say it here, out
	// loud, because from the outside "it restored" and "it declined to restore" look
	// identical.
	for _, name := range paths.AlreadyLive {
		out(ctx).println(color.YellowString("  %s", alreadyLiveRestoreNote(name)))
	}

	// The NATS broker-auth credentials (ADR-025): the callout issuer nkey and the
	// shared service password. These can't be generated declaratively (nkeys aren't a
	// TF primitive), so dcctl mints them here and threads the public issuer + bcrypt
	// password hash into the NATS config (applyInfra) and the seed + plaintext
	// password into the services' instance config (helmInstall) — one mint, both
	// sides, so the hash and the plaintext it verifies can't drift.
	//
	// A RE-RUN MUST NOT MINT. The two sides of that pair are updated by different
	// mechanisms with different timing — the broker picks up its ConfigMap when its
	// reloader sidecar sees the projected file change, the services get theirs when
	// Helm rolls the pods — so fresh credentials mean an interval in which the broker
	// enforces one password and the pods present another. Every pod that starts in
	// that interval dies on `nats: Authorization Violation`, which is enough to fail
	// the Helm step of the very run that caused it, and enough to leave device
	// connects rejected while the callout responder signs with a seed the broker no
	// longer trusts. It is silent, delayed, and detached from its cause.
	// Read once. The dry-run branch below reports on the same value the switch consulted,
	// rather than asking again — two reads of one file is two chances to disagree.
	localRecord := readDeployedBrokerRecord(st.Instance)

	var creds natsauth.Credentials
	switch {
	case deployed != nil:
		// The hashes the broker is ALREADY configured with, so reuse means reuse:
		// bcrypt salts, so re-hashing an unchanged password writes a different string
		// and — now that the broker adopts its config by rolling on a checksum change
		// — that would restart the broker on every idempotent re-run. Best-effort by
		// design: an empty result costs a fresh hash, and a supplied one is used only
		// if it verifies against the plaintext below.
		creds, err = brokerCredentialsFromRunning(ctx, st,
			deployed.Infrastructure.Nats.Auth.CalloutIssuerSeed,
			deployed.Infrastructure.Nats.Auth.CalloutXKeySeed,
			deployed.Infrastructure.Nats.Auth.IdentityPassword,
			deployed.Infrastructure.Nats.Auth.AreaPasswords,
			deployed.Infrastructure.Nats.Auth.Password,
			deployed.Infrastructure.Nats.Auth.SysPassword)
		if err != nil {
			return out(ctx).fail("reusing the running instance's NATS auth credentials", err)
		}
		notes = append(notes, "NATS broker credentials reused from the running instance")
	default:
		// NO DEPLOYED INSTANCE — WHICH IS NOT THE SAME AS NO DEPLOYED BROKER. The
		// lookup above reads the instance chart's config, written by the chart install,
		// while the BROKER is configured by the infrastructure apply — two steps earlier.
		// A run that died between them left a live
		// broker whose credentials this branch would happily rotate out from under it,
		// permanently, because nothing the cluster still holds can be turned back into
		// the seed and plaintexts. broker_record.go is the bridge, and this is the only
		// place it is consulted: the deployed instance config stays authoritative
		// whenever it exists, because it is what the running SERVICES are actually
		// holding, and a disagreement between the two means services are already failing
		// to connect — exactly when preferring the config is what lets a re-run repair.
		//
		// The record cannot make this branch fail. A missing, torn or foreign record
		// reads as absent and mints, which is what this branch did before it existed.
		if localRecord != nil && !st.DryRun {
			// 🔴 A RECORD THAT DOES NOT WORK IS A RECORD THAT IS NOT THERE. readBrokerRecord
			// screens shape, not cryptography: a hand-edited file can carry a non-empty seed
			// that is not a valid nkey, and CredentialsFromDeployed rejects it on the CRC.
			// Returning that error would be a bootstrap that fails in the render step where it used to
			// succeed — the standing objection to adding this read at all — so it falls
			// through to the mint below, loudly. Post-adoption a wrong mint converges on the
			// broker's next roll; a refused run does not converge on anything.
			reused, rerr := brokerCredentialsFromRunning(ctx, st,
				localRecord.IssuerSeed, localRecord.XKeySeed, localRecord.IdentityPassword,
				localRecord.AreaLogins, localRecord.ServicePassword, localRecord.SysPassword)
			if rerr == nil {
				creds = reused
				notes = append(notes, "NATS broker credentials reused from this machine's bootstrap record")
				break
			}
			notes = append(notes, fmt.Sprintf(
				"the bootstrap record for this instance is unusable (%v); minting fresh broker "+
					"credentials, which a running broker would be reconfigured with", rerr))
		}
		creds, err = mintBrokerCredentials()
		if err != nil {
			return out(ctx).fail("minting NATS auth credentials", err)
		}
	}
	setBrokerCredentialValues(st, creds)
	// A run without the shared login must give every area one of its own and tell them so.
	if err := checkSharedLoginHasSuccessors(st); err != nil {
		return out(ctx).fail("settling the broker logins", err)
	}
	// A LIVE instance whose broker does not encrypt its callout yet keeps it that way for this run:
	// the responder must be rolled onto a build that can open encrypted requests first, and the
	// pipeline applies the broker before the services. `dcctl upgrade` orders that correctly.
	if deployed != nil && withholdXKeyFromBroker(ctx, st) {
		notes = append(notes, "this instance's broker is not encrypting its device auth callout yet; "+
			"this run leaves it so, because the services roll after the broker here. "+
			"Run `dcctl upgrade` to enable it in the order that does not interrupt device connects")
	}

	// RECORD THEM BEFORE ANYTHING CONSUMES THEM — the same placement, and the same
	// reasoning, as the root-key escrow write further down: the value of the artifact is
	// that it exists for every broker that exists, so a run that cannot write one must not
	// go on to configure a broker whose credentials have no second copy.
	//
	// Rewritten on every real run, including a reuse, so the record can never drift from
	// the instance config. That makes it a no-op write in the healthy case and a repair
	// when a stale record survived a rebuild.
	//
	// 🔴 NEVER UNDER --dry-run. A dry run skips the cluster lookup and mints throwaway
	// values; writing them here would overwrite the only bridge copy of a live
	// half-bootstrapped broker's credentials with garbage — worse than the defect this
	// record exists to fix. It reads the record (above) and reports, which is what a
	// rehearsal owes the operator.
	//
	// Failing the run on a write error is deliberate and costs nothing: the directory is
	// the one OpenTofu is about to write its state into, so a run that cannot write here
	// was going to die at the infrastructure apply anyway, later and with a worse message.
	if st.DryRun {
		// 🔑 REPORTED, NOT USED, AND WORDED FOR WHAT A REHEARSAL CAN ACTUALLY KNOW. A dry run
		// skips the deployed-instance lookup, so it cannot tell which of the two sources a
		// real run would take — and saying "reused from the record" over a healthy instance
		// would name the wrong one. The values it renders are throwaway either way, so the
		// record is not consulted for them at all; its existence is the useful fact.
		if localRecord != nil {
			notes = append(notes, "a bootstrap record for this instance exists on this machine; "+
				"a real run would reuse it if the instance itself is not yet deployed")
		}
	} else if err := storeBrokerRecord(st.Instance, brokerRecord{
		Instance:         st.Instance,
		Written:          time.Now().UTC(),
		IssuerSeed:       creds.IssuerSeed,
		XKeySeed:         creds.XKeySeed,
		IdentityPassword: creds.IdentityPassword,
		AreaLogins:       loginPlaintexts(creds),
		ServicePassword:  creds.ServicePassword,
		SysPassword:      creds.SysPassword,
	}); err != nil {
		return out(ctx).fail("recording the broker credentials before the broker is configured", err)
	}

	// The shared service secret (ADR-044 amendment) backing the synchronous
	// cross-service call primitive: a caller presents it to user-management's mint
	// endpoint for a short-lived service token. Threaded into every service's
	// instance config (helmInstall); user-management compares the presented value
	// against its copy. One secret, all services — the same trusted-boundary
	// tradeoff the NATS service credential above makes.
	//
	// Reused on a re-run for the same reason, with a narrower blast radius: every
	// service reads it from the one Secret and Helm rolls them together, so the
	// exposure is the rollout itself — a caller that has already restarted presenting
	// the new secret to a user-management that has not. That is a spell of failing
	// cross-service calls, not a broken instance, but it is still a rotation nobody
	// asked for.
	serviceSecret := ""
	if deployed != nil {
		serviceSecret = deployed.Infrastructure.ServiceAuth.Secret
	}
	if serviceSecret == "" {
		serviceSecret, err = randomSecret(32)
		if err != nil {
			return out(ctx).fail("minting service auth secret", err)
		}
	}
	st.Values["serviceAuthSecret"] = serviceSecret

	// Establish the instance secret-store root key (ADR-059): a base64-encoded
	// 256-bit KEK that wraps every per-secret DEK, threaded into every service's
	// instance config (helmInstall). One key for the whole instance.
	//
	// Normally minted fresh here and escrowed to a file the operator keeps, because
	// the K8s Secret this ends up in lives in etcd and etcd is in no backup the
	// platform takes — see escrow.go for what that costs at restore time. On the
	// recovery path the key instead comes FROM an escrow artifact, so that a fresh
	// cluster can read a restored database rather than rehydrating ciphertext
	// nothing alive can open.
	//
	// The three cases are decided here rather than anywhere downstream, because two
	// of them are irreversible and one of them used to be silent.
	secretsRootKey := st.Escrow.RestoredRootKey
	reused := false

	// 🔴 A RUN KILLED BEFORE THE HELM STEP LEFT AN ARTIFACT AND NO KEY IN THE CLUSTER, so
	// the decision to adopt that artifact's key has to be made HERE, before the mint — once
	// the default arm below has run, a second key exists and the only way to honour the
	// artifact is to refuse, which is what used to send the operator off to re-run with
	// --restore-root-key. See keyFromHalfBuiltEscrow for the evidence it requires. Never
	// consulted when restoring, dry-running, or when the instance's config document exists
	// (`deployed`): those have their own answers below.
	var (
		escrowedKey   string
		escrowedKeyID string
	)
	if secretsRootKey == "" && deployed == nil && !st.DryRun {
		escrowedKey, escrowedKeyID = keyFromHalfBuiltEscrow(ctx, st)
	}
	switch {
	case secretsRootKey != "":
		// Recovery: the key comes from the artifact — and the rule the default
		// branch below states applies here WORD FOR WORD. helmInstall upgrades an
		// existing release with this value, so aiming a restore at an instance that
		// is already alive under a different key rewrites its KEK and makes every
		// secret it holds permanently undecryptable, silently, on a run that reports
		// success. That is the same defect this switch was written to close; it was
		// closed on the re-run path and left open on this one.
		//
		// A genuine recovery runs where the instance does not exist at all, so this
		// costs nothing. Where it does exist, only an artifact carrying the key it is
		// already running is a no-op, and that case is worth allowing: re-running a
		// restore is exactly as ordinary as re-running a bootstrap.
		if err := refuseRestoreOverADifferentKey(st, deployed, secretsRootKey); err != nil {
			return out(ctx).fail("restoring the root key", err)
		}
		notes = append(notes, fmt.Sprintf("root key restored from %s", st.Escrow.RestoredFrom))

	case deployed != nil && deployed.Infrastructure.Secrets.RootKey != "":
		// A RE-RUN MUST NOT MINT. helmInstall upgrades an existing release with
		// whatever is in this value, so minting here would rewrite the KEK of a live
		// instance and make every secret it has stored permanently undecryptable —
		// silently, on a run that reports success, of a pipeline that documents itself
		// as idempotent. The lookup that answers this failed closed above, so reaching
		// here on a live instance without its key is not possible by accident.
		secretsRootKey = deployed.Infrastructure.Secrets.RootKey
		reused = true
		notes = append(notes, "root key reused from the running instance")

	case escrowedKey != "":
		// The artifact IS the escrow of the key this half-built instance is being built
		// around, so it is neither rewritten nor refused. `reused` stays false: it routes
		// to ReconcileEscrow, and the write below is skipped by escrowedKey instead.
		secretsRootKey = escrowedKey
		notes = append(notes, fmt.Sprintf(
			"escrow artifact %s already holds this instance's key (key id %s); reusing it",
			st.Escrow.Path, escrowedKeyID))

	default:
		secretsRootKey, err = randomKeyBase64(32)
		if err != nil {
			return out(ctx).fail("minting secrets root key", err)
		}
	}
	st.Values["secretsRootKey"] = secretsRootKey

	// Escrow it BEFORE it is used for anything. The whole value of the artifact is
	// that it exists for every instance that exists, so a run that cannot write one
	// must not go on to build an instance around a key with no second copy — the
	// resulting cluster would look perfectly healthy and be unrecoverable.
	if st.Escrow.Path != "" {
		switch {
		case st.DryRun:
			// A dry run must predict the same outcome the real run produces, so it
			// checks the destination rather than assuming it is free. Reporting a clean
			// plan for a run that dies in the render step is the defect this whole line exists
			// to avoid.
			if _, statErr := os.Stat(st.Escrow.Path); statErr == nil {
				notes = append(notes, fmt.Sprintf(
					"an escrow artifact already exists at %s; a real run would stop here", st.Escrow.Path))
			} else {
				notes = append(notes, "would write the root-key escrow to "+st.Escrow.Path)
			}
		case escrowedKey != "":
			// Already on disk and already proven to open this key; writing would only
			// collide with it.
			st.EscrowOutcome = string(escrowVerified)
		case reused:
			outcome, recErr := ReconcileEscrow(st.Escrow, secretsRootKey, st.Instance, time.Now().UTC())
			if recErr != nil {
				return out(ctx).fail("reconciling the root-key escrow", recErr)
			}
			st.EscrowOutcome = outcome
			notes = append(notes, "root-key escrow "+outcome)
		default:
			if err := WriteEscrow(st.Escrow, secretsRootKey, st.Instance, time.Now().UTC()); err != nil {
				return out(ctx).fail("escrowing the secret-store root key", err)
			}
			st.EscrowOutcome = string(escrowWritten)
		}
	}

	// Re-settle the image source. The command layer resolves this before the
	// cluster exists and the two steps ahead of this one consume it, so on the
	// bootstrap path the call below is a no-op that recomputes the label. It stays
	// here because it is idempotent and because a State assembled by anything
	// other than the bootstrap command still gets a sane answer rather than an
	// empty registry. See ResolveImageSource.
	img, err := ResolveImageSource(st.ImageRegistry, st.ImageVersion, st.BuildImages)
	if err != nil {
		return out(ctx).fail("resolving image source", err)
	}
	st.ImageRegistry, st.ImageVersion = img.Registry, img.Version
	imageSource := img.Label

	st.Values["instance"] = st.Instance
	st.Values["namespace"] = namespace
	// Profile label. When --enable-area added areas the deployment is an explicit set,
	// so name the base profile and the additive delta rather than a bare (possibly
	// empty) profile — otherwise a run that deployed lwm2m-ingest would report only
	// "default" and hide it.
	profileLabel := st.Profile
	if len(st.EnableAreas) > 0 {
		base := st.Profile
		if base == "" {
			base = "default"
		}
		profileLabel = fmt.Sprintf("%s (+ %s)", base, strings.Join(st.EnableAreas, ", "))
	}
	st.Values["profile"] = profileLabel

	// Ingress host + scheme. Default to DefaultIngressHost; a loopback host
	// (localhost/127.0.0.1) needs no /etc/hosts edit. TLS is on unless --no-tls,
	// which serves plain HTTP — a self-signed cert adds friction with no benefit
	// on localhost.
	st.Values["ingressHost"] = ingressHostFor(st)

	scheme := "https"
	if st.NoTLS {
		scheme = "http"
	}
	st.Values["scheme"] = scheme
	// NOTE: there is deliberately no generated database password here. One used to be
	// minted and stashed in Values on every run, and nothing ever read it — the
	// relational Postgres takes its credentials from the OpenTofu `postgres_password`
	// variable, which is stable across applies. It was removed rather than wired up:
	// it looked like a rotating credential in the audit of this step (which is how it
	// was found) while being dead weight, and a value nothing consumes is not the
	// place to introduce database credential management.
	st.Values["imageRegistry"] = st.ImageRegistry
	st.Values["imageVersion"] = st.ImageVersion
	st.Values["imageSource"] = imageSource
	out(ctx).done()
	// Printed AFTER done(), because doing() leaves its line unterminated and anything
	// written before the matching done() lands in the middle of it.
	for _, n := range notes {
		out(ctx).printf("  %s\n", color.WhiteString(n))
	}
	return nil
}

// stepLocalRegistry ensures a local registry exists and builds+pushes images
// from source for the developer build path. End users pull published images, so
// this is a no-op unless BuildImages is set.
func stepLocalRegistry(ctx context.Context, st *State) error {
	if !st.BuildImages {
		out(ctx).doing("local image registry")
		out(ctx).println(color.GreenString("not needed (using published images)."))
		return nil
	}
	if err := requireResolvedImages(st, "building images from source"); err != nil {
		return err
	}

	if st.DryRun {
		out(ctx).doing("ensuring local registry + building images from source")
		out(ctx).println()
		out(ctx).wouldDo(fmt.Sprintf("provision a registry at %s, wire it to the kind network, and ko-build+push images at tag %q",
			installflow.RedactURL(st.ImageRegistry), st.ImageVersion))
		return nil
	}

	root, err := repoRoot()
	if err != nil {
		return err
	}

	out(ctx).doing("ensuring local image registry")
	if err := ensureLocalRegistry(ctx, st); err != nil {
		return out(ctx).fail("provisioning local registry", err)
	}
	out(ctx).done()

	out(ctx).doing("building + pushing images from source (ko)")
	if err := buildImages(ctx, root, st); err != nil {
		return out(ctx).fail("building images", err)
	}
	out(ctx).done()
	return nil
}

// ensureLocalRegistry starts the localRegistryImage container (if not running), connects
// it to the kind network so cluster nodes can pull by reference, and advertises
// it to the cluster via the KEP-1755 ConfigMap.
func ensureLocalRegistry(ctx context.Context, st *State) error {
	port := registryPort(st.ImageRegistry)

	if err := ensureRegistryContainer(ctx, port); err != nil {
		return err
	}

	// KEP-1755 ConfigMap so tooling in the cluster can discover the registry.
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return err
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "local-registry-hosting", Namespace: "kube-public"},
		Data: map[string]string{
			"localRegistryHosting.v1": fmt.Sprintf("host: \"localhost:%s\"\nhelp: \"https://kind.sigs.k8s.io/docs/user/local-registry/\"\n", port),
		},
	}
	_, err = typed.CoreV1().ConfigMaps("kube-public").Create(ctx, cm, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		_, err = typed.CoreV1().ConfigMaps("kube-public").Update(ctx, cm, metav1.UpdateOptions{})
	}
	return err
}

// A missing container gives an empty result. A failed lookup must never trigger creation.
func registryState(ctx context.Context) (string, error) {
	state, err := outputOf(ctx, "docker", "ps", "-a", "--filter", "name=^/"+registryContainerName+"$", "--format", "{{.State}}")
	if err != nil {
		return "", fmt.Errorf("checking %s: %w", registryContainerName, err)
	}
	return strings.TrimSpace(state), nil
}

// Check HostConfig before starting a stopped container. Runtime port mappings
// are absent until it starts. Require the one loopback binding we create.
func checkRegistryConfig(ctx context.Context, port string) error {
	const format = `{{.Config.Image}} {{.Image}}{{range index .HostConfig.PortBindings "5000/tcp"}} {{.HostIp}}:{{.HostPort}}{{end}}`
	config, err := outputOf(ctx, "docker", "inspect", "-f", format, registryContainerName)
	if err != nil {
		return fmt.Errorf("inspecting %s: %w", registryContainerName, err)
	}
	ref, rest, _ := strings.Cut(strings.TrimSpace(config), " ")
	id, published, _ := strings.Cut(rest, " ")
	if published != "127.0.0.1:"+port {
		return fmt.Errorf("%s must publish 5000/tcp on 127.0.0.1:%s, got %q", registryContainerName, port, published)
	}

	tag, digest, _ := strings.Cut(localRegistryImage, "@")
	switch ref {
	case localRegistryImage, "registry@" + digest:
		return nil
	case tag:
		// docker-pull.sh gives mirror pulls a local tag. Verify the image
		// used by the container, since the tag can move after creation.
		digests, err := outputOf(ctx, "docker", "image", "inspect", "-f", "{{range .RepoDigests}}{{println .}}{{end}}", id)
		if err != nil {
			return fmt.Errorf("inspecting %s image: %w", registryContainerName, err)
		}
		for _, repoDigest := range strings.Fields(digests) {
			if strings.HasSuffix(repoDigest, "@"+digest) {
				return nil
			}
		}
	}
	return fmt.Errorf("%s uses image %q, expected %s", registryContainerName, ref, localRegistryImage)
}

func registryConnected(ctx context.Context) (bool, error) {
	connected, err := outputOf(ctx, "docker", "inspect", "-f",
		fmt.Sprintf(`{{if index .NetworkSettings.Networks %q}}true{{end}}`, kindNetwork), registryContainerName)
	if err != nil {
		return false, fmt.Errorf("checking %s network: %w", registryContainerName, err)
	}
	return strings.TrimSpace(connected) == "true", nil
}

func ensureRegistryContainer(ctx context.Context, port string) error {
	state, err := registryState(ctx)
	if err != nil {
		return err
	}
	if state == "" {
		runErr := run(ctx, "docker", "run", "-d", "--restart=always",
			"-p", fmt.Sprintf("127.0.0.1:%s:5000", port), "--name", registryContainerName, localRegistryImage)
		if runErr != nil {
			// Another bootstrap or rig may have claimed the name during the pull.
			if !strings.Contains(runErr.Error(), "container name") || !strings.Contains(runErr.Error(), "already in use") {
				return runErr
			}
			state, err = registryState(ctx)
			if err != nil || state == "" {
				return errors.Join(runErr, err)
			}
		}
	}
	switch state {
	case "": // Successfully created above.
	case "running", "exited", "created":
		if err := checkRegistryConfig(ctx, port); err != nil {
			return err
		}
		if state != "running" {
			if err := run(ctx, "docker", "start", registryContainerName); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unexpected %s state %q", registryContainerName, state)
	}

	// Docker may restore the attachment on start, or another caller may
	// connect between our inspection and the connect command.
	connected, err := registryConnected(ctx)
	if err != nil || connected {
		return err
	}
	if err := run(ctx, "docker", "network", "connect", kindNetwork, registryContainerName); err != nil {
		if connected, checkErr := registryConnected(ctx); !connected {
			return errors.Join(err, checkErr)
		}
	}
	return nil
}

// koBuild builds one Go module into one image reference and pushes it. --bare
// names the image exactly REGISTRY/<area>:TAG, matching what the chart and the
// operator overlay pull.
//
// Extracted from buildImages so `dcctl install` can build the operator WITHOUT
// building the services. The two verbs deploy different things — install puts the
// operator on a cluster, bootstrap puts services in a namespace — and a shared
// builder that always built everything would make `dcctl install --build` spend a
// full bootstrap's worth of ko builds on images it never applies.
func koBuild(ctx context.Context, root string, st *State, moduleDir, imageName string, extraEnv ...string) error {
	env := append(append(secretenv.Scrub(os.Environ()),
		"KO_DOCKER_REPO="+imageName,
		"KO_CONFIG_PATH="+filepath.Join(root, ".ko.yaml")), extraEnv...)
	var out string
	var err error
	for attempt := 1; ; attempt++ {
		out, err = koAttempt(ctx, moduleDir, env, "build", "--bare",
			"--tags", st.ImageVersion, "--platform", "linux/amd64", "./")
		if err == nil {
			return nil
		}
		// Only a registry rate limit is retried, and only a few times: any other
		// failure is a real one and ends the build on its first occurrence, and a
		// limit that does not lift ends it with the registry's own words.
		if attempt >= koBuildAttempts || !isRegistryRateLimit(out) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(attempt) * koRetryUnit):
		}
	}
	return fmt.Errorf("ko build %s: %w\n%s", installflow.RedactURL(imageName), err,
		installflow.RedactURLsInText(out))
}

// koBuildAttempts bounds the tries of one ko build against a registry rate limit.
const koBuildAttempts = 3

// koRetryUnit paces those tries (1x, then 2x). A variable so a test need not wait.
var koRetryUnit = 15 * time.Second

// isRegistryRateLimit reports whether ko's output says the base-image registry (cgr.dev,
// Docker Hub, ghcr.io) refused for rate, as opposed to any other failure.
func isRegistryRateLimit(out string) bool {
	low := strings.ToLower(out)
	return strings.Contains(low, "rate exceeded") || strings.Contains(low, "toomanyrequests") ||
		strings.Contains(low, "too many requests")
}

// koAttempt runs one ko command and returns its combined output. A variable for tests.
var koAttempt = func(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "ko", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// buildOperatorImage builds just the controller image the operator overlay names.
//
// This is `dcctl install --build`'s half of what stepLocalRegistry does for a
// bootstrap. It deliberately does NOT call dockerBuildNetwork: that check exists
// for the frontend's docker build, which this path never reaches, and refusing an
// install over a variable only the console build reads would be a refusal about
// something the operator does not use.
// Where the controller's source lives and what the built image is called are both
// the operator package's to answer, so that a build pushing to one name and an
// overlay pulling from another cannot happen. What ko does with them is this
// module's business, which is why the builder stays here — it builds the services
// too.
func buildOperatorImage(ctx context.Context, root string, st *State) error {
	return koBuild(ctx, root, st, operator.SourceDir(root),
		fmt.Sprintf("%s/%s", st.ImageRegistry, operator.ImageName))
}

// buildImages ko-builds every service (backend/services/*/main.go) and the
// operator, pushing to ImageRegistry at ImageVersion. --bare names each image
// exactly REGISTRY/<area>:TAG, matching what the chart and operator deploy pull.
func buildImages(ctx context.Context, root string, st *State) error {
	// Checked here rather than in buildFrontend, which runs last: see
	// dockerBuildNetwork for why an unusable value must not wait for it.
	if _, err := dockerBuildNetwork(); err != nil {
		return err
	}
	build := func(moduleDir, imageName string, extraEnv ...string) error {
		return koBuild(ctx, root, st, moduleDir, imageName, extraEnv...)
	}

	servicesDir := filepath.Join(root, "backend", "services")
	entries, err := os.ReadDir(servicesDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		moduleDir := filepath.Join(servicesDir, e.Name())
		if _, err := os.Stat(filepath.Join(moduleDir, "main.go")); err != nil {
			continue
		}
		if err := build(moduleDir, fmt.Sprintf("%s/%s", st.ImageRegistry, e.Name())); err != nil {
			return err
		}
	}
	// The broker administrator the chart's pre-install/pre-upgrade hook runs. It is not a service
	// (it serves nothing, and the chart gives it no Deployment), so it is not under services/;
	// the image is named for the module, as the chart pulls it.
	if err := build(filepath.Join(root, brokerAdminModuleDir), fmt.Sprintf("%s/%s", st.ImageRegistry, brokerAdminImageName)); err != nil {
		return err
	}
	// The broker itself: DeviceChain's nats-server build, which the infrastructure apply's nats
	// module pulls as {registry}/dc-nats-server:{tag}. Built here, ahead of that apply, because
	// the apply waits for the broker to be ready and a missing image would hold it in
	// ImagePullBackOff until the release times out.
	if err := build(filepath.Join(root, brokerModuleDir), fmt.Sprintf("%s/%s", st.ImageRegistry, brokerImageName), brokerBuildEnv...); err != nil {
		return err
	}
	// Through buildOperatorImage rather than inline, so "which module is the
	// operator, and what is it called in a registry" has ONE answer that install
	// and bootstrap share.
	if err := buildOperatorImage(ctx, root, st); err != nil {
		return err
	}

	// The web console is a static nginx SPA, not a Go service, so ko can't build
	// it — docker build from frontend/Dockerfile and push to the same registry
	// the chart resolves ({registry}/frontend:{tag}).
	return buildFrontend(ctx, root, st)
}

// buildFrontend builds the web console image from frontend/Dockerfile and pushes
// it to the local registry at the same registry/tag the services use, so the
// chart's default frontend image (registry/frontend:tag) resolves.
func buildFrontend(ctx context.Context, root string, st *State) error {
	network, err := dockerBuildNetwork()
	if err != nil {
		return err
	}
	image := fmt.Sprintf("%s/frontend:%s", st.ImageRegistry, st.ImageVersion)
	frontendDir := filepath.Join(root, "frontend")
	if err := run(ctx, "docker", "build", "--network="+network, "-t", image, frontendDir); err != nil {
		return err
	}
	return run(ctx, "docker", "push", image)
}

// dockerBuildNetwork resolves the network mode for the frontend image build,
// honouring DOCKER_BUILD_NET and defaulting to host.
//
// 🔴 THIS DEFAULT IS NOT A PREFERENCE, AND ITS ABSENCE HERE IS WHAT THIS FUNCTION
// EXISTS TO FIX. deploy/local/build-images.sh has carried --network=host since it
// was written, with the measurement behind it in a comment: on at least one WSL2
// host, `npm ci` inside a container on docker's default BRIDGE network fails with
// ECONNRESET reproducibly — 3/3, not a flake — while the same install succeeds on
// the host and succeeds in a container with --network=host. MTU, conntrack and npm
// socket concurrency were each measured and ruled out.
//
// dcctl's --build path was doing the same docker build with no --network at all,
// so the two developer paths diverged on the one host where the difference decides
// whether a bootstrap completes: the shell bring-up worked and `dcctl bootstrap
// --dev` — the zero-config path a newcomer is steered to — died in `npm ci`. That
// shell path is gone and build-images.sh remains, so the rule is unchanged:
// whatever build-images.sh needs, this needs, for the same reason.
//
// The value is validated before the first image is built rather than at the point
// of use, because the frontend is built LAST: an unusable value discovered here
// would surface ten minutes into a bootstrap, after every ko build, which is the
// worst possible moment to learn about a typo.
//
// 🔑 `default`, NOT `bridge`. BuildKit accepts only default|host|none and rejects
// `bridge` outright — the obvious spelling for "docker's ordinary networking" is
// the one that does not work, which is why it is named in the error.
//
// The accepted set is BuildKit's, and that is stated precisely rather than as
// "docker's": with DOCKER_BUILDKIT=0 the legacy builder does accept `bridge`
// (measured). Refusing it anyway is the deliberate call — docker 23+ builds with
// BuildKit unless it is switched off, so accepting a value that works only on an
// opted-out builder would trade a clear message now for an obscure failure later.
//
// 🔴 THAT REASON NOW STANDS ALONE. It used to be softened by an escape hatch — a
// legacy-builder user who genuinely wanted `bridge` still had deploy/local/up.sh,
// which passed the value straight through. That script is gone, so refusing here
// refuses outright. The refusal is kept anyway: it was never the hatch that made
// it right, and a value that works only on an opted-out builder is still a clear
// message now against an obscure failure later.
func dockerBuildNetwork() (string, error) {
	network := os.Getenv(dockerBuildNetEnv)
	if network == "" {
		return "host", nil
	}
	switch network {
	case "default", "host", "none":
		return network, nil
	}
	hint := ""
	if network == "bridge" {
		hint = ` (buildkit rejects "bridge"; docker's ordinary networking is "default")`
	}
	return "", fmt.Errorf("%s=%q is not a BuildKit network mode%s; use default, host or none",
		dockerBuildNetEnv, network, hint)
}

// dockerBuildNetEnv is the override deploy/local/build-images.sh and
// deploy/local/bounce.sh read under the same name, so one spelling covers every
// LOCAL path that builds this image. CI and the release pipeline build the same
// Dockerfile on their own runners and read nothing here — see build-images.sh.
//
// The literal is asserted as a literal in the tests, not through this constant: a
// test that reaches the environment through the name under test cannot notice the
// name moving, which is precisely how the split this function closes would reopen.
const dockerBuildNetEnv = "DOCKER_BUILD_NET"

// stepInfraApply deploys the shared data/infra stack via OpenTofu, driving the
// tofu/terraform binary through terraform-exec.
func stepInfraApply(ctx context.Context, st *State) error {
	// Check the planned fresh-install reservation before creating infrastructure.
	// The Helm step also checks the applied broker's actual ceiling.
	cfg, err := shardGroupsFromValues(authoringValues(st))
	if err != nil {
		return err
	}
	if cfg != nil {
		// The volume the apply will provision, the operator's stated size included: judging
		// the preset's instead refused an operator who had already grown it, with advice to
		// grow it. A size dcctl cannot read is left to the check after the apply.
		planned := *st
		volume, unread := plannedJetStreamVolume(st)
		if unread == "" {
			planned.LiveVolumes.JetStream = volume
			if planned.LiveMaxFileStore == "" {
				if v, stated, readable := operatorStatedValue(st, "nats_jetstream_max_file_store"); stated && readable && v != "" {
					planned.LiveMaxFileStore = v
				}
			}
			if err := precheckJetStreamReservation(ctx, &planned); err != nil {
				return err
			}
		} else {
			out(ctx).printf("  %s JetStream reservation not checked before the infrastructure apply (%s); it is "+
				"checked against the provisioned volume before the chart is installed\n", color.YellowString("note:"), unread)
		}
	}
	if err := checkHaNodeCapacity(ctx, st); err != nil {
		return err
	}
	// An immutable field on an EXISTING StatefulSet, so this must be answered
	// before the apply that would trip it, not after.
	if err := checkJetStreamVolumeIsUpgradable(ctx, st); err != nil {
		return err
	}
	if st.DryRun {
		out(ctx).doing("applying infrastructure stack (OpenTofu)")
		out(ctx).println()
		// The cluster prerequisites are named as NOT applied, because an operator
		// reading a rehearsal is deciding whether to let dcctl touch a shared cluster.
		out(ctx).wouldDo("create this instance's own login and database on the shared relational store")
		out(ctx).wouldDo("tofu init+apply deploy/opentofu/instance — this instance only " +
			"(NATS, Timescale), on the prerequisites `dcctl install` put in place")
		return nil
	}
	if err := runStreamed("applying infrastructure stack (OpenTofu)", "infrastructure stack",
		func() error { return applyInfra(ctx, st) }); err != nil {
		return err
	}
	recordMQTTNodePortAfterApply(out(ctx), st)
	return nil
}

// operatorImageRef is the controller image this run's settled image source names.
//
// A State-shaped convenience over operator.ImageRef, so callers that already hold
// a State do not restate which two fields feed it.
func operatorImageRef(st *State) string {
	if artifact, ok := st.releaseImagePins[operator.ImageName]; ok {
		return pinnedImageRef(st.ImageRegistry, st.ImageVersion, artifact)
	}
	return operator.ImageRef(st.ImageRegistry, st.ImageVersion)
}

// stepInstallCore puts the operator on the cluster: CRDs, RBAC and the controller
// Deployment, rendered in-process from manifests embedded in the binary.
//
// 🔴 IT IS NO LONGER A BOOTSTRAP STEP. The name survives from when it was one; it
// is now reached only by `dcctl install`, which is the verb that owns the operator.
// A bootstrap applying it was a per-instance verb moving a resource every instance
// on the cluster shares, so it was removed from the pipeline and replaced with a
// refusal — see RequireOperator.
func stepInstallCore(ctx context.Context, st *State) error {
	c := out(ctx)
	if err := requireResolvedImages(st, "installing the operator"); err != nil {
		return err
	}
	operatorImage := operatorImageRef(st)
	c.doing("installing the operator (CRDs + RBAC + controller)")

	// Rendered BEFORE the dry-run branch, and on both paths, because the overlay
	// is where the operator's namespace is decided and the next step takes the
	// cluster lock inside it. Rendering is pure — no cluster is touched — so a dry
	// run that renders here also stops reporting a plan it could not have built.
	manifests, err := operator.Render(operatorImage)
	if err != nil {
		return c.fail("rendering operator manifests", err)
	}
	ns, err := operator.NamespaceOf(manifests)
	if err != nil {
		return c.fail("reading the operator namespace from the rendered overlay", err)
	}
	st.OperatorNamespace = ns

	if st.DryRun {
		c.println()
		c.wouldDo("render the operator overlay and apply CRDs/RBAC/operator (" + operatorImage + ") to " + st.KubeContext)
		return nil
	}

	dyn, disco, _, err := kubeClients(st.KubeContext)
	if err != nil {
		return c.fail("building kube clients", err)
	}
	err = instanceCRDConflictRemedy(applyOperatorManifests(ctx, dyn, disco, manifests, operatorApplyFence(st, dyn)))
	if err != nil {
		return c.fail("applying operator manifests", err)
	}
	c.done()
	return nil
}

// instanceCRDConflictRemedy adds the storage recheck's remedy to a conflict on the pinned
// Instance CRD, and only to that: a conflict on any other object is not about storage.
func instanceCRDConflictRemedy(err error) error {
	var applyErr *operator.ObjectError
	if errors.As(err, &applyErr) && applyErr.Kind == "CustomResourceDefinition" && applyErr.Name == instanceCRDName && apierrors.IsConflict(err) {
		return fmt.Errorf("%w. Instance CRD %s changed after this install checked its storage; rerun dcctl install, which checks it again", err, instanceCRDName)
	}
	return err
}

// operatorApplyFence is asked before each object of the operator apply: every object asks
// the cluster lock again, and the Instance CRD is written only as the storage recheck
// judged it.
func operatorApplyFence(st *State, dyn dynamic.Interface) func(context.Context, *unstructured.Unstructured) error {
	return func(ctx context.Context, obj *unstructured.Unstructured) error {
		if err := stillHoldsTheCluster(ctx, st, "applying "+obj.GetKind()+" "+obj.GetName()); err != nil {
			return err
		}
		if obj.GetKind() == "CustomResourceDefinition" && obj.GetName() == instanceCRDName {
			return pinInstanceCRDApply(ctx, dyn, st.instanceStorageCRDPin, obj)
		}
		return nil
	}
}

// applyOperatorManifests lets console tests finish the step without a live API server.
var applyOperatorManifests = operator.ApplyFenced

// stepHelmInstall installs (or upgrades) the per-instance chart via the Helm Go
// SDK, blocking until the rendered workloads are ready.
func stepHelmInstall(ctx context.Context, st *State) error {
	if st.RecoveryHold {
		return prepareHeldInstanceConfig(ctx, st)
	}
	// A fresh shard-group install must fit the broker that the infra step just
	// provisioned, before any hook creates the multiplied stream reservations.
	cfg, err := shardGroupsFromValues(authoringValues(st))
	if err != nil {
		return err
	}
	if cfg != nil && !st.DryRun {
		if err := precheckJetStreamReservation(ctx, st); err != nil {
			return err
		}
	}

	// The broker that was actually provisioned must be able to host the replica
	// factor this install is about to configure. Checked here — after the infra
	// apply, before the chart — because that is the only point where BOTH halves of
	// the HA toggle are known: the applied server count is an output of the step
	// before, and the replica factor is a value of the step after.
	if err := checkBrokerHostsReplication(st); err != nil {
		return err
	}
	if st.DryRun {
		out(ctx).doing("installing instance chart (Helm)")
		out(ctx).println()
		out(ctx).wouldDo("write the instance configuration to Secret " +
			instanceConfigSecretName(st.Instance) + " in namespace " + st.Values["namespace"] +
			", then helm upgrade --install the devicechain chart pointing at it")
		return nil
	}
	return runStreamed("installing instance chart (Helm)", "instance chart",
		func() error { return helmInstall(ctx, st) })
}

// runStreamed frames a step whose underlying tool (tofu, helm) streams its own
// progress to stdout: it prints a heading, runs the work, then prints a final
// indented status line so the noisy sub-tool output is bracketed cleanly.
func runStreamed(heading, label string, work func() error) error {
	return stdConsole.runStreamed(heading, label, work)
}

// stepWaitReady blocks until every area's Deployment has rolled onto the template
// this run rendered. The Helm step already blocks on readiness; this is an explicit
// confirmation gate.
//
// 🔴 IT USED TO ASK `AvailableReplicas >= want`, WHICH IS NOT A ROLLOUT CHECK. On a
// re-bootstrap that condition is satisfied by the pods already running — the ones
// the new configuration is replacing — so the step returned while the rollout had
// not started, and the run reported an instance ready on credentials and config it
// was still in the middle of changing. On a first install it happened to be
// harmless, because there are no old pods for it to be true of, and that is exactly
// why it survived: the path that exercises it most is the path it cannot fail on.
//
// deploymentRolledOut is the check `dcctl upgrade` already used, shared rather than
// restated. The list is re-read each pass so a Deployment that appears late is still
// waited for, and `total > 0` keeps an empty namespace from reporting success — an
// absence answering a question about health.
//
// It then waits for every instance of the event store to have joined
// (waitForInstanceReady): the areas are ready on the primary alone.
func stepWaitReady(ctx context.Context, st *State) error {
	if st.DryRun {
		out(ctx).doing(waitReadyMessage)
		out(ctx).println()
		out(ctx).wouldDo("poll each area's deployment until it has rolled over")
		out(ctx).wouldDo("wait until every instance of the event store " + st.Values["namespace"] + "/" +
			TsdbClusterName + " has joined")
		return nil
	}
	dyn, typed, err := stepWaitReadyClients(st.KubeContext)
	if err != nil {
		out(ctx).doing(waitReadyMessage)
		return out(ctx).fail("building kube clients", err)
	}
	return waitForInstanceReady(ctx, typed, dyn, st.Values["namespace"], stepWaitReadyBounds)
}

// stepWaitReadyBounds are step 9's real bounds; a variable for the same reason as
// stepWaitReadyClients.
var stepWaitReadyBounds = instanceReadyWaits{
	areas: areaReadyTimeout, store: cnpgClusterReadyTimeout, poll: areaReadyPollInterval}

// stepWaitReadyClients builds the clients step 9 waits with. A variable so a test can hand
// the step a cluster it can reach: the step is where the event store wait is made, and a
// call site nothing can drive is a call site whose removal nothing notices.
var stepWaitReadyClients = func(kubeContext string) (dynamic.Interface, kubernetes.Interface, error) {
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return nil, nil, err
	}
	return dyn, typed, nil
}

// instanceReadyWaits are step 9's bounds, as a value so a test can shorten them.
type instanceReadyWaits struct{ areas, store, poll time.Duration }

const eventStoreJoinMessage = "waiting for every instance of the event store to join"

// waitForInstanceReady is step 9 against given clients: the areas' rollout, then the
// instance's event store.
//
// 🔴 THE DEPLOYMENTS BECOME READY ON THE PRIMARY ALONE. The event store's Cluster release
// holds only the Cluster resource (modules/cnpg-cluster/main.tf), so neither Helm nor the
// areas' rollout says whether its replicas have joined — and the report that follows says
// both databases are replicated. Areas first: replicas clone while the areas roll, so the
// store is usually ready by the time it is asked, and the areas' bound is not spent
// waiting behind a replica. The check is the one `dcctl upgrade` applies to the same
// Cluster.
//
// The cluster Lease is still held through this wait, unlike install's: step 9 belongs to a
// run that has yet to write its terminal phase, so handing the lock back here would let
// another bootstrap or upgrade in under a run that is not finished. The cost is that the
// store wait can add up to its bound to the time the Lease is held.
func waitForInstanceReady(ctx context.Context, typed kubernetes.Interface, dyn dynamic.Interface,
	ns string, w instanceReadyWaits) error {
	if err := waitForAreasStep(ctx, typed, ns, waitReadyMessage, w.areas, w.poll); err != nil {
		return err
	}
	out(ctx).doing(eventStoreJoinMessage)
	if err := waitForCNPGClusterReady(ctx, dyn, typed, ns, TsdbClusterName, w.store, w.poll); err != nil {
		return out(ctx).fail(eventStoreJoinMessage, fmt.Errorf("%w. Nothing has been undone; run the same `dcctl bootstrap` "+
			"command again to finish the instance", err))
	}
	out(ctx).done()
	return nil
}

const (
	areaReadyTimeout      = 5 * time.Minute
	areaReadyPollInterval = 3 * time.Second
	waitReadyMessage      = "waiting for areas to become ready"
)

// waitForAreasStep opens the progress line, waits, and lets waitForAreas close it.
// All three belong together, which is the whole reason it exists: waitForAreas
// closes its own line (see below), so a call site that opens the line itself has to
// KNOW that and add no terminator — and knowing is exactly what a call site turns
// out not to do. `dcctl upgrade` opened the line, let waitForAreas close it, and
// then closed it again, printing a bare `done.` under the real one on every upgrade.
// Callers add nothing before this and nothing after it.
func waitForAreasStep(ctx context.Context, typed kubernetes.Interface, ns, msg string,
	timeout, poll time.Duration) error {
	out(ctx).doing(msg)
	return waitForAreas(ctx, typed, ns, timeout, poll)
}

// waitForAreas carries the body of stepWaitReady, separated from it so the
// predicate this gate applies can be exercised without a cluster. That separation
// is the point rather than a tidying: the naive check this replaced lived here for
// as long as it did because nothing could reach it, and a fix to an untested gate
// leaves the next reader no way to tell which check is in force.
//
// 🔴 IT CLOSES ITS OWN PROGRESS LINE, ON BOTH PATHS — `done (12/12 ready).` when
// every area has rolled over, `timed out (3/12 ready).` when one has not. The counts
// are why: a generic done()/fail() terminator would drop the one number an operator
// needs, and this function is the only place that holds it. So do not call done() or
// fail() around it; go through waitForAreasStep instead.
func waitForAreas(ctx context.Context, typed kubernetes.Interface, ns string, timeout, poll time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		deps, err := typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return out(ctx).fail("listing deployments", err)
		}
		ready, total := 0, len(deps.Items)
		var pending []string
		for i := range deps.Items {
			d := &deps.Items[i]
			if deploymentRolledOut(d) {
				ready++
				continue
			}
			want := int32(1)
			if d.Spec.Replicas != nil {
				want = *d.Spec.Replicas
			}
			pending = append(pending, fmt.Sprintf("%s (%d/%d updated, %d available)",
				d.Name, d.Status.UpdatedReplicas, want, d.Status.AvailableReplicas))
		}
		if total > 0 && ready == total {
			out(ctx).println(color.GreenString("done (%d/%d ready).", ready, total))
			return nil
		}
		// ONE deadline decision, asked as "how much time is left". Asking it twice —
		// once as a comparison and once as a subtraction — gives two answers that
		// disagree at the boundary, and the branch that disagreement produced was a
		// re-list with no sleep in front of it: a spin, reachable only in the instant
		// the two forms differ, which is exactly the kind nobody finds by reading.
		remaining := time.Until(deadline)
		if remaining <= 0 {
			out(ctx).println(color.RedString("timed out (%d/%d ready).", ready, total))
			if total == 0 {
				return fmt.Errorf("no area workloads exist in namespace %q after %s: "+
					"the chart install rendered nothing to wait for", ns, timeout)
			}
			// Name what did not converge. The counts alone send the operator back to
			// kubectl to work out which area stalled and on which of the four
			// conditions — and this gate can now actually fail, so that is a question
			// it has to answer rather than one it can leave open.
			return fmt.Errorf("not all areas became ready in namespace %q within %s (%d/%d): %s",
				ns, timeout, ready, total, strings.Join(pending, ", "))
		}
		// A local, so the caller's interval is not narrowed permanently by one short
		// final wait.
		wait := poll
		if remaining < wait {
			wait = remaining
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// printBackups is the report's backups line, for an install and a bootstrap alike.
//
// 🔴 THE DEFAULT BRANCH IS THE ONE THAT MATTERS MOST. The in-cluster destination is
// real backups — WAL archived continuously, a base backup taken on schedule — and it
// is not disaster recovery, because it dies with the cluster it lives in. Those two
// facts are easy to hold at once and almost impossible to infer, so the report says
// both.
func printBackups(c console, subject string, enabled, offsite bool) {
	switch {
	case !enabled:
		c.printf("  %s %s\n",
			color.WhiteString("Backups:"),
			color.YellowString("NONE — no WAL archiving and no base backups for %s, so no point-in-time restore is possible", subject))
	case offsite:
		c.printf("  %s %s\n",
			color.WhiteString("Backups:"),
			color.GreenString("WAL archiving + scheduled base backups, to storage outside this cluster"))
	default:
		c.printf("  %s %s\n",
			color.WhiteString("Backups:"),
			color.GreenString("WAL archiving + scheduled base backups, to an object store IN THIS CLUSTER"))
		c.printf("           %s\n",
			color.YellowString("this is point-in-time recovery, NOT disaster recovery — the backups share the cluster's"))
		c.printf("           %s\n",
			color.YellowString("failure domain and are lost with it. Off-site backups are set by `dcctl install --backup-credentials-file`."))
	}
}

// stepReport prints an access-info summary from State. This step is real.
func stepReport(ctx context.Context, st *State) error {
	out(ctx).println(color.HiGreenString("\nDeviceChain bootstrap summary"))
	out(ctx).printf("  %s %s\n", color.WhiteString("Instance:"), color.GreenString(st.Values["instance"]))
	out(ctx).printf("  %s %s\n", color.WhiteString("Namespace:"), color.GreenString(st.Values["namespace"]))
	out(ctx).printf("  %s %s\n", color.WhiteString("Profile:"), color.GreenString(st.Values["profile"]))
	// Print the resolved footprint next to the profile, so the sizing a run applied
	// is visible without reading the chart. Only when compact — the default sizing
	// is the one the docs describe.
	if st.Compact {
		out(ctx).printf("  %s %s\n", color.WhiteString("Footprint:"), color.GreenString(compact.summary()))
	}
	if p := sizeFor(st); p != nil {
		out(ctx).printf("  %s %s\n", color.WhiteString("Size:"), color.GreenString(p.summary()))
		for _, n := range sizeNotices(st, overlayEnvelopesOn(st.ValuesOverlay)) {
			out(ctx).printf("  %s %s\n", color.WhiteString("Note:"), color.YellowString(n))
		}
	}
	// The sharding level, custom included (a raw shardGroups block with no level), whenever the
	// instance is sharded at all.
	if word, err := shardingOfRun(st); err == nil && word != ShardingOff {
		out(ctx).printf("  %s %s\n", color.WhiteString("Sharding:"), color.GreenString(word))
	}
	// The messaging topology, and only when it is the replicated one. Printed from
	// the SAME haTopology both tools rendered from, so the summary cannot describe a
	// topology the instance does not have — and printed at all because "is this
	// instance actually HA?" is otherwise a question answered by reading a tofu
	// variable and a Helm value in two different places.
	if ha := haFor(st.HA); ha.Replicated() {
		out(ctx).printf("  %s %s\n", color.WhiteString("Messaging HA:"), color.GreenString(ha.summary()))
	}
	out(ctx).printf("  %s %s\n", color.WhiteString("Images:"), color.GreenString(st.Values["imageSource"]))
	out(ctx).printf("  %s %s\n", color.WhiteString("Kube context:"), color.GreenString(st.KubeContext))
	lines, consoleURL := addressReportLines(st)
	if host := st.Values["ingressHost"]; host != "" {
		scheme := st.Values["scheme"]
		for _, line := range lines {
			if label, rest, ok := strings.Cut(line, ":  "); ok {
				out(ctx).printf("  %s %s\n", color.WhiteString(label+":"), color.GreenString("%s", rest))
			} else {
				out(ctx).printf("  %s\n", color.YellowString("%s", line))
			}
		}
		if line := mqttReportLine(st); line != "" {
			out(ctx).printf("  %s %s\n", color.WhiteString("MQTT:"), color.GreenString("%s", line))
		}
		if note := ssoUnavailableNote(scheme, host); note != "" {
			out(ctx).printf("  %s %s\n", color.WhiteString("Single sign-on:"), color.YellowString("%s", note))
		}
	}
	// The superuser: its email, where its seed password lives, and — once, when this
	// run generated it — the password itself. The bootstrap is tenant-less (ADR-033):
	// the superuser signs in to the admin console and creates the first tenant there.
	//
	// 🔴 READ FROM THE SETTLED CREDENTIALS, NEVER FROM st.Values. This block used to
	// print a literal a step had copied into st.Values — the same password on every
	// instance — and st.Values is a string map other steps range over. The password is
	// kept out of it entirely.
	printSuperuserReport(ctx, st)
	if svc := st.Values["grafanaService"]; svc != "" {
		// 🔴 THIS LINE USED TO PRINT THE PASSWORD, AND IT WAS WRONG THE MOMENT
		// dcctl STARTED MINTING ONE. It said the login was `admin / devicechain`
		// and offered `monitoring_grafana_admin_password` as the way to change it
		// — a shared literal, and an infrastructure variable that has since been
		// retired. Both were true when the dashboard's password was the same value
		// on every installation anyone had ever built. Neither survived that
		// change, and nothing failed: the report simply kept saying it, so an
		// operator following it was told the wrong password and pointed at a knob
		// that no longer exists. Measured on a live instance, by comparing the
		// digest of the stored credential against the digest of the old literal.
		//
		// It now says where the password IS rather than what it is, which is also
		// the only form that stays true when it is rotated.
		//
		// 🔴 AND WHOSE IT IS. Grafana runs once per cluster, so its admin login and the
		// Secret holding it are the CLUSTER's, shared by every instance on it. Calling it
		// "this instance's own" told an operator of a second instance they had a password
		// nobody else held — and that rotating it touched only their own instance.
		ns := st.Values["grafanaNamespace"]
		out(ctx).printf("  %s %s\n",
			color.WhiteString("Grafana:"),
			color.GreenString("kubectl -n %s port-forward svc/%s 3000:80  → http://localhost:3000/", ns, svc))
		out(ctx).printf("           %s\n", color.WhiteString(fmt.Sprintf(
			"sign in as %q; the cluster's Grafana admin password, shared by every instance on this cluster, is in Secret %s/%s, key %s:",
			grafanaAdminUser, monitoringNamespace, grafanaSecretName, keyGrafanaAdminPass)))
		out(ctx).printf("           %s\n", color.GreenString(
			"kubectl -n %s get secret %s -o jsonpath='{.data.%s}' | base64 -d",
			monitoringNamespace, grafanaSecretName, keyGrafanaAdminPass))
	}
	// Database backups, printed here for exactly the reason the escrow line below
	// is: this is the screen an operator actually reads, and every branch of it
	// says something they need. Unconditional — see printBackups.
	//
	// Before this existed, the only surfaces stating it were the OpenTofu README
	// and terraform.tfvars.example. A `dcctl bootstrap` user reads neither.
	// 🔴 A DRY RUN HAS NO OUTPUTS TO READ, AND READING THEIR ABSENCE AS "NO BACKUPS"
	// MAKES THE REHEARSAL SAY THE OPPOSITE OF WHAT THE REAL RUN DOES. The two values
	// below are read back from the apply, deliberately — reality rather than our own
	// request. A dry run never applies, so both are empty and every rehearsal printed
	// "Backups: NONE", including one that had just been handed an off-site
	// destination. Same rule, and the same fix, as the archive-path read above.
	//
	// Predicted from what THIS RUN decided, not from a default: the install record
	// settles whether backups exist at all, and whether they leave the cluster.
	if st.DryRun {
		if databaseBackupsEnabled(st) {
			st.Values[databaseBackupsKey] = "true"
			st.Values[databaseBackupOffsiteKey] = strconv.FormatBool(backupsAreExternal(st))
		}
	}
	printBackups(out(ctx), "this instance", st.Values[databaseBackupsKey] == "true", st.Values[databaseBackupOffsiteKey] == "true")
	// The archive path each store OWNS — which is the INPUT to the next restore.
	//
	// Printed only when it is not the default, because that is exactly when an
	// operator cannot work it out: after a recovery the paths are stamped names
	// nobody chose, and `--restore-tsdb-from dc-tsdb` — the obvious guess — points at
	// the archive of the instance that already died. Alongside it, the escrow line
	// below completes the pair a restore actually needs.
	if st.Values[databaseBackupsKey] == "true" {
		for _, p := range []struct{ label, path string }{
			{"Event archive:", st.Values["backupServerNameTsdb"]},
		} {
			if p.path != "" {
				printArchivePath(out(ctx), p.label, p.path)
			}
		}
	}
	// The root-key escrow, printed here because this is the screen an operator
	// actually reads. Every branch says something: the file to back up, the artifact
	// a restore came from, or — for --no-escrow — that this instance's secrets die
	// with its cluster. The last one is the whole reason the line is unconditional.
	//
	// Keyed on the PLAN, not on a value the write step leaves behind. Keying it on
	// the side effect is what the first version did, and under --dry-run — where
	// there is no side effect — the summary announced "none (--no-escrow)" for a run
	// that had a passphrase, a path and every intention of escrowing. A line whose
	// whole job is to tell an operator whether their key has a second copy must not
	// be able to say no when the answer is yes. A failed write aborts the pipeline
	// before this ever prints, so the plan is also the truth.
	switch {
	case st.Escrow.Path != "":
		what := st.Escrow.Path
		if st.DryRun {
			what += "  (dry run — not written)"
		}
		out(ctx).printf("  %s %s\n", color.WhiteString("Root-key escrow:"), color.GreenString(what))
		out(ctx).printf("                   %s\n", color.YellowString(
			"copy this off the machine and store the passphrase separately — it is the ONLY copy of the key outside the cluster, and no database backup contains it"))
	case st.Escrow.RestoredFrom != "":
		out(ctx).printf("  %s %s\n", color.WhiteString("Root-key escrow:"),
			color.GreenString("restored from %s (that artifact remains the second copy)", st.Escrow.RestoredFrom))
	default:
		out(ctx).printf("  %s %s\n", color.WhiteString("Root-key escrow:"), color.RedString("none (--no-escrow)"))
		out(ctx).printf("                   %s\n", color.YellowString(
			"this instance's root key exists only inside the cluster; if the cluster is lost, every stored secret is permanently unreadable even with a database backup"))
	}
	if !st.DryRun {
		host := st.Values["ingressHost"]
		scheme := st.Values["scheme"]
		if consoleURL != "" {
			out(ctx).println(color.HiGreenString("\nDeviceChain is up. Open the web console at %s and sign in.", consoleURL))
		} else {
			// No address answers directly; the lines above say how to reach it.
			out(ctx).println(color.HiGreenString("\nDeviceChain is up."))
		}
		// A non-loopback host on a local cluster won't resolve, so a non-dev needs
		// the one-time hosts mapping spelled out. localhost/127.0.0.1 need nothing.
		if looksLocal(st.KubeContext) && !isLoopbackHost(host) {
			out(ctx).println(color.YellowString("  Local cluster: map the host first — add \"127.0.0.1 %s\" to /etc/hosts (or bootstrap with --host localhost).", host))
		}
		// A self-signed cert (TLS on) makes the browser warn once.
		if scheme == "https" {
			out(ctx).println(color.YellowString("  The TLS cert is self-signed (dev-grade), so your browser will warn once (or use --no-tls)."))
			out(ctx).printf("  A client that should verify it trusts the instance's CA instead: kubectl -n %s get secret %s -o jsonpath='{.data.ca\\.crt}' | base64 -d\n", InstanceNamespace(st.Instance), servingTLSSecret(st))
		}
		sayMqttFailClosedHint(out(ctx), st)
	}
	return nil
}

// ssoUnavailableNote says why single sign-on and the MCP authorization server are OFF on an
// instance reached at scheme://host, or "" when they are on.
//
// The chart derives user-management's issuer from the ingress, and only for an origin the
// service will accept: https, or a loopback host. A plain-HTTP instance on a real hostname
// (`--no-tls` with a host other than localhost) gets no issuer, and the sign-in buttons that
// depend on one would silently not be there. This is the same rule as the chart's
// devicechain.userManagementDerivedIssuerUrl, kept in step by the chart render guard
// hack/check-oauth-discovery-routing.sh, which renders every combination.
func ssoUnavailableNote(scheme, host string) string {
	if scheme == "https" || isLoopbackHost(host) {
		return ""
	}
	return "off: it needs an https address. Bootstrap without --no-tls, or with --host localhost, to turn it on."
}

// isLoopbackHost reports whether a host resolves to the local machine with no
// /etc/hosts entry.
func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1"
}

// randomSecret returns a hex-encoded random string with the given byte length
// of entropy. Uses crypto/rand so generated credentials are not predictable.
func randomSecret(nbytes int) (string, error) {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// randomKeyBase64 returns a base64-encoded random key of the given byte length.
// Base64 (not hex) because the secret-store root key is consumed as base64 by the
// instance config (SecretsConfiguration.DecodedRootKey), and 32 bytes → a 256-bit
// AES key. Uses crypto/rand so the KEK is not predictable.
func randomKeyBase64(nbytes int) (string, error) {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// refuseRestoreOverADifferentKey stops a recovery from overwriting the root key of
// an instance that is already alive under a different one.
//
// The destructive case is not exotic: point --restore-root-key at the wrong
// artifact, or at the right artifact but the wrong instance name, and the helm
// upgrade rewrites the KEK of a running instance. Every secret it holds becomes
// permanently unreadable, with no error at the time. There is no undo, so this
// fails closed on anything it cannot establish — including not being able to tell
// whether the instance exists, since "could not tell" plus "overwrite" is the one
// combination with no recovery.
//
// Keys are compared DECODED. Both sides are base64 the platform produced, but a
// string compare would treat a difference in padding or encoding as a different
// key and refuse a legitimate re-run; comparing bytes asks the question actually
// being asked.
// deployed is what the caller's single lookup already returned: nil when the
// instance is not there, and nil under --dry-run, which deploys nothing and so has
// nothing to put at risk (and must not require a reachable cluster).
func refuseRestoreOverADifferentKey(st *State, deployed *config.InstanceConfiguration, restoredKeyBase64 string) error {
	if deployed == nil {
		return nil // the ordinary recovery: the instance is not there yet
	}
	existing := deployed.Infrastructure.Secrets.RootKey
	if existing == "" {
		return nil
	}

	existingKey, err := base64.StdEncoding.DecodeString(existing)
	if err != nil {
		return fmt.Errorf("instance %q is running a root key that is not valid base64, so it cannot be "+
			"compared with the artifact's: %w", st.Instance, err)
	}
	restoredKey, err := base64.StdEncoding.DecodeString(restoredKeyBase64)
	if err != nil {
		return fmt.Errorf("the artifact's root key is not valid base64: %w", err)
	}
	if subtle.ConstantTimeCompare(existingKey, restoredKey) == 1 {
		return nil // re-running a restore, which is as ordinary as re-running a bootstrap
	}

	return fmt.Errorf("instance %q is already running a DIFFERENT secret-store root key.\n"+
		"Restoring %s over it would rewrite the KEK and make every secret that instance has "+
		"stored permanently unreadable — connector credentials, SMTP passwords, AI provider keys — "+
		"with no error at the time and no way back.\n"+
		"If this IS the instance you meant to recover, it is already up: destroy it first "+
		"(dcctl destroy %s) and bootstrap again from the artifact. If it is not, recover under a "+
		"different instance name",
		st.Instance, st.Escrow.RestoredFrom, st.Instance)
}

// registryPort extracts the port from an ImageRegistry like "localhost:5000".
// Defaults to 5000 when no port is present.
func registryPort(registry string) string {
	host := registry
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		return host[i+1:]
	}
	return "5000"
}

// run executes a command, returning a combined-output error on failure.
//
// The command line the error repeats is shown through installflow.RedactURL, one
// argument at a time: its arguments include image references built from --registry,
// which is user-supplied. An argument with no credential in it is shown unchanged.
func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		shown := make([]string, len(args))
		for i, a := range args {
			shown[i] = installflow.RedactURL(a)
		}
		return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(shown, " "), err,
			installflow.RedactURLsInText(string(out)))
	}
	return nil
}

// outputOf returns stdout unchanged and keeps Docker diagnostics on failure.
func outputOf(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		err = fmt.Errorf("%w: %s", err, installflow.RedactURLsInText(strings.TrimSpace(string(exit.Stderr))))
	}
	return string(out), err
}

// mqttReportLine is where a device on this machine reaches a LOCAL instance's MQTT gateway: the
// host port the kind cluster publishes for the node port the instance was given, or a note that
// it has none. Empty off a local context, where the broker is reached by its Service.
func mqttReportLine(st *State) string {
	if !monitoringSlim(st) {
		return ""
	}
	port := mqttNodePortOf(st)
	if port == 0 {
		return "in-cluster only: every MQTT node port this cluster publishes is another instance's"
	}
	if hp, ok := KindPublishedHostPort(st.KubeContext, int(port)); ok {
		return fmt.Sprintf("ssl://localhost:%d (node port %d)", hp, port)
	}
	return fmt.Sprintf("node port %d", port)
}
