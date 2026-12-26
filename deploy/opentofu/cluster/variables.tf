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

variable "namespace" {
  description = "The cluster's shared namespace: the relational database, the object store, the install record and the cluster-owned credentials. Each instance's broker and event store run in the instance's own namespace instead. Services reach the relational database at <name>.<namespace> (e.g. dc-postgresql.dc-system)."
  type        = string
  default     = "dc-system"
}

variable "create_namespace" {
  description = "Whether this root creates the namespace (set false if it is managed elsewhere)."
  type        = bool
  default     = true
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

# --- Relational Postgres (control-plane RDB) ------------------------------------

variable "postgres_statement_stats" {
  description = "A profiling RUN switch, off by default: preload pg_stat_statements on the relational database and track statements, so a performance run can read the top statements by total time. Needs no image change. Restarts Postgres when it changes, so set it before the run and unset it after. See modules/cnpg-cluster var.statement_stats."
  type        = bool
  default     = false
}

variable "postgres_image" {
  description = <<-EOT
    Operand image for the relational Postgres database (ADR-020 A2.3).

    🔴 This must be a CloudNativePG OPERAND image, not a stock `postgres:` one.
    CNPG's instance manager runs initdb and supervises the server itself, and it
    expects the operand's layout (uid 26, PGDATA conventions, the barman client
    tools on PATH). `postgres:16-alpine` — which this defaulted to while the
    store was a plain StatefulSet — does not satisfy that.

    PostgreSQL 17, matching the TimescaleDB operand image A2.6 builds, so both
    stores sit on one major version.

    This store is deliberately the STOCK image and not our TimescaleDB operand:
    `rdb` holds the control plane and has no hypertables, so the extension would
    be 36 MB of attack surface serving nothing.
  EOT
  type        = string
  default     = "ghcr.io/cloudnative-pg/postgresql:17.11-standard-bookworm"
}

variable "allow_legacy_rdb_removal" {
  description = <<-EOT
    Proceed even though this cluster still runs the pre-A2.3 relational-database
    StatefulSet (dc-postgresql).

    🔴 This is an ASSERTION THAT YOU HAVE HANDLED THE DATA, not a migration.
    Nothing verifies it. Setting it true and applying will destroy the old
    StatefulSet and leave whatever was in it on an orphaned PersistentVolumeClaim
    while a new, empty CloudNativePG Cluster takes over the same hostname — and
    the instance will come up perfectly healthy in that state, which is what makes
    the mistake expensive rather than obvious.

    The guard exists because Terraform's own does not fire here: prevent_destroy
    protects a resource that is still in the configuration, and removing a module
    block orphans its resources instead — orphans are destroyed without consulting
    a lifecycle block that no longer exists. Measured, not assumed.

    Leave false unless you have dumped the data or are deliberately discarding it.
  EOT
  type        = bool
  default     = false
}

variable "postgres_instances" {
  description = <<-EOT
    Number of relational-database instances. 0 (default) derives it from var.ha —
    3 when true, 1 when false.

    🔴 1 OR 3, NEVER 2, and the middle is the whole reason this is not a plain
    bool. Synchronous replication needs one standby to confirm every commit, so
    at two instances losing EITHER one stalls every write — strictly worse for
    availability than the single node it replaced, while being better for
    durability. Three means a standby can go without the cluster losing its
    synchronous candidate. The module derives synchronous replication from this
    count, and the chart refuses to render the unsafe combination, so an
    unattainable value fails at plan/render time rather than at 3am.

    1 is a fully supported production topology (decision D4), not a degraded
    one: CloudNativePG owns the store on every install so that backup and
    point-in-time recovery exist independently of HA. At one instance there is
    no standby, commits are a local fsync, and the latency is what the
    StatefulSet gave.
  EOT
  type        = number
  default     = 0

  validation {
    condition     = contains([0, 1, 3, 5], var.postgres_instances)
    error_message = "postgres_instances must be 0 (derive from var.ha), 1, 3, or 5. 2 is deliberately rejected: it makes any standby loss a total write outage."
  }
}

variable "postgres_database" {
  description = "The relational store's bootstrap database. Instances do not use it: each gets its own database, owned by its own login, created by the provisioner role. 🔴 Contains an underscore so it can never equal an instance id (a DNS-1123 label), which names every instance database."
  type        = string
  default     = "dc_owner"
}

variable "postgres_username" {
  description = "The relational store's initdb owner. NOT a superuser, and not what services connect as -- each instance has its own login. 🔴 Contains an underscore so it can never equal an instance id, which names every instance login."
  type        = string
  default     = "dc_owner"
}

variable "postgres_storage" {
  description = "PersistentVolume size for the relational Postgres, PER INSTANCE. 🔴 This is spec.storage.size on the CloudNativePG Cluster, so the cluster-wide total is this times postgres_instances — three times this under --ha. It sized a single StatefulSet before A2.3."
  type        = string
  default     = "8Gi"
}

variable "postgres_max_connections" {
  description = "max_connections on the shared relational store: the connection budget every instance on this cluster is admitted against. Each instance's logins are limited to their services' pools, twice over for a rollout, so 700 admits two default-profile instances (2 x 339 + 20 for the operator, the exporter and dcctl). Changing it restarts the store's instances one at a time."
  type        = number
  default     = 700

  validation {
    condition     = var.postgres_max_connections >= 100 && floor(var.postgres_max_connections) == var.postgres_max_connections
    error_message = "postgres_max_connections must be a whole number of at least 100."
  }
}

