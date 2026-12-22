# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Database coverage shared by migration and integration planning and verification."""

import os
import sys


def postgres_scope(event, ref, base):
    # Merge builds run every version, and tagging requires full ci.yml on the exact commit,
    # so a PR retargeted to a release branch cannot ship with only PostgreSQL 16 coverage.
    if event == "pull_request" and base:
        return "main-pr" if base == "main" else "full-pr"
    if event == "push" and ref == "refs/heads/main":
        return "cache-warm"
    if event in ("merge_group", "schedule", "workflow_dispatch"):
        return "full"
    raise ValueError(f"no PostgreSQL policy for event={event!r}, ref={ref!r}, base={base!r}")


if __name__ == "__main__":
    try:
        print(postgres_scope(os.environ["GITHUB_EVENT_NAME"], os.environ["GITHUB_REF"],
                             os.environ.get("GITHUB_BASE_REF", "")))
    except (KeyError, ValueError) as error:
        sys.exit(f"::error::{error}")
