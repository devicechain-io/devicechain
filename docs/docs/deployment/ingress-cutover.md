---
sidebar_position: 4.7
title: Moving to Traefik
---

# Moving an existing install to Traefik {#ingress-cutover}

New installs serve their host through **Traefik** and the Kubernetes **Gateway API**. Earlier releases used
`ingress-nginx`, which the Kubernetes project has retired. This page is for an install that already runs
`ingress-nginx`: the move is done in steps, and the host keeps answering throughout. A cluster with no
`ingress-nginx` needs none of it; `dcctl install` puts Traefik alone on it.

:::caution Removed in v2.0
The chart no longer renders Ingress objects, and `--ingress-controller nginx` is refused. A new instance is always served by Traefik and the Gateway API. The steps on this page are for an install that has **not** finished the move, and they must be run with a **v1.18** `dcctl`: v2.0 refuses a plain upgrade while the instance still has Ingress objects.

- If the serving configuration is already ready and stays the same, v2.0 can also remove the Ingress objects with `dcctl upgrade --drop-legacy-ingress` after the checks below pass.
- `--drop-legacy-ingress`, `dcctl install --remove-legacy-ingress` and `--aws-nlb nginx` are deprecated. An install that finished the move on v1.18 can still remove the old controller from v2.0.
- Upgrading with Helm directly is guarded too: while the release still owns live Ingress objects, the chart refuses to render, because applying it would delete them. Finish the move first. To delete them on purpose, set `ingress.removeLegacyRoutes=true`; `--drop-legacy-ingress` sets it after its own checks.
- **Before a pruning sync (Argo CD with prune, Flux, or any tool that renders without reading the cluster), run `kubectl -n dci-<instance> get ingress` yourself.** A chart cannot refuse what it cannot see: those tools render offline and the chart's guard sees nothing. If an Ingress object is listed, finish the move first. The chart prints this command in its notes. When Helm can read the cluster, an upgrade that has not set `ingress.removeLegacyRoutes` needs permission to `list` Ingress objects in the instance namespace; an install, and an upgrade that sets it, need none.
- `dcctl` also counts every Ingress object that the revision Helm upgrades from names in its manifest (the deployed revision; when nothing is deployed, the latest failed or superseded one), so an edited or missing ownership annotation, or a failed upgrade that left a route out of the newest revision, cannot hide a route from it.
- The drop needs more than a Ready certificate: the Gateway must be Programmed and every HTTPRoute of the instance Accepted by that exact Gateway, each condition written for the generation that is there now, and the GatewayClass the upgrade will apply (`ingress.gateway.className` from your overlay, else `traefik`) must exist and be Accepted. The v2.0 drop makes these checks. The v1.18 drop checks the certificate and the HTTPS Secret only: it removed the Ingress objects of a host whose Gateway was serving nothing (its controller stopped). Before you run it on v1.18, confirm with `kubectl -n dci-<instance> get gateway devicechain` that the Gateway is `Programmed`. Run `kubectl -n dci-<instance> get httproute -o yaml` and check each instance route under `status.parents`. The entry for the `devicechain` Gateway must have `Accepted=True` and an `observedGeneration` that matches the route's `metadata.generation`. For a class or hostname change, use v1.18 dcctl to run `dcctl upgrade <provider> <instance> --ingress-controller auto` without `--drop-legacy-ingress`. Pass `--values <file>` containing `ingress.gateway.className` to change the class. To change the HTTP host, edit `spec.host` on `instances.core.devicechain.io/<instance>` first. This also updates the hostname on the retained Ingresses. To change the MQTT host, pass `--mqtt-host <host>`. Wait for Programmed and Accepted, verify TLS and traffic, and move DNS. Then run `dcctl upgrade <provider> <instance> --drop-legacy-ingress` with v1.18 dcctl before upgrading to v2.0. The v2.0 drop compares hosts by listener name and by route. The bounded DNS check warns on missing, unresolved or unmatched addresses. It skips a local cluster only if both front ends report loopback addresses.
- A manual OpenTofu plan with `enable_ingress_nginx=true` requires a same-named Helm Secret record. The configuration can query Kubernetes for this record, but cannot inspect its own prior state to establish ownership, so a foreign release of that name can pass the plan check. Keep the setting false unless the selected state manages `module.ingress_nginx[0].helm_release.ingress_nginx`.
- Whether an ingress-nginx is DeviceChain's is read from the OpenTofu state `dcctl` keeps for the cluster's prerequisites, not from a Helm release name (the upstream quick start uses the same release name and namespace). `dcctl install` passes `enable_ingress_nginx=true` only when that state tracks the release and the newest Helm revision is deployed. An ingress-nginx the state does not track is left exactly as it is, whatever it is called: the instance is served through the Gateway, and Traefik is reached on its NodePort on a local cluster, whose host ports 80/443 stay with your controller until you move them (the install report prints the port-forward that works meanwhile; on a cloud cluster Traefik has a load balancer of its own and nothing is contested). If the state tracks the release but the live release cannot be confirmed (its records are in another Helm storage, are not readable with your access, or are failed, pending or uninstalling), `dcctl install` stops and says why. It has applied nothing to ingress or the cluster prerequisites, but a cluster claim or the operator namespace may already exist, and OpenTofu's local working files may have been written. The advisory preflight cannot read that state: on a cluster that runs an ingress-nginx it reports the ingress-nginx chart repository as not checked. Immediately before applying cluster prerequisites, dcctl checks the active workspace and refuses to disable a tracked release unless the `--remove-legacy-ingress` checks passed.
:::