variable "postgres_max_wal_size_mib" {
  description = <<-EOT
    The relational store's max_wal_size in MiB. 0 (the default) leaves Postgres's own 1GB.

    Set it to keep checkpoints on the checkpoint_timeout clock instead of on WAL volume: a
    checkpoint is requested after roughly a third of max_wal_size has been written. Measured on
    GKE at 12,000 and 16,000 events a second, the stock 1GB took four to six requested
    checkpoints per measurement window and 4096 took one; about 8192 suits 20,000. The
    sizing page lists the value each size was measured with.

    This is the store's setting and not an instance's, so it is stated here, at install, and not
    by a bootstrap size. CloudNativePG refuses ALTER SYSTEM, so this is the only way to change
    it. Reload-only: changing it restarts nothing.

    🔴 pg_wal sits on the data volume, so this must stay at or under a quarter of
    postgres_storage; the plan refuses a larger value.
  EOT
  type        = number
  default     = 0

  validation {
    condition     = var.postgres_max_wal_size_mib == floor(var.postgres_max_wal_size_mib) && (var.postgres_max_wal_size_mib == 0 || var.postgres_max_wal_size_mib >= 64)
    error_message = "postgres_max_wal_size_mib is a whole number of MiB of at least 64 (Postgres refuses to start below twice its 16 MiB segment size), or 0 to leave Postgres's own 1GB."
  }
}

variable "postgres_storage_class" {
  description = "StorageClass for the relational Postgres data volume. Empty uses the cluster default (often reclaimPolicy Delete). FOR PRODUCTION DURABILITY set this to a StorageClass whose reclaimPolicy is Retain, so the underlying volume and its data outlive PVC/PV deletion and can still be recovered FROM. 🔴 That is the whole guarantee: a retained PV goes to Released and will not bind a new claim without someone clearing its claimRef, and a new CloudNativePG Cluster bootstraps via initdb rather than adopting an existing PGDATA. It does NOT mean a redeploy comes back up on the old volume — an earlier version of this description said it did. The supported recovery path is bootstrap.recovery from a backup."
  type        = string
  default     = ""
}

# --- Ingress + TLS (ADR-002) ----------------------------------------------------

variable "enable_ingress_nginx" {
  description = <<-EOT
    DEPRECATED. Install the ingress-nginx controller, which the Kubernetes project has retired.
    Off by default: a new cluster gets Traefik (enable_traefik) and the Gateway API alone. Set
    true to keep ingress-nginx on a cluster that already runs it, or to install it for an
    instance that has not moved off it (dcctl install does this for a cluster that has it).
    Turning it off over a cluster that has it is refused while an Ingress of its class remains
    (allow_ingress_nginx_removal).
  EOT
  type        = bool
  default     = false
}

variable "ingress_nginx_is_foreign" {
  description = <<-EOT
    The ingress-nginx on this cluster was NOT installed by this root (its state does not track it),
    so a Helm release record of the same name and namespace is not this root's to guard or to take
    over. dcctl sets it from the root's state; a hand-run apply leaves it false, which treats any
    release record of that name as this root's own (the cautious reading for removal).
  EOT
  type        = bool
  default     = false
}

variable "allow_ingress_nginx_removal" {
  description = <<-EOT
    Allow this apply to REMOVE ingress-nginx (enable_ingress_nginx = false over a cluster that
    has the controller) while Ingress objects of its class still exist.

    Removing the controller does not remove those Ingresses: they stay, unserved, and every
    host they carry goes dark -- the console, the API and the OAuth discovery documents --
    with nothing reporting a fault. So the removal is refused while any exists. dcctl lists
    them and sets this itself once none is left; set it by hand only after moving every one
    of them to another controller.
  EOT
  type        = bool
  default     = false
}

variable "ingress_nginx_namespace" {
  description = "Namespace for the ingress-nginx controller."
  type        = string
  default     = "ingress-nginx"
}

variable "ingress_nginx_chart_version" {
  description = <<-EOT
    ingress-nginx chart version. Pinned by default — 4.15.1 ships controller 1.15.1,
    which is what the module's snippet/risk-level values were verified against.
    Upstream keeps tightening that surface, and when it moves again the symptom is
    not a version diff: the instance chart's Ingress is REJECTED BY THE ADMISSION
    WEBHOOK partway through bootstrap.
  EOT
  type        = string
  default     = "4.15.1"

  # Fail closed. An empty string used to mean "install latest", which made the chart
  # version resolve at APPLY time — the chart repository became a dependency of
  # planning, and a repo hiccup surfaced as the helm provider's "inconsistent final
  # plan ... .version: was known, but now unknown", naming neither the chart nor the
  # network. The regex also refuses a helm version RANGE ("4.15.1 - 5.0.0"), which is
  # a constraint resolved at apply time wearing a pin's clothes.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.ingress_nginx_chart_version))
    error_message = "ingress_nginx_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
  }
}

variable "ingress_use_host_port" {
  description = <<-EOT
    Local-kind only: bind the ingress controller to the node's host 80/443 and use
    a NodePort Service instead of a LoadBalancer (which stays <pending> on kind and
    times out the apply). Leave false on real clouds. deploy/local/up.sh sets true.
  EOT
  type        = bool
  default     = false
}

