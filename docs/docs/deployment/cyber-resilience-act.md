---
sidebar_position: 15
title: Cyber Resilience Act
---

# Cyber Resilience Act {#cyber-resilience-act}

The Cyber Resilience Act (CRA) is [Regulation (EU) 2024/2847](https://eur-lex.europa.eu/eli/reg/2024/2847/oj/eng).
It sets security requirements for hardware and software that is sold in the European Union. This page
summarizes what it asks, what this project provides, and what you must do yourself if you sell a
product that contains DeviceChain.

:::warning This is not legal advice
This page is a summary by a software project, checked against the official sources on 1 January 2027. The
legal text decides. Ask a lawyer how the law applies to your product.
:::

## Dates {#dates}

| Date | What applies |
| --- | --- |
| 10 December 2024 | The regulation entered into force. |
| 11 June 2026 | The rules for the bodies that assess products (Chapter IV). |
| 11 September 2026 | The duty of manufacturers to report (Article 14). It also covers products that were placed on the market earlier. |
| 11 December 2027 | All other rules, including the reporting duties of open-source software stewards. |

A product that was placed on the market before 11 December 2027 comes under the other requirements only if it is
substantially modified from that date on (Article 69). The dates are in Article 71. The Commission
lists them in its [summary](https://digital-strategy.ec.europa.eu/en/policies/cra-summary) and on its page about
[reporting](https://digital-strategy.ec.europa.eu/en/policies/cra-reporting).

## Who has which duties {#roles}

The law gives different duties to different roles:

- A **manufacturer** places a product on the EU market under its own name or trademark, as a commercial
  activity. It has the full set of duties (Articles 13 and 14).
- An **open-source software steward** is a legal person, other than a manufacturer, that gives lasting support to the
  development of open-source software intended for commercial use. It has lighter duties (Article 24): a documented
  security policy, cooperation with the authorities, and reports of exploited vulnerabilities and severe incidents
  as far as it is involved. It may not affix the CE marking (recital 19).
- Someone who only **contributes** code to open-source software that is not under their responsibility has no duties under the CRA (recital 18).

Open-source software is covered only when it is made available on the market, that is, supplied in the course of a commercial activity.
Publishing it without making money from it is not such an activity (recital 18). See the Commission's page on
[open source](https://digital-strategy.ec.europa.eu/en/policies/cra-open-source) and its
[guidance](https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=OJ%3AC_202606013) with examples.

Pure cloud services are usually a matter for another law, the NIS 2 directive (EU) 2022/2555. A cloud service that
your own product needs in order to work can be part of that product (recitals 11 and 12).

### DeviceChain's position {#project-position}

DeviceChain is published under the Apache 2.0 license and is not sold. It has no CE marking and no EU declaration of conformity. This page makes no statement
about the legal role of anyone. Do not treat DeviceChain as a component that somebody else has already
assessed for you.

## What a manufacturer must do {#manufacturer}

In short, Articles 13 and 14 and Annexes I and II ask a manufacturer to:

1. Assess the security risks of the product, and keep the assessment up to date.
2. Design and build the product to the requirements in Annex I, Part I. Examples are a secure default
   configuration, protection against unauthorized access, encryption where it is relevant, security updates, and a way to delete data.
3. Take due care with components from others, including open-source software.
4. Handle vulnerabilities as Annex I, Part II asks: an SBOM, fixes without delay, regular tests, and a policy for
   coordinated disclosure.
5. Set a support period. It is at least five years, unless the product is expected to be used for a shorter time.
6. Write the technical documentation, have the conformity assessed, sign the EU declaration of conformity and affix the CE marking.
7. Give users the information in Annex II, including the contact for vulnerabilities and the end of the support period.
8. Report actively exploited vulnerabilities and severe incidents: an early warning within 24 hours, a notification within
   72 hours, and then a final report.

Some kinds of product, listed in Annexes III and IV, need a stricter assessment. Check whether yours is one of them.

## What this project provides {#project-provides}

These items can support your own work. None of them replaces it.

| Topic | What you can take from the project |
| --- | --- |
| SBOM | A signed SPDX file for each image, with [known limits](./supply-chain-evidence.md#limits). |
| Origin of the software | Signatures and build provenance. See [Supply-chain evidence](./supply-chain-evidence.md). |
| Disclosure policy and contact | The [security policy](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md) and a machine-readable contact. |
| Handling of vulnerabilities | Targets for answers and fixes. They are targets, not guarantees. See [Security process](./security-process.md). |
| Reports to authorities | The project's own procedure. See [Reporting duties](./security-process.md#cra). It covers the software that the project publishes, not your product. |
| Security updates | Patch releases, free of charge, within the [support window](./versioning-policy.md#support-window). |
| Security properties | The [Security model](../concepts/security-model.md), with its known gaps. |
| Secure setup | [Production hardening](./production-hardening.md). |
| Deletion of data | [Tenant deletion](./tenant-deletion.md). |
| Updates for devices | [Over-the-air updates](../concepts/over-the-air-updates.md), signed by default. |

## What an integrator must do {#integrator}

If you sell a product or a packaged solution that contains DeviceChain under your own name, expect to be its
manufacturer. Plan at least for these points:

- **The support period is yours.** DeviceChain supports its latest minor release, and the one before it for a
  limited time. That is much shorter than five years. You have to keep upgrading, or maintain the
  version you ship yourself.
- **Assess DeviceChain as a component.** Read its known gaps, test it in your setup, and record the result.
- **Cover the whole product.** Your SBOM and risk assessment also need your devices, your apps and the
  third-party components that are installed with DeviceChain.
- **Set up your own contact and reporting.** Your users report to you. You report to the authorities through the
  [single reporting platform](https://www.enisa.europa.eu/topics/product-security/vulnerability-services/eu-incident-response-and-cyber-crisis-management/cra-single-reporting-platform-srp/frequently-asked-questions).
- **Report vulnerabilities in components to their maintainers.** Article 13(6) requires it, and asks you to share a fix if you
  have made one. For DeviceChain, use the private route in the security policy.
- **Follow the advisories.** Watch the
  [security advisories](https://github.com/devicechain-io/devicechain/security/advisories) and releases, and pass the
  fixes on to your customers.
- **Be careful with changes.** A substantial modification of a product that is already on the market can make you its manufacturer (Articles 21 and 22).

If you only run DeviceChain for your own organization and do not supply it to others, you are not placing it on the market by doing so. Other laws, such
as national laws that implement NIS 2, can still apply to you.

## Related {#related}

- [Security process](./security-process.md)
- [Supply-chain evidence](./supply-chain-evidence.md)
- [Security questionnaire](./security-questionnaire.md)
