<!-- Copyright The DeviceChain Authors -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Fleet prior-release state

The gate re-plans the previous stable release's encrypted state with each current fleet
root. It checks the three managed resource addresses, their actions and replacement paths,
and the names and values of all four root outputs. Refresh is disabled. The gate then
plants one database pool size change in a fresh copy of `gke-gcs` and requires OpenTofu
exit 2 and rejection by the same plan judge for the update from three to four nodes.

## Regenerate

Use Linux with a full Git history, Python 3, the Go toolchain from `deploy/go.mod`, and
the OpenTofu version used by the stable baseline. The capture script resolves that baseline
with the same rule as the check. It extracts the tagged roots and shared module, retains
their provider locks, and removes `backend.tf` from the scratch roots. Initialization
runs before any state is present. You can use `TF_PLUGIN_CACHE_DIR` to reuse installed
provider packages. Provider installation on a cold cache can access the registry.

```sh
bash hack/capture-fleet-release-state.sh
bash hack/check-fleet-release-plans.sh
```

Capture publishes the new tag directory only after both tagged roots apply and re-plan
cleanly. To regenerate an existing tag, pass a new output directory as the capture
script's argument, then review the replacement before copying it into this directory.
The manifest records the tag, peeled commit, tool versions and SHA-256 of every artifact.

The inputs are synthetic. Both roots use the same retained, zonal configuration with
non-spot pools of three nodes each. The GKE and Compute stubs bind to loopback in an
isolated Linux network namespace. The provider uses a dummy token and the test process
receives a fixture-only PBKDF2 key from `replay.py`. It receives no operator cloud
credentials. The public fixture passphrase protects no customer data. Capture state
only from the stubbed apply.

Advance the tag directory in a coordinated fixture refresh when the baseline advances.
Missing or stale fixtures, unexpected roots, address moves and all resource changes fail
the gate. The recorded state proves re-plan compatibility for these inputs with refresh
disabled. Live drift and remote backends are outside this check.
