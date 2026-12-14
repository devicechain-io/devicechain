<!--
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
-->

# Dormant LTS skip-minor rehearsal

The rehearsal uses the following local release refs. The clean target builds
`dcctl` and `apiprobe` from the v1.14.0 commit and pulls the published service
images. The planted control builds images from the same commit plus the fixture
migration and uses the rig's local registry.

| Role | Tag | Tag object | Commit |
| --- | --- | --- | --- |
| Baseline | v1.12.0 | `a0a82b181c99ca44eebcf2cd9a05e13c3d581e82` | `5d456888e78693484358c72728a348f1f8299495` |
| Target | v1.14.0 | `b10c8c033ef40fe0ac057a46f2d958cdbe4f776f` | `937e94a0f1acb3b27b034864fdea25aa7ab89a91` |

Run `bash hack/lts-upgrade-drill.sh rehearse` on a fresh Linux runner with full
tag history and the upgrade rig's dependencies, or dispatch
`lts-upgrade-drill` with `rehearse` enabled. Leave `current-lts: none`.

1. The control seeds v1.12.0 and upgrades to the v1.14.0 build with the
   fixture appended to the device-management migration chain. The verifier
   must report a changed row and show the planted ` (planted)` suffix.
2. The clean run seeds v1.12.0 again. The ordinary upgrade must refuse the
   skip, name v1.13 as the intervening minor, and leave the instance's pod
   images in place. The rig retries with `DC_UPGRADE_ALLOW_SKIPPED_MINOR=1`,
   which passes `--allow-skipped-minor` to `dcctl upgrade`.
3. The same `apiprobe` build compares the baseline seed receipt with the
   upgraded API. It verifies the entities that the baseline could express.
   The run log carries the binary SHA-256 sums, instance pod image IDs,
   and the refusal and read-back verdicts. The seed receipt holds test
   credentials and stays in the rig's disposable work directory.

The local attempt reached Docker preflight and stopped because the Docker
engine pipe denied access. The tag objects and commits above were resolved
locally. The control verdict, flagless refusal, and read-back were exercised
with fixtures. Live image IDs, binary checksums, and data-survival results
remain pending a cluster run.
