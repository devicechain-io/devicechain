---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
draft: true
title: Long-term support policy
---

# Long-term support policy {#long-term-support-policy}

No DeviceChain release line is designated for long-term support (LTS). The
[versioning and upgrade policy](./versioning-policy.md) applies to every release.

## Fixes for designated lines {#fixes}

The LTS policy provides public security and critical fixes as patch releases on a designated line.
Critical fixes cover defects such as data loss, failures to start or upgrade, authentication or tenant
isolation failures, and reachable vulnerabilities in shipped dependencies. Each designation will name
the line and its support dates.

## Upgrading between lines {#upgrading}

Follow the versioning policy and the upgrade notes for each release on your path. The ordinary
`dcctl upgrade` command checks the running version and refuses a move that skips a minor.
`--allow-skipped-minor` is an unsupported override. The database still enforces its protections.
