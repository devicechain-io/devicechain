# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

def text: type == "string" and length > 0;
def fingerprint: type == "string" and test("^[0-9a-f]{64}$");
def digest: type == "string" and test("^sha256:[0-9a-f]{64}$");
def unique_text: type == "array" and length > 0 and all(.[]; text) and length == (unique | length);
def ok: .status == 200 and .tlsVerified == true;
def denied: .status == 404 and .code == "NotFound";

def exposure:
  .gatewayAddresses as $addresses
  | .outsideCluster == true and ($addresses | unique_text)
    and (.controls | map(.address) | sort) == ($addresses | sort)
    and all(.controls[]; ok)
    and .inventory == {
      ingressBackends: [], routeBackends: [], directServices: [], hostPorts: [],
      services: {console: "ClusterIP", identity: "ClusterIP"}
    }
    and (.before | map([.target, .path, .address]) | sort) ==
        ([$addresses[] | ["console", "/auth/session", .],
                         ["identity", "/.well-known/openid-configuration", .]] | sort)
    and all(.before[];
      (.status == 0 and (.curlExit | IN(7, 35, 52, 56)))
      or (.status == 404 and .curlExit == 0 and .tlsVerified == true and .gatewayMiss == true))
    and (.privateAfter | map([.path, .address]) | sort) ==
        ([$addresses[] | ["/provider/enroll", .], ["/private/fleet/standing", .]] | sort)
    and all(.privateAfter[];
      .curlExit == 0 and .status == 404 and .tlsVerified == true and .gatewayMiss == true);

def endpoint_set:
  type == "array" and length > 0
  and all(.[]; (.uid | text) and (.address | text) and .port == 9443)
  and length == (map([.uid, .address, .port]) | unique | length);
def endpoint_keys: map([.uid, .address, .port]) | sort;
def certificates:
  .expected as $expected
  | ($expected | (.leafSHA256 | fingerprint) and (.host | text)
       and (.providerImage | digest) and (.frontendImage | digest))
    and (.before | endpoint_set) and (.after | endpoint_set)
    and (.before | endpoint_keys) == (.after | endpoint_keys)
    and (.readyPodUIDs | unique_text)
    and (.before | map(.uid) | unique) == (.readyPodUIDs | sort)
    and (.probes | endpoint_set) and (.probes | endpoint_keys) == (.before | endpoint_keys)
    and all(.probes[];
      .tlsVerified == true and .leafSHA256 == $expected.leafSHA256
      and .host == $expected.host and .sni == $expected.host
      and .providerImage == $expected.providerImage and .frontendImage == $expected.frontendImage
      and .path == "/auth/session" and .sentCookies == false and .status == 204 and .redirects == 0);

def signin:
  (.flows | map(.mode) | sort) == ["builtin", "external"]
  and all(.flows[];
    .mode as $mode
    | (.expectedSubject | text) and .browser == true
    and (.anonymous | .status == 204 and .tlsVerified == true)
    and (.callback | .status == 303 and .path == ("/auth/callback/" + $mode) and .tlsVerified == true)
    and (.session | ok and (.subject | text))
    and .session.subject == .expectedSubject and .consoleRendered == true);

def isolation:
  .projects as $projects
  | ($projects | keys) == ["a", "b"]
    and all($projects[]; (.subject | text) and (.marker | text))
    and $projects.a.subject != $projects.b.subject and $projects.a.marker != $projects.b.marker
    and (.requests | map([.actor, .project]) | sort) == [["a","a"],["a","b"],["b","a"],["b","b"]]
    and all(.requests[];
      .subject == $projects[.actor].subject
      and if .actor == .project then .status == 200 and .markers == [$projects[.project].marker]
          else denied and .markers == [] end);

def revocation:
  .before.subject as $subject | .before.project as $project | .before.marker as $marker
  | ($subject | text) and ($project | text)
  and (.before | .status == 200 and (.marker | text))
  and (.revoke | .exit == 0 and .subject == $subject and .project == $project)
  and (.after | denied and .markers == [] and .subject == $subject and .project == $project
       and .sameBrowserSession == true and .sessionStatus == 200)
  and (.otherUser | .status == 200 and (.subject | text) and .subject != $subject
       and .project == $project and .marker == $marker);

def observer_snapshot:
  (.namespaceUID | text)
  and (.objects | type == "object" and length > 0
    and any(keys[]; startswith("Deployment/"))
    and any(keys[]; startswith("ServiceAccount/"))
    and any(keys[]; startswith("ClusterRoleBinding/") or startswith("RoleBinding/"))
    and all(.[]; (.uid | text) and (.specSHA256 | fingerprint)))
  and (.observation | .status == "ready" and (.marker | text));
def observer:
  (.before | observer_snapshot) and .after == .before;

def databases:
  .relationalCluster.uid as $uid
  | ($uid | text) and .relationalCluster.name == "dc-rdb"
  and .relationalCluster.namespace == "dc-system"
  and (.clean.databases | map(.name) | sort) == ["rig-provider-fleet", "rig-provider-identity"]
  and all(.clean.databases[]; .clusterUID == $uid and .extensions == ["plpgsql"])
  and (.clean.pending | .exit == 0 and .problems == [])
  and (.control | .name == "rig-provider-contaminated" and (.clusterUID | text)
       and .clusterUID != $uid and .template == "rig_provider_ts_template"
       and (.templateExtensions | type == "array" and index("timescaledb") != null)
       and (.extensions | type == "array" and index("timescaledb") != null)
       and (.pending | .exit == 1 and .problems == [
         "fleet owner pending database not empty", "fleet runtime pending database not empty"
       ]));

# One cluster registered through dcctl and read by the reader container.
def reader_objects:
  type == "array" and length == 3
  and (map(split("/")[1]) | unique | length) == 1
  and (map(split("/")[0] | split(".")[0]) | sort) == ["clusterrole", "clusterrolebinding", "serviceaccount"];
def cluster_read:
  .state == "active" and .connected == true and (.generation | text)
  and (.checkedBefore | type) == "number" and (.checked | type) == "number" and .checked > .checkedBefore
  and (.lists | type) == "number" and .lists > 0
  and .observer == true and .bundle == ["live"] and .instances == ["rig-managed", "rig-ordinary"]
  and (.accounts | reader_objects);
# Removal clears the last observation, so any time at all is a write after it.
def cluster_unread:
  .state == "removed" and .connected == false and .checkedBefore == null and .checked == null
  and .lists == 0 and .bundle == [] and .instances == ["rig-managed", "rig-ordinary"];
def cluster_gone: cluster_unread and .accounts == [];
def clusters:
  (.added | cluster_read) and (.renewed | cluster_read)
  and .renewed.generation != .added.generation and .renewed.accounts != .added.accounts
  and (.removed | cluster_gone and .atOnce == {state: "removed", bundle: [], accounts: []})
  and (.offline | .accounts as $kept | .refused == true and (.accounts | reader_objects)
       and (.stranded | cluster_unread and .accounts == $kept
            and .atOnce == {state: "removed", bundle: [], accounts: $kept})
       and (.left | cluster_gone));
