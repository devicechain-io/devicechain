# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
# shellcheck disable=SC2016,SC2015,SC2154
#
# Sign-in, GraphQL and seeding for a customer of one instance, sourced by gateway-handoff-rig.sh and
# cells-rig.sh. The caller sets HOST, INST, TENANT, W (its private directory) and CA, and defines k
# (kubectl on its own cluster), note and fail. gql_connect may hold extra curl arguments that send the
# host name to an address the system resolver does not know.

gql() { # <url> <token|-> <query> [vars-json]
  local url=$1 token=$2 query=$3 vars=${4:-'{}'} body resp
  body=$(jq -n --arg q "$query" --argjson v "$vars" '{query:$q,variables:$v}')
  local auth=()
  [[ "$token" == - ]] || auth=(-H "Authorization: Bearer $token")
  resp=$(curl -s --max-time 20 ${gql_connect[@]+"${gql_connect[@]}"} --cacert "$CA" -X POST "$url" -H 'Content-Type: application/json' "${auth[@]}" -d "$body") || true
  jq -e . >/dev/null 2>&1 <<<"$resp" || { echo "transport: no GraphQL answer from $url: ${resp:0:200}" >&2; return 1; }
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then jq -c '.errors' <<<"$resp" >&2; return 1; fi
  jq -c '.data' <<<"$resp"
}
um() { echo "https://${H:-$HOST}/api/user-management"; }
dm() { echo "https://${H:-$HOST}/api/device-management"; }
em() { echo "https://${H:-$HOST}/api/event-management"; }

superuser_login() { # prints an identity token
  local pw
  pw=$(k -n "dci-${I:-$INST}" get secret "dci-${I:-$INST}-superuser" -o jsonpath='{.data.password}' | base64 -d)
  [[ -n "$pw" ]] || fail "no superuser password Secret"
  gql "$(um)/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e superuser@devicechain.local --arg p "$pw" '{e:$e,p:$p}')" | jq -r '.login.identityToken'
}

fetch_ca() { # the instance CA, from the Secret the Ingress certificate lives in
  k -n "dci-${I:-$INST}" get secret devicechain-tls -o jsonpath='{.data.ca\.crt}' | base64 -d >"${1:-$CA}"
  [[ -s "${1:-$CA}" ]] || fail "devicechain-tls holds no ca.crt"
}

# Creates tenant $TENANT with one member, device and integration. DEVICE_NAME names the device.
handoff_seed() {
  fetch_ca
  local id tier pw tok
  id=$(superuser_login)
  adm() { gql "$(um)/admin/graphql" "$id" "$@"; }
  tier=$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')
  adm 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$TENANT" --arg tier "$tier" '{r:{token:$t,name:"Gateway handoff",tierToken:$tier}}')" >/dev/null || note "tenant exists"
  pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  local email="handoff-admin@$INST.example"
  adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" >/dev/null || fail "could not create the member"
  adm 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$email" --arg t "$TENANT" '{e:$e,t:$t}')" >/dev/null || fail "could not add the membership"
  printf '%s\n%s\n' "$email" "$pw" >"$W/member.cred"
  chmod 600 "$W/member.cred"
  tenant_token >"$W/tenant.tok"
  tok=$(<"$W/tenant.tok")
  dmq() { gql "$(dm)/graphql" "$tok" "$@"; }
  dmq 'mutation($r:DeviceProfileCreateRequest){createDeviceProfile(request:$r){token}}' \
    "$(jq -n '{r:{token:"gw-profile",name:"Gateway handoff"}}')" >/dev/null
  dmq 'mutation($r:MetricDefinitionCreateRequest){createMetricDefinition(request:$r){token}}' \
    "$(jq -n '{r:{token:"gw-profile-temperature",deviceProfileToken:"gw-profile",metricKey:"temperature",name:"temperature",dataType:"DOUBLE",unit:"C"}}')" >/dev/null
  dmq 'mutation($t:String!){publishDeviceProfile(token:$t){version}}' '{"t":"gw-profile"}' >/dev/null
  dmq 'mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}' \
    '{"r":{"token":"gw-type","name":"Gateway handoff sensor","profileToken":"gw-profile"}}' >/dev/null
  dmq 'mutation($r:DeviceCreateRequest){createDevice(request:$r){token}}' \
    "$(jq -n --arg n "${DEVICE_NAME:-Gateway handoff device}" '{r:{token:"gw-dev-001",name:$n,deviceTypeToken:"gw-type",aliases:[{scheme:"custom.serial",value:"gw-dev-001"}]}}')" >/dev/null
  local out
  out=$(dmq 'mutation($r:IntegrationCreateRequest!){createIntegration(request:$r){issuedToken}}' \
    "$(jq -n '{r:{token:"gw-int",name:"Gateway handoff",type:"GENERIC_JSON",enabled:true,deviceTypeTokens:["gw-type"],identity:"ALIAS:custom.serial",generic:"{\"idFrom\":\"pointer:/serial\",\"timePointer\":\"/ts\"}"}}')") ||
    fail "could not create the integration"
  jq -r '.createIntegration.issuedToken' <<<"$out" >"$W/int.tok"
  chmod 600 "$W/int.tok"
  note "device gw-dev-001 and integration gw-int created (token kept in $W/int.tok, never printed)"
}

tenant_token() { # prints an access token for the tenant member
  local email pw ident
  email=$(sed -n 1p "$W/member.cred")
  pw=$(sed -n 2p "$W/member.cred")
  ident=$(gql "$(um)/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" | jq -r '.login.identityToken')
  gql "$(um)/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$TENANT" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken'
}
