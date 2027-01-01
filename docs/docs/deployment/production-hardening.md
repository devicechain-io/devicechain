# Production hardening {#production-hardening}

Before opening an instance to the internet, check what its public port serves, use trusted TLS
certificates, and restrict cluster access. This page describes the service listeners of the
current release. Before v1.6.0, metrics and health probes were served on the public API port and
reachable through `/api/<area>/...`; upgrade before relying on the boundary described below.

## Public port and operations port {#public-port}

Each area's pods and Service have two HTTP ports:

| Port | Name | What it serves | Routed from outside |
| --- | --- | --- | --- |
| **8080** | `graphql` | `/graphql`, the area's own HTTP routes, and `/graphiql` when developer tools are enabled | Yes: the chart forwards `/api/<area>/<path>` to `/<path>` |
| **8083** | `ops` | `/metrics`, `/healthz`, `/readyz` and `/startupz` | No: no chart route targets it |

The operational endpoints answer without authentication, which is why they live on a port no
public route reaches. Through the public prefix route, `/api/<area>/metrics`,
`/api/<area>/healthz`, `/api/<area>/readyz` and `/api/<area>/startupz` return **404**: the API port does not serve those
paths at all. Kubernetes probes and the chart's Prometheus ServiceMonitors use the `ops` port
directly inside the cluster. See [Observability](./observability.md).

`/graphiql` serves the explorer page without authentication when developer tools are enabled.
Developer tools are disabled by default, and schema introspection is disabled with them.

`/graphql` is also reachable before sign-in: authentication and authorization depend on the
operation. Login, SSO initiation and public discovery must work before a user has a token;
protected operations still require verified credentials and permissions.

The service-token mints `/auth/service-token` and `/auth/area-service-token` and the signing-key set `/auth/jwks` are on
user-management's separate internal listener, not port 8080. The chart publishes no route to
that listener; the public port returns 404 for those paths. Keep its Service internal.
Go profiles are off by default and use a separate loopback listener when enabled;
see [Profiling a service](./observability.md#profiling).

## Service-token authority ceiling {#service-token-ceiling}

From v1.13, `functionalAreas.user-management.serviceTokenCeilingMode` defaults to `enforce`. It governs the shared-secret mint (`/auth/service-token`) only; the area-bound mint (`/auth/area-service-token`, used by the automation area) always enforces its ceiling.
In both modes, `/auth/service-token` returns HTTP 403 for area-bound callers, bound service callers
and requests for reserved service authorities. It returns HTTP 400 for unknown authorities.
These requests never reach the ceiling check. User-management compares each remaining request with the
authorities allowed for its caller and records the verdict on
`devicechain_usermanagement_service_token_checks_total{caller,verdict}`. In `enforce` mode, a mint outside the
caller's ceiling, with wildcard authority, or from an unknown caller returns HTTP 403 with code
`SERVICE_TOKEN_CEILING_VIOLATION` and no token. Existing tokens remain valid until their normal
expiration.

The chart sets `DC_SERVICE_TOKEN_CEILING_MODE` only on user-management. The service reads it at
startup, logs the effective mode, and publishes
`devicechain_usermanagement_service_token_ceiling_mode{mode="enforce"}` (or `mode="observe"`) with value 1.
Verify the gauge on each replica after a change.

Every DeviceChain service asks only for authorities inside its own ceiling, and a v1.12 service
asks for nothing a v1.13 user-management refuses, so the rolling upgrade needs no preparation.
If you run a modified service, a duplicated area under another name, or anything else that mints
with the shared secret, check the counter on v1.12 before you upgrade: any increase for
`over_ceiling`, `wildcard` or `unknown_caller` is a mint that v1.13 refuses.

In `observe` mode, user-management records ceiling violations and issues the token if the request
passed the earlier checks. To use this mode, set `observe` in a `dcctl --values` overlay and roll
user-management; set it back to `enforce`, or remove it, to enforce again.

## Your own ingress or edge {#edge-rule}

When you supply your own ingress controller, Gateway or reverse proxy, route the API only to
the `graphql` port, never to `ops`, and never to user-management's internal listener. Close
direct public access to node ports, load balancers and service ports other than your edge, so
callers cannot reach the `ops` port by going around it.

If you enable developer tools on an instance reachable from the internet, block the explorer at
the edge as well. For an NGINX reverse proxy **in front of** the chart's ingress or Gateway, add
this location to the instance's HTTPS `server` block, before the general proxy location.
`devicechain_edge` stands for your existing upstream to the ingress or Gateway:

```nginx
location ~* ^/api/[^/]+/graphiql(/|$) {
    return 403;
}
location / {
    proxy_pass http://devicechain_edge;
}
```

Blocking the explorer does not block GraphQL queries, and with developer tools enabled schema
introspection stays available on `/graphql`. Keep developer tools disabled on an
internet-facing instance.

After an install, an upgrade or an edge change, check from outside without credentials:

```bash
curl -i https://INSTANCE_HOST/api/device-management/metrics
curl -i https://INSTANCE_HOST/api/device-management/healthz
curl -i https://INSTANCE_HOST/api/device-management/readyz
curl -i https://INSTANCE_HOST/api/device-management/startupz
curl -i https://INSTANCE_HOST/api/device-management/graphiql
```

`/metrics`, `/healthz`, `/readyz` and `/startupz` must return **404**, or **403** if your own edge also
blocks them. `/graphiql` must return 404 with developer tools disabled, or 403 with the rule
above. Repeat for every enabled public area. Confirm sign-in and an authorized GraphQL request
still work, probes stay healthy, and Prometheus still scrapes the services. Treat any metrics or
health response from outside as an edge that routes to the `ops` port.

## Cluster and credential controls {#controls}

- Use trusted TLS certificates at the public edge and preserve broker TLS. See
  [Connecting from outside](./connecting-from-outside.md).
- Configure [trusted proxies](./bootstrap.md#trusted-proxies) for the actual proxy chain so
  client-address limits use the intended source address.
- Restrict network access to databases, the broker, monitoring and internal service ports,
  including `ops`; a public edge does not isolate pods from other cluster workloads.
- Limit Kubernetes permissions to read Secrets, exec into pods or port-forward. Keep profiling
  disabled outside a controlled diagnostic session.
- Protect the instance root key and backup material, and rehearse
  [disaster recovery](./disaster-recovery.md). Use least-privilege tenant roles and rotate leaked
  credentials. Review the remaining boundaries in the [Security model](../concepts/security-model.md).
