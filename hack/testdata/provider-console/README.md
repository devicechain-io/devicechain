<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Provider console rig

`bash hack/provider-console-rig.sh selftest` exercises the judges with synthetic
recordings and single-defect controls. For replay, extract a judge's object
from [good.json](good.json) and run `bash hack/provider-console-rig.sh judge NAME FILE`.

## Part B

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