variable "ingress_nginx_replicas" {
  description = <<-EOT
    ingress-nginx controller replicas. 0 (default) derives it from var.ha: 2 when HA is on,
    otherwise 1; ingress_use_host_port forces 1 (two pods cannot share a node's host ports).
    The Service keeps the client address (externalTrafficPolicy: Local), so a cloud load
    balancer sends traffic only to nodes that run a controller pod: with one replica a rolling
    update or a node loss leaves no target until the pod is back. Replicas are spread over
    nodes by a preferred anti-affinity.
  EOT
  type        = number
  default     = 0

  validation {
    condition     = var.ingress_nginx_replicas >= 0 && var.ingress_nginx_replicas == floor(var.ingress_nginx_replicas)
    error_message = "ingress_nginx_replicas must be 0 (derive from var.ha) or a whole number of at least 1."
  }
}

variable "ingress_nginx_aws_nlb" {
  description = "EKS: annotate the ingress-nginx LoadBalancer Service for an AWS Network Load Balancer, which passes the client address through (a Classic balancer proxies TCP and hides it). Off by default because it REPLACES an existing Classic balancer and changes its hostname."
  type        = bool
  default     = false
}

variable "ingress_class" {
  description = "IngressClass name the controller registers; set the same on the Helm chart's ingress.className."
  type        = string
  default     = "nginx"
}

variable "enable_cert_manager" {
  description = "Install cert-manager (+ CRDs). Set false if the cluster already has it."
  type        = bool
  default     = true
}

variable "cert_manager_namespace" {
  description = "Namespace for cert-manager."
  type        = string
  default     = "cert-manager"
}

variable "cert_manager_chart_version" {
  description = <<-EOT
    cert-manager chart version. Pinned by default — v1.21.1 is the version the CRD
    install path was verified against, and that path is the whole reason this module
    runs: with no cert-manager CRDs the instance chart's Issuer/Certificate cannot
    apply, and enable_database_backups fails outright.
  EOT
  type        = string
  default     = "v1.21.1"

  # Fail closed. An empty string used to mean "install latest", which made the chart
  # version resolve at APPLY time — the chart repository became a dependency of
  # planning, and a repo hiccup surfaced as the helm provider's "inconsistent final
  # plan ... .version: was known, but now unknown", naming neither the chart nor the
  # network. The regex also refuses a helm version RANGE ("4.15.1 - 5.0.0"), which is
  # a constraint resolved at apply time wearing a pin's clothes.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.cert_manager_chart_version))
    error_message = "cert_manager_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
  }
}

# --- Gateway API + Traefik (G15) ------------------------------------------------
#
# Traefik is the Gateway API controller that replaces ingress-nginx. It is installed
# NEXT TO ingress-nginx wherever the cluster already has it (the instance chart renders
# its Gateway and, during the cutover, the legacy Ingress set beside it), and INSTEAD of
# it on a cluster that does not. dcctl decides which and says so with these variables;
# a raw apply gets the defaults below.

variable "enable_gateway_api_crds" {
  description = <<-EOT
    Install the Gateway API standard-channel CRDs (v1.6.3) -- or, when the cluster already
    has a set, check it and leave it alone -- and turn on cert-manager's Gateway API shim.

    On by default: the instance chart renders a Gateway and HTTPRoutes. Turning it off with
    Traefik on is refused by Traefik's own need for the CRDs, not by this variable, so turn
    both off together.

    The module never overwrites a set it did not install. A set it cannot use (a platform's,
    such as GKE's, that lacks a CRD Traefik needs or is below the provisional v1.5.1 floor)
    is NOT an error: Traefik and the cert-manager shim are skipped and the reason is in the
    gateway_api_notice output and a plan warning.
  EOT
  type        = bool
  default     = true
}

variable "enable_traefik" {
  description = "Install the Traefik Gateway API controller. On by default. Next to ingress-nginx it is a second load balancer (on a cloud) or reachable on its NodePort (on kind, where only one controller can hold the node's host ports). Skipped, with a warning, when the cluster's Gateway API CRDs are not usable."
  type        = bool
  default     = true
}

variable "traefik_namespace" {
  description = "Namespace for the Traefik controller."
  type        = string
  default     = "traefik"
}

variable "traefik_chart_version" {
  description = <<-EOT
    Traefik chart version. Pinned by default -- 42.0.0 ships Traefik v3.7.14, which is
    what the module's entrypoint, timeout and Service values were verified against. The
    chart silently ignores a key it does not know, so a bump is verified by rendering it
    and reading the container args and Service back, not by the install succeeding.
  EOT
  type        = string
  default     = "42.0.0"

  # Fail closed. See ingress_nginx_chart_version for why an empty value or a range is not
  # a pin.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.traefik_chart_version))
    error_message = "traefik_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
  }
}

variable "traefik_use_host_port" {
  description = <<-EOT
    Bind Traefik to the node's host 80/443 behind a NodePort Service (the local-kind
    recipe). Only ONE controller per node can hold those ports, so this cannot be on
    together with ingress_use_host_port while ingress-nginx is installed: the second pod
    would stay Pending and the apply would time out. The root refuses that combination.
    Leave false while both controllers run side by side; the swap is a later step.
  EOT
  type        = bool
  default     = false
}

