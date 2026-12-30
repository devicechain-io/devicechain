# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

include "provider-console-evidence";
def complete($names; $value): keys == ($names | sort) and all(.[]; . == $value);
length == 1 and (.[0] |
  keys == ["archive","checks","controls","images","judges","manifest","retries","session"]
  and (.retries | type == "number" and . == floor and . >= 0)
  and .session == $session and (.archive | digest) and (.manifest | digest)
  and .archive == ("sha256:" + env.PROVIDER_ARCHIVE_SHA) and .manifest == env.PROVIDER_MANIFEST
  and (.checks | complete(["networkPolicy","backendTLS","ordinary","interrupt","retry","publication"]; "passed"))
  and (.judges | complete(["exposure","certificates","signin","isolation","revocation","observer","databases","clusters"]; "passed"))
  and (.controls | complete(["early-console","early-issuer","wrong-leaf","bad-callback","extra-grant",
                            "surviving-grant","changed-spec","skip-empty","owner-login","missing-bundle"]; "rejected"))
  and (.images | keys == ["dc-nats-server","fleet-provider","frontend","operator","user-management"]
    and all(to_entries[]; .key as $repo | .value |
      type == "object" and keys == ["index","platform","runtime"] and all(.[]; digest)
      and (.runtime == .index or .runtime == .platform)
      and (env.PROVIDER_REFS | fromjson)[$repo] == ("ghcr.io/devicechain-io/"+$repo+"@"+.index))))
