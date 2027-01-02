# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0


# --- Cluster access -------------------------------------------------------------

variable "kubeconfig_path" {
  description = "Path to the kubeconfig for the target cluster."
  type        = string
  default     = "~/.kube/config"
}

variable "kubeconfig_context" {
  description = "kubeconfig context to use. Empty uses the current-context."
  type        = string
  default     = ""
}

variable "instance_namespace" {
  description = "The instance's own namespace: `dci-` followed by the instance id, so instance `acme` runs in `dci-acme`. The broker, the event store and their Secrets live here, so two instances on one cluster share no names and a destroyed instance leaves nothing of its own behind. 🔴 IT IS NOT THE INSTANCE ID — the id still names the database, the database login, the Helm release (`dc-<id>`) and the messaging subject prefix, and this root never reconstructs one from the other: it is handed the namespace and uses it as one. 🔴 Deliberately NOT named `namespace`: dcctl routes each variable to every root that declares it, and the cluster root's `namespace` is the shared one."
  type        = string

  # The `dci-` prefix is REQUIRED, not merely expected, and this is the only place
  # outside dcctl that says so. dcctl computes this string and the Helm chart computes
  # it again from instance.id; if the two ever disagree, the broker and the event store
  # land in one namespace while every Deployment, Service and Secret lands in another —
  # an instance built in the wrong place, which nothing downstream reports as wrong. A
  # namespace that does not carry the prefix cannot be the one the chart will render
  # into, so refusing it here turns that disagreement into a failed first apply.
  validation {
    condition     = can(regex("^dci-[a-z0-9]([-a-z0-9]*[a-z0-9])?$", var.instance_namespace))
    error_message = "instance_namespace is the instance's NAMESPACE, not its id: it must be `dci-` followed by the instance id — for instance `acme`, pass `dci-acme` — and the whole string must be a DNS-1123 label (lower-case alphanumerics and `-`, starting and ending alphanumeric)."
  }

  # 54 = 4 + 50, and both terms come from somewhere else:
  #   4   the `dci-` prefix above.
  #   50  the instance id's own cap (deploy/helm/devicechain's values.schema.json caps
  #       instance.id at 50 — itself Helm's 53-character release-name limit less the
  #       `dc-` the release name carries).
  # A DNS-1123 LABEL, which a namespace is, is capped at 63, so 54 is the tighter of the
  # two bounds and the one worth enforcing: a longer value is either not a namespace this
  # platform produces or an id that the chart would have refused first.
  #
  # 🔴 This read `<= 50` before the prefix existed, when the namespace WAS the id. Left
  # that way it refuses every id longer than 46 characters — and refuses it at APPLY
  # time, after dcctl has already written the Instance declaration, the namespace and
  # every credential into the cluster.
  validation {
    condition     = length(var.instance_namespace) <= 54
    error_message = "instance_namespace must be at most 54 characters: the 4-character `dci-` prefix plus an instance id of at most 50, which is the id length the DeviceChain chart accepts. Shorten the instance id."
  }
}

variable "legacy_namespace" {
  description = "Where an instance built before the CloudNativePG cutover ran its database StatefulSets. Read only by the cutover guard, which refuses to orphan them."
  type        = string
  default     = "dc-system"
}

# --- High availability ----------------------------------------------------------

variable "ha" {
  description = <<-EOT
    Shorthand for the ADR-020 NATS topology: 3 NATS servers in a RAFT cluster,
    spread one-per-node, instead of 1. Defaults to single-node.

    It ALSO now sets BOTH databases to 3 replicated CloudNativePG instances —
    the relational store synchronously (ADR-020 A2.3, see postgres_instances,
    where synchronous replication is what forces a third instance rather than a
    second) and the event store with `preferred` durability (A2.4, see
    timescale_instances). The two differ deliberately: a lost standby stalls
    writes on the relational store and merely degrades the event store to
    asynchronous replication, because event ingest has an upstream replay and the
    audit journal does not.

    WHAT THIS DOES NOT DO: it does not, on its own, replicate
    the JetStream STREAMS: that is a per-stream replica factor in the services'
    config (instance.config.infrastructure.nats.streamReplicas), rendered by the
    DeviceChain Helm chart, which this root does not install. Both halves must be
    raised together or the instance runs a 3-node broker holding single-replica
    streams — replicated servers, unreplicated data. `dcctl install --ha` sets
    both from one value and preflights that they agree; a direct tofu user must set
    the Helm value themselves.
  EOT
  type        = bool
  default     = false
}

variable "nats_cluster_replicas" {
  description = "Number of NATS servers. 0 (default) derives it from var.ha — 3 when true, 1 when false. Set explicitly for a topology the toggle cannot express (5). ODD ONLY, at most 5: RAFT commits on a majority, so an even cluster tolerates no more failures than the odd size below it while costing a server and a wider quorum, and JetStream refuses more than 5 replicas per stream. See the nats module variable for the full rationale, including why this is only half the HA toggle."
  type        = number
  default     = 0

  validation {
    condition     = contains([0, 1, 3, 5], var.nats_cluster_replicas)
    error_message = "nats_cluster_replicas must be 0 (derive from var.ha), 1, 3, or 5."
  }
}

variable "nats_prom_exporter" {
  description = "Run the prometheus-nats-exporter sidecar on each NATS server, publishing BROKER-side metrics (routes, RAFT/JetStream cluster health) on :7777. The PodMonitor that scrapes it is rendered by the DeviceChain Helm chart, not here — it is an Operator CRD, and rendering one from this root would fail the apply on a fresh cluster where the monitoring stack is still installing alongside it. Set false to drop the sidecar (dcctl's compact preset does)."
  type        = bool
  default     = true
}

# --- NATS (messaging + MQTT + JetStream KV, ADR-003/006/007) --------------------

variable "nats_chart_version" {
  description = <<-EOT
    Version of the nats Helm chart to install. See the chart_version variable in
    modules/nats for why this is pinned rather than tracked. In short, the module's
    config-adoption mechanism and
    its helm timeout are both sized against chart internals verified at this
    version, and the pod-template checksum includes the chart's own version label —
    so "latest" would roll the broker whenever upstream cuts a release.
  EOT
  type        = string
  default     = "2.15.1"

  # Fail closed. An empty string used to mean "install latest", which made the chart
  # version resolve at APPLY time — the chart repository became a dependency of
  # planning, and a repo hiccup surfaced as the helm provider's "inconsistent final
  # plan ... .version: was known, but now unknown", naming neither the chart nor the
  # network. The regex also refuses a helm version RANGE ("4.15.1 - 5.0.0"), which is
  # a constraint resolved at apply time wearing a pin's clothes.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.nats_chart_version))
    error_message = "nats_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
  }

  # A floor, for the reason the module's chart_version gives: the broker config it
  # renders is nats-server 2.15's, and an older server refuses it at startup.
  validation {
    condition     = try(tonumber(regex("^v?([0-9]+)\\.([0-9]+)\\.", var.nats_chart_version)[0]) * 1000 + tonumber(regex("^v?([0-9]+)\\.([0-9]+)\\.", var.nats_chart_version)[1]) >= 2015, false)
    error_message = "nats_chart_version must be 2.15.0 or later: the broker configuration this release renders is nats-server 2.15's, which an older server refuses at startup."
  }
}