variable "traefik_service_type" {
  description = "Service type for Traefik: LoadBalancer on a cloud, NodePort on kind (a LoadBalancer stays <pending> there and hangs helm --wait). Forced to NodePort by traefik_use_host_port. A raw `tofu apply` on kind (no dcctl) must set traefik_service_type=NodePort itself: dcctl does, and the default LoadBalancer stays <pending> there."
  type        = string
  default     = "LoadBalancer"

  validation {
    condition     = contains(["LoadBalancer", "NodePort", "ClusterIP"], var.traefik_service_type)
    error_message = "traefik_service_type must be LoadBalancer, NodePort or ClusterIP."
  }
}

variable "traefik_replicas" {
  description = <<-EOT
    Traefik replicas. 0 (default) derives it from var.ha: 2 when HA is on, otherwise 1;
    traefik_use_host_port forces 1 (two pods cannot share a node's host ports). The Service
    keeps the client address (externalTrafficPolicy: Local), so a cloud load balancer sends
    traffic only to nodes that run a controller pod: with one replica a rolling update or a
    node loss leaves no target until the pod is back. Replicas are spread over nodes by a
    preferred anti-affinity and covered by a PodDisruptionBudget.
  EOT
  type        = number
  default     = 0

  validation {
    condition     = var.traefik_replicas >= 0 && var.traefik_replicas == floor(var.traefik_replicas)
    error_message = "traefik_replicas must be 0 (derive from var.ha) or a whole number of at least 1."
  }
}

variable "traefik_aws_nlb" {
  description = "EKS: annotate the Traefik LoadBalancer Service for an AWS Network Load Balancer, which passes the client address through (a Classic balancer proxies TCP and hides it). Off by default. Switching an existing Service REPLACES its load balancer, and with it the hostname clients resolve: repoint DNS afterwards. PROXY protocol is not configured."
  type        = bool
  default     = false
}

variable "traefik_mqtt_entrypoint" {
  description = "Open an 8883 entrypoint on Traefik and expose it on its Service, so an instance can serve MQTT over TLS through the Gateway (TLSRoute, Passthrough, routed by SNI; the broker terminates TLS). Off by default: it publishes a new port on the controller's load balancer. dcctl install --mqtt-gateway sets it."
  type        = bool
  default     = false
}

variable "traefik_trusted_proxy_cidrs" {
  description = "Ranges of an L7 load balancer or proxy IN FRONT of Traefik, whose X-Forwarded-* it should trust. Empty (default) is the edge posture. When set, core's infrastructure.http.trustedProxies must list the pod CIDR AND these same ranges."
  type        = list(string)
  default     = []

  validation {
    condition     = alltrue([for c in var.traefik_trusted_proxy_cidrs : can(cidrhost(c, 0))])
    error_message = "traefik_trusted_proxy_cidrs must be CIDR ranges such as 10.0.0.0/8."
  }
}

variable "traefik_max_artifact_bytes" {
  description = "The largest OTA artifact any instance on this cluster accepts (updates.maxArtifactBytes; default 512 MiB). Traefik's read timeout is derived from it so an upload of that size can finish, so raise this BEFORE raising an instance's limit."
  type        = number
  default     = 536870912

  validation {
    condition     = var.traefik_max_artifact_bytes > 0 && var.traefik_max_artifact_bytes == floor(var.traefik_max_artifact_bytes)
    error_message = "traefik_max_artifact_bytes must be a positive whole number of bytes."
  }
}

variable "traefik_gateway_allow_list" {
  description = "Optional: accept only these Gateways ({name, namespace}). Empty accepts any Gateway of the traefik class, and hostname ownership across Gateways is then enforced by RBAC alone. When set it must name EVERY instance Gateway."
  type = list(object({
    name      = string
    namespace = string
  }))
  default = []
}

variable "traefik_access_log_enabled" {
  description = "Turn Traefik's access log on. Off by default. Whichever way it is set, query strings are dropped from it, so the OTA download capability carried in ?cap= never reaches a log."
  type        = bool
  default     = false
}

variable "gateway_api_accept_unversioned_crds" {
  description = "Accept a Gateway API CRD set that is not ours and carries no bundle-version annotation, so its version cannot be read. Off: 'cannot tell' is not 'new enough'. Turn it on only after checking by other means that the set is v1.5.1 or newer."
  type        = bool
  default     = false
}

variable "traefik_image_registry" {
  description = "Registry Traefik's image is pulled from; set with traefik_image_repository to use a mirror."
  type        = string
  default     = "docker.io"
}

variable "traefik_image_repository" {
  description = "Repository (without registry) Traefik's image is pulled from."
  type        = string
  default     = "traefik"
}

# --- CloudNativePG (database HA + backup, ADR-020 A2 / ADR-028) -----------------

variable "enable_cnpg" {
  description = "Install the CloudNativePG operator (+ CRDs). Default-on for every install, HA or not: backup is not an HA feature, and one storage shape means HA becomes an instance count rather than a migration (decision D4). Set false if the cluster already runs CNPG."
  type        = bool
  default     = true
}

variable "cnpg_namespace" {
  description = "Namespace for the CloudNativePG operator and the backup plugin."
  type        = string
  default     = "cnpg-system"
}

variable "cnpg_chart_version" {
  description = "cloudnative-pg chart version. Pinned by default — 0.29.0 ships operator 1.30.0, the version the A2 spike validated the DNS contract, failover timing and synchronous semantics against."
  type        = string
  default     = "0.29.0"

  # Fail closed. An empty string used to mean "install latest", which made the chart
  # version resolve at APPLY time — the chart repository became a dependency of
  # planning, and a repo hiccup surfaced as the helm provider's "inconsistent final
  # plan ... .version: was known, but now unknown", naming neither the chart nor the
  # network. The regex also refuses a helm version RANGE ("4.15.1 - 5.0.0"), which is
  # a constraint resolved at apply time wearing a pin's clothes.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.cnpg_chart_version))
    error_message = "cnpg_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
  }
}

