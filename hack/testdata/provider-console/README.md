<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Provider console rig

`bash hack/provider-console-rig.sh selftest` uses Bash, jq, Node, Python 3.11+ and
OpenSSL. It exercises the judges and collectors with synthetic recordings,
single-defect controls and two loopback TLS peers. For replay, extract a judge's object
from [good.json](good.json) and run `bash hack/provider-console-rig.sh judge NAME FILE`.

## Drill VM, slices 1–6

Use an isolated Linux amd64 runner with 16 vCPUs, 60 GiB free, Docker with
Buildx, kind v0.27.0, kubectl, OpenTofu 1.10.10, the Go toolchain from
go.work, Python 3.11+, Bash, jq, curl and OpenSSL. Leave loopback ports 443,
5556 and 5432 on 127.0.0.2 and 127.0.0.3 free. The Playwright container
needs npm and Ubuntu package access. Budget 35–50 minutes warm or 60–90 cold.

1. From the stamped RC checkout run `bash hack/provider-console-rig.sh selftest`
   (under a minute). Run the existing candidate intake and
   `.github/actions/stamped-candidate-cli` handoff for this attempt first
   (allow 3–5 minutes). Keep its verified pair and environment. Use the
   `candidate-rigs` provider-console step in release.yml for the exact
   `PROVIDER_SESSION`, `PROVIDER_REFS`, `PROVIDER_ARCHIVE_SHA` and
   `PROVIDER_MANIFEST` job outputs. Never reconstruct them from a live pod.
2. Run `bash hack/stamped-candidate-rig.sh provider-console` once. This runs
   `all` on a fresh cluster. Allow 20–30 minutes warm for installation and
   both bootstraps, 12–18 for verification and controls, and 1–2 for teardown.
   A missing current BackendTLSPolicy acceptance after the early issuer
   control blocks publication. Never patch policy status or weaken TLS.
3. Check the two outputs (under a minute) before the candidate verdict job.

   ```bash
   session=$(bash hack/stamped-candidate.sh session)
   jq -es -L hack/lib --arg session "$session" -f hack/lib/provider-console-receipt.jq "$RUNNER_TEMP/provider-console.json"
   printf '%s provider-console passed sha256:%s\n' "$session" "$(sha256sum "$RUNNER_TEMP/provider-console.json" | cut -d' ' -f1)" |
     cmp - "$RUNNER_TEMP/rc-receipts/provider-console.receipt"
   ```

For diagnosis on a fresh handoff, export `DC_RIG_STAMPED_CLI=$DC_TARGET_CLI`
and `DC_RIG_STAMPED_TAG=$GITHUB_REF_NAME`, then run
`bash hack/provider-console-rig.sh up`, `bash hack/provider-console-rig.sh run`
and always `bash hack/provider-console-rig.sh down` in that order.
`down` deletes the one kind cluster the rig created and only the files the rig itself
wrote into its private directory; it never follows a link, and anything else it finds
there is left in place and named. Only the stamped wrapper records a receipt, and the
receipt carries the SHA-256 of the companion: the candidate verdict job downloads the
companion and refuses a receipt whose companion is missing, duplicated, altered or from
another session. A run is single-use. Keep the
private directory under RUNNER_TEMP out of uploads, including on failure.

## Collector contract

- Bind `k` to a fresh kind cluster with an isolated kubeconfig. Source
  `hack/lib/provider-console-fixtures.sh` with `say`, `fail` and private
  `rig_tmp`. Use `provider_kind_config 443`, verify NetworkPolicy enforcement,
  install the stamped prerequisites, and give Traefik the Fleet login labels
  before recording the observer baseline.
  Apply `provider_private_pki NAMESPACE` and `provider_gateway_manifest NAMESPACE`.
  Configure private issuer resolution and verified issuer backend TLS using
  `provider-rig-ca`. Run `provider_install_oidc CONSOLE_ORIGIN` for the external
  public client. Resolve its hostname in the browser via a loopback port-forward
  and trust the Dex CA. Keep Dex itself private.
- Run `provider_db_fixture clean REALM` against the dcctl-installed relational
  primary and `provider_db_fixture control CONTROL_REALM NAMESPACE CLUSTER`
  against a disposable Timescale-capable CNPG event store. Compute each realm
  using its exact plan. Before migration, call the product pending verifier on
  the clean pair and then with the cloned Timescale database as the Fleet
  target. Record sanitized findings and catalog extensions.
- Connect probes to the slice 6 pre-publication boundary. Inventory all route
  kinds and direct exposure. Verify a known route from the same external
  client on every address before classifying a closed listener or a verified
  Gateway miss. Plant each early exposure independently. Probe each ready pod
  over verified TLS and re-read EndpointSlices before publication. Publish only
  the five issuer paths and check enrollment and standing stay private.
- Drive built-in password/TOTP and external sign-in in a browser through the
  published console. Seed both project inventories, test both access directions,
  revoke one grant in the existing browser session, and compare observer snapshots.
  Capture stamped image digests. Write only the fields in the recordings.
  Keep keys, passwords, tokens, cookies, request bodies and raw logs in private
  custody. Wire the existing session-bound receipt after the live gates and
  planted controls succeed.