# The broker image: DeviceChain's own nats-server build (backend/broker/dc-nats-server).
# See modules/nats for what it adds and for the upstream rollback. dcctl sets the
# repository from the image registry the instance runs from and the tag from its
# DeviceChain release, as for every service image.
variable "nats_server_image_repository" {
  description = "Repository of the broker image, without a tag or digest (see modules/nats server_image_repository). The upstream rollback is \"nats\" with tag \"2.15.3-alpine\"; it disables certificate device authentication."
  type        = string
  default     = "ghcr.io/devicechain-io/dc-nats-server"

  validation {
    condition     = can(regex("^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*$", var.nats_server_image_repository))
    error_message = "nats_server_image_repository must be an image repository with no tag or digest (for example ghcr.io/devicechain-io/dc-nats-server); the tag goes in nats_server_image_tag and the digest in nats_server_image_digest."
  }
}

variable "nats_server_image_tag" {
  description = "Tag of the broker image: the DeviceChain release, which dcctl passes. Empty is refused at plan time unless nats_server_image_digest is set. A new tag rolls the broker unless `nats_server_image_digest` is set (dcctl sets it for its own release); with a digest, only a new digest rolls it."
  type        = string
  default     = ""

  validation {
    condition     = var.nats_server_image_tag == "" || can(regex("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$", var.nats_server_image_tag))
    error_message = "nats_server_image_tag must be a valid image tag: letters, digits, underscore, period and dash, at most 128, not starting with a period or a dash."
  }
}

variable "nats_server_image_digest" {
  description = "Optional digest of the broker image (sha256:<64 hex>); when set the chart pulls by digest."
  type        = string
  default     = ""

  validation {
    condition     = var.nats_server_image_digest == "" || can(regex("^sha256:[0-9a-f]{64}$", var.nats_server_image_digest))
    error_message = "nats_server_image_digest must be empty or sha256: followed by 64 lowercase hex digits."
  }
}

variable "nats_jetstream_storage_class" {
  description = "StorageClass for new broker JetStream volumes. Empty uses the cluster default. dcctl selects premium-rwo for new GKE brokers only; upgrades leave this unset. The module remembers its first choice and ignores later changes because PVC storage classes are immutable. Leave unset when adopting an existing broker."
  type        = string
  default     = ""
}

