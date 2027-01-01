---
sidebar_position: 15
title: 《网络弹性法案》
---

# 《网络弹性法案》 {#cyber-resilience-act}

《网络弹性法案》（CRA）即[欧盟第 2024/2847 号条例](https://eur-lex.europa.eu/eli/reg/2024/2847/oj/eng)。它为在欧盟销售的硬件和软件规定了安全要求。本页概述它的要求、本项目提供什么，以及如果你销售包含 DeviceChain 的产品，必须自己做什么。

:::warning 这不是法律意见
本页是一个软件项目所写的摘要，已于 2027 年 1 月 1 日对照官方来源核对。一切以法律文本为准。请向律师咨询该法律如何适用于你的产品。
:::

## 日期 {#dates}

| 日期 | 适用内容 |
| --- | --- |
| 2024 年 12 月 10 日 | 条例生效。 |
| 2026 年 6 月 11 日 | 关于产品评估机构的规则（第四章）。 |
| 2026 年 9 月 11 日 | 制造商的报告义务（第 14 条）。它也涵盖更早投放市场的产品。 |
| 2027 年 12 月 11 日 | 所有其他规则，包括开源软件管理者的报告义务。 |

在 2027 年 12 月 11 日之前投放市场的产品，只有从该日起发生实质性修改时，才受其他要求约束（第 69 条）。这些日期见第 71 条。欧盟委员会在其[摘要](https://digital-strategy.ec.europa.eu/en/policies/cra-summary)和关于[报告](https://digital-strategy.ec.europa.eu/en/policies/cra-reporting)的页面中列出了它们。

## 谁承担哪些义务 {#roles}

该法律为不同角色规定了不同的义务：

- **制造商**在商业活动中以自己的名称或商标将产品投放欧盟市场。它承担全部义务（第 13 条和第 14 条）。
- **开源软件管理者**是制造商以外的法人，为面向商业用途的开源软件的开发提供持续支持。它的义务较轻（第 24 条）：成文的安全策略、与主管机构合作，以及在其参与的范围内报告被利用的漏洞和严重事件。它不得加贴 CE 标志（序言第 19 段）。
- 仅向不由自己负责的开源软件**贡献**代码的人，在 CRA 下没有义务（序言第 18 段）。

开源软件只有在市场上提供时，即在商业活动中供应时，才受该法律约束。发布它而不从中获利，不属于这类活动（序言第 18 段）。参见欧盟委员会关于[开源](https://digital-strategy.ec.europa.eu/en/policies/cra-open-source)的页面及其附有示例的[指南](https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=OJ%3AC_202606013)。

纯云服务通常由另一部法律管辖，即 NIS 2 指令 (EU) 2022/2555。如果你自己的产品需要某个云服务才能工作，该云服务可以是产品的一部分（序言第 11 和 12 段）。

### DeviceChain 的情况 {#project-position}

DeviceChain 以 Apache 2.0 许可证发布，不出售。它没有 CE 标志，也没有欧盟符合性声明。本页不对任何人的法律角色作出陈述。请不要把 DeviceChain 当作已由他人替你评估过的组件。

## 制造商必须做什么 {#manufacturer}

简而言之，第 13 条、第 14 条以及附件一和附件二要求制造商：

1. 评估产品的安全风险，并保持评估为最新。
2. 按附件一第一部分的要求设计和构建产品。例如：安全的默认配置、防止未经授权的访问、在相关时加密、安全更新，以及删除数据的方法。
3. 对来自他人的组件（包括开源软件）尽到应有的谨慎。
4. 按附件一第二部分的要求处理漏洞：SBOM、及时修复、定期测试，以及协调披露策略。
5. 设定支持期。除非预计产品的使用时间更短，否则至少为五年。
6. 编写技术文档，完成符合性评估，签署欧盟符合性声明，并加贴 CE 标志。
7. 向用户提供附件二中的信息，包括漏洞联系方式和支持期的结束日期。
8. 报告被积极利用的漏洞和严重事件：24 小时内预警，72 小时内通报，之后提交最终报告。

附件三和附件四所列的某些产品类别需要更严格的评估。请检查你的产品是否属于其中之一。

## 本项目提供什么 {#project-provides}

这些内容可以支持你自己的工作，但都不能取代它。

| 主题 | 你可以从项目中获得什么 |
| --- | --- |
| SBOM | 每个镜像一份已签名的 SPDX 文件，附有[已知限制](./supply-chain-evidence.md#limits)。 |
| 软件来源 | 签名和构建溯源。参见[供应链证据](./supply-chain-evidence.md)。 |
| 披露策略和联系方式 | [安全策略](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md)和机器可读的联系方式。 |
| 漏洞处理 | 答复和修复的目标。它们是目标，不是保证。参见[安全流程](./security-process.md)。 |
| 向主管机构报告 | 项目自己的流程。参见[报告义务](./security-process.md#cra)。它涵盖项目发布的软件，不涵盖你的产品。 |
| 安全更新 | [支持窗口](./versioning-policy.md#support-window)内免费提供的补丁版本。 |
| 安全特性 | [安全模型](../concepts/security-model.md)，包括已知的不足。 |
| 安全设置 | [生产环境加固](./production-hardening.md)。 |
| 数据删除 | [租户删除](./tenant-deletion.md)。 |
| 设备更新 | [空中（OTA）更新](../concepts/over-the-air-updates.md)，默认要求签名。 |

## 集成商必须做什么 {#integrator}

如果你以自己的名称销售包含 DeviceChain 的产品或打包解决方案，请预期自己就是它的制造商。至少要为以下几点做好计划：

- **支持期由你负责。**DeviceChain 支持其最新的次要版本，并在有限时间内支持前一个次要版本。这远短于五年。你必须持续升级，或自行维护你交付的版本。
- **把 DeviceChain 作为组件进行评估。**阅读它的已知不足，在你的环境中测试，并记录结果。
- **覆盖整个产品。**你的 SBOM 和风险评估还需要包括你的设备、你的应用，以及随 DeviceChain 一起安装的第三方组件。
- **建立自己的联系方式和报告流程。**你的用户向你报告。你通过[单一报告平台](https://www.enisa.europa.eu/topics/product-security/vulnerability-services/eu-incident-response-and-cyber-crisis-management/cra-single-reporting-platform-srp/frequently-asked-questions)向主管机构报告。
- **向组件的维护者报告组件中的漏洞。**第 13(6) 条要求这样做，并要求你在已制作修复时分享它。对于 DeviceChain，请使用安全策略中的私密渠道。
- **关注公告。**留意[安全公告](https://github.com/devicechain-io/devicechain/security/advisories)和新版本，并把修复传递给你的客户。
- **谨慎对待变更。**对已在市场上的产品进行实质性修改，可能使你成为它的制造商（第 21 条和第 22 条）。

如果你只为自己的组织运行 DeviceChain，而不向他人供应，你并没有因此将它投放市场。其他法律，例如实施 NIS 2 的各国法律，仍可能适用于你。

## 相关文档 {#related}

- [安全流程](./security-process.md)
- [供应链证据](./supply-chain-evidence.md)
- [安全问卷](./security-questionnaire.md)
