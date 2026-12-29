# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash

# Source in a rig with k (kubectl bound to its owned kind cluster), say, fail
# and a fresh, private rig_tmp directory outside the evidence directory.
# shellcheck source=hack/lib/sso-stub-idp.sh
source "$(dirname "${BASH_SOURCE[0]}")/sso-stub-idp.sh"

provider_console_host=fleet.provider.test
provider_issuer_host=login.provider.test
provider_db_namespace=dc-system
provider_identity_db=rig-provider-identity
provider_fleet_db=rig-provider-fleet
provider_control_db=rig-provider-contaminated

provider_kind_config() {
  local host_port="$1" address="${2:-127.0.0.1}"
  if ! [[ "$host_port" =~ ^[1-9][0-9]{0,4}$ ]] || ((host_port > 65535)); then
    fail "invalid provider rig host port"
    return 1
  fi
  cat <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    labels:
      ingress-ready: "true"
    extraPortMappings:
      - containerPort: 443
        hostPort: $host_port
        listenAddress: $address
        protocol: TCP
EOF
}

# The dcctl-installed Traefik owns these listeners. Routes are publication
# writes and are deliberately absent from the fixture.
provider_gateway_manifest() {
  local release_ns="$1"
  [[ "$release_ns" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] ||
    { fail "invalid provider rig namespace"; return 1; }
  cat <<EOF
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: fleet-login-gateway
  namespace: $release_ns
spec:
  gatewayClassName: traefik
  listeners:
    - name: fleet-console
      hostname: $provider_console_host
      port: 443
      protocol: TLS
      tls: {mode: Passthrough}
      allowedRoutes:
        namespaces: {from: Same}
        kinds: [{kind: TLSRoute}]
    - name: fleet-issuer
      hostname: $provider_issuer_host
      port: 443
      protocol: HTTPS
      tls:
        mode: Terminate
        certificateRefs: [{kind: Secret, name: fleet-identity-tls}]
      allowedRoutes:
        namespaces: {from: Same}
        kinds: [{kind: HTTPRoute}]
EOF
}

provider_private_pki() (
  set +x
  umask 077
  local release_ns="$1" name host san
  mkdir "$rig_tmp/provider-pki" || return 1
  cd "$rig_tmp/provider-pki" || return 1
  export MSYS2_ARG_CONV_EXCL="/CN="
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=dc-provider-rig-ca \
    -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign \
    -keyout ca.key -out ca.crt || return 1
  for name in fleet-tls fleet-identity-tls fleet-identity-broker-tls wrong-leaf; do
    case "$name" in
      fleet-tls|wrong-leaf) host="$provider_console_host" ;;
      fleet-identity-tls) host="$provider_issuer_host" ;;
      fleet-identity-broker-tls) host=devicechain-fleet-identity-nats ;;
    esac
    openssl req -newkey rsa:2048 -nodes -subj "/CN=$host" \
      -keyout "$name.key" -out "$name.csr" || return 1
    san="DNS:$host"
    if [[ "$name" == fleet-tls ]]; then san+=",DNS:control.provider.test"; fi
    if [[ "$name" == fleet-identity-broker-tls ]]; then
      san+=",DNS:$host.$release_ns.svc.cluster.local"
    fi
    printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\n' "$san" >leaf.ext || return 1
    openssl x509 -req -in "$name.csr" -CA ca.crt -CAkey ca.key -CAcreateserial \
      -days 2 -extfile leaf.ext -out "$name.crt" || return 1
    if [[ "$name" != wrong-leaf ]]; then
      k -n "$release_ns" create secret tls "$name" --cert="$name.crt" --key="$name.key" --dry-run=client -o json |
        jq '.immutable=true' | k -n "$release_ns" create -f - >/dev/null || return 1
    fi
  done
  k -n "$release_ns" create configmap provider-rig-ca --from-file=ca.crt=ca.crt --dry-run=client -o json |
    jq '.immutable=true' | k -n "$release_ns" create -f - >/dev/null
)

provider_install_oidc() {
  local origin="$1"
  local sso_stub_redirect_uri="$origin/auth/callback/external" sso_stub_public_client=true
  sso_stub_install_dex
}