variable "nats_jetstream_storage" {
  description = <<-EOT
    PersistentVolume size for NATS JetStream file storage. The default must fit the
    platform's OWN stream set on a cold start: every per-suffix stream reserves its
    byte ceiling UP FRONT at creation, against max_file_store (90% of this, FLOORED
    to whole units of the size's own magnitude — 16Gi yields 14Gi, not 14.4Gi). The
    platform creates 16 such streams — a FIXED set (streams are per-suffix and cover
    every tenant via the wildcard subject), so this does not grow with tenant count.

    THIS IS PER NODE, not per cluster. JetStream reserves on the server that holds a
    replica, so a 3-node HA cluster (var.ha) provisions this volume three times and
    each node stores one copy of the same reservation. Do NOT multiply it by the
    replica factor — that would triple a budget that is already correct, and the
    only thing it would buy is the illusion of headroom. (The account-level quota
    WOULD multiply, which is exactly why the APP account is left on dynamic limits;
    see the landmine note in modules/nats/main.tf.)

    Sizing history, because getting this wrong fails in a confusing way: 8Gi (→7Gi
    ceiling) fit only ~7 streams at the old uniform 1 GiB bound, so a fresh bring-up
    crashlooped its last stream-creating services (device-management,
    event-processing, event-sources) with "insufficient storage resources available".
    That was first fixed by raising the PV to 32Gi, which worked but spent most of it
    on control-plane streams that never hold more than a few MiB.

    The bound is now split hot/cold in backend/core/streams (see streams.All): 8 hot
    streams at 1 GiB (the device-events capture stream among them: it was capped at
    256 MiB until a perf run lost acknowledged MQTT events at that cap), 13
    control-plane streams at 128 MiB and the max-delivery capture at 8 MiB reserve
    9864Mi (9.63Gi).
    The MQTT gateway's own streams — which nats-server creates UNBOUNDED, and which
    the platform bounds at startup so they cannot eat the rest — add 384Mi. The KV
    buckets are bounded on the same principle (see kv.All): 8 State buckets at 128Mi
    + 5 Cache buckets at 64Mi reserve a further 1344Mi. Total reserved: 11592Mi (11.32Gi).

    Why 16Gi and not 12Gi: at 12Gi the ceiling is 10Gi, which left 120Mi unreserved
    when 16Gi was chosen — BELOW the 512Mi headroom floor the budget test asserts. It
    cannot hold today's reservation at all. A PV sized to the margin
    has to be moved for every stream or bucket the platform adds, and the failure for
    not doing so is the crashloop above rather than a test. 16Gi (→14Gi ceiling) leaves 2744Mi (2.68Gi), which is
    room for the reservation to grow by about 24%. The extra 4Gi of disk is the
    cheapest part of this deployment; the alternative was a budget where every new
    bucket is a deploy-time landmine.

    NEVER shrink this independently of the stream bounds, and do NOT size the PV as
    (sum of stream ceilings) / 0.9 — the flooring above makes that formula unsafe.
    At any sum above 10Gi, (sum) / 0.9 rounds to a 12Gi PV, whose ceiling is
    floor(12 × 0.9) = 10Gi, which is BELOW the sum and brings the crashloop back; today's
    11.32Gi sum is already 1352Mi over it. Pick the smallest whole
    magnitude where floor(magnitude × 0.9) >= the sum, then leave real margin above
    it. Raise it for real ingest volume.

    This value IS linked to a test. dcctl's TestRenderedReservationFitsTheJetStreamStore
    (backend/cli/bootstrap) reads this default out of the embedded infrastructure
    config, applies the flooring rule above, and checks the ceilings the Helm chart
    actually renders against it — so lowering this without lowering the stream bounds
    fails there rather than on someone's fresh install.

    CAVEAT — one copy is still un-linked. backend/core/config/instance_test.go carries
    its own `pvGi` constant mirroring this default, and lowering this value will not
    make those tests fail. They pin the arithmetic on the values core/config computes
    for itself, which is worth keeping; just do not read them as a guard on THIS
    variable. Changing this value means updating that constant by hand.
  EOT
  type        = string
  default     = "16Gi"
}

variable "nats_jetstream_max_file_store" {
  description = "Server-level max_file_store — the hard aggregate JetStream disk ceiling (ADR-023). Empty derives it as 90% of nats_jetstream_storage, FLOORED to a whole unit of that size's own magnitude (16Gi yields 14Gi, not 14.4Gi), leaving filesystem headroom; set explicitly to override. Must be <= nats_jetstream_storage. Note this is a PER-NODE ceiling: an HA cluster applies it on every server, each holding one replica."
  type        = string
  default     = ""
}

variable "nats_mqtt_reject_qos2_publish" {
  description = "Refuse MQTT QoS 2 PUBLISH at the broker (ADR-023). QoS 2 buys nothing over the platform's own event de-duplication and is the one gateway store a device can fill on purpose. Note the rejection tears down the CONNECTION rather than NACKing the message, so a device that publishes QoS 2 in a loop reconnects in a loop; QoS 0/1 are unaffected. See the nats module variable for the full rationale."
  type        = bool
  default     = true
}

variable "nats_enable_tls" {
  description = "Terminate TLS on the NATS client + MQTT listeners (ADR-025). Keep in sync with the services' instance config: when true the bring-up must thread the nats_ca output into infrastructure.nats.tls so clients dial over TLS. Set false only for plaintext debugging."
  type        = bool
  default     = true
}

variable "nats_ca_cert_pem" {
  description = "PEM-encoded certificate of the authority that signed the broker's server certificate (ADR-025). dcctl mints the authority and writes the TLS Secret the broker mounts BEFORE this apply, so only this public half crosses into the infrastructure state -- the private key that signs with it never does. Empty leaves the CA-only ConfigMap and the nats_ca output empty, which is a broker clients cannot verify."
  type        = string
  default     = ""
}

variable "nats_enable_auth" {
  description = "Enable broker authentication + the device auth-callout (ADR-025). Defaults false because it needs credentials minted out-of-band (nkeys aren't a TF primitive); the bring-up (dcctl / up.sh) mints them, sets this true, and threads the corresponding plaintext credential into the services' instance config (the broker gets the bcrypt hash). The broker flag and the client flag MUST agree."
  type        = bool
  default     = false
}

variable "area_bound_areas_enabled" {
  description = "The area-bound functional areas this instance deploys (today only automation). Such an area holds no broker login, which keeps it off the broker only while the broker refuses a connection presenting none, so a non-empty list requires nats_enable_auth. dcctl passes it; a root applied by hand must state it for the check to apply."
  type        = list(string)
  default     = []
}

variable "nats_callout_issuer_public" {
  description = "Public account nkey (A...) the auth-callout signs device user JWTs with. Minted by the bring-up; required when nats_enable_auth is true."
  type        = string
  default     = ""
}

variable "nats_callout_xkey_public" {
  description = "Public curve key (X...) the broker encrypts its auth-callout requests to, so a device's CONNECT password never crosses the callout subject in plaintext. Minted by the bring-up; the matching seed is held only by device-management. Empty leaves the callout unencrypted (an upgrade passes empty for its first apply, then the key once the responder can read it)."
  type        = string
  default     = ""
}

variable "nats_service_password_bcrypt" {
  description = "BCRYPT HASH ($2a$...) of the TRANSITIONAL shared `dc_service` password, placed in the broker config only on an instance upgraded from a release that had one and not yet through the upgrade that retires it (the plaintext goes only into the services' instance-config Secret; the broker bcrypt-compares). Empty renders no such user: every fresh install and every retired instance, which then needs nats_login_password_bcrypts. Sensitive."
  type        = string
  default     = ""
  sensitive   = true
}

variable "nats_identity_password_bcrypt" {
  description = "BCRYPT HASH ($2a$...) of the `dc_identity` password: the one login of the broker's IDENTITY account, which holds user-management's sign-in buckets (refresh tokens, OAuth and single sign-on codes, sign-in backoff) apart from every other service's login. The plaintext goes only into a Secret that only user-management mounts. Minted by the bring-up. Empty renders no IDENTITY account. Sensitive."
  type        = string
  default     = ""
  sensitive   = true
}

variable "nats_login_password_bcrypts" {
  description = "BCRYPT HASHES ($2a$...) of the per-area broker logins and the broker administrator's, keyed by username (`dc-<area>-g<generation>`). Each area holds only its own plaintext, in a Secret only its Deployment mounts. Each is held to the permissions nats_service_users carries for it; the shared login stays beside them. Minted by the bring-up. Empty renders none. Sensitive."
  type        = map(string)
  default     = {}
  sensitive   = true
}

variable "nats_max_connections" {
  description = "The broker's cap on simultaneous client connections (nats-server max_connections). 0 leaves it unset, the server's own default. Set it (TF_VAR_nats_max_connections, on every apply) to bound a connection flood against the exposed MQTT port; see the nats module variable."
  type        = number
  default     = 0
}

variable "nats_max_payload" {
  description = "Broker max_payload in bytes. dcctl adds relay header room for device-state affinity. Zero leaves the server default."
  type        = number
  default     = 0
}

variable "nats_mqtt_websocket" {
  description = "Preview MQTT over WebSocket for password and token devices. The Gateway terminates TLS, so certificate devices cannot use this listener. Requires broker authentication and a CNI enforcing NetworkPolicy."
  type        = bool
  default     = false
}

variable "nats_mqtt_websocket_origin" {
  description = "Exact instance HTTPS origin for browser clients, for example https://devices.example.org. Devices may omit Origin."
  type        = string
  default     = ""
}

variable "traefik_namespace" {
  description = "Namespace of the cluster root's Traefik Gateway controller."
  type        = string
  default     = "traefik"
}

variable "nats_mqtt_capable_users" {
  description = "The static broker logins that may connect over MQTT; every static login is otherwise held to the NATS protocol (allowed_connection_types), so a platform credential cannot authenticate through the MQTT port exposed to devices. dcctl sets it to the event-sources login (the one platform area that speaks MQTT) and, while it exists, the transitional shared login. Null leaves the logins unrestricted. See the nats module variable."
  type        = list(string)
  default     = null
}

variable "nats_mqtt5_preview" {
  description = "Staged MQTT 5 broker account credentials and named admin services. Null preserves the existing broker accounts."
  type = object({
    passwords      = map(string)
    admin_subjects = list(string)
  })
  default   = null
  sensitive = true
}

variable "nats_service_users" {
  description = "The generated permissions of every static broker login, as one JSON document (`{\"APP\": {<username>: <permissions>}, \"SYS\": {...}}`), rendered into the broker's users verbatim. dcctl produces it from the stream and bucket declarations the services are held to; `dcctl broker permissions` prints it. Required whenever nats_enable_auth is true: a login with no block would be unrestricted, so the broker module refuses to render one."
  type        = string
  default     = ""
}

variable "nats_observer_password_bcrypt" {
  description = "Dedicated publisher census login hash. Empty removes the observer and its grants."
  type        = string
  default     = ""
  sensitive   = true
}

variable "nats_sys_password_bcrypt" {
  description = "BCRYPT HASH ($2a$...) of the `dc_sys` system-account password, read by the event-sources broker-presence tap. Minted by the bring-up alongside the service password; a separate credential because the system account observes every account's connections. Empty leaves SYS without users and the tap off. Sensitive."
  type        = string
  default     = ""
  sensitive   = true
}

variable "nats_mqtt_node_port" {
  description = <<-EOT
    Local-kind only: expose the MQTT gateway as a NodePort on this node port so a
    host device/tool reaches the broker at ssl://127.0.0.1:1883 through the kind
    1883->31883 host map. 0 = ClusterIP only (the cloud default; a NodePort would
    publish MQTT on every node IP). dcctl sets 31883 on a local context, matching the
    kind map; leave it 0 on real clouds. See the nats module var for the full story.
  EOT
  type        = number
  default     = 0
}

variable "nats_cpu_request" {
  description = "CPU each NATS server requests: millicores (\"500m\") or cores. 500m by default, deliberately below a server's use under load; dcctl --compact passes its own lowered request. See modules/nats var.cpu_request for why."
  type        = string
  default     = "500m"

  validation {
    condition     = can(regex("^([0-9]+m|[0-9]+(\\.[0-9]+)?)$", var.nats_cpu_request)) && !can(regex("^[0.]+m?$", var.nats_cpu_request))
    error_message = "nats_cpu_request must be a nonzero number of millicores (\"500m\") or cores (\"1\", \"1.5\")."
  }
}

variable "nats_memory_request" {
  description = "Memory each NATS server requests, in Mi or Gi. 768Mi by default, from the highest resident memory measured; dcctl --compact passes its own lowered request. See modules/nats var.memory_request."
  type        = string
  default     = "768Mi"

  validation {
    condition     = can(regex("^[1-9][0-9]*(Mi|Gi)$", var.nats_memory_request))
    error_message = "nats_memory_request must be a nonzero whole number of Mi or Gi (e.g. \"768Mi\")."
  }
}

variable "nats_memory_limit" {
  description = "Memory limit of each NATS server, in Mi or Gi; GOMEMLIMIT is set to 80% of it. 4Gi by default, from the duplicate-detection budget at 10,000 events/s; raise it when a server's working set sits at its soft limit (not only after an OOM kill), about 0.35 GiB per 1,000 events/s of design rate. See modules/nats var.memory_limit, including what was not measured."
  type        = string
  default     = "4Gi"

  validation {
    condition     = can(regex("^[1-9][0-9]*(Mi|Gi)$", var.nats_memory_limit))
    error_message = "nats_memory_limit must be a nonzero whole number of Mi or Gi (e.g. \"2Gi\")."
  }
}

variable "nats_route_compression" {
  description = "S2 compression of the traffic between the servers of a clustered broker (routes, port 6222): off, s2_fast, s2_better, s2_best or s2_auto. Unset (the default) means s2_fast on a clustered broker and off on a single server; an explicit value, off included, always wins. off renders nothing and leaves nats-server's default, under which no route compresses. s2_fast is the mode to choose; s2_auto is uncompressed on any route under 10 ms, which is every route in one zone. Changing it restarts the broker's servers one at a time. A mode set on a single server, which has no routes, is refused. See modules/nats var.route_compression."
  type        = string
  default     = null

  validation {
    # A conditional, not `||`: OpenTofu before 1.10 evaluates both operands of
    # `||`, and contains() refuses a null value.
    condition     = var.nats_route_compression == null ? true : contains(["off", "s2_fast", "s2_better", "s2_best", "s2_auto"], var.nats_route_compression)
    error_message = "nats_route_compression must be one of off, s2_fast, s2_better, s2_best, s2_auto (lowercase, as written), or left unset."
  }
}

variable "nats_profiling_port" {
  description = "A profiling RUN switch, off (0) by default: a positive port sets nats-server's prof_port on every broker pod, serving Go pprof for a performance run. Never exposed by a Service or a container port; reach it with kubectl port-forward. It is unauthenticated, so turn it off after the run. Changing it restarts the broker's servers one at a time. See modules/nats var.profiling_port."
  type        = number
  default     = 0

  validation {
    condition     = var.nats_profiling_port == floor(var.nats_profiling_port) && var.nats_profiling_port >= 0 && var.nats_profiling_port <= 65535
    error_message = "nats_profiling_port must be 0 (off) or a TCP port from 1 to 65535."
  }
}

variable "nats_profiling_block_rate" {
  description = "With nats_profiling_port, nats-server's prof_block_rate (nanoseconds blocked per sampled event; 0 leaves the block profile off). Refused without nats_profiling_port. See modules/nats var.profiling_block_rate."
  type        = number
  default     = 0

  validation {
    condition     = var.nats_profiling_block_rate == floor(var.nats_profiling_block_rate) && var.nats_profiling_block_rate >= 0
    error_message = "nats_profiling_block_rate must be 0 (off) or a positive whole number of nanoseconds."
  }
}

variable "enable_database_backups" {
  description = <<-EOT
    WAL archiving, scheduled base backups and PITR for both database stores
    (ADR-028, ADR-020 A2.5). This is the master switch: it installs the Barman
    Cloud plugin AND provisions the destination the plugin writes to.

    🔴 Requires cert-manager to be installed and READY — the plugin's chart
    renders an Issuer and two Certificates, so it fails outright without the
    CRDs. Turning this off yields an install with database HA and NO backups,
    which is a real configuration (compact uses it) but must be a deliberate one:
    the difference is invisible from the Cluster resources.

    🔑 Until A2.5 this flag installed the PLUGIN and nothing else — no object
    store, no ObjectStore resources, no ScheduledBackup — so `true` meant "point-
    in-time recovery is possible in principle" while nothing was being archived
    anywhere. It now means what it says. Where the backups LAND is
    var.backup_destination, and an in-cluster destination is not off-site backup;
    read that variable before believing an instance is recoverable.
  EOT
  type        = bool
  default     = true
}

variable "backup_endpoint_url" {
  description = <<-EOT
    S3 endpoint for backup_destination = "external", e.g.
    https://s3.eu-west-1.amazonaws.com or a MinIO/Ceph/R2 endpoint.

    🔴 Required when the destination is external, and refused when it is
    in-cluster — the in-cluster endpoint is an output of the object-store module,
    and accepting an override would let the two disagree. An empty value is the
    same string as "I forgot", so it is a validation error rather than a fallback
    to AWS's default endpoint.
  EOT
  type        = string
  default     = ""
}

variable "backup_bucket_tsdb" {
  description = "Bucket for the event store's backups. Separate from the relational one so event data can be restored without touching the control plane, and vice versa."
  type        = string
  default     = "devicechain-tsdb"
}

variable "backup_credentials_secret" {
  description = "Name of the Secret holding the credentials the archiver presents to an EXTERNAL backup destination, under keys ACCESS_KEY_ID / SECRET_ACCESS_KEY. 🔴 This tree is told the NAME, never the value: those credentials belong to somebody else's object store, so they are SUPPLIED rather than minted, and a supplied secret in a variable lands in the state file exactly as a generated one would. dcctl writes it from --backup-credentials-file before the apply. Unused when backup_destination is \"in-cluster\"."
  type        = string
  default     = "dc-backup-credentials"
}

variable "backup_server_name_tsdb" {
  description = "Path within the event store's bucket. Empty means the Cluster's own name (`dc-tsdb`). See backup_server_name_rdb — a restored cluster must set this, or it hangs in `Setting up primary` rather than failing."
  type        = string
  default     = ""
}

variable "backup_schedule" {
  description = <<-EOT
    Cron schedule for the recurring base backup, applied to both stores.

    🔴 SIX FIELDS, NOT FIVE. CloudNativePG's cron carries a leading SECONDS
    field, unlike a Kubernetes CronJob. A five-field entry is accepted by the API
    and then never runs: the object exists, `kubectl get scheduledbackup` shows
    it, and no backup is ever taken. The default below is 03:00 daily. The chart
    counts the fields and refuses at render time.

    Empty disables the recurring base backup while leaving WAL archiving on,
    which is a destination that grows forever and restores nothing.
  EOT
  type        = string
  default     = "0 0 3 * * *"
}

variable "backup_snapshot_class" {
  description = <<-EOT
    Take each database's scheduled base backup as a CSI VOLUME SNAPSHOT with this
    VolumeSnapshotClass, instead of a full copy in the object store. Empty (the
    default) keeps object-store base backups. WAL archiving does not change.

    The class must exist, and must delete the provider's snapshot when its
    VolumeSnapshot is deleted (deletionPolicy Delete): old snapshots are removed by
    deleting them, and under Retain the window would never be honoured. It must
    also belong to the driver that provisions the database volumes, or every
    snapshot fails; dcctl checks that, this configuration cannot (it does not know
    which StorageClass the volumes use when none is named). The first two are
    refused at plan time below.

    🔴 AN OBJECT-STORE BASE BACKUP STAYS, on backup_object_store_schedule (weekly).
    Barman prunes archived WAL only against base backups in the object store, and
    every restore reads the object store: restore from a snapshot is not wired.
    The trade is that the store keeps up to one interval of that schedule MORE
    WAL than it does with daily object-store base backups, and a restore replays
    up to that much more. See backup_object_store_storage in the cluster root.

    CloudNativePG does not prune snapshots. The DeviceChain operator does, to this
    store's recovery window, so a cluster without the operator is refused at plan
    time. One from a release before this setting keeps every snapshot, and the
    DatabaseSnapshotPruningStalled alert says so.
  EOT
  type        = string
  default     = ""

  validation {
    condition     = var.backup_snapshot_class == "" || can(regex("^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$", var.backup_snapshot_class))
    error_message = "backup_snapshot_class must be a Kubernetes object name (lowercase letters, digits, '-' and '.', starting and ending with a letter or digit), or empty to keep base backups in the object store."
  }
}

variable "backup_object_store_schedule" {
  description = <<-EOT
    Six-field schedule for the object-store base backup while
    backup_snapshot_class is set (read only then). Default Sunday 04:00. It is what
    keeps the WAL archive pruned and what every restore reads, so it cannot be
    turned off; a longer interval keeps more WAL in the store.
  EOT
  type        = string
  default     = "0 0 4 * * 0"

  validation {
    condition     = length(compact(split(" ", var.backup_object_store_schedule))) == 6
    error_message = "backup_object_store_schedule takes SIX fields -- CloudNativePG's schedule leads with SECONDS, unlike a Kubernetes CronJob -- for example \"0 0 4 * * 0\" for Sunday 04:00."
  }
}

variable "database_node_selector" {
  description = <<-EOT
    Node labels the database instances must run on: the relational store's in the
    cluster root, and every instance's event store in the instance root. dcctl sets it
    in BOTH roots from `dcctl install --database-node-selector`, recorded in the
    install record, so an instance's event store follows the install. Empty (the
    default) places nothing. Validated once, in modules/cnpg-cluster.
  EOT
  type        = map(string)
  default     = {}
  nullable    = false
}

