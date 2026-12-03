---
title: API explorer
sidebar_position: 12.8
---

# API explorer {#api-explorer}

The **API Explorer** page runs a GraphQL query or mutation against one area of your instance, with your own sign-in. Use it to try a call before you write it into a script or an integration, or to read something the console has no screen for. This chapter is for members and operators who work with the API.

## Open the page {#open}

Choose **Connect → API Explorer** in the sidebar. It is offered to every member who can read the device registry. The page itself grants nothing: each area checks every request it receives against your role, exactly as it does for the rest of the console.

## Choose an area {#area}

Each functional area of DeviceChain serves its own API. Choose one in **Area**. The hint under the picker says which sign-in the area takes:

- **Tenant access token**: the ordinary areas. Requests run as you, in your current tenant, with the authorities your role grants.
- **Identity token, operators only**: the instance administration areas. They accept only an operator's sign-in.

If the area is not deployed on your installation, the page says so and does not send anything.

## Write and check a document {#write}

Type the query or mutation in **Document**. Press **Ctrl+Space** to see what can go at the cursor: the fields of the selection you are in, the arguments of a field, the values of an enumeration, or a type name. Use the arrow keys and **Enter** or **Tab** to insert a suggestion.

The suggestions and checks come from the published GraphQL schema of the area, the same one listed in the [GraphQL API reference](../reference/graphql-api.md), so they work even though introspection is turned off on your instance. The page never asks the server to describe its schema, and a document that does (`__schema` or `__type`) is not sent.

Under the editor, the page says whether the document matches the published schema, and lists each problem with its line and column. **Run** stays unavailable until the document is a single valid query or mutation. Subscriptions cannot be run here.

Put variables, if the document declares any, in **Variables (JSON)** as a JSON object.

## Run it {#run}

Select **Run**, or press **Ctrl+Enter** in the editor. The response appears under **Response**. When the area refuses the request, the page says why:

| Message | What it means |
| --- | --- |
| *refused this request: your role does not grant the authority it needs* | Your sign-in was accepted, but your role lacks the authority the operation names. Ask an administrator for the grant. |
| *did not accept your sign-in* | The area did not accept your session. Sign in again; for an operator area, sign in as an operator. |
| *could not be reached* | The area did not answer. Try again later, or tell your operator. |

A mutation run here changes your data exactly as the same call from any other client would.