What each command does to a cluster that still has `ingress-nginx`:

- **`dcctl install`** leaves `ingress-nginx` serving and installs Traefik and the Gateway API definitions beside it.
  Traefik gets a load balancer of its own, so it has its own address.
- **`dcctl upgrade`** gives each instance a Gateway and HTTPRoutes, and keeps its Ingress objects beside them for
  as long as `ingress-nginx` is on the cluster. Both serve the host.
- **DNS** is yours to move, when you are ready.
- **`dcctl upgrade --drop-legacy-ingress`** stops rendering the instance's Ingress objects.
- **`dcctl install --remove-legacy-ingress`** removes `ingress-nginx`, and only once no Ingress object names its class.

## Before you start {#ingress-cutover-before}

- Know what is different at the edge. See [What changes at the edge](#ingress-cutover-differences).
- If the instance gets its certificate from an ACME issuer (`ingress.tls.selfSigned: false` and a `ClusterIssuer`),
  read [Certificates from an ACME issuer](#ingress-cutover-acme): it needs a change after DNS has moved, not before.
- Give `dcctl install` the settings the cluster was installed with, such as `--ha`,
  as for any [rolling upgrade](./releases-and-upgrades.md#rolling-upgrades).

## The steps {#ingress-cutover-steps}

1. **Install the new controller.** This leaves `ingress-nginx` serving.

   ```bash
   dcctl install <provider>
   ```

2. **Upgrade each instance.** `--dry-run` first prints which front end the instance will have.

   ```bash
   dcctl upgrade <provider> <instance> --ingress-controller auto --dry-run
   dcctl upgrade <provider> <instance> --ingress-controller auto
   ```

   The instance now has a Gateway named `devicechain` in its namespace (`dci-<instance>`), with an `http` and an
   `https` listener, and HTTPRoutes behind it. Its Ingress objects are still there. The two have **separate
   certificates**: the Ingress objects keep `devicechain-tls`, which is what DNS still reaches, so the live host
   never waits for a new certificate; the Gateway uses `devicechain-tls-gateway`. The Gateway keeps that name
   for good, even after the Ingress objects are gone.

   The upgrade then checks the Gateway's certificate. See [The certificate gate](#ingress-cutover-cert-gate).

3. **Find Traefik's address** and check the instance through it, before DNS moves.

   ```bash
   kubectl -n traefik get service traefik
   kubectl -n dci-<instance> get gateway devicechain
   curl --resolve <host>:443:<traefik-address> https://<host>/
   ```

   The Service's `EXTERNAL-IP` (or hostname, on AWS) is Traefik's address. The Gateway should report
   `Programmed`. `--resolve` makes `curl` send the request to Traefik while still using your host name, so the
   certificate and the routes are the ones a browser would see. Add `-k` (or `--cacert` with the instance's
   CA, see [TLS, flags and a laptop install](./bootstrap.md#install-tls-and-flags)) when the instance is
   self-signed.

4. **Move DNS.** Point the host at Traefik's address. Nothing else is needed, and nothing has to be quick:
   the Ingress objects keep answering for as long as clients still resolve the old address.

5. **Check the Gateway's certificate.** On an instance that terminates TLS with its own CA (the default
   self-signed setup), confirm the Gateway's certificate was issued by the instance CA before you drop the
   Ingress objects. An instance upgraded across the issuer switch could be left with a Gateway certificate
   issued by the earlier self-signed issuer: it has an empty subject and is not a CA-signed leaf, so an
   OpenSSL-based client has nothing to anchor it to, although a browser that accepts exceptions does not
   show the difference.

   Releases from v0.26.1 sign under a new issuer name, so a certificate issued by an upgrade cannot come out
   that way, and `dcctl upgrade --drop-legacy-ingress` reads the certificate itself and refuses, naming the
   Secret, when it is self-signed or was not signed by its own `ca.crt`. What follows is the fallback: for an
   instance whose certificate was issued by an earlier release, and for when that refusal names the Secret.
   The rename also makes cert-manager issue every host certificate of the instance once more, from the same CA;
   each Secret keeps serving its current certificate until the new one is ready, so there is no outage.

   ```bash
   kubectl -n dci-<instance> get secret devicechain-tls-gateway -o jsonpath='{.data.tls\.crt}' \
     | base64 -d | openssl x509 -noout -subject -issuer
   ```

   The subject must not be empty, and the issuer must be the instance CA, `CN=<instance> DeviceChain CA`.
   If it is not, ask cert-manager to issue it again from the instance CA and check once more:

   ```bash
   cmctl renew -n dci-<instance> devicechain-tls-gateway
   # without cmctl: delete the Secret and cert-manager recreates it
   kubectl -n dci-<instance> delete secret devicechain-tls-gateway
   ```

   An instance whose certificate comes from an ACME or other `ClusterIssuer` has nothing to do here.

6. **Drop the Ingress objects.** When traffic has moved, stop rendering them:

   ```bash
   dcctl upgrade <provider> <instance> --drop-legacy-ingress
   ```

   Do this for every instance on the cluster.

   The drop refuses, with nothing changed, when the Gateway's certificate is not ready, and also when the Gateway names an https Secret that does not exist or holds no `tls.crt` and `tls.key` (one you supply yourself, with no cert-manager issuer). It then **warns**, and carries on, when DNS for the host still resolves to the ingress-nginx address or cannot be read from where you run it: check DNS before you confirm.

7. **Remove `ingress-nginx`.**

   ```bash
   dcctl install <provider> --remove-legacy-ingress
   ```

   Pass the same settings as in step 1. Removing the controller does not remove Ingress objects, and one left
   behind would stop answering without any fault being reported, so the command **refuses** while any exists:

   ```text
   ingress-nginx is still serving 1 Ingress object(s), and removing the controller leaves them in place with
   nothing to serve them, so every host they carry stops answering:
     dci-beta/devicechain-api
   Move each instance to the Gateway first: point DNS at the new controller, then run
   `dcctl upgrade <provider> <instance> --drop-legacy-ingress` for it. Nothing has been changed
   ```

   The list names every Ingress served by the `ingress-nginx` class, in any namespace, including ones you made
   yourself. Move or delete those too. The Ingress the install made for Grafana does not count: it moves to
   Traefik in the same apply.

### On a local cluster {#ingress-cutover-local}

A local (kind) cluster publishes a node's ports 80 and 443, and only one controller can hold them. While both controllers are installed, `ingress-nginx` holds the ports and Traefik is reachable only on a NodePort.

On a local cluster there is no DNS to move: the browser reaches whichever controller holds the node's ports. Steps 3 and 4 (the external address and DNS) do not apply, and a plain `dcctl upgrade` already moves an instance that has Ingress objects into the window. Run steps 6 and 7 back to back: the host does not answer from `--drop-legacy-ingress` until the removal has handed the ports to Traefik, and expect a short gap while that happens.

A **fresh** local cluster has no `ingress-nginx`, and Traefik holds the ports from the start. On a local cluster that has both, a new instance is served by the Gateway, and Traefik answers on its NodePort until `--remove-legacy-ingress` hands it the ports.

### Several instances {#ingress-cutover-several}

The cluster step is shared and each instance moves on its own schedule. `ingress-nginx` stays until the last
instance has run `--drop-legacy-ingress`. A cluster whose instances use different hosts needs DNS moved for each.

## The certificate gate {#ingress-cutover-cert-gate}

A Gateway with no certificate answers `https` with the controller's default certificate, so the move checks the Gateway's certificate at four points. The checks apply when the instance terminates TLS and the cluster has cert-manager; `--no-tls` skips them. A Gateway whose Secret you supply yourself (it carries no cert-manager issuer annotation and no `kubernetes.io/tls-acme: "true"`) has nothing to wait for and passes.

- **During the window,** `dcctl upgrade` waits 30 seconds for the certificate, then **warns and continues**. The Ingress objects still serve the host, and many issuers can only issue the Gateway's certificate once DNS points at Traefik.
- **`dcctl upgrade --drop-legacy-ingress`** refuses, before it renders or changes anything, unless the Gateway's cert-manager Certificate is `Ready` and controlled by the Gateway. It also refuses when the instance has no Gateway yet. Move DNS first so the certificate can be issued, check `kubectl -n dci-<instance> get certificate`, and run the command again.
- **`dcctl install --remove-legacy-ingress`** checks the Gateway of every instance on the cluster, and names each one whose certificate is not `Ready`. Removing `ingress-nginx` does not change how those instances are served; the check keeps a broken Gateway certificate from going unnoticed until nothing else serves the host.
- **An upgrade that leaves an instance on the Gateway alone** waits up to five minutes, and fails with the reason. The services are already up when it fails.

A refusal of an upgrade ends with "Nothing has been changed". (An install that refuses over ingress-nginx ownership says instead that nothing has been applied to ingress or the cluster prerequisites; a cluster claim or the operator namespace may already exist.) Fix what it names and **run the same command again**. The common causes:

- **A Certificate exists for the Secret, but the Gateway does not control it.** cert-manager will not adopt a Certificate it did not create for the Gateway, so one left over from an Ingress, or made by hand, under the same Secret name leaves the Gateway with none. The message prints the command that deletes it (`kubectl -n dci-<instance> delete certificate <name>`); the Gateway's own is then created.
- **No Certificate is created at all.** cert-manager's Gateway API support is not on, or it started before the Gateway API definitions existed. `kubectl -n cert-manager logs deploy/cert-manager` says. A `dcctl install` of this release turns it on.
- **The Certificate is not `Ready`.** The message carries the issuer's own text. With an ACME issuer, see below.

## Certificates from an ACME issuer {#ingress-cutover-acme}

An HTTP-01 issuer that solves through the `nginx` ingress class keeps working during the window, for the Gateway's certificate too: the challenge is served by `ingress-nginx`, where DNS still points. Leave it as it is until DNS has moved. Then, before `--drop-legacy-ingress` and `--remove-legacy-ingress`, give it a `gatewayHTTPRoute` solver, or its renewals fail once `ingress-nginx` is gone. A `gatewayHTTPRoute` solver set before DNS moves fails, because the challenge reaches `ingress-nginx`, which has no route for it. A DNS-01 solver works throughout.

The `gatewayHTTPRoute` solver names the `http` listener of the instance's Gateway, `devicechain`:

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: letsencrypt
spec:
  acme:
    # server, email and privateKeySecretRef as before
    solvers:
      - http01:
          gatewayHTTPRoute:
            parentRefs:
              - group: gateway.networking.k8s.io
                kind: Gateway
                name: devicechain
                sectionName: http
```

The `parentRef` has no namespace, and one covers every instance: cert-manager creates the solver's route in the namespace of the Certificate being issued, so it attaches to that instance's `devicechain` Gateway. The chart's redirect from `http` to `https` is a less specific match than the challenge path, so it does not intercept the challenge.

## Rolling back {#ingress-cutover-rollback}

On v1.18, while `ingress-nginx` is still on the cluster, an instance can be put back on it with `--ingress-controller nginx`. From v2.0 that choice is refused, with nothing changed, and the refusal names `--ingress-controller gateway`: the chart has no Ingress objects to roll back to. If DNS already points at Traefik, finish the move; if you must go back, do it on v1.18 before you upgrade.

## What changes at the edge {#ingress-cutover-differences}

The Gateway serves the same hosts, paths and backends as the Ingress objects did. What differs is who configures
the edge:

- **Annotations no longer apply.** `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` and `ingress.legacy` are gone from the chart. A value you type for them in a run is **refused**, and one the instance already recorded is dropped from the render with a warning.
- **Uploads are not capped or buffered.** Traefik streams the request body, and the update service enforces its
  own ceiling. Traefik's read timeout bounds the **whole request**, body included, so it is derived from the
  largest artifact the cluster accepts: the OpenTofu variable `traefik_max_artifact_bytes`, 512 MiB by default,
  gives a window of 2,228 seconds. Raise it **before** raising an instance's `updates.maxArtifactBytes`. The same
  window is how long a client sending headers slowly can hold a connection, against 60 seconds before.
- **Download query strings stay out of the access log**, which is off by default. The download capability travels
  in `?cap=`.
- **Paths are case-sensitive and end on a path boundary.** `/API/<area>` and `/api/<area>X` fall through to the
  console instead of reaching the area.
- **Client addresses.** Traefik writes the real peer into `X-Forwarded-For` and its Service uses
  `externalTrafficPolicy: Local`; see [Client addresses and trusted proxies](./bootstrap.md#trusted-proxies). On AWS a Classic Load Balancer hides the client address. `dcctl install --aws-nlb traefik` gives Traefik's Service a Network Load Balancer, and it is the value to use during the window because `ingress-nginx` keeps serving on its own load balancer. Changing a Service replaces its load balancer and changes its hostname, so repoint DNS afterwards.
- **Rollouts drain.** Behind a cloud load balancer (`externalTrafficPolicy: Local`) the balancer keeps sending to a node until its health check fails it, so a controller pod that left at once dropped requests while the balancer caught up. Both controllers now keep serving for 40 seconds after they are told to stop, and a new pod must be ready for 15 seconds before an old one is removed, so a rollout or a pod moving node loses nothing. A rollout therefore takes about a minute per replica longer than before. The wait applies only behind a load balancer: on a local cluster, where a controller binds the node's ports or sits behind a NodePort, there is nothing to wait for and rollouts are as quick as before. The OpenTofu variables `drain_seconds` and `min_ready_seconds` of each controller module adjust it; `0` turns it off.

## Related {#ingress-cutover-related}

- [`dcctl install`](../reference/dcctl.md) and [`dcctl upgrade`](../reference/dcctl.md) list every flag used here.
- [Releases & upgrades](/1.0/deployment/releases-and-upgrades#v0260-upgrade) has the notes for the release that
  ships this change.