variable "database_tolerations" {
  description = "Taints the database instances tolerate, from `dcctl install --database-toleration`, merged with the node-loss tolerations. Needs database_node_selector. Validated once, in modules/cnpg-cluster."
  type = list(object({
    key      = string
    operator = optional(string, "Equal")
    value    = optional(string, "")
    effect   = optional(string, "")
  }))
  default  = []
  nullable = false
}

variable "restore_tsdb_from" {
  description = "Recover the EVENT store from this serverName instead of initialising an empty one. Same rules as restore_rdb_from, including the mandatory distinct backup_server_name_tsdb."
  type        = string
  default     = ""
}

variable "restore_tsdb_target_time" {
  description = "Point-in-time recovery target for the event store. Empty replays the entire archive. See restore_rdb_target_time."
  type        = string
  default     = ""

  validation {
    condition     = var.restore_tsdb_target_time == "" || var.restore_tsdb_from != ""
    error_message = "restore_tsdb_target_time is set but restore_tsdb_from is empty, so nothing is being restored and the target would be silently ignored. Set restore_tsdb_from, or drop the target."
  }
}

variable "backup_retention_tsdb" {
  description = <<-EOT
    Recovery WINDOW for this instance's EVENT store. The relational store's
    window is the cluster root's backup_retention_rdb (default 30d). Not a backup
    count: barman keeps the base backup predating the window plus every WAL
    segment since, so the store stays restorable to any point inside it. A whole
    number and a unit -- days (d), weeks (w) or months (m), e.g. "7d"; `m` is
    MONTHS, not minutes. Empty disables pruning.

    Seven days, not thirty: event history is bulk and already under its own
    lifecycle (event-management's retentionDays), and this store's archive is
    what fills the backup destination.

    🔴 WAL IS CHEAP ONLY WHILE THE INSTANCE IS QUIET. `archive_timeout` forces a
    segment every 5 minutes, but a segment closed early is zero-filled past the
    switch record and compresses to tens of KiB, so an idle store costs well under a
    GiB per month. Under sustained ingest the archived WAL grows with the write
    rate instead, and costs about as much as the data it records. Measured on GKE
    benchmark clusters (v0.18.x): up to about 1.9 KB of archive per ingested
    event for both databases together -- most of it this store's -- against about
    1 KB per event of this store's own data. Under sustained ingest the WAL term
    dominates:

        destination ≈ (days + 2) × compressed(event store)
                      + days × daily_events × this store's archived WAL per event

    (days + 2): one base backup is uploading while the oldest still predates the
    window, so 7 days keeps nine compressed copies of this store.

    🔴 Shortening the window is the wrong lever for ingest: it still keeps a full
    day of WAL, and it buys space by shrinking how far back telemetry can be
    recovered. Size the destination instead (the cluster root's
    backup_object_store_storage, whose description gives the sizing rule and
    what it does not cover), or send backups to an object store you run.

    Raising this REQUIRES raising that with it -- and on an existing store that
    means growing its volume, because that variable is read only when the store
    is created. No check can enforce it: a database's compressed size is not
    knowable at plan time. Barman prunes only a LIVE Cluster's own archive path,
    so an archive left by a destroyed instance is pruned by nothing -- which is
    why `dcctl destroy` removes the instance's archive from the in-cluster store.
  EOT
  type        = string
  default     = "7d"

  validation {
    condition     = can(regex("^([1-9][0-9]*[dwm])?$", var.backup_retention_tsdb))
    error_message = "backup_retention_tsdb must be a whole number followed by d (days), w (weeks) or m (MONTHS), for example \"7d\" or \"2w\"; or empty to keep every backup. CloudNativePG accepts no other form, and the API server would refuse it part-way through the apply."
  }
}

# --- TimescaleDB (event hypertables, ADR-004) -----------------------------------

variable "timescale_image" {
  description = <<-EOT
    Operand image for the event store (ADR-020 A2.4).

    🔴 This must be a CloudNativePG OPERAND image that also carries TimescaleDB,
    and no community image satisfies both. It is OURS, built by
    deploy/images/timescaledb and published by .github/workflows/operand-image.yml,
    because every community option measured shipped a TimescaleDB below 2.26.4 —
    the release that fixes continuous-aggregate jobs sticking at
    `next_start = -infinity` after a failover, a state in which the database looks
    entirely healthy and has silently stopped aggregating.

    🔴 The tag here is a SECOND COPY. Its source of truth is
    deploy/images/timescaledb/versions.conf, from which the workflow computes
    `<pg_minor>-ts<timescaledb_version>-r<revision>`. Nothing links the two, so
    hack/check-tofu-validations.sh recomputes the tag from versions.conf and
    asserts this default matches it.
  EOT
  type        = string
  default     = "ghcr.io/devicechain-io/postgresql-timescaledb:17.11-ts2.28.3-r1"
}

variable "timescale_statement_stats" {
  description = "A profiling RUN switch, off by default: preload pg_stat_statements on the event store (after timescaledb) and track statements, so a performance run can read the top statements by total time. The operand image already carries the library, so no image change is needed. Restarts Postgres when it changes, so set it before the run and unset it after. See modules/cnpg-cluster var.statement_stats."
  type        = bool
  default     = false
}

variable "timescale_instances" {
  description = <<-EOT
    Number of event-store instances. 0 (default) derives it from var.ha — 3 when
    true, 1 when false. Same 1-or-3-never-2 rule as postgres_instances, and for
    the same reason; see that variable.

    This store runs `preferred` data durability rather than `required`, so a lost
    standby degrades it to asynchronous replication instead of stalling ingest.
    The instance-count rule still applies: two instances buy no fault tolerance
    worth the second node.
  EOT
  type        = number
  default     = 0

  validation {
    condition     = contains([0, 1, 3, 5], var.timescale_instances)
    error_message = "timescale_instances must be 0 (derive from var.ha), 1, 3, or 5. 2 is deliberately rejected: it costs a node without tolerating a standby loss."
  }
}

variable "allow_legacy_tsdb_removal" {
  description = <<-EOT
    Proceed even though this cluster still runs the pre-A2.4 event-database
    StatefulSet (dc-timescaledb-single).

    🔴 An ASSERTION THAT YOU HAVE HANDLED THE DATA, not a migration — the exact
    sibling of allow_legacy_rdb_removal, and see that variable for why Terraform's
    own prevent_destroy does not cover this. The data at risk here is all recorded
    device event history.
  EOT
  type        = bool
  default     = false
}

variable "timescale_database" {
  description = "The event store's one database, created by initdb. dcctl sets it to the instance id: every service connects to the database named after the instance, and none of them creates it."
  type        = string
  default     = "devicechain"
}

variable "timescale_username" {
  description = <<-EOT
    Application role for the event store. Owns the instance databases and is the
    identity every event-management connection uses.

    🔴 This was `postgres` for as long as this store was a plain StatefulSet, and
    A2.4 changes it to `devicechain` to match the relational store. That is not
    tidying. On the stock postgres image POSTGRES_USER *is* the superuser, so the
    platform has been connecting to the event store as a superuser all along;
    under CloudNativePG the application role is a distinct, unprivileged role and
    `postgres` is reserved for the operator.

    Measured on CNPG 1.30.0: a managed role named `postgres` is refused by the
    admission webhook, but `bootstrap.initdb.owner: postgres` is ACCEPTED — so the
    old value fails loudly only by accident of which fields the chart renders. The
    chart now refuses a reserved owner outright.

    Changing this changes the DSN, so it must move together with the event-store
    username in deploy/helm/devicechain/values.yaml, the compiled-in default in
    backend/core/config/instance.go and dcctl's shipped default CR.
  EOT
  type        = string
  default     = "devicechain"
}

variable "timescale_analytics_readers" {
  description = <<-EOT
    Read-only SQL/BI login roles on the event store -- the roles a Metabase,
    Grafana or Power BI connection authenticates as.

    Telemetry already lives in a Postgres-speaking database with continuous
    aggregates, so a BI tool needs no export and no second store. What it needs is
    a role that is safe to hand out, and this is where one is declared.

    🔴 THE ROLE NAME CARRIES THE TENANT, AND IT IS THE ONLY THING THAT DOES. A
    role named `analytics_acme` reads tenant `acme`; the read surface derives that
    from the connected role's own identity, which a client cannot change. Get the
    name wrong and the role reads a different tenant's telemetry, or -- if no
    tenant matches -- nothing at all. There is no second place to correct it.

    Each entry:
      name              must be `analytics_<tenant id>`
      connection_limit   REQUIRED, above 0. These sessions come out of the same
                         max_connections event-management's pool draws on, so an
                         unlimited role can stall ingest without failing loudly.
      password_secret    a kubernetes.io/basic-auth Secret in the INSTANCE's own
                         namespace (the event store's), holding `username` and
                         `password`. YOU create
                         it; CloudNativePG reconciles the role to match. The
                         password is deliberately not a variable here -- putting
                         it in this file would put it in OpenTofu state.
      reads_location     OPTIONAL, defaults to false. Whether this reader can read
                         device POSITIONS -- latitude, longitude, elevation,
                         accuracy, speed, heading.

    🔴 POSITION IS OFF BY DEFAULT, AND THAT IS THE PLATFORM'S OWN BOUNDARY RATHER
    THAN CAUTION APPLIED HERE. Everywhere else, reading where a device IS is a
    separate authority from reading what it MEASURES: knowing a vehicle's or a
    person's location differs in kind from knowing how warm it is, so that authority
    is deliberately absent from the read-only viewer baseline and is only ever held
    by explicit grant. This surface had no notion of it, so declaring any BI reader
    handed it every tracked position.

    A SQL session cannot be asked which authorities it holds -- it authenticates as
    a role and carries nothing else -- so the authority is a GRANT: position lives on
    a second group role, and `reads_location` is what puts this reader in it. The
    tenant filter is unchanged either way; a location reader reads its own tenant's
    positions and nobody else's.

    What an ordinary reader keeps is the base event envelope, which carries no
    coordinates. It can still see THAT a location event occurred, from which device
    and when -- the same line the API draws.

    Nothing further is needed: the role is a member of the reader group, which the
    event store grants the read surface to on every boot.

    🔴 BI ACCESS IS OPERATOR-DECLARED, NOT TIER-GOVERNED, and that divergence is
    deliberate rather than an omission. Every other per-tenant ceiling on this
    platform cascades tenant override -> tier -> platform default and is resolved by
    the enforcing service at request time. This one cannot be: the value is consumed
    once, by the database, when the role is created — and the platform's application
    role holds no CREATEROLE, so it could not apply a resolved value to a role even
    if it read one. The ceiling therefore lives where it binds, and the render-time
    check below is what keeps it honest.
  EOT
  type = list(object({
    name             = string
    connection_limit = number
    password_secret  = optional(string, "")
    reads_location   = optional(bool, false)
  }))
  default = []

  validation {
    condition     = alltrue([for r in var.timescale_analytics_readers : startswith(r.name, "analytics_") && length(r.name) > length("analytics_")])
    error_message = "Every analytics reader must be named analytics_<tenant id>; the read surface derives the tenant from the role name and a role outside that convention reads nothing."
  }

  validation {
    # 🔴 63 IS POSTGRESQL'S IDENTIFIER LIMIT, AND EXCEEDING IT IS SILENT. A longer name is
    # TRUNCATED with a NOTICE, not refused — measured: `analytics_` + 53 x's + `y` (64
    # bytes) becomes the 63-byte name, which is the role for the tenant `x`*53. So a reader
    # declared for one tenant reads a DIFFERENT one, and every check downstream agrees it is
    # correct, because by then the name really is the other tenant's. Tenant tokens are
    # allowed 128 characters, so this is reachable rather than theoretical.
    condition     = alltrue([for r in var.timescale_analytics_readers : length(r.name) <= 63])
    error_message = "An analytics reader's role name must be at most 63 characters, which caps the tenant id at 53: PostgreSQL truncates a longer identifier instead of rejecting it, and the truncated name can be another tenant's reader."
  }

  validation {
    # Neither group role is a reader. Declaring one here would give it LOGIN and a password,
    # and a role that can start a session is one whose own name the tenant derivation has to
    # keep refusing — a boundary better kept out of reach than kept correct.
    #
    # 🔴 BOTH NAMES ARE LISTED, and the second is the one that will be forgotten: it arrived
    # with the position split, it matches the reader prefix exactly as the first does, and
    # `analytics_location_reader` given LOGIN would resolve to a tenant called
    # `location_reader` — a legal tenant token.
    condition     = alltrue([for r in var.timescale_analytics_readers : !contains(["analytics_reader", "analytics_location_reader"], r.name)])
    error_message = "analytics_reader and analytics_location_reader are the read surface's group roles, not readers. Declaring either here would give it LOGIN; name the reader after its tenant instead."
  }

  validation {
    # 🔴 THE EVENT STORE'S CHART REFUSES THE SAME OVER-COMMITMENT, BUT ONLY WHEN IT
    # RENDERS, WHICH IS AT APPLY. An apply that moves the broker and the event store
    # together can have rolled the broker by then, so `dcctl upgrade` would stop part
    # way. Here it is refused at plan, before anything moves. The 97 is what the chart
    # computes for this store: PostgreSQL's default max_connections 100 less its 3
    # superuser slots, neither of which this root overrides (main.tf). The reserve is
    # the one main.tf hands the store, so the two checks count the same number.
    condition     = sum(concat([0], [for r in var.timescale_analytics_readers : r.connection_limit])) + local.event_store_reserved_connections <= 97
    error_message = "The analytics readers' connection_limit values total ${sum(concat([0], [for r in var.timescale_analytics_readers : r.connection_limit]))}, and the platform keeps ${local.event_store_reserved_connections} of the event store's 97 usable connections for event-management (${var.timescale_analytics_reserved_connections} per pod, ${var.event_management_replicas} pod(s)), so together they may take at most ${97 - local.event_store_reserved_connections}. Lower a reader's connection_limit. If you raised timescale_analytics_reserved_connections to run a second event-management pod, set it back to 40: the reserve now grows with event_management_replicas on its own."
  }
}

variable "timescale_analytics_reserved_connections" {
  description = <<-EOT
    Connections the platform itself must still be able to open on the event store
    after every analytics reader has taken its limit.

    Sized from the pools that actually exist rather than from a round number:
    event-management holds a pool against this store, capped at 20
    (backend/core/rdb defaultMaxOpenConnections), and a RollingUpdate has two of its
    pods alive at once. 40 is that, PER event-management POD: main.tf multiplies it
    by event_management_replicas (a two-pod rollout can hold four pools, because the
    next new pod starts while an old one is still terminating), and the product is
    what a check keeps available, at plan (timescale_analytics_readers' validation)
    and when the event store renders. So it is not raised here for a second pod.
    Raise it only for a larger pool per pod; the shortfall otherwise lands on
    whichever connection is opened last -- normally the application's.

    (user-management's tenant purge also opens a connection here, serially and
    normally one at a time; the per-pod doubling is what absorbs it.)

    🔴 IT IS 20, NOT THE `maxConnections: 5` IN THE HELM VALUES, and the two are easy
    to confuse because they sit under the same store. That key is the LEGACY
    instance-level PostgresConfig.MaxConnections; backend/core/rdb/postgres.go states
    it is subsumed by the per-microservice MaxOpen/MaxIdle and no longer drives the
    pool. event-management sets neither, so poolSizing falls back to 20 — which is
    what the pod logs on startup ("max_open_connections":20). Deriving this number
    from the Helm value would under-reserve by a factor of four.
  EOT
  type        = number
  default     = 40
}

variable "event_management_replicas" {
  description = <<-EOT
    How many event-management pods the instance runs: the DeviceChain chart's
    functionalAreas.event-management.replicas. dcctl passes both from one value (2
    under --ha without --compact when the instance runs event-management, otherwise
    1). It is here because each pod holds its own pool against the event store, so
    the reserve above is multiplied by it. A direct tofu user who raises the chart
    value must raise this with it.
  EOT
  type        = number
  default     = 1

  validation {
    condition     = var.event_management_replicas >= 1 && floor(var.event_management_replicas) == var.event_management_replicas
    error_message = "event_management_replicas must be a whole number of at least 1: the count of event-management pods, each of which holds its own pool against the event store."
  }
}

variable "timescale_storage" {
  description = <<-EOT
    PersistentVolume size for the event store, PER INSTANCE. 🔴 This is spec.storage.size
    on the CloudNativePG Cluster, so the cluster-wide total is this times
    timescale_instances — three times this under --ha. It sized a single StatefulSet
    before A2.4.

    Sized from measurement (v0.18.0, GKE, SSD persistent disks): a stored measurement
    event costs about 1.05 KB on the primary, and pg_wal about 1.1 GB more, held at
    max_wal_size only while WAL archiving keeps up. 32Gi holds about 27 million events
    with 10% kept free — about seven hours of one tenant at its full default ceiling of
    1000 readings/s (backend/cli/bootstrap/compact_test.go holds it to six). 8Gi, the
    previous default, filled at about six million. event-management's
    lifecycle.retentionDays bounds the STORED DATA; the volume only decides how long
    filling takes.

    🔴 With the default in-cluster backup destination (the cluster root's
    backup_object_store_storage, sized from THIS default) and one instance
    ingesting, this volume is what fills first under sustained ingest, and its own
    alerts name the cause. The destination can still fill first: with several
    instances on it, an event store that takes more than about a day to fill or is
    bounded by retentionDays, or a smaller destination -- see that variable. Then
    archiving fails and WAL accumulates on THIS volume until it fills and
    PostgreSQL stops. Growing this volume moves that point too: every GiB added
    here wants about five GiB more in the destination.

    Applied when an instance is created, or when a re-run finishes an interrupted
    bootstrap. dcctl upgrade applies this root but passes the event store's live size,
    so an existing instance keeps its volume. Growing one in place is a patch to the Cluster's spec.storage.size and
    needs a StorageClass with allowVolumeExpansion (kind's local-path has none). The
    one path that meets an existing volume is a bootstrap interrupted under an earlier
    release (8Gi) and finished by this one: the apply asks for the larger size, which
    a StorageClass without expansion refuses. Destroy the half-built instance and
    bootstrap it again instead.
  EOT
  type        = string
  default     = "32Gi"
}

variable "timescale_checkpoint_timeout" {
  description = <<-EOT
    Postgres checkpoint_timeout for the event store (default 15min; Postgres's own is
    5min). The first change to each page after a checkpoint logs a whole 8 KB image, so
    fewer checkpoints means less WAL, and on this store those images were about half the
    log. The cost is crash recovery: after an unclean stop Postgres replays from the
    last COMPLETED checkpoint's start, and a checkpoint is spread over 90% of this interval,
    so the replay can span up to about twice this much time of log (bounded as well by
    max_wal_size). At the rates
    measured so far (single-digit MB/s of WAL) that is seconds. At 100k events/s, about
    150 MB/s of WAL, 15 minutes is over 100 GB of log (up to twice that to replay), which takes minutes:
    lower this, or accept that recovery time, before sizing for that rate.
    Reload-only: changing it restarts nothing.
  EOT
  type        = string
  default     = "15min"

  validation {
    condition = can(regex("^[0-9]+(ms|s|min|h|d)?$", var.timescale_checkpoint_timeout)) && (
      tonumber(regex("^[0-9]+", var.timescale_checkpoint_timeout)) * lookup(
        { ms = 0.001, s = 1, min = 60, h = 3600, d = 86400 },
        try(regex("[a-z]+$", var.timescale_checkpoint_timeout), "s"), 0
      ) >= 30
      && tonumber(regex("^[0-9]+", var.timescale_checkpoint_timeout)) * lookup(
        { ms = 0.001, s = 1, min = 60, h = 3600, d = 86400 },
        try(regex("[a-z]+$", var.timescale_checkpoint_timeout), "s"), 0
      ) <= 86400
    )
    error_message = "timescale_checkpoint_timeout is a Postgres time with an optional unit (ms, s, min, h, d), such as 15min, between 30 seconds and 1 day (Postgres refuses to start outside that range). A bare number is in seconds."
  }
}

variable "timescale_max_wal_size_mib" {
  description = <<-EOT
    The event store's max_wal_size in MiB. 0 (the default) derives it as a fifth of
    timescale_storage, never below 1024 (Postgres's own 1GB).

    Set it to size checkpoints for a rate. A checkpoint is requested after roughly a third
    of max_wal_size has been written, so to keep checkpoints on the checkpoint_timeout
    clock choose at least 3 x WAL-per-second x checkpoint_timeout. The measured figure with
    wal_compression=lz4 is about 0.8 to 1.7 KB of WAL per event stored: 20,000 events/s at
    1 KB is 20 MB/s, 18 GB per 15 minutes, so about 54 GB.
    🔴 pg_wal sits on the data volume, so this must stay well inside timescale_storage;
    with archiving behind, the log grows past it.
    Reload-only: changing it restarts nothing.

    🔴 UPGRADING an existing instance applies the derived value to the volume it already has:
    on the default 32Gi the allowance goes from the stock 1 GiB to 6.4 GiB, and pg_wal may
    now grow that far between checkpoints. An event store that is already close to full has
    less room than that to give. To keep the stock allowance, set this to 1024; under dcctl,
    `dcctl upgrade --event-store-max-wal-mib 1024` does it and records the value beside the state.
  EOT
  type        = number
  default     = 0

  validation {
    condition     = var.timescale_max_wal_size_mib == floor(var.timescale_max_wal_size_mib) && (var.timescale_max_wal_size_mib == 0 || var.timescale_max_wal_size_mib >= 64)
    error_message = "timescale_max_wal_size_mib is a whole number of MiB of at least 64 (Postgres refuses to start below twice its 16 MiB segment size, and a few segments of room is the practical floor), or 0 to derive it from timescale_storage."
  }
}

variable "timescale_storage_class" {
  description = "StorageClass for the event store data volume. Empty uses the cluster default (often reclaimPolicy Delete). FOR PRODUCTION DURABILITY set this to a StorageClass whose reclaimPolicy is Retain, so the underlying volume and its data outlive PVC/PV deletion and can still be recovered FROM. 🔴 That is the whole guarantee: a retained PV goes to Released and will not bind a new claim without someone clearing its claimRef, and a new CloudNativePG Cluster bootstraps via initdb rather than adopting an existing PGDATA. It does NOT mean a redeploy comes back up on the old volume — an earlier version of this description said it did. The supported recovery path is bootstrap.recovery from a backup."
  type        = string
  default     = ""
}

# 🔴 THE ARCHIVE CONTRACT, SUPPLIED — this root cannot derive any of it.
#
# The object store is a cluster prerequisite now: it lives in the cluster root,
# beside the shared relational store whose archive it also holds. This root writes
# the event store's archive into it and has no way to see it — the endpoint is a
# Service DNS name the other root composes, and the key names inside the Secret
# depend on which kind of store it turned out to be.
#
# 🔑 THE KEY NAMES ARE VALUES, NOT ASSUMPTIONS, and that is the point of taking
# four variables where a `backup_destination` enum would have taken one. An
# in-cluster MinIO names them MINIO_ROOT_USER/MINIO_ROOT_PASSWORD; an external
# store names them ACCESS_KEY_ID/SECRET_ACCESS_KEY. A copy of that decision here
# could disagree with the store that actually exists, and the symptom would be an
# archiver that authenticates with nothing and fails per WAL segment without
# stalling a single write. dcctl reads all four from the cluster root's outputs.

variable "backup_access_key_id_key" {
  description = "Key within backup_credentials_secret holding the access key ID. Read from the cluster root's output of the same name; never guessed from the destination."
  type        = string
  default     = "MINIO_ROOT_USER"
}

variable "backup_secret_access_key_key" {
  description = "Key within backup_credentials_secret holding the secret access key. Read from the cluster root's output of the same name; never guessed from the destination."
  type        = string
  default     = "MINIO_ROOT_PASSWORD"
}

variable "nats_shard_groups" {
  description = "Opt-in shard group count; zero leaves the broker configuration unchanged."
  type        = number
  default     = 0
}
