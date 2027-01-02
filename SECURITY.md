# Security Policy

## Reporting a vulnerability

**Please do not report security vulnerabilities through public GitHub issues,
discussions, or pull requests.**

Report privately, by either route:

1. **GitHub private vulnerability reporting (preferred).** Open the
   [Security tab](https://github.com/devicechain-io/devicechain/security/advisories/new)
   and choose *Report a vulnerability*. The report is visible only to the maintainers; a fix
   is developed privately and published as a GitHub Security Advisory (with a CVE where one
   applies).
2. **Email** **admin@devicechain.io**, if you cannot use GitHub.

Include, as far as you can:

- A description of the vulnerability and its potential impact.
- Steps to reproduce (proof-of-concept, affected version/commit, configuration).
- Any suggested remediation, if you have one.

## What to expect

We aim to meet these targets, but they are targets, not guarantees: DeviceChain is maintained
by a small team, and a hard report can take longer.

| Step | Target |
| --- | --- |
| Acknowledge and triage your report (read it, reproduce or reject it, make a first severity call) | within 24 hours, every day of the week |
| Full assessment (valid? severity? affected versions?) | within 7 days |
| Fix released, by severity | Critical: 14 days. High: 30 days. Medium: 90 days. Low: the next scheduled release |
| Advisory published | with the fix, crediting you unless you ask us not to |

We aim to keep you informed as we go, and to tell you if a target will be missed, and why. We
ask for a reasonable opportunity to release a fix before any public disclosure (coordinated
disclosure), and will seek to agree a disclosure date with you; the default is the day the fix ships.

A report of a vulnerability that is being actively exploited is handled on the clock the EU Cyber
Resilience Act sets, not the one in this table; see
[Security process](https://docs.devicechain.io/deployment/security-process).

The machine-readable contact is [`security.txt`](https://docs.devicechain.io/.well-known/security.txt).

## Supported versions

| Release | Security fixes |
| --- | --- |
| The latest minor release | All severities |
| The minor release before it | High and Critical, for 90 days after the next minor release ships |
| Anything older | None. Upgrade to a supported release |

Fixes ship as patch releases of each supported minor. See the
[upgrade guide](https://docs.devicechain.io/deployment/releases-and-upgrades) for moving
between versions.

## Verifying a release

From `v0.25.0`, every container image and Helm chart a release publishes carries a keyless Sigstore
signature bound to this repository's release workflow and SLSA build provenance. Each image also
carries an SBOM. From `v1.18.0-rc.1`, the release publishes both the instance and fleet Helm charts.
To check a release, fetch the script from its tag and run it.

```bash
curl -fsSLO https://raw.githubusercontent.com/devicechain-io/devicechain/v0.25.0/hack/verify-release-signatures.sh
chmod +x verify-release-signatures.sh
./verify-release-signatures.sh v0.25.0
```

[Verifying releases](https://docs.devicechain.io/deployment/verifying-releases) explains what
is checked, the `cosign` commands to verify a single image by hand, and what a signature does
and does not tell you.

## Evidence for security reviews

For a vendor security questionnaire, a release candidate can carry a dated **evidence pack**
(`hack/evidence-pack.sh`): a CycloneDX SBOM per image, an OpenVEX document stating which known
advisories in our dependencies are reachable and which are not (generated from `govulncheck`'s
call-graph analysis, not written by hand), the release signature and provenance verification
output, the CodeQL and Scorecard state, and the results of the high-availability, disaster-recovery,
X.509 and OTA validation rigs, each with the date it finished and the commit it ran at. The pack
is hashed into a manifest and signed with cosign. A rig result older than its freshness window
(30 days by default) stops the pack from being built.

The pack states what was run and when. It is not a certification, and it makes no claim of
conformance to any standard. No release has published an evidence pack yet.

## Scope

This policy covers the DeviceChain source in this repository and the artifacts built from it
(container images, the Helm chart, `dcctl`, the edge agent and the published SDK packages). For
issues in third-party dependencies, please also report upstream where appropriate.

Examples of what is in scope: crossing a tenant boundary, bypassing authentication or
authorization, executing code, reaching a network location the egress guard is meant to deny,
reading or forging a secret, or tampering with a release artifact.

---

DeviceChain is stewarded by IoT Innovations, LLC.
