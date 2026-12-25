# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Keep in sync with candidate-verdict.needs in release.yml. The offline
# publication self-test feeds that job's declared dependency names here.
keys == ["candidate-bulk-nightly", "candidate-claims", "candidate-deprecation",
         "candidate-intake", "candidate-loadtest-gate", "candidate-migrations", "candidate-refusal",
         "candidate-rigs", "candidate-upgrade-gate", "guard"]
and all(.[]; .result == "success")