# Run psql on a CNPG primary's local socket. The negative-control cluster must
# be a separate disposable Timescale-capable CNPG Cluster. dc-rdb ships stock
# Postgres and cannot create the extension. No shared template is modified.
provider_db_fixture() (
  set +x
  umask 077
  local mode="$1" realm="$2" db_ns db_cluster primary dir db area marker template runtime owner_pw runtime_pw db_host
  local -a databases
  [[ "$realm" =~ ^[a-f0-9]{64}$ ]] || { fail "expected the CLI's realm digest"; return 1; }
  case "$mode" in
    clean)
      db_ns="$provider_db_namespace" db_cluster=dc-rdb
      databases=("$provider_identity_db" "$provider_fleet_db")
      ;;
    control)
      db_ns="${3:?Timescale control namespace required}" db_cluster="${4:?Timescale control Cluster required}"
      [[ "$db_ns/$db_cluster" != "$provider_db_namespace/dc-rdb" ]] ||
        { fail "the Timescale control requires a separate CNPG Cluster"; return 1; }
      databases=("$provider_control_db")
      ;;
    *) fail "unknown database fixture"; return 1 ;;
  esac
  dir="$rig_tmp/db-$mode"
  mkdir "$dir" || return 1
  primary="$(k -n "$db_ns" get cluster.postgresql.cnpg.io "$db_cluster" -o jsonpath='{.status.currentPrimary}')" || return 1
  [[ -n "$primary" ]] || { fail "no CNPG primary for $db_ns/$db_cluster"; return 1; }
  db_host="$db_cluster-rw.$db_ns.svc.cluster.local"
  printf '%s\n' "$db_host" >"$dir/host" || return 1
  # CNPG advertises the rw Service name and its FQDN in the server certificate.
  k -n "$db_ns" get cluster.postgresql.cnpg.io "$db_cluster" -o jsonpath='{.status.certificates.serverCASecret}' >"$dir/ca-secret" || return 1
  [[ -s "$dir/ca-secret" ]] || { fail "no CNPG server CA Secret"; return 1; }
  k -n "$db_ns" get secret "$(<"$dir/ca-secret")" -o 'jsonpath={.data.ca\.crt}' |
    openssl base64 -d -A >"$dir/ca.crt" || return 1
  [[ -s "$dir/ca.crt" ]] || { fail "no CNPG server CA certificate"; return 1; }

  for db in "${databases[@]}"; do
    area=fleet marker="devicechain-provider-fleet:v1:$realm" template=template0
    if [[ "$db" == "$provider_identity_db" ]]; then
      area=user-management marker="devicechain-provider-identity:v1:https://$provider_issuer_host"
    fi
    if [[ "$db" == "$provider_control_db" ]]; then template=rig_provider_ts_template; fi
    runtime="${db}_$area"
    owner_pw="$(openssl rand -hex 32)" || return 1
    runtime_pw="$(openssl rand -hex 32)" || return 1
    printf '%s' "$owner_pw" >"$dir/$db.owner" || return 1
    printf '%s' "$runtime_pw" >"$dir/$db.runtime" || return 1
    # All interpolated SQL is fixed fixture data, the validated realm, or
    # random hex. Feed passwords on stdin, discard raw psql output.
    if ! {
      cat <<'SQL'
SET log_statement = 'none';
SET log_min_duration_statement = -1;
SET log_min_error_statement = 'panic';
SQL
      if [[ "$mode" == control ]]; then
        cat <<'SQL'
CREATE DATABASE rig_provider_ts_template TEMPLATE template0;
\connect rig_provider_ts_template
CREATE EXTENSION timescaledb;
\connect postgres
SET log_statement = 'none';
SET log_min_duration_statement = -1;
SET log_min_error_statement = 'panic';
SQL
      fi
      cat <<SQL
CREATE ROLE "$db" LOGIN PASSWORD '$owner_pw';
CREATE ROLE "$runtime" LOGIN PASSWORD '$runtime_pw';
ALTER ROLE "$db" SET log_parameter_max_length = 0;
ALTER ROLE "$db" SET log_parameter_max_length_on_error = 0;
ALTER ROLE "$runtime" SET log_parameter_max_length = 0;
ALTER ROLE "$runtime" SET log_parameter_max_length_on_error = 0;
CREATE DATABASE "$db" OWNER "$db" TEMPLATE "$template";
REVOKE ALL ON DATABASE "$db" FROM PUBLIC;
GRANT CONNECT ON DATABASE "$db" TO "$runtime";
COMMENT ON DATABASE "$db" IS 'pending:$marker';
SQL
    } | k -n "$db_ns" exec -i "$primary" -c postgres -- \
      psql -X -U postgres -d postgres -v ON_ERROR_STOP=1 -q -f - >/dev/null 2>&1; then
      fail "could not provision the $mode database fixture ($db)"
      return 1
    fi
  done
)
