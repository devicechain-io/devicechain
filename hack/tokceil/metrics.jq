# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Match the workload container by name, even when the pod also has sidecars.
def pods:
  .items[] | .metadata.labels["devicechain.io/functional-area"] as $area
  | select(.status.phase == "Running" and $area != null)
  | (.status.containerStatuses[] | select(.name == $area and .state.running != null)) as $status
  | (.spec.containers[] | select(.name == $area)) as $container
  | {
      area: $area, pod: .metadata.name, uid: .metadata.uid,
      started: ($status.state.running.startedAt | fromdateiso8601),
      container_id: $status.containerID,
      restarts: $status.restartCount, image: $container.image,
      port: ([ $container.ports[] | select(.name == "ops") | .containerPort ][0]
        // error("missing ops port on " + .metadata.name))
    };

# The selected metric families use ordinary Prometheus samples with quoted
# labels. Parse labels individually because a canonical grant contains commas.
def family($name):
  [
    split("\n")[] | select(startswith($name + "{"))
    | capture("^[^{]+\\{(?<labels>.*)\\}[ \\t]+(?<value>[^ \\t\\r]+)[ \\t\\r]*$")
    | {
        labels: (.labels | [
          scan("([a-zA-Z_][a-zA-Z_0-9]*)=(\"(?:[^\"\\\\]|\\\\.)*\")")
          | {key: .[0], value: (.[1] | fromjson)}
        ] | from_entries),
        value: (.value | tonumber | if . >= 0 and floor == . then . else error("invalid " + $name) end)
      }
  ];

def sample($text; $legacy_grants; $legacy_mode):
  .area as $area
  | ($text | family("devicechain_svcclient_service_token_mints_total")) as $totals
  | ($text | family("devicechain_svcclient_service_token_grant_mints_total")) as $grants
  | del(.port)
  # mcp builds no service client, so it carries the process-wide totals (all zero) and no
  # per-grant series. Any mint on such a pod still fails the scrape below.
  | if $legacy_grants and ($totals | length) > 0 and ($grants | length) == 0 then
      . + {mint_totals: ($totals | map({key: .labels.result, value}) | from_entries)}
    elif ($grants | length) == 0 and all($totals[]; .value == 0) and
      (["user-management", "automation", "mcp"] | index($area)) != null then
      . + {mint_totals: ($totals | map({key: .labels.result, value}) | from_entries)}
    elif ($totals | length) == 0 or ($grants | length) == 0 then
      error("incomplete svcclient counters on " + .pod)
    else . + {
      mint_totals: ($totals | map({key: .labels.result, value}) | from_entries),
      mints: ($grants | map([(.labels.caller // error("missing mint caller label")), .labels.grant, .labels.result, .value]))
    } end
  | if $area == "user-management" then
      ($text | family("devicechain_usermanagement_service_token_checks_total")) as $checks
      | ($text | family("devicechain_usermanagement_service_token_ceiling_mode")
        | map(select(.value == 1) | .labels.mode)) as $modes
      | if ($checks | length) > 0 then
          . + {checks: ($checks | map([.labels.caller, .labels.verdict, .value]))} else . end
      | if ($modes | length) > 1 or ($legacy_mode and ($modes | length) != 0) then
          . + {mode: "ambiguous"}
        elif ($modes | length) == 1 then . + {mode: $modes[0]} else . end
    else . end;
