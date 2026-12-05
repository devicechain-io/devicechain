# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Report status and refusal fields from the in-cluster curl probe."""

import json
from pathlib import Path


def evidence(status, body):
    data = json.loads(body)
    if not isinstance(data, dict):
        raise ValueError("mint response must be a JSON object")
    code = "SERVICE_TOKEN_CEILING_VIOLATION"
    return {"status": status, "code": code if data.get("code") == code else None,
            "token_present": "token" in data}


def main():
    status = int(Path("/probe/status").read_text(encoding="ascii"))
    print(json.dumps(evidence(status, Path("/probe/body").read_bytes())))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError):
        raise SystemExit("cannot measure mint response")
