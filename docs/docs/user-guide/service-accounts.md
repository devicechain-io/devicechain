---
title: Service accounts
sidebar_position: 20
---

# Service accounts

This chapter is for **tenant administrators** connecting an integration — a script, an ETL job, a
backend service — to DeviceChain. A **service account** is a non-human account of your tenant. The
integration presents the account's **client ID** and **client secret** to the OAuth token endpoint
and receives a short-lived access token, which it sends to the APIs like any other. No person's
sign-in is involved, so the integration keeps working when someone leaves, resets a password or
changes roles.

**Service accounts** is under **Access** in the sidebar, next to **Members**. It uses the same
permissions: `member:read` to list accounts and `member:write` to create or change them. A member
limited to part of the tenant (a customer user) cannot see the page.

## What an account can do {#what-an-account-can-do}

An account acts with **exactly the authorities of its roles**. Unlike a member, it does not also
receive the read-only viewer baseline: if the integration needs to read devices, give it a role
that grants `device:read` (the built-in **Viewer** role does).

Like a member, an account can be limited to **specific customers or groups**. Its tokens then see
only those customers' and groups' devices and their data, exactly as a
[customer user](./members-roles-and-customer-users.md#customer-users) does.

The rules that protect delegated administration apply here too:

- You can give an account only roles whose authorities you hold yourself.
- You can change, rotate, disable or delete an account only if you hold every authority it holds.
  Otherwise the console refuses the change and says so.
- An account cannot administer the tenant: it cannot manage members, roles or other service
  accounts, whatever its roles say.

A tenant can hold up to 200 service accounts.

## Creating an account {#creating-an-account}

Choose **New service account** and fill in:

- **Token**, a unique identifier within the tenant (letters, digits, hyphens and underscores). It
  names the account in the audit log and cannot be changed later.
- **Name** and **Description**, optional.
- **Roles**, what the account may do.
- **Can see**: **Whole tenant**, or **Specific customers or groups**.

Choose **Create service account**. The console then shows the **Client ID**, the **Client secret**
and the **Token endpoint**.

{/* TODO(screenshot): service-account-secret, the one-time client credentials panel. */}

The secret is shown **only once**. DeviceChain stores a keyed digest of it, never the secret
itself, so nothing can show it to you again. Copy it into your integration's secret store now. If
it is lost, rotate the secret (below).

The reveal dialog stays open when you press Escape or click outside it. Copy the value, then choose **Done** to close it. This also applies after rotating a secret or reissuing an invitation.

Every secret expires. A new secret is valid for 365 days unless the API is told otherwise (1 to
730 days). The **Secrets** column shows how many secrets are working, their last four characters,
and when the next one expires.

## Obtaining a token {#obtaining-a-token}

The integration requests a token with the OAuth `client_credentials` grant at the token endpoint
the console shows (the instance's issuer URL followed by `/oauth/token`). It authenticates with
HTTP Basic:

```bash
curl -s -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials \
  https://dc.example.com/api/user-management/oauth/token
```

or, for a client that cannot set an `Authorization` header, with the credentials as form fields:

```bash
curl -s \
  -d grant_type=client_credentials \
  --data-urlencode "client_id=$CLIENT_ID" \
  --data-urlencode "client_secret=$CLIENT_SECRET" \
  https://dc.example.com/api/user-management/oauth/token
```

The answer is a JSON object with an `access_token` and its `expires_in`. Send the token as a
Bearer token to any tenant API:

```bash
curl -s -X POST https://dc.example.com/api/device-management/graphql \
  -H "Authorization: Bearer $DC_TOKEN" -H 'Content-Type: application/json' \
  -d '{"query":"query($c:DeviceSearchCriteria!){devices(criteria:$c){results{token}}}",
       "variables":{"c":{"pageNumber":1,"pageSize":10}}}'
```

What to know about the token:

- **It lasts 5 minutes, and there is no refresh token.** Request a new token when it expires; each
  request re-reads the account, so a change you make reaches the integration at its next token.
- **It names the account's tenant** and no other. A request cannot ask for another tenant.
- Two optional form fields narrow it. `scope` caps the token to an OAuth scope's ceiling (for
  example `read-only`). `resource` binds it to one resource server by its address (an absolute
  `https` URI): the MCP server, for instance, accepts only a token bound to its own address. Send a
  `scope` with every `resource`; see [Binding a token to a resource](#binding-a-token-to-a-resource).
- The token endpoint is rate limited. Each account can obtain about one token every 30 seconds,
  after a burst of 10, and each source address can make about one attempt every 3 seconds, after a
  burst of 20. A client that asks too often is answered `429` (`slow_down`) with a `Retry-After`
  header in seconds. Reuse a token until it is about to expire rather than asking for one per call.

Every failed attempt — an unknown client ID, a wrong or expired secret, a disabled account —
gets the same answer, `401 invalid_client`, so a caller cannot tell which it was. An account of a
tenant that is disabled or being deleted is answered `400 invalid_grant`.

The tenant's own single sign-on requirement applies to people, not to service accounts.

## Binding a token to a resource {#binding-a-token-to-a-resource}

Without `resource`, the token is bound to nothing and the platform's APIs accept it, with all the authorities of the account's roles, or the ceiling of the `scope` you send. That is the right token for an integration that calls the platform's APIs. The MCP server does not accept it, because it requires a token bound to itself.

With `resource`, the token names that resource as its audience. Under `enforce`, the default from `v1.3`, the authorization server binds a token only to a resource it serves: the MCP server, an area's API at `<origin>/api/<area>`, or an address the operator listed as an external resource. See [Token audience](../concepts/security-model.md#token-audience). An API accepts a token that is bound to nothing, to that API's own area, or to the MCP server. It refuses a token bound to anything else. From `v1.4` the instance always enforces; `enforcement: observe`, accepted in `v1.2` and `v1.3`, is refused.

Ask for a resource only when something other than the platform checks the audience, such as a service of your own that validates the token with the instance's published key set, and **always send a `scope` with it**:

```bash
curl -s -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials \
  -d scope=read-only \
  --data-urlencode "resource=https://my-service.example.com/api" \
  https://dc.example.com/api/user-management/oauth/token
```

A request with a `resource` and no `scope` is **deprecated**. What happens to it depends on the instance's `functionalAreas.user-management.unscopedClientCredentials` setting. Under `observe`, the default, it still succeeds and the token carries the account's eligible authorities: those of its roles, without any that a machine may not hold. An agent account's token carries only its roles' read authorities. The platform counts the request in `devicechain_usermanagement_oauth_unscoped_client_credentials_total` as `would_reject` and writes a warning that names your client. From `v1.18` an operator can set `enforce`, and the request is then refused with `invalid_scope` and counted as `rejected`. The next major release refuses it by default. A scoped token carries only the scope's read authorities. An integration that has to write should leave out the `resource` and get an unbound token.

:::note For operators: when refusal is complete
Setting `enforce` changes each user-management pod as it is replaced, and requests are spread over
all of them. Refusal is reliable only after **every** serving user-management replica runs `v1.18`
or later with `enforce`. Until then a replica that still observes can issue the token. Tokens
already issued stay valid until they expire. Pinning user-management to an older image, or rolling
it back, restores issuance. To stop refusing on purpose, set `observe` instead of removing the
setting. After a restore to a fresh cluster, set the value again: see
[Recovering an instance](../deployment/disaster-recovery.md#recover).
:::

A request whose `resource` the instance does not serve is refused with `invalid_target`, from `v1.3`. `v1.4` refuses `enforcement: observe`, which `v1.2` and `v1.3` accepted as an opt-out. At the token endpoint, a request with more than one `resource`, or one that is not an absolute `https` URL (`http` is accepted only for `localhost`, `127.0.0.1` and `::1`), is refused today.

## Rotating a secret {#rotating-a-secret}

Choose **Rotate secret** in the row's menu. Set **Overlap (hours)**, how long the current secret
keeps working (0 to 168, 24 by default), and confirm. The console shows the new secret once.

During the overlap both secrets work, so you can deploy the new one without downtime. When the
overlap ends, the old secret stops working. An account never has more than two working secrets:
rotating again during an overlap stops the oldest one at once. An overlap of 0 stops the current
secret immediately, which is what to do when a secret has leaked.

## Disabling and deleting {#disabling-and-deleting}

**Disable** stops the account obtaining new tokens, after you confirm; **Enable** lets it again. **Delete** removes
the account and all its secrets. Its token can be reused for a new account, which gets a new client
ID, so an old secret never works for it.

Neither recalls a token already issued: it stays valid until it expires, within 5 minutes. The
same is true of a change to the account's roles or scope.

A role held by a service account cannot be deleted until no account (and no member) holds it.

## The audit log {#the-audit-log}

What an account does is recorded under its own name, `service-account:<token>`, so the
[audit log](./audit.md) never attributes an integration's changes to a person. Each token it
obtains is recorded as a `service_account_token` event. Creating, changing and deleting accounts
is recorded under the administrator who did it. Failed attempts are not recorded.

## The API {#the-api}

The page is a view over the tenant's user-management API. For example, to create an account:

```graphql
mutation {
  createServiceAccount(request: { token: "ci-bot", name: "CI", roleTokens: ["viewer"] }) {
    clientId
    clientSecret
    tokenEndpoint
  }
}
```

`serviceAccounts`, `serviceAccount`, `setServiceAccountAccess`, `setServiceAccountEnabled`,
`rotateServiceAccountSecret` and `deleteServiceAccount` do the rest; the
[GraphQL API reference](../reference/graphql-api.md) describes each one.