variable "cnpg_plugin_chart_version" {
  description = "plugin-barman-cloud chart version. Pinned by default — 0.7.0 ships plugin v0.13.0. The plugin is 0.x and stands between the platform and its backups, so an unpinned minor is entitled to break the thing we least want broken."
  type        = string
  default     = "0.7.0"

  # Fail closed. An empty string used to mean "install latest", which made the chart
  # version resolve at APPLY time — the chart repository became a dependency of
  # planning, and a repo hiccup surfaced as the helm provider's "inconsistent final
  # plan ... .version: was known, but now unknown", naming neither the chart nor the
  # network. The regex also refuses a helm version RANGE ("4.15.1 - 5.0.0"), which is
  # a constraint resolved at apply time wearing a pin's clothes.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.cnpg_plugin_chart_version))
    error_message = "cnpg_plugin_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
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

variable "backup_destination" {
  description = <<-EOT
    Where database backups go when enable_database_backups is on.

      in-cluster  Provision a single-replica MinIO in this cluster and archive to
                  it. The default, so that a plain bootstrap produces an instance
                  whose WAL is genuinely archived rather than one carrying a
                  backup plugin with nowhere to put anything.

      external    Archive to an S3-compatible endpoint you supply via
                  backup_endpoint_url + backup_access_key/backup_secret_key. The
                  recommended production configuration.

    🔴 `in-cluster` IS NOT OFF-SITE BACKUP. It shares the cluster's failure
    domain and, on a single-node install, the node's disk — lose the cluster and
    the backups go with it. What it does buy is the recovery that is actually
    needed most often: point-in-time recovery from an operator error, a bad
    migration or a bad delete, where the cluster is fine and the data is wrong.
    It also makes the restore drill exercise the same code path production uses.

    There is deliberately no third value meaning "backups on, destination none".
    That state is the one this slice exists to remove: a plugin installed, a flag
    reading true, and nothing archived anywhere. Set enable_database_backups to
    false instead, which is honest and is reported as such.
  EOT
  type        = string
  default     = "in-cluster"

  validation {
    condition     = contains(["in-cluster", "external"], var.backup_destination)
    error_message = "backup_destination must be \"in-cluster\" or \"external\"."
  }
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

variable "backup_bucket_rdb" {
  description = "Bucket for the relational store's backups. One bucket per store, never a shared bucket with two prefixes: two stores are two independent restore domains, and the core-data half is what the root-key escrow gates."
  type        = string
  default     = "devicechain-rdb"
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

variable "backup_server_name_rdb" {
  description = <<-EOT
    Path within the relational store's bucket. Empty means the Cluster's own name
    (`dc-rdb`), which is right for every ordinary install.

    🔴 A RESTORED CLUSTER MUST SET THIS, and it is exposed at the root precisely
    so that a restore does not require editing module source during an incident.
    CloudNativePG refuses to let a recovered cluster archive back over the path it
    recovered from, and the refusal is not a clean error: the cluster stays in
    `Setting up primary` indefinitely, logging `WAL archive check failed for
    server ...: Expected empty archive`. It does not fail the apply — it hangs
    half-built, which is a far worse thing to meet at 3am than a rejection.

    Set it to something new (e.g. "dc-rdb-restored-2026-07-28") on the cluster you
    recover INTO, so it starts a fresh timeline alongside the archive it read
    rather than writing into it.
  EOT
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

# ---------------------------------------------------------------------------
# restore (ADR-028, ADR-020 A2.5)
#
# 🔴 THESE ARE REBUILD-TIME LEVERS, NOT REPAIR LEVERS. `spec.bootstrap` is read
# when CloudNativePG CREATES a Cluster, so pointing one of these at a store that
# already exists is expected to do nothing whatsoever — no error, no restore, a
# green apply. The procedure is: lose (or deliberately destroy) the instance,
# then rebuild it with these set. hack/dr-rig.sh rehearses exactly that.
#
# One pair per store rather than a single switch, because the two stores keep
# independent WAL timelines and are genuinely restored separately: an event
# store rewound to yesterday does not mean the control plane should be, and
# rewinding it anyway discards every tenant, device and rule created since.
# ---------------------------------------------------------------------------

variable "restore_rdb_from" {
  description = <<-EOT
    Recover the RELATIONAL store from this serverName (the folder inside
    backup_bucket_rdb) instead of initialising an empty one. Empty is a normal
    install.

    🔴 Setting this REQUIRES backup_server_name_rdb, set to something else.
    CloudNativePG refuses to archive into a non-empty archive, so a restored
    cluster pointed back at the path it recovered from comes up and then hangs
    in `Setting up primary` with its WAL going nowhere. The root guard below
    refuses the combination at PLAN time rather than letting an operator find it
    mid-incident.
  EOT
  type        = string
  default     = ""
}

variable "restore_rdb_target_time" {
  description = <<-EOT
    Point-in-time recovery target for the relational store: an RFC3339 or
    PostgreSQL timestamp. Empty replays the entire archive, which is what a
    hardware-loss restore wants.

    Set this for the OTHER kind of disaster — the one where the data was
    destroyed correctly, by a bad migration or a mistaken delete, and the goal
    is the state just before it. Recovery stops at the target, so pick a moment
    strictly before the damage.
  EOT
  type        = string
  default     = ""

  validation {
    condition     = var.restore_rdb_target_time == "" || var.restore_rdb_from != ""
    error_message = "restore_rdb_target_time is set but restore_rdb_from is empty, so nothing is being restored and the target would be silently ignored. Set restore_rdb_from, or drop the target."
  }
}

variable "backup_retention_rdb" {
  description = <<-EOT
    Recovery WINDOW for the RELATIONAL store: tenants, users, devices, rules,
    secrets and every device's last-known state, for every instance on this
    cluster. Each instance's EVENT store has its own window, the instance root's
    backup_retention_tsdb (default 7d). Not a backup count: barman keeps the base
    backup that predates the window plus every WAL segment since, so the store
    stays restorable to any point inside it. A whole number and a unit -- days
    (d), weeks (w) or months (m), e.g. "30d" -- which is the only form
    CloudNativePG accepts; `m` is MONTHS, not minutes. Empty disables pruning.

    Why 30 days here and 7 for the event store: this store is the one an
    instance cannot be rebuilt without, and the damage it is recovered from -- a
    bad migration, a mistaken delete -- is often found days later. Event history
    is bulk, has its own lifecycle (event-management's retentionDays), and its
    archive is what fills the backup destination.

    🔴 30 DAYS WAS ONCE THE DEFAULT FOR BOTH STORES, AND IT WAS RETIRED. A window
    of that length for both databases filled a 20 GiB destination monotonically --
    pruning removes nothing until backups start ageing out -- and what followed
    was the documented cascade: the destination fills, archiving fails, WAL
    accumulates on the DATABASES' volumes, and PostgreSQL stops. It is back for
    this store alone because this store is small (megabytes; it grows with a
    fleet's configuration, not with time) and its share of the archive under
    ingest is small, and because the default destination is now sized from the
    event store. A destination still at 20 GiB -- an existing one, which keeps
    its size through `dcctl install`, or `--compact`'s -- has far less room for
    it: see backup_object_store_storage.

    What the window keeps in the destination, at the peak:

        (days + 2) × compressed(relational store) + days × its archived WAL per day

    (days + 2): one base backup is uploading while the oldest still predates the
    window. So 30 days keeps 32 compressed copies of this store.

    🔴 ITS WAL IS NOT QUIET UNDER INGEST. device-state writes last-known state
    here as events arrive, so this store's archive grows with the ingest rate of
    EVERY instance on the cluster. In the one sample taken (GKE, v0.18.x, a small
    fleet reporting fast, about 4,000 events/s) this store held about 14% of the
    backup store's contents, the event store the rest. That share is not measured
    at lower rates or for larger, slower fleets, where device-state batches less
    and it is likely higher. See backup_object_store_storage for what the longer
    window does to the rate the default destination absorbs.

    Raising this REQUIRES raising backup_object_store_storage with it -- and on
    an existing store that means growing its volume, because that variable is
    read only when the store is created. No check can enforce it: a database's
    compressed size is not knowable at plan time.
  EOT
  type        = string
  default     = "30d"

  validation {
    condition     = can(regex("^([1-9][0-9]*[dwm])?$", var.backup_retention_rdb))
    error_message = "backup_retention_rdb must be a whole number followed by d (days), w (weeks) or m (MONTHS), for example \"30d\", \"4w\" or \"1m\"; or empty to keep every backup. CloudNativePG accepts no other form, and the API server would refuse it part-way through the apply."
  }
}

variable "backup_object_store_storage" {
  description = <<-EOT
    Data volume for the in-cluster object store.

    🔴 SIZED FROM THE EVENT STORE, so that under sustained ingest the EVENT STORE
    fills first. Every base backup that lands here is a FULL copy of its
    database (volume-snapshot base backups, below, are taken at the storage
    driver instead, with a weekly full copy still landing here), and under ingest the archived WAL costs more per event than the data it
    records (see the instance root's backup_retention_tsdb). The default holds,
    with 35% of it still free, what has landed here by the time one default
    event store (the instance root's timescale_storage, 32Gi) is FULL: up to
    about 1.9 KB of archived WAL per event for both databases (measured on GKE,
    v0.18.x, with the archive gzip-compressed -- zstd's, shipped since, is no
    larger -- against about 1 KB per event of stored data), plus one full base
    backup of each database, bounded by its volume. That is about 98 GiB; 35% free is BackupDestinationFillingFast's gate,
    so neither backup-store alert fires before the event store's own alerts do.
    backend/cli/bootstrap/backupsizing_test.go holds this default to that rule.

    What it does NOT cover:
      - an event store that takes more than about a day to fill. Every 03:00 base
        backup in each store's window is then kept, not one: (days + 2) compressed
        copies of each database -- at the default windows, 32 of the relational
        store (backup_retention_rdb, 30d) and 9 of the event store (the instance
        root's backup_retention_tsdb, 7d). The default fits that only while
        32 × compressed(relational) + 9 × compressed(event store) stays under 160
        GiB, less the WAL: an event store compressing to about 17 GiB leaves no
        room for the relational store's copies, and every GiB the relational
        store compresses to costs 32 here. (It is normally megabytes; a relational
        volume near its 8Gi default would not fit at all.)
      - an event store that never fills, because event-management's retentionDays
        bounds it. The store then holds each database's window of WAL at whatever
        rate the instances ingest: 7 days of the event store's and 30 days of the
        relational store's. At the measured cost, and at the relational share
        measured once (about 14% of the backup store's contents, a small fleet
        reporting fast at 4,000 events/s), about 100 events/s sustained fills this
        default before any base backup is counted. That share is not measured at
        lower rates or for larger, slower fleets, where it is likely higher; if
        the relational store's log were all of the archive, the figure would be
        about 35 events/s. A 20 GiB store -- one created before this default, or
        --compact's -- fills at about an eighth of those rates.
        backend/cli/bootstrap/backupsizing_test.go derives both figures from
        these defaults.
      - volume-snapshot base backups (backup_snapshot_class). The object-store
        base backup is then weekly, so each database keeps log back to the
        newest weekly one before its window: up to 7 days more of each. With the
        event store bounded as above, and at the measured relational share, the
        default then fills at about 60 events/s sustained with snapshots, and at
        about 29 if the relational store's log were all of it. The same test
        derives both.
        Snapshots do not change this default either: the rule above counts one
        full base backup of each database and the WAL of every event a full
        event store holds, whatever the base-backup schedule, and the
        object-store base backup still lands here at creation and weekly, so the
        rule gives the same size in both modes.
      - several instances ingesting into this one store: it is the CLUSTER's. Add
        about this much again per instance that ingests continuously, or use an
        external destination.
      - an event store grown past its default: every GiB added there wants about
        five here.
    In those cases the percentage alerts (BackupDestinationAlmostFull at 85%,
    BackupDestinationFillingFast) are the warning, and PostgresWALArchivingFailing
    and PostgresWALArchiveBacklog the backstop. A base backup lands as one step,
    so a store already past 85% can fill at the next 03:00.

    Raising either store's window (backup_retention_rdb here,
    backup_retention_tsdb in the instance root) still REQUIRES raising this with
    it: the arithmetic is multiplicative in the window and no check can enforce
    it, because the compressed size of a database is not knowable at plan time.

    🔴 When it fills, archiving fails — and failed archiving does not stall
    commits, it accumulates WAL on the DATABASES' own volumes until those fill and
    PostgreSQL stops. A too-small destination takes the instance down by a route
    that points nowhere near a bucket. BackupDestinationAlmostFull fires at 85%,
    and BackupDestinationFillingFast on a rate that fills it within the hour, to
    give warning — which is the only reason the failure is survivable.

    🔴 READ ONLY WHEN THE VOLUME IS CREATED. The claim ignores later changes to
    its size (a lifecycle rule in modules/object-store), so an existing store
    keeps the size it has through every re-run of `dcctl install` -- the first
    step of every upgrade -- and through a direct `tofu apply` alike. Without
    that, a new default re-plans the live claim: a StorageClass without
    allowVolumeExpansion (kind's local-path) refuses the growth, and every
    provisioner refuses a shrink, which is what a store grown by hand, or
    `install --compact` over a full-size store, would be asked for. Changing this
    variable on an existing store does nothing; grow it with `kubectl -n
    <namespace> patch pvc dc-object-store-data` on a StorageClass that allows
    expansion.
  EOT
  type        = string
  default     = "160Gi"
}

variable "backup_object_store_storage_class" {
  description = "StorageClass for NEW in-cluster object store volumes. Empty uses the dedicated pd-standard class when backup_object_store_gke_standard_disk is set, and the cluster default otherwise. Explicit values override this selection. Existing PVCs keep their class through upgrades; changing this setting never migrates a volume."
  type        = string
  default     = ""
}

variable "backup_object_store_gke_standard_disk" {
  description = <<-EOT
    GKE only: create a dedicated pd-standard StorageClass for the in-cluster object store
    and give it to a NEW volume when backup_object_store_storage_class is empty, so bulk
    backups draw on the HDD quota instead of the SSD quota that standard-rwo (pd-balanced)
    and premium-rwo share. dcctl install sets it when the cluster's StorageClasses name
    the GKE persistent-disk provisioner. A variable rather than detection here because the
    decision has to be known when a fresh cluster is planned. An existing volume keeps its class.
  EOT
  type        = bool
  default     = false
}

variable "allow_backup_destination_removal" {
  description = <<-EOT
    Proceed even though this apply destroys an in-cluster backup destination that
    currently holds backups.

    🔴 An ASSERTION THAT YOU HAVE HANDLED THE BACKUPS, not a migration — the same
    shape as allow_legacy_rdb_removal, and for the same reason Terraform's own
    prevent_destroy does not cover it: the object store is conditional on
    `enable_database_backups && backup_destination == "in-cluster"`, and dropping a
    module's count to zero ORPHANS its resources, which are then destroyed without
    consulting any lifecycle rule.

    What is at risk is the entire recovery window for BOTH databases — every base
    backup and every archived WAL segment, for the control plane and the event
    history alike. Nothing here can tell a copied archive from an abandoned one,
    so setting this is a claim only you can make.
  EOT
  type        = bool
  default     = false
}

# --- Observability (kube-prometheus-stack — Prometheus/Grafana/Alertmanager) -----

variable "enable_monitoring" {
  description = "Install the kube-prometheus-stack observability stack (Prometheus Operator + Prometheus + Grafana + Alertmanager). Default-on like Postgres/Timescale; set false if the cluster already has the Prometheus Operator, or to skip metrics collection entirely."
  type        = bool
  default     = true
}

variable "monitoring_namespace" {
  description = "Namespace for the monitoring stack."
  type        = string
  default     = "monitoring"
}

variable "monitoring_chart_version" {
  description = "kube-prometheus-stack chart version. Pinned by default — Helm installs this chart's Operator CRDs once and never upgrades them, so an unpinned 'latest' drifting across bootstraps skews the operator against install-day CRDs. The monitoring module runs the chart's CRD upgrade job, so a bump also updates the CRDs on an existing cluster. Bump deliberately."
  type        = string
  default     = "92.13.1"

  # Fail closed. An empty string used to mean "install latest", which made the chart
  # version resolve at APPLY time — the chart repository became a dependency of
  # planning, and a repo hiccup surfaced as the helm provider's "inconsistent final
  # plan ... .version: was known, but now unknown", naming neither the chart nor the
  # network. The regex also refuses a helm version RANGE ("4.15.1 - 5.0.0"), which is
  # a constraint resolved at apply time wearing a pin's clothes.
  validation {
    condition     = can(regex("^v?[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$", var.monitoring_chart_version))
    error_message = "monitoring_chart_version must be an exact chart version (e.g. \"1.2.3\" or \"v1.2.3\"); an empty value or a version range is resolved at apply time, which is not a pin."
  }
}

variable "monitoring_slim" {
  description = "Reduce the footprint for a local/kind cluster: Prometheus keeps its TSDB on emptyDir (no PVC) and requests fewer resources. The bring-up sets this true on a local context."
  type        = bool
  default     = false
}

variable "monitoring_unscraped_control_plane" {
  description = "Control-plane components the monitoring stack does not scrape (kube-prometheus-stack keys: kubeControllerManager, kubeScheduler, kubeEtcd, kubeProxy). dcctl install lists those whose chart selector finds no pod in kube-system, as on a managed control plane, and its value wins over this file; empty scrapes all four. Ignored when monitoring_slim is true, which switches all four off."
  type        = list(string)
  default     = []
  nullable    = false
}

variable "monitoring_prometheus_retention" {
  description = "How long Prometheus retains samples (e.g. 15d). Lower it for a slim/local cluster on emptyDir."
  type        = string
  default     = "15d"
}

variable "monitoring_prometheus_storage" {
  description = "PVC size for the Prometheus TSDB when NOT slim. Ignored in slim mode (emptyDir)."
  type        = string
  default     = "20Gi"
}

variable "monitoring_storage_class" {
  description = "StorageClass for the Prometheus PVC; empty uses the cluster default. Ignored in slim mode."
  type        = string
  default     = ""
}

# --- Grafana SSO (ADR-047) — operator-set; dcctl does not wire this ---------------

variable "monitoring_grafana_oauth_enabled" {
  description = "Turn on Grafana OAuth SSO against user-management (ADR-047), operator/superuser-tier only. Operator-set (tfvars): dcctl does not provision the client or set this, so the client secret and the URLs below are yours to mint and compute (see README.md, Grafana auth)."
  type        = bool
  default     = false
}

variable "monitoring_grafana_oauth_client_id" {
  description = "OAuth client_id Grafana authenticates as (the confidential client seeded in user-management)."
  type        = string
  default     = "grafana"
}

variable "monitoring_grafana_oauth_client_secret" {
  description = "Cleartext Grafana OAuth client secret (user-management stores its bcrypt hash). Operator-provisioned; dcctl does not mint it. Sensitive."
  type        = string
  default     = ""
  sensitive   = true
}

variable "monitoring_grafana_oauth_auth_url" {
  description = "Browser-facing authorize endpoint (public host via the /api/user-management ingress), e.g. https://<host>/api/user-management/oauth/authorize."
  type        = string
  default     = ""
}

variable "monitoring_grafana_oauth_token_url" {
  description = "Server-side token endpoint Grafana's pod calls — an IN-CLUSTER service URL (the pod cannot reach the public host), e.g. http://user-management.dci-<instance-id>:8080/oauth/token."
  type        = string
  default     = ""
}

variable "monitoring_grafana_oauth_api_url" {
  description = "Server-side userinfo endpoint Grafana's pod calls — an in-cluster service URL, e.g. http://user-management.dci-<instance-id>:8080/oauth/userinfo."
  type        = string
  default     = ""
}

variable "monitoring_grafana_root_url" {
  description = "External root URL Grafana is served at, e.g. https://<host>/grafana (drives root_url + serve_from_sub_path + the OAuth redirect base)."
  type        = string
  default     = ""
}

variable "monitoring_grafana_ingress_host" {
  description = "Host the /grafana ingress answers on (same host as the app ingress). Empty leaves Grafana ClusterIP + port-forward only."
  type        = string
  default     = ""
}
