---
title: 预配置与信任锚
sidebar_position: 12.5
---

import GuideShot from '@site/src/components/GuideShot';

# 预配置与信任锚 {#provisioning-and-trust-anchors}

本章面向**租户管理员**，介绍如何在不逐台创建、配置设备的前提下，把成批设备接入 DeviceChain。内容涉及侧边栏 **Connect**（连接）下和设备页面上的三项功能：

- **Provisioning profiles**（预配置文件）：设备群自行注册所用的共享入口。
- **Trust anchors**（信任锚）：你的租户信任的、用来为设备证书担保的证书颁发机构。
- **证书凭据**：设备使用客户端证书而不是令牌或密码登录。

这两个页面需要 `device:read` 权限才能打开，需要 `device:write` 权限才能做出任何更改。仅限于租户部分客户或分组的成员看不到它们。

:::note 目前已提供的部分
证书认证分阶段推出。在控制台中，你可以创建信任锚、为设备添加证书凭据，并创建证书预配置文件。证书已登记为凭据的设备，可以用它连接 MQTT 代理。证书链到某个证书预配置文件信任锚的设备，会在首次连接时自行注册。可在控制台或通过 GraphQL 启用证书原地续期。参见[目前证书方面可用的功能](#certificates-today)。
:::

## 预配置文件 {#provisioning-profiles}

**预配置文件**（provisioning profile）让设备群自行注册。每台设备出厂时带有同一组密钥和机密，第一次通电时自行报到，你无需先创建每一台设备。本章讲控制台一侧。固件如何发出请求、会收到什么应答，参见[设备自注册](/guides/device-self-registration)。

打开 **Connect → Provisioning profiles**。列表显示每个预配置文件的名称、ID、设备类型和策略，它已注册的设备数（若设有上限则与上限对比），以及状态，其中**已禁用**、**已过期**或标有 **Rotate required**（需要轮换）的预配置文件会带徽标。

### 创建预配置文件 {#creating-a-profile}

选择 **New provisioning profile**（新建预配置文件），然后填写：

- **Name**（名称）和 **Description**（描述），与其他实体相同。
- **Authenticates by**（认证方式）：**Shared secret**（共享机密）或 **Certificate**（证书）（参见[证书预配置文件](#certificate-profiles)）。创建预配置文件时选定。
- **Provision key**（预配置密钥，仅共享机密）：设备注册时使用的公开名称。它在租户内唯一，并按输入原样保存。它不是机密。
- **Device type**（设备类型）：配置文件创建或接管的所有设备的类型。
- **Strategy**（策略）：选择 **Allow new devices**（允许新设备）可让未知设备注册。选择 **Only pre-registered devices**（仅限预先注册的设备）会拒绝未知设备。使用共享密钥的配置文件可以接管你为它预先创建的设备。如果你已创建设备且设备使用证书，请手动添加证书。
- **Device limit**（设备上限）：此预配置文件最多可注册的设备数。留空表示不设上限。调低它只会拒绝后续注册，不会删除任何东西。
- **Expires**（过期时间）：此时间之后，预配置文件拒绝新的注册。已注册的设备不受影响。留空表示永不过期。
- **Accepting registrations**（接受注册）：关闭后立即拒绝新的注册。

选择 **Create provisioning profile**。对于共享机密的预配置文件，接下来会出现对话框 **Copy the provision secret now**（立即复制预配置机密），其中显示预配置密钥和服务器生成的机密。**机密只显示一次。**平台只保存单向摘要，因此无法再次显示；如果丢失，请轮换。把密钥和机密烧录到设备群的固件中。

### 跟踪预配置文件 {#following-a-profile}

选择一个预配置文件即可打开。**Registration**（注册）面板统计 **Registered devices**（已注册设备，即持有该预配置文件所签发凭据的设备，含已吊销的）和 **Devices expected for this profile**（预期归于此预配置文件的设备，即为它创建但不一定已注册的设备）。**View devices** 会打开按这两类之一筛选的设备列表。

在预配置文件页面上你还可以：

- **Rotate secret**（轮换机密）：替换机密。旧机密立即失效，没有重叠期，新机密只显示一次。已注册的设备保留其凭据。如果某个预配置文件的机密是在平台开始生成机密之前选定的，它会被标为 **Rotate required**，在你轮换之前拒绝所有注册。
- **Revoke devices**（吊销设备）：禁用通过该预配置文件注册的设备的凭据，并终止其在线连接。在你重置每台设备的预配置之前，它们都会被拒绝。如果机密可能已经泄露，请这样做，并同时轮换机密。
- **Delete**（删除）：只要仍有设备持有该预配置文件签发的凭据，就会被拒绝。请先吊销这些设备，然后重置其预配置或删除它们。

### 预期设备 {#expecting-a-device}

使用共享密钥的配置文件只能接管你为它预留的设备。创建设备时，在设备表单中设置 **Expected provisioning profile**（预期的预配置文件）；该选项会列出与设备类型匹配的预配置文件。它只能在创建设备时设置。原因以及 CSV 和 API 中的对应方式，参见[预先标记](/guides/device-self-registration#earmarking)。

设备页面会显示它是如何进入平台的，并提供 **Reset provisioning**（重置预配置）。可用它让已被吊销的设备，或丢失了凭据的设备重新注册。

## 信任锚 {#trust-anchors}

**信任锚**（trust anchor）是一份证书颁发机构（CA）证书。只有证书链通向你已登记的某个信任锚时，设备证书才会被接受。打开 **Connect → Trust anchors**。列表显示每个信任锚的主体、过期时间，以及有多少凭据和预配置文件在使用它，已禁用、已过期或 **Expires in N d**（N 天后过期）的信任锚会带徽标。

<GuideShot id="trust-anchors-list" alt="Trust anchors（信任锚）页面。描述说明这些是本租户信任的、用来为其设备的客户端证书担保的证书颁发机构。右上角有 New trust anchor 按钮。表格只有一行：Acme device CA，ID acme-device-ca，主体 CN=Acme Device CA,O=Acme Properties，一个过期日期，In use 为“Credentials 0 · Profiles 0”，以及绿色的 Enabled 徽标。" />

### 添加信任锚 {#adding-an-anchor}

选择 **New trust anchor**（新建信任锚），为它设置 ID 和名称，并提供 **CA certificate (PEM)**（CA 证书）：粘贴文本，或选择文件。

- 只提供一份证书。它可以是根证书，也可以是中间证书（如果你只想信任某一个子 CA）。
- 只提供证书，**绝不要提供私钥**。表单会拒绝包含私钥的文本。
- 证书之后无法更改。另一个 CA 就是另一个信任锚。

一个租户最多可以有 32 个信任锚。如果服务器拒绝了证书，表单会用一句话说明原因，例如它不是证书。

### 查看、禁用和删除信任锚 {#managing-an-anchor}

选择一个信任锚，可以看到它的 SHA-256 指纹、主体、颁发者、有效期，以及 **In use**（使用中）面板，其中给出指向它的凭据数和预配置文件数。

- **Disable**（禁用）会停止信任该信任锚。控制台会先给出警告：证书链通向它的所有设备都会停止认证并被**立即断开**，在你重新启用该信任锚之前无法重新连接。
- **Enable**（启用）则撤销上述操作。
- **Delete**（删除）在仍有凭据或预配置文件指向该信任锚时会被拒绝。控制台会说明具体数量。请先移除这些引用或改指其他信任锚，或者禁用该信任锚以停止信任它。

## 设备上的证书凭据 {#certificate-credentials}

设备可以持有一种证书类型的凭据。打开设备，再打开其 **Credentials** 部分（参见[凭据](/user-guide/devices#credentials)）。在 **Type** 中选择 **X.509 certificate**（X.509 证书），然后：

1. 粘贴 **Device certificate (PEM)**（设备证书）。这是设备自己的证书，后面可以附上把它连到信任锚的中间证书。只能是证书，绝不能是私钥。
2. 选择证书链必须到达的 **Trust anchor**（信任锚）。只会提供已启用且未过期的信任锚。
3. 选择 **Add certificate credential**（添加证书凭据）。

平台会立即验证证书链，并拒绝证书链无法完成认证的证书。随后它计算证书的 **SHA-256 pin**（指纹），将其作为凭据的 id，并以 **Certificate pinned**（证书已固定）的形式回显，同时给出通用名称和有效期截止日期。该 pin 是公开的；它用于标识证书，不是机密。

该部分的每一行显示通用名称、pin、信任锚，以及证书及其证书链中最早的过期时间，临近或已过期时会加以标记。一台设备最多可以持有**三个**证书凭据；在你尝试添加第四个之前，控制台就会提示这一点。没有信任锚的证书凭据无法完成认证；请移除后重新添加。

## 证书预配置文件 {#certificate-profiles}

**Authenticates by** 为 **Certificate** 的预配置文件指定的是一个信任锚，而不是机密。没有需要签发、显示或轮换的内容。设备的 ID 由其证书派生：`pv-`、证书通用名称的可读形式，以及该名称的短哈希。计算方法见[客户端 ID](../guides/device-x509.md#client-id)。通用名称就是设备的外部 id。

在你为这种预配置文件预期设备时，这条规则会体现出来。在设备表单中，把 **External id**（外部 id）设为证书的通用名称，并把 ID 设为派生出的值；其他 ID 会被拒绝。通过 API 创建时可以省略 ID。为证书预配置文件预期的设备之后不能更改外部 id。一个租户最多可以有八个证书预配置文件。

打开证书预配置文件，找到**证书续期**。拥有 `device:write` 权限的成员可以使用
**保存续期设置**更改策略。

- **允许现有设备就地续期证书**默认关闭。
- **宽限期**默认为零。可按小时或天输入，最长七天，保存时换算为整秒。允许在旧证书过期后的这段时间内续期。宽限期绝不会延长证书可用于身份验证的时间。
- **替换证书首次成功连接时停用旧证书。** 默认关闭。关闭此选项并沿用原密钥时，旧证书按原定时间到期。如果你更换密钥，新证书首次成功连接时，旧证书一定会停用。

如需了解替换证书的要求以及启用 OCSP 的信任锚所受的限制，请参阅
[原地续期证书](../guides/device-x509.md#renewal)。

## 目前证书方面可用的功能 {#certificates-today}

- **已登记的证书可以连接。**设备通过 TLS 连接 MQTT 代理，并出示其客户端证书。其 MQTT 用户名为 `{tenant}:@x509`，不带密码，客户端 id 是平台分配给该设备的 id。平台查找证书的 pin，在每次连接时按凭据的信任锚检查证书链，并让会话最迟在证书链中最早的过期时间结束。禁用凭据、信任锚或设备，都会让下一次连接被拒绝。
- **首次连接时注册已可用。**没有任何凭据固定、且链到某个已启用的证书预配置文件（策略为 **Allow new devices**）的信任锚的证书，会创建设备并把证书固定到它上面。设备 ID 由其通用名称派生，因此客户端 id 可以根据证书计算出来。如果一张证书链到多个预配置文件的信任锚，信任锚离证书最近的预配置文件胜出，并列则被拒绝。步骤和客户端 id 规则见[使用证书连接设备](/guides/device-x509#registration)。
- **现有设备。** 对于按常规流程预先创建的设备，或已重置预配置的设备，请手动添加证书凭据。符合条件的证书设备可以在[证书重置](../concepts/device-certificates.md#certificate-reset-and-recovery)后，使用原有设备记录重新注册。要接受符合条件的替换证书，请为预配置文件启用[原地续期](../guides/device-x509.md#renewal)。也可以在旧证书到期前手动固定新证书。
- **需要 DeviceChain 的代理。**默认代理会向每台设备请求客户端证书。回退到上游代理镜像的实例，仍可服务令牌和密码设备，但会拒绝证书设备。参见[版本与升级](/deployment/releases-and-upgrades)。
- **监控。**`DeviceX509ChainFailuresSustained` 及相关告警在[可观测性](/deployment/observability)中说明。

## 相关内容

- [设备自注册](/guides/device-self-registration)：固件一侧、错误代码，以及机密泄露后的恢复。
- [设备凭据](/guides/device-credentials)
- [设备](/user-guide/devices)：设备页面及其 Credentials 部分。
- [入站集成](/user-guide/inbound-integrations)：本身不是设备的发送方。
- [审计](/user-guide/audit)：注册和凭据变更都会被记录。
