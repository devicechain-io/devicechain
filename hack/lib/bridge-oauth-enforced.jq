# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# A completed rollout can still list terminating pods from the old ReplicaSet.
[.items[] | select(.metadata.deletionTimestamp == null and
  .status.phase != "Succeeded" and .status.phase != "Failed")]
| length > 0 and
  any(.[]; any(.status.conditions[]?; .type == "Ready" and .status == "True")) and
  all(.[]; [.spec.containers[] | select(.name == "user-management") |
    [.env[]? | select(.name == "DC_UNSCOPED_CLIENT_CREDENTIALS")] | last] ==
    [{"name": "DC_UNSCOPED_CLIENT_CREDENTIALS", "value": "enforce"}])
