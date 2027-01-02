---
sidebar_position: 16
title: Security questionnaire
---

# Security questionnaire {#security-questionnaire}

This page answers the questions that a security or purchasing team usually asks about a product. The
answers include what DeviceChain does not do and what you must do as the operator. They describe the
current release with its default settings, unless the answer says otherwise.

## Before you read {#before-you-read}

DeviceChain is open-source software under the Apache 2.0 license. You install it on your own Kubernetes
cluster. The project does not host it for you and has no access to your instance. Many questions in a
questionnaire for cloud services therefore concern **you**, or the company that runs DeviceChain for you, and not the project.

## Company and assurance {#assurance}

| No. | Question | Answer |
| --- | --- | --- |
| 1 | Is there a certificate, such as ISO 27001 or SOC 2? | **No.** There is no certificate and no audit report for the project or the product. The [control mapping](./security-control-mapping.md) shows which functions can support your own certification. |
| 2 | Is there a report of an external penetration test? | **No.** None has been published. See [What is not enforced yet](../concepts/security-model.md#accepted-gaps). |
| 3 | What can we check ourselves? | The source code is public, and each release carries signatures, SBOMs and build provenance. See [Supply-chain evidence](./supply-chain-evidence.md). An [OpenSSF Scorecard](https://scorecard.dev/viewer/?uri=github.com/devicechain-io/devicechain) result is published. |
| 4 | Is there a warranty or a guaranteed response time? | **No.** The [license](https://github.com/devicechain-io/devicechain/blob/main/LICENSE) provides the software without a warranty. The [security policy](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md) gives targets for security reports, not guarantees. |

## Data location and privacy {#data}

| No. | Question | Answer |
| --- | --- | --- |
| 5 | Where is our data stored? | In the databases, the message broker and the object store of your installation. You choose the cluster, the region and the backup location. |
| 6 | Does the product send data to the vendor? | **No.** The services, the console and `dcctl` report no usage or telemetry to the project. The telemetry of the TimescaleDB extension is turned off. This documentation site counts visits; that is separate from the product. |
| 7 | Does the product contact other outside systems? | Yes, in these cases. The cluster downloads images from public registries. By default, maps load their tiles from OpenStreetMap in the user's browser; you can [set another source](../concepts/basemaps.md). Connectors, notifications, sign-in providers, AI providers and checks for revoked device certificates contact other systems only when you set them up. |
| 8 | Which subprocessors are used? | The project uses none for your data, because it does not receive your data. Your own hosting, mail, map or AI providers can be subprocessors of yours. |
| 9 | Which personal data does the product hold? | Email addresses and optional names of users, sign-in records and the names in the audit journal. Positions and readings of devices can also be personal data. What you store about your customers is up to you. |
| 10 | How long is data kept? | Event data is kept without a limit by default. You can set a retention time, and a different one for positions. The audit journal is not pruned automatically. |
| 11 | How is data deleted? | Deleting a tenant erases its data in all live stores and records the result. The erasure is confirmed after at least five minutes of clean checks; the whole process takes at least 12 hours by default. Copies in backups remain until the backups expire. See [Tenant deletion](./tenant-deletion.md). Deleting one device keeps its event history. |
| 12 | Can we take our data out? | Yes. The databases are PostgreSQL. You can read event data with [SQL](../guides/sql-and-bi-access.md), use the [GraphQL API](../reference/graphql-api.md), and export lists as CSV in the console. |

## Encryption {#encryption}

| No. | Question | Answer |
| --- | --- | --- |
| 13 | Is data encrypted in transit? | **Partly.** TLS protects device connections to the broker, the connections of the services to the broker, and the public web address. Calls between services inside the cluster use HTTP without TLS. Database connections use TLS when the server offers it, but do not insist on it. If you need encryption everywhere in the cluster, add it at the network level. |
| 14 | Is data encrypted at rest? | **Partly.** Stored secrets are encrypted with AES-256-GCM. Device passwords and tokens are stored only as keyed digests, and account passwords as bcrypt hashes. The product does not encrypt other data, such as readings, device records and backups. Use encrypted volumes and encrypted backup storage. |
| 15 | How are keys managed? | One root key per instance wraps the keys of the stored secrets. It is kept in a Kubernetes Secret. An external key service is not supported yet, and the root key cannot be changed in place. See [Disaster recovery](./disaster-recovery.md#replace-root-key). |
| 16 | Is the cryptography validated under FIPS 140? | **No** such validation is claimed. |

## Tenants and access {#access}

| No. | Question | Answer |
| --- | --- | --- |
| 17 | How are tenants separated? | In software, within shared services and databases. Every query on tenant data is limited to one tenant, and a query without a tenant is refused. At the broker, each device can use only its own subjects. The database itself does not enforce the separation. If you need a stronger separation, run one instance per customer. See [Multi-tenancy](../concepts/multi-tenancy.md). |
| 18 | How do users sign in? | With a password, or through your identity provider with OpenID Connect. SAML 2.0 is available as a Preview, off by default. A tenant can require single sign-on. See [Single sign-on](../concepts/single-sign-on.md). |
| 19 | Is there multi-factor authentication? | Yes, with an authenticator app and recovery codes. A tenant can require it. There is no setting yet that requires it for operators of the whole instance. |
| 20 | Are there rules for passwords? | **No** minimum length or complexity is enforced for account passwords. Failed attempts are slowed down with growing delays. For stricter rules, use your identity provider. |
| 21 | How are permissions managed? | By roles. The API checks permissions on each call. A member can be limited to the data of certain customers or groups, and nobody can grant more than they hold. See [Members, roles and customer users](../user-guide/members-roles-and-customer-users.md). |
| 22 | How fast does access end when it is withdrawn? | At the next refresh of the session, at most 15 minutes later by default. |
| 23 | How do devices sign in? | With a password, a token or a client certificate of their own. An event from a device without a valid credential is not accepted by default. See [Device credentials](../guides/device-credentials.md). |
| 24 | How do other systems sign in? | With [service accounts](../user-guide/service-accounts.md), which receive access tokens that are valid for five minutes. |

## Logging and monitoring {#logging}

| No. | Question | Answer |
| --- | --- | --- |
| 25 | Is there an audit trail? | Yes. Create, update and delete operations on tenant data are recorded with the acting identity, and so are sign-ins. Reading data is not recorded there; the tool calls of AI assistants are written to a log of their own. See [Audit](../user-guide/audit.md). |
| 26 | Can the audit trail be changed? | The product does not edit entries, except that it empties the names when a tenant is deleted. The entries are rows in the database and are not signed. Someone with direct write access to the database could change them. |
| 27 | Can we send logs to our own system? | Services write structured JSON logs to the standard error output. Your log collector can read them there. The product has no log store of its own. |
| 28 | Do logs contain secrets? | The configuration of a service is never logged, and database statements are logged without their values. An error message from the database can quote a rejected value. See [Logs](./observability.md#logs). |
| 29 | Is there monitoring? | Yes. Metrics and alerts for Prometheus are included, with an [alert runbook](./alert-runbook.md). Nobody is notified until you set a receiver. |

## Backup and availability {#availability}

| No. | Question | Answer |
| --- | --- | --- |
| 30 | Are there backups? | Yes, both databases are archived continuously. The default recovery window is 30 days for core data and 7 days for event data. By default, the backups are stored in the same cluster. Set a location outside it for production. The object store needs a backup of its own. |
| 31 | Which recovery times are guaranteed? | **None.** They depend on your installation. Practice the [documented procedure](./disaster-recovery.md) and measure. |
| 32 | Is high availability possible? | Yes. The [`--ha`](./bootstrap.md#ha) option runs three brokers and three servers per database. It survives the loss of one node. It is not the default. |

## Vulnerabilities and development {#development}

| No. | Question | Answer |
| --- | --- | --- |
| 33 | How do we report a vulnerability? | Privately, as described in the [security policy](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md). |
| 34 | How are vulnerabilities found? | CI scans the Go code for known vulnerabilities that it can reach, runs static analysis on the Go and web code, and checks new dependencies in each pull request. |
| 35 | How are we informed, and how do we get fixes? | Through [GitHub security advisories](https://github.com/devicechain-io/devicechain/security/advisories) and patch releases. Subscribe to them. You install the updates yourself. |
| 36 | Which versions receive fixes? | The latest minor release, and the one before it for High and Critical findings during 90 days. See [Support window](./versioning-policy.md#support-window). |
| 37 | How are changes to the code controlled? | The main branch is protected. Changes come through pull requests with required checks. See [Security process](./security-process.md). |
| 38 | Is AI used in development? | Yes. AI agents write code, documentation and reviews. They cannot sign or publish a release. See [AI-assisted development](./security-process.md#ai-assisted-sdl). |

## AI functions in the product {#ai}

| No. | Question | Answer |
| --- | --- | --- |
| 39 | Does the product use AI on our data? | Not by default. The AI service is optional. It helps to write rules and to set up a solution, and it does not take part in processing events. |
| 40 | Which data goes to an AI provider? | For a rule draft: the description that the user types and the list of metrics of the device profile. For a solution draft (Preview): only the text that the user types. The operator chooses the provider, which can be a model on your own servers. Each tenant must be opted in first. See [AI-assisted authoring](../concepts/ai-authoring.md). |
| 41 | Can an AI assistant operate the platform? | Only if you install the optional [MCP server](../concepts/mcp.md). The assistant has the rights of its user at most. It can read, and if you allow it, propose actions that a person must approve. |

## Network {#network}

| No. | Question | Answer |
| --- | --- | --- |
| 42 | Which ports are public? | The web address of the instance, and the TLS port for MQTT (8883) if you expose it. Optional device services, such as LwM2M, have ports of their own. Metrics, health checks and internal endpoints have no public route. See [Production hardening](./production-hardening.md). |
| 43 | Can a tenant reach our internal network through the product? | Webhooks, mail and connectors refuse private, loopback and cloud-metadata addresses, unless the operator permits them. See [Outbound traffic](../concepts/security-model.md#egress). |
| 44 | How are the containers secured? | The services run without root rights, with a read-only file system and without extra privileges. A network policy is available but is off by default. |

## Related {#related}

- [Security model](../concepts/security-model.md)
- [Control mapping](./security-control-mapping.md)
- [Cyber Resilience Act](./cyber-resilience-act.md)
