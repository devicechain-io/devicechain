---
sidebar_position: 13
title: Control mapping
---

# Control mapping {#control-mapping}

This page lists which DeviceChain functions can help you meet a control area of four security
standards, and what remains your work. Use it as a starting point for your own assessment.

:::warning This is not a claim of compliance
DeviceChain is open-source software under the Apache 2.0 license. Neither the project nor the product
holds a certificate, an audit report or an attestation for any standard on this page, and none is claimed.
A row says that a function exists. It does not say that the function is enough to meet the control.
:::

## How to read the tables {#how-to-read}

- **Reference** is the number of the control in the standard. The topic next to it is in our own words.
  Read the standard itself for the actual requirement.
- **What the product does** describes the current release. The link leads to the page with the details and limits.
- **Left to you** is the part that software cannot do, or that this software does not do.

You run DeviceChain on your own Kubernetes cluster. Physical security, staff, suppliers, the cluster, the
network and the storage are therefore yours in every row, and the tables do not repeat it. Control areas
with no row have no function in the product.

The accepted gaps of the product are in [What is not enforced yet](../concepts/security-model.md#accepted-gaps).
Read them together with this page.

## ISO/IEC 27001:2022, Annex A {#iso-27001}

ISO/IEC 27001 certifies the management system of an organization, not a product. Annex A lists the controls
that the organization selects from.

| Reference | What the product does | Left to you |
| --- | --- | --- |
| 5.15, 5.18 Access control and access rights | Roles carry permissions, and the API checks them on each call. A membership can be limited to a customer's data. Nobody can grant more than they hold. See [People and programs](../concepts/security-model.md#api-access). | Design the roles, review them regularly, and remove people who leave. |
| 5.16, 5.17 Identities and sign-in secrets | One identity per person, [single sign-on](../concepts/single-sign-on.md) with OpenID Connect, and passwords stored as one-way hashes. | Set rules for passwords. The product enforces no minimum length for account passwords. |
| 5.21 Supply chain | Signed images and charts, an SBOM per image, and build provenance. See [Supply-chain evidence](./supply-chain-evidence.md). | Verify what you deploy. Assess the third-party components that the installer adds. |
| 5.24 to 5.26 Incident management | Alerts, each with an entry in the [alert runbook](./alert-runbook.md). The project handles reports about the software through its [security process](./security-process.md). | Route alerts to a person. Write and practice your own incident plan. |
| 5.34 Personal data | Removal of a tenant's data, with a record of the result. See [Tenant deletion](./tenant-deletion.md). | Decide which personal data you process and on what legal basis. |
| 8.2 Privileged access | Operator rights are separate from tenant roles. A superuser who enters a tenant is recorded. See [Two-factor authentication](../concepts/security-model.md#two-factor). | Keep the number of superusers small. Restrict who can administer the cluster. |
| 8.3 Restriction of access to information | Every query on tenant data is limited to one tenant. A query without a tenant is refused. See [Tenants](../concepts/security-model.md#tenants). | Decide whether shared services are enough for you, or whether you need an instance of your own. |
| 8.5 Secure sign-in | Authenticator-app codes, recovery codes, a delay after failed attempts, and a per-tenant requirement for the second factor. See [Two-factor authentication](../guides/two-factor-authentication.md). | Turn the requirement on. There is no such setting for operators of the whole instance. |
| 8.8 Technical vulnerabilities | Dependency and code scans in CI, private reporting, and published advisories. See [Security process](./security-process.md). | Watch the advisories and upgrade. Scan the cluster and its nodes. |
| 8.9 Configuration management | A service refuses to start with an unknown or invalid configuration key. Settings are applied through `dcctl`. See [Tuning an instance](./tuning-an-instance.md). | Keep your values files under version control and review changes. |
| 8.10 Deletion of information | Tenant deletion across all stores, and an optional retention time for event data. | Choose the retention time. By default, event data is kept without a limit. |
| 8.13 Backup | Continuous archiving of both databases. See [Disaster recovery](./disaster-recovery.md). | Store backups outside the cluster, back up the object store, and test a restore. |
| 8.14 Redundancy | An installation with three brokers and three database servers per database. See [`--ha`](./bootstrap.md#ha). | Choose it at installation, and provide the nodes. The default has one of each. |
| 8.15, 8.16 Logging and monitoring | An [audit journal](../concepts/security-model.md#audit), structured logs, metrics and alerts. See [Observability](./observability.md). | Collect, keep and review the logs. |
| 8.20, 8.22 Network security and separation | Internal endpoints and metrics have ports of their own that no public route reaches. An optional network policy limits access to pods. See [Production hardening](./production-hardening.md). | Turn the network policy on. It is off by default. Protect the edge. |
| 8.24 Cryptography | TLS at the broker and at the edge, and AES-256-GCM for stored secrets. See [Secrets](../concepts/security-model.md#secrets). | Encrypt the volumes and the backup storage. Keep the root-key escrow safe. |
| 8.25, 8.28, 8.29 Secure development and testing | Required checks and review before a merge, static analysis, and tests that must fail on a planted defect. See [Security process](./security-process.md#ai-assisted-sdl). | Apply your own process to what you build on top. |
| 8.32 Change management | Release notes, an upgrade procedure, and a [policy](./versioning-policy.md) for what may change in which release. | Test and approve each upgrade. |

## SOC 2, Trust Services Criteria {#soc-2}

A SOC 2 report is written by an independent auditor about an organization that provides a service. The
DeviceChain project provides software and runs no service for you, so it has no such report. If you offer a service that runs on
DeviceChain, these functions can support your own audit.

| Reference | What the product does | Left to you |
| --- | --- | --- |
| CC6.1 Logical access | Signed tokens checked in every service, tenant isolation, and encryption of stored secrets. See [Security model](../concepts/security-model.md). | Protect the cluster, the databases and the root key. |
| CC6.2, CC6.3 Granting, changing and removing access | Invitations, roles, and memberships that can be disabled or removed. See [Members, roles and customer users](../user-guide/members-roles-and-customer-users.md). | Approve access, review it, and keep the evidence. |
| CC6.6 Threats from outside | Rate limits per tenant for device traffic, limits on failed sign-in, and a check on every outbound destination a tenant supplies. See [Governance](../concepts/governance.md). | Protect the public edge. The GraphQL API has no request limit per tenant. |
| CC6.7 Data in transit and removal of data | TLS for devices and for the public edge. Permissions decide who can read which data. | Use trusted certificates. Control who exports data. |
| CC6.8 Unauthorized software | Signed images, containers that do not run as root, and a read-only file system in the service containers. See [Supply-chain evidence](./supply-chain-evidence.md). | Refuse unsigned images when they are deployed. Protect the nodes against malware. |
| CC7.1, CC7.2 Detection of weaknesses and anomalies | Metrics and alerts, including one for a locked second factor. See [Observability](./observability.md). | Scan your environment. Watch the alerts. |
| CC7.3, CC7.4 Assessing and handling incidents | The audit journal shows who changed what. See [Audit](../user-guide/audit.md). | Run the incident process. |
| CC7.5 Recovery | A documented restore procedure. See [Disaster recovery](./disaster-recovery.md). | Practice it. |
| CC8.1 Change management | Versioned releases with notes. Detection rules are versioned and can be [reviewed](../guides/reviewing-a-rule-change.md) before they are published. | Record your own approvals. |
| A1.2, A1.3 Recovery infrastructure and tests | Continuous database archiving, and an installation with replicas. | Plan capacity, choose the backup location, and test the recovery. |
| C1.1, C1.2 Confidential information and its disposal | Tenant isolation, sealed secrets, and [tenant deletion](./tenant-deletion.md). | Classify the data. Delete backups when they are due. |

## IEC 62443-4-2 {#iec-62443}

IEC 62443-4-2 sets technical requirements for components of industrial automation systems, in several
security levels. DeviceChain has not been assessed against it, and this page names no security level. The table covers the platform,
not your devices. Requirements for embedded devices, hosts and network devices are not covered.

| Reference | What the product does | Left to you |
| --- | --- | --- |
| CR 1.1 Human users | Password, second factor or single sign-on. | Require the second factor or single sign-on. |
| CR 1.2 Devices and software | Each device signs in with its own password, token or certificate. Integrations use service accounts. See [Device credentials](../guides/device-credentials.md). | Give every device its own credential. |
| CR 1.3, CR 1.5 Accounts and authenticators | Accounts and credentials can be disabled, rotated and deleted. Secrets are shown once. | Rotate credentials on your own schedule. |
| CR 1.7 Password strength | Device passwords of fewer than 16 bytes are refused. Account passwords have no minimum length. | Enforce password rules through your identity provider. |
| CR 1.8, CR 1.9 Certificates | Device certificates are checked against a trust anchor that you add. Weak keys and SHA-1 are refused. See [Certificate identity](../concepts/device-certificates.md). | Run the certificate authority and protect its keys. |
| CR 1.11 Failed sign-in | Growing delays after failed passwords and codes. | Watch for attempts on operator accounts. |
| CR 2.1 Authorization | Permission checks on each API call. A device can use only its own subjects at the broker. | Assign the least rights that work. |
| CR 2.8, CR 6.1 Audit events and access to them | A journal of changes with the acting identity, a screen for the tenant, and CSV export. Reading data is not recorded there. | Export or collect the entries you must keep. |
| CR 2.9 Audit storage | The journal is not pruned automatically. | Watch the size of the database. |
| CR 2.10 Failure to write an audit entry | For the device registry, the change is not made if its entry cannot be written. A failed entry for a sign-in does not block the sign-in. See [Audit](../concepts/security-model.md#audit). | Watch the logs for failed sign-in entries. |
| CR 3.1, CR 4.1 Integrity and confidentiality of communication | TLS at the broker and at the public edge. Calls between services inside the cluster use HTTP without TLS. | Encrypt the cluster network if you need it. |
| CR 3.4 Integrity of software and information | Signed releases. Update files for devices are checked against a size and a digest, and by default must be signed. See [Over-the-air updates](../concepts/over-the-air-updates.md). | Verify the releases. Check the signature on the device. |
| CR 3.9 Protection of audit information | The product does not edit entries, except that it empties the names when a tenant is deleted. Entries are not signed. | Restrict direct access to the database. |
| CR 4.2 Removal of information | [Tenant deletion](./tenant-deletion.md). | Erase volumes, snapshots and backups. |
| CR 4.3 Cryptography | AES-256-GCM for secrets, RS256 for tokens, TLS in transit. No FIPS validation is claimed. | Check the algorithms against your own rules. |
| CR 6.2 Continuous monitoring | Metrics, alerts and structured logs. | Connect them to your monitoring. |
| CR 7.1 Denial of service | A limit on readings per tenant, a share of it per device on the broker, and limits on request size. See [Governance](../concepts/governance.md). | Protect the network edge. |
| CR 7.3, CR 7.4 Backup and recovery | Database archiving, encrypted root-key escrow, and a restore procedure. | Test the recovery. |
| CR 7.7 Least functionality | Optional services are installed only when you choose them. Developer tools and profiling are off by default. | Enable only what you use. |
| CR 7.8 Component inventory | An SBOM for each released image. | Keep an inventory of the whole system. |

## ETSI EN 303 645 {#etsi-en-303-645}

This standard is about consumer IoT devices. The manufacturer of the device meets it, not the platform. The references are
to [version 3.1.3](https://www.etsi.org/deliver/etsi_en/303600_303699/303645/03.01.03_60/en_303645v030103p.pdf),
which ETSI publishes free of charge. The platform can supply the following parts.

| Reference | What the product does | Left to you |
| --- | --- | --- |
| 5.1 No universal default passwords | Each device can have its own credential. A device can also [register itself](../guides/device-self-registration.md) once with a shared secret and then choose its own. | Passwords on the device itself. Protect the shared secret: whoever has it can register devices that are not registered yet. |
| 5.2 Reports of vulnerabilities | A policy and a contact for DeviceChain itself. | A policy and a contact for your product. |
| 5.3 Keeping software updated | Signed update files, staged rollouts and a status per device, over MQTT. See [Over-the-air updates](../concepts/over-the-air-updates.md). | The update function on the device, timely updates, and a published support period. |
| 5.4 Secure storage of security parameters | The platform keeps device passwords and tokens only as keyed digests. | Secure storage on the device. |
| 5.5 Secure communication | TLS for MQTT, and device certificates. | The TLS settings and certificate checks on the device. |
| 5.6 Small attack surface | Over MQTT and HTTPS the device opens the connection, so it needs no open port for the platform. | Interfaces, services and debug ports of the device. |
| 5.7 Software integrity | The signature of an update file is passed to the device. | Secure boot and the check of the signature. |
| 5.8 Personal data | Encryption in transit, and a separate permission for positions. | Information for users about sensors and data. |
| 5.9 Outages | The broker keeps messages while a service is down, within [limits](../concepts/security-model.md#accepted-gaps). The [edge agent](./edge-services.md) buffers data at a site. | Local operation of the device without a network. |
| 5.10 Telemetry data | Detection rules can look for unusual values and for devices that stop reporting. See [Event processing](../concepts/event-processing.md). | Write rules that fit your product. |
| 5.11 Deleting user data | Deleting a device removes its latest state and credentials but keeps its event history. Deleting the tenant erases the data in the live stores. | A function for your users, and deletion on the device. |
| 5.13 Checking input | Messages that cannot be decoded are refused and recorded. Declared metrics have a type. | Checks on the device and in your apps. |

Sections 5.12 (installation and maintenance) and 6 (data protection for consumer IoT) have no row: they concern your device and your organization.

## Sources for the numbers {#sources}

The control numbers were checked against these public documents:

- the public table of contents of [ISO/IEC 27002:2022](https://www.iso.org/standard/75652.html), whose numbering Annex A uses
- the public [table of contents of ISA/IEC 62443-4-2](https://www.isa.org/documents/d/isa-public/isa-62443-4-2-toc)
- the full text of ETSI EN 303 645
- public lists of the Trust Services Criteria. The criteria themselves are available from the
  [AICPA](https://www.aicpa-cima.com/resources/download/2017-trust-services-criteria-with-revised-points-of-focus-2022).

The full text of the ISO, IEC and AICPA documents was not used.

## Related {#related}

- [Security questionnaire](./security-questionnaire.md)
- [Supply-chain evidence](./supply-chain-evidence.md)
- [Cyber Resilience Act](./cyber-resilience-act.md)
