# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

[.items[] | select(.status.phase != "Succeeded" and .status.phase != "Failed")]
| length > 0 and
  any(.[]; .metadata.deletionTimestamp == null and
    any(.status.conditions[]?; .type == "Ready" and .status == "True")) and
  all(.[]; [.spec.containers[] | select(.name == "user-management") |
    [.env[]? | select(.name == "DC_UNSCOPED_CLIENT_CREDENTIALS")] | last] ==
    [{"name": "DC_UNSCOPED_CLIENT_CREDENTIALS", "value": "enforce"}])
