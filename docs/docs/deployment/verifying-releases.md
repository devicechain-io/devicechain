---
sidebar_position: 11
title: Verifying releases
---

# Verifying releases {#verifying-releases}

The release workflow **signs** container images and Helm charts. It signs a statement of how each
was made (build provenance) and a list of what each image contains (an SBOM). A final release can go
out even if the workflow's own verification failed, so check the signatures and attestations of the
digests you plan to deploy. You need no key. Checking provenance requires a GitHub sign-in.

| What | Where it lives | What it tells you |
| --- | --- | --- |
| **Signature** | Next to the image or chart in the registry | It was published by DeviceChain's release workflow, for that exact tag. |
| **SBOM** (SPDX) | Next to each image, as a signed attestation | The packages inside the image. |
| **Build provenance** (SLSA) | Next to each image and chart, and in GitHub's attestation store | Which commit, workflow and run built it. |

The signing is **keyless**: there is no long-lived key to leak or rotate. Each signature is bound to
the identity of the workflow run that made it, recorded in a public transparency log, and verified
against that identity. A signature from any other workflow, repository or branch does not verify as
a release.

:::note Which releases
Signing starts with `v0.25.0`. Releases before `v0.25.0` carry no signature, and verifying one fails
with "no signatures found". That is the correct answer, not a fault in your setup.
:::

## What is signed {#what}

- every service image: `ghcr.io/devicechain-io/<service>` (for example `device-management`)
- the Kubernetes operator image: `ghcr.io/devicechain-io/operator`
- the edge agent image: `ghcr.io/devicechain-io/dc-edge-agent`
- the broker administrator image, which the chart's pre-install and pre-upgrade job runs: `ghcr.io/devicechain-io/dc-broker-admin`
- the message broker image, DeviceChain's build of the NATS server, which the infrastructure installs: `ghcr.io/devicechain-io/dc-nats-server`
- the web console image: `ghcr.io/devicechain-io/frontend`
- the instance Helm chart (`chart`): `oci://ghcr.io/devicechain-io/charts/devicechain`
- the fleet manager Helm chart (`fleet-chart`, from v1.18): `oci://ghcr.io/devicechain-io/charts/devicechain-fleet`

Images are tagged with the release tag (`v0.25.0`). Charts are tagged with the version **without**
the `v` (`0.25.0`). The `dcctl` and edge agent archives attached to the GitHub Release have their
own provenance; see [Releases & Upgrades](./releases-and-upgrades.md).

## Verify everything at once {#script}

The repository ships one script that checks every image and chart, then proves its own check can
fail. It needs [`cosign`](https://docs.sigstore.dev/cosign/system_config/installation/) 3 or later,
`jq`, and the [GitHub CLI](https://cli.github.com/) signed in (`gh auth login`) for provenance. From `v1.18` it also
needs [`oras`](https://oras.land/docs/installation) and `sha256sum`.

```bash
TAG=v1.18.0
curl -fsSLO "https://raw.githubusercontent.com/devicechain-io/devicechain/$TAG/hack/verify-release-signatures.sh"
chmod +x verify-release-signatures.sh
./verify-release-signatures.sh "$TAG"
```

Fetch the script from the **same tag** you are verifying. It exits non-zero if any signature,
SBOM or provenance check fails, and prints which one. From v1.18 it verifies the signature and
provenance of both charts. Pass `--source-digest` with the full release commit SHA to check that
the provenance names that commit.

From `v1.18`, a pass ends with a list of every image and chart it verified, by digest. The pass vouches
for **those digests only**. The script reads each tag a second time at the end and fails if one has
changed, but a tag can move at any time after that, so [deploy the digests](#digest).

:::note On Windows
Git Bash rewrites arguments that look like paths before it starts a Windows program such as
`cosign.exe` or `gh.exe`, which breaks the identity the check demands. The script turns that off for
the commands it runs. If you run `cosign` or `gh` by hand from Git Bash, turn it off yourself first:

```bash
export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*'
```

Without it, a signed release can fail with "no matching CertificateIdentity found".
:::

The script runs two **negative controls** before rechecking the tags. A verifier that has only ever seen good input has never been
shown to reject anything, so the script verifies a signed DeviceChain image against an identity that
cannot match, and verifies an image that was not signed for this release (by default, an older
DeviceChain operator image, from before releases were signed), and requires both to be rejected for
the right reason. A run that skips either is not a pass.

## Verify one image by hand {#by-hand}

```bash
TAG=v0.25.0
IMAGE=ghcr.io/devicechain-io/device-management:$TAG

cosign verify "$IMAGE" \
  --certificate-identity "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Both flags matter. Without the identity, `cosign verify` would accept a signature from anyone who
can sign keylessly, which is everyone. Naming the workflow **and the tag** is what makes the
answer mean "DeviceChain's `$TAG` release".

The SBOM and the provenance:

```bash
# The SBOM, as a signed attestation; print the package list.
cosign verify-attestation --type spdxjson "$IMAGE" \
  --certificate-identity "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  | jq -r '.payload | @base64d | fromjson | .predicate.packages[].name' | sort -u

# Build provenance.
gh attestation verify "oci://$IMAGE" --repo devicechain-io/devicechain \
  --signer-workflow devicechain-io/devicechain/.github/workflows/release.yml
```

To check a chart signature by hand, select its registry path and version. This example checks the
instance chart from v0.25.0. For the fleet chart, use `charts/devicechain-fleet` and a tag from v1.18
or later, and match the workflow identity to that release.

```bash
cosign verify ghcr.io/devicechain-io/charts/devicechain:0.25.0 \
  --certificate-identity "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/v0.25.0" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Pin by digest {#digest}

A tag is a pointer, and a registry can move it. `cosign verify` prints the digest it verified;
deploy **that** (`image@sha256:...`) and what you ran is what you checked. If you mirror images into
your own registry, copy the signatures with them (`cosign copy`), or verify before mirroring and
record the digests. To [install the fleet manager](./fleet-manager.md#install), use the released
`dcctl` for the version you verified. It includes the chart and pins the operator image by digest.

To refuse unsigned images at admission rather than by hand, enforce the same identity and issuer
with an admission policy such as [Sigstore's policy controller](https://docs.sigstore.dev/policy-controller/overview/).

## What this does and does not tell you {#limits}

- **Origin, not fitness.** A signature says DeviceChain's release workflow produced the artifact. It
  does not say the code is free of defects; that is what the release gates and your own testing are
  for.
- **The SBOM is generated from the image's `amd64` variant.** The `arm64` variant is built from the
  same source and dependencies, but the attestation covers the multi-architecture index as a whole
  and was produced from one platform.
- **Provenance names the builder, not the contents.** It lets you confirm the commit and workflow;
  it is not a substitute for reading the SBOM.
- **Replay manifest publication and approval are signed separately.** A release publishes a signed replay manifest, and the release maintainer approves it in a second signed step. Nothing in the manifest turns [failed-event replay](../user-guide/ingest-failures.md#replay) on, and switching it on does not need the manifest.
- **Verification trusts the public Sigstore infrastructure** (the certificate authority and the
  transparency log) and GitHub's identity tokens. If you cannot reach them from where you verify, do
  the verification where you can, and carry the digests across.

To report a problem with a signature, or a vulnerability in anything verified here, see the
[security policy](https://github.com/devicechain-io/devicechain/security/policy).
