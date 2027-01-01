---
sidebar_position: 14
title: Supply-chain evidence
---

# Supply-chain evidence {#supply-chain-evidence}

Every DeviceChain release publishes evidence about its own files: signatures, lists of contents and
statements about the build. This page lists what exists for which file, how to save it for your records, and
what does not exist. How the signing works is explained in [Verifying releases](./verifying-releases.md).

The commands on this page were run against release `v2.1.0`. Set `TAG` to the release you use.

## What exists for which file {#what-exists}

| Published file | Signature | List of contents (SBOM) | Build provenance |
| --- | --- | --- | --- |
| Container images | Yes, Sigstore | Yes, SPDX 2.3, signed | Yes, SLSA, signed |
| Helm charts | Yes, Sigstore | No | Yes, SLSA, signed |
| `dcctl`, edge agent and simulator archives | No separate signature; the provenance is signed | No | Yes, SLSA, signed |
| Checksum files for the archives | No | No | No |
| npm packages | By npm | No | Yes, npm provenance |
| C# package on NuGet | None from this project | No | No |

An **SBOM** (software bill of materials) is a list of the packages in a file. **Provenance** is a signed
statement that names the source commit and the workflow that built the file. This page does not claim a SLSA level.

## Before you start {#tools}

You need [`cosign`](https://docs.sigstore.dev/cosign/system_config/installation/) 3 or later, `jq`, and the
[GitHub CLI](https://cli.github.com/), signed in. The script for a whole release also needs
[`oras`](https://oras.land/docs/installation) and `sha256sum`. In Git Bash on Windows, first read the
[note on paths](./verifying-releases.md#script).

## Verify a whole release {#whole-release}

This checks every image and both charts, and proves that the check can fail:

```bash
TAG=v2.1.0
COMMIT=$(gh api "repos/devicechain-io/devicechain/commits/$TAG" --jq .sha)
curl -fsSLO "https://raw.githubusercontent.com/devicechain-io/devicechain/$TAG/hack/verify-release-signatures.sh"
bash verify-release-signatures.sh "$TAG" --source-digest "$COMMIT" | tee "verification-$TAG.txt"
```

The output ends with the digest of every file that was verified. Keep it with your purchase or approval
records, and deploy those digests. If a check fails because of a network error, run the script again: a
result counts only when the whole run passes.

## Save the SBOMs {#save-sboms}

This verifies and saves one SPDX file per image. It uses the script from the previous step for the list of images:

```bash
IDENTITY="https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG"
ISSUER=https://token.actions.githubusercontent.com
mkdir -p sbom
for image in $(bash verify-release-signatures.sh --list-images "$TAG"); do
  cosign verify-attestation --type spdxjson "ghcr.io/devicechain-io/$image:$TAG" \
    --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
    | jq -r '.payload | @base64d | fromjson | .predicate' > "sbom/$image.spdx.json"
done
```

To see which images contain a package, and in which version, search the files:

```bash
jq -r --arg name github.com/nats-io/nats.go \
  '.packages[] | select(.name == $name) | "\(input_filename) \(.versionInfo)"' sbom/*.spdx.json
```

Your vulnerability scanner can probably read the same files.

## Verify a downloaded archive {#archives}

The archives have checksums and signed provenance. The checksum finds a damaged download. The
provenance proves where the file came from:

```bash
VERSION=${TAG#v}
FILE=dcctl_${VERSION}_linux_amd64.tar.gz
gh release download "$TAG" --repo devicechain-io/devicechain \
  --pattern "$FILE" --pattern checksums.txt --pattern "devicechain_${VERSION}_provenance.sigstore.json"

sha256sum --ignore-missing -c checksums.txt

gh attestation verify "$FILE" --repo devicechain-io/devicechain \
  --signer-workflow devicechain-io/devicechain/.github/workflows/release.yml \
  --source-ref "refs/tags/$TAG"
```

To use the provenance file from the release instead of GitHub's store, add
`--bundle "devicechain_${VERSION}_provenance.sigstore.json"` to the last command.

`checksums.txt` covers the `dcctl` archives. The edge agent and the simulator have their own files,
`dc-edge-agent_checksums.txt` and `dc-simulator_checksums.txt`.

## Check an npm package {#npm}

```bash
npm view "@devicechain/client@${TAG#v}" dist.attestations --json
```

The answer names the provenance type and the address of the attestation. This command shows that
provenance exists. It does not verify it.

## Limits of the evidence {#limits}

- **JavaScript libraries are missing from the console's SBOM.** The list for the `frontend` image contains its
  operating-system packages. The libraries built into the web pages are not listed. They are in
  [`frontend/package-lock.json`](https://github.com/devicechain-io/devicechain/blob/main/frontend/package-lock.json)
  at the release tag.
- **Most licenses are not stated in the SBOMs.** Most packages have the license value `NOASSERTION`. Use your own license
  scanner if you need a license list.
- **SBOMs describe the `amd64` images.** See [Limits](./verifying-releases.md#limits) in Verifying releases.
- **Third-party components are not covered.** `dcctl` also installs software from other projects, such as the
  database operator, the certificate manager, the gateway and the monitoring stack. Their images are not
  signed by DeviceChain and are not in its SBOMs. Assess them as you assess any other supplier.
- **Images and charts are not checked for reproducible builds.** `dcctl` and the edge agent are. See
  [Reproducible builds](./security-process.md#reproducible).
- **A signature shows origin, not quality.** It does not say that the software has no defects.

## Evidence pack {#evidence-pack}

The repository has a workflow that can collect SBOMs, a statement about known vulnerabilities, the verification output and
test results in one signed file for a release candidate. See the
[security policy](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md#evidence-for-security-reviews). It is started by hand, and not every release
has such a file: `v2.1.0` has none. If it exists, it is attached to the GitHub Release.

## Related {#related}

- [Verifying releases](./verifying-releases.md)
- [Security process](./security-process.md)
- [Control mapping](./security-control-mapping.md)
