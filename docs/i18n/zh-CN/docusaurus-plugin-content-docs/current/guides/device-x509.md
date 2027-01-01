---
sidebar_position: 3.7
title: 使用证书连接设备
---

# 使用证书连接设备 {#connecting-with-a-certificate}

设备可以用 X.509 客户端证书而不是令牌或密码向平台消息代理认证。本指南带你从证书颁发机构（CA）一直走到设备发布第一个事件，并展示证书成为设备的两种方式：为已存在的设备创建的**固定凭据**，以及在设备首次连接时为其注册的**证书配置**。

平台如何决定信任一张证书，以及这种信任到哪里为止，见[证书身份](../concepts/device-certificates.md)。在围绕它规划设备群之前，请先阅读其中的[限制](../concepts/device-certificates.md#not-supported)：CRL 由你上传或从你配置的地址获取，从不使用证书内的地址，OCSP 是按信任锚配置的可选检查且默认关闭，带名称约束的 CA 会被拒绝。

:::note 状态
在平台消息代理上的 MQTT 中可用，也可用于[通过 HTTPS](#https) 发送事件（预览）。LwM2M 设备[也可以](../deployment/edge-services.md#lwm2m-certificates)使用证书（预览）。
:::

## 你需要什么 {#what-you-need}

- 一个你打算信任其证书的 CA，以及每台设备的证书。本指南用 `openssl` 生成一个一次性的 CA，让你可以试跑整个流程；生产环境请使用你自己的 PKI。
- 一个租户，以及管理设备的权限（`device:write`）。
- 实例 CA 证书，让设备可以验证消息代理，与[连接设备](./connecting-a-device.md#publishing-an-event)中相同。

## 生成测试 CA 和设备证书 {#mint}

设备证书必须带有**客户端认证**扩展密钥用途，且不能是 CA。设备在首次连接时注册，证书的通用名称（CN）就会成为设备的外部 ID。请使用序列号或你希望用来标识设备的其他 ID。为已有设备固定证书时，设备保留原来的外部 ID。

```bash
# A CA: a P-256 key and a self-signed certificate that may sign certificates.
openssl ecparam -name prime256v1 -genkey -noout -out ca.key
openssl req -x509 -new -key ca.key -sha256 -days 3650 -subj "/CN=Acme Device CA" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out ca.crt

# A device: its own key, and a certificate the CA signs for it. CN = the device's external id.
openssl ecparam -name prime256v1 -genkey -noout -out device.key
openssl req -new -key device.key -subj "/CN=SN-000123" -out device.csr
cat > device.ext <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
EOF
openssl x509 -req -in device.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -sha256 -days 90 -extfile device.ext -out device.crt

# Check what you made.
openssl x509 -in device.crt -noout -subject -ext extendedKeyUsage -enddate
openssl verify -CAfile ca.crt -purpose sslclient device.crt
```

最后一条命令必须输出 `device.crt: OK`。请妥善保管 `ca.key` 和 `device.key`。只有 `ca.crt` 和 `device.crt` 会交给平台。

平台接受 2,048 至 8,192 位的 RSA 密钥、P-256 或 P-384 的 ECDSA，以及 Ed25519，并拒绝证书链中任何位置的 SHA-1 签名。90 天的有效期是有意为之：即使没有吊销列表列出不需要的证书，短有效期也会让它自行失效。

## 将 CA 添加为信任锚 {#trust-anchor}

信任锚告诉租户该相信哪个 CA。在控制台中打开**信任锚（Trust Anchors）**，选择添加，然后粘贴或上传 `ca.crt`。控制台会拒绝包含私钥的文件。控制台页面见 [预配置与信任锚](../user-guide/provisioning-and-trust-anchors.md)。通过 GraphQL：

```graphql
mutation {
  createDeviceTrustAnchor(request: {
    token: "acme-device-ca"
    name: "Acme device CA"
    certificatePem: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
  }) { token fingerprintSha256 notAfter enabled }
}
```

信任锚必须恰好是一张 CA 证书，未过期，使用受支持的密钥，且不带名称约束。如果你的设备证书由中间 CA 签发，请锚定在中间 CA 而不是根 CA 上，这样租户只信任签发你设备群的那个 CA。

## 选择设备的出现方式 {#choose}

每个设备群选择其中一种。

### 方案 A：把证书固定到你创建的设备上 {#pinned}

适用于你自己创建设备并且知道每台设备证书的情形。

1. 创建设备（批量创建见[导入设备](./importing-devices.md)）。令牌由你选择。
2. 添加一个 `X509_CERTIFICATE` 凭据。在控制台中打开设备的**凭据（Credentials）**部分，选择证书类型，粘贴 `device.crt` 并选择信任锚。通过 GraphQL：

   ```graphql
   mutation {
     createDeviceCredential(request: {
       token: "sn-000123-cert"
       deviceToken: "sensor-001"
       credentialType: "X509_CERTIFICATE"
       credentialId: ""
       enabled: true
       certificatePem: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
       trustAnchorToken: "acme-device-ca"
     }) { token credentialId expiresAt }
   }
   ```

3. 如上所示将 `credentialId` 留空：架构要求该字段，而非空值会被该类型拒绝。服务器把它计算为证书的 SHA-256 并返回。它是公开的，就是固定值（pin）。

平台在你创建凭据时验证证书链，并拒绝无法通过认证的凭据。一台设备最多可持有三个证书凭据，因此可以在旧证书到期前先添加下一张。已禁用和已过期的凭据在删除之前也计入这三个。凭据的到期时间是整条证书链上最早的到期时间。

### 方案 B：设备首次连接时注册 {#registration}

适用于出厂时已装好证书的设备群。事先不需要存在任何设备。

1. 创建**证书配置**。在控制台中打开**预配配置文件（Provisioning Profiles）**，选择**证书（Certificate）**模式并选择信任锚。通过 GraphQL，创建一个指明信任锚的自动注册配置：

   ```graphql
   mutation {
     createProvisioningProfile(request: {
       token: "acme-sensors-certs"
       provisionKey: "acme-sensors-certs"
       strategy: "ALLOW_NEW"
       deviceTypeToken: "acme-sensor"
       enabled: true
       maxDevices: 5000
       trustAnchorToken: "acme-device-ca"
     }) { profile { token trustAnchor { token } } issuedSecret }
   }
   ```

   `issuedSecret` 返回 null：证书配置没有需要烧录、保护或轮换的密文。
2. 设置 `maxDevices`。在 `ALLOW_NEW` 下，该信任锚的 CA 签发的、通用名称尚无设备使用过的任何证书都会注册一台新设备，所以上限和较窄的信任锚决定了一次失误的影响范围。
3. 启动设备群。设备第一次连接时，平台以证书的通用名称作为外部 ID 创建设备，把证书固定到它上面并放行。之后的连接使用这个固定值。

设备令牌由其通用名称派生，这对下面的客户端 ID 很重要。常规首次连接注册会创建新设备。对于预先创建并指定给该配置的设备，请使用固定凭据（方案 A）。

若要让符合条件的证书设备使用原有设备记录重新注册，请按 [`resetDeviceCertificates` 操作步骤](../concepts/device-certificates.md#certificate-reset-and-recovery)重置证书，然后使用同一身份的有效证书重新连接以注册新的固定凭据。对于已启用续期的配置文件，常规续期请参见[原地续期](#renewal)。

## 连接 {#connect}

设备通过 TLS 连接到与其他设备相同的 MQTT 端点。不同之处：

| 设置 | 值 |
| --- | --- |
| 客户端证书 | `device.crt`（后面跟任何中间 CA 证书）和 `device.key` |
| 用户名 | `{tenant}:@x509` |
| 密码 | 无。与该用户名一起发送密码会被拒绝 |
| 客户端 ID | `{instanceId}:{tenant}:{deviceToken}`，与所有设备相同 |

`@` 使该用户名不可能与凭据 ID 混淆。租户来自用户名，绝不来自证书。

```bash
mosquitto_pub \
  --cafile instance-ca.crt --cert device.crt --key device.key \
  -h <mqtt-host> -p 1883 \
  -i 'devicechain:acme:pv-SN-000123-06e08144e3e8' \
  -u 'acme:@x509' \
  -t 'devicechain/acme/devices/pv-SN-000123-06e08144e3e8/events' \
  -m '{"device":"pv-SN-000123-06e08144e3e8","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}'
```

事件正文和主题与其他设备相同，见[连接设备](./connecting-a-device.md)。证书由中间 CA 签发的设备，必须在自己的证书之后发送该中间证书，因为平台是用设备出示的内容构建到信任锚的证书链。请发送叶子证书加至多一张中间证书：平台最多接受五张证书和 16 KiB，而且某些 TLS 栈（默认 16 KiB 输出缓冲区的 mbedTLS）无法发送更长的证书链。

### 客户端 ID {#client-id}

固定凭据的设备（方案 A）使用你给它的令牌，一如既往。首次连接时注册的设备（方案 B）使用平台根据其通用名称派生的令牌，因此设备可以根据自己的证书计算出它：

```text
pv-{slug}-{hash}
```

- `slug`：通用名称中除字母、数字、`-` 和 `_` 之外的每个字符都替换为 `-`，再去掉首尾的 `-` 和 `_`。
- `hash`：通用名称的 SHA-256 的前 12 个十六进制字符。
- 整个令牌最长 128 个字符；过长的 `slug` 会被截短以适应，截短后留在末尾的 `-` 或 `_` 会被去掉。
- 如果通用名称中没有任何字符能保留进 `slug`，令牌就是 `pv-{hash}`。

用 shell 计算上面那张证书的结果：

```bash
CN=SN-000123
slug=$(printf '%s' "$CN" | sed -E 's/[^A-Za-z0-9_-]/-/g; s/^[-_]+//; s/[-_]+$//')
hash=$(printf '%s' "$CN" | openssl dgst -sha256 -hex | sed 's/^.*= //' | cut -c1-12)
echo "devicechain:acme:pv-$slug-$hash"     # devicechain:acme:pv-SN-000123-06e08144e3e8
```

客户端 ID 不匹配的首次连接会在创建任何内容之前被拒绝，所以一次失误不会留下注册了一半的设备。通用名称必须是 1 到 256 个字符的有效 UTF-8，不能含有 NUL 字符，也不能有前导或尾随空白。

如果你事先为某个证书配置创建设备，请把令牌留空并填写外部 ID：控制台和 API 会填入派生的令牌，并拒绝不同的值。

## 连接被拒绝时 {#refused}

与所有设备拒绝一样，设备只会看到 CONNACK 返回码 5。原因在运维方一侧，体现为计数器 `devicechain_devicemanagement_callout_x509_total` 的 `result` 标签。请按以下顺序检查：

1. **`no_cert`。** 客户端没有发送证书。检查 `--cert`，以及密钥是否与证书匹配。
2. **`chain_invalid`。** 证书链无法构建到信任锚、某张证书已过期、扩展密钥用途缺少客户端认证、签名使用了 SHA-1，或密钥不在允许范围内。可以用 `openssl verify -CAfile ca.crt -purpose sslclient device.crt` 重现，并检查设备是否发送了中间证书。
3. **`anchor_disabled`、`revoked`、`cert_revoked`、`revocation_unknown`。** 信任锚或凭据被有意禁用（`anchor_disabled`、`revoked`），证书被已上传的吊销列表或手动撤销所列（`cert_revoked`），或信任锚要求其签发者有当前列表而实际没有（`revocation_unknown`）。
4. **`client_id_mismatch`。** 客户端 ID 不是该设备的 `{instanceId}:{tenant}:{deviceToken}`；对于首次连接，则不是派生的那个。
5. **`unknown_pin`。** 该证书未被固定，也未链到任何可用的证书配置。
6. **`jit_*`。** 首次连接时的注册被拒绝：`jit_rate_limited` 和 `jit_busy` 表示设备应退避后重试，`jit_ambiguous` 表示两个配置并列，其余的带有注册错误码。

[可观测性](../deployment/observability.md#certificate-alerts)列出了各项告警及处理方法。与令牌或密码用户名一起发送的证书会被忽略（计为 `x509_cert_ignored`），连接按令牌或密码判断。

## 重试与有效期 {#lifetimes}

- **带退避地重试。** 因 `jit_rate_limited` 或 `jit_busy` 被拒绝的设备并没有错；MQTT 无法表达“稍后再试”。请使用带完全抖动（full jitter）的指数退避，避免一批出厂设备冲击消息代理。
- **会话在最早到期时结束。** 证书链中最早的证书到期时，平台会关闭会话。续期宽限期只影响旧凭据能否授权换发。
- **5 分钟的容差**用于这种情况：证书刚刚签发，而设备的时钟略慢。

## 原地续期设备证书 {#renewal}

在控制台打开证书预配置文件，使用**证书续期**设置是否允许就地续期、以秒为单位的宽限期，
以及是否在替换证书首次成功连接时停用旧证书。续期和提前停用默认关闭，宽限期默认为零秒。
宽限期允许在旧证书过期后最多七天内续期，绝不会延长证书可用于身份验证的时间。

在控制台保存设置或使用 GraphQL 变更操作 `setProvisioningProfileRenewal` 均需
`device:write` 权限。以下示例通过 GraphQL 启用续期：

```graphql
mutation EnableCertificateRenewal($token: String!) {
  setProvisioningProfileRenewal(token: $token, input: { enabled: true }) {
    x509RenewalEnabled
    x509RenewalGraceSeconds
    x509RetireOnFirstUse
  }
}
```

签发使用相同通用名称、公钥和信任锚的客户端证书，并确保新证书链的到期时间更晚。使用相同的 MQTT 客户端 ID 和新证书重新连接。续期会在原设备上新增固定凭据。续期连接成功时，计数器记录 `jit_renewed`。

旧凭据默认在原定时间到期。在变更操作的 `input` 参数中传入 `retireOnFirstUse: true` 后，认证服务首次为新凭据授予会话时会停用旧凭据。提前停用会安排清理该设备的代理会话，因此新连接可能需要重连。`graceSeconds` 默认为零，可设置最长七天的到期后续期宽限期。省略的设置保留已保存的值。已禁用或撤销的旧凭据不能授权续期。在宽限期内，只要旧证书的序列号曾出现在已存储的 CRL 中，即使 CA 移除了该条目，也无法续期。更新的证书可以替代尚未使用的替换凭据，续期历史会记录该凭据的移除时间。

如果私钥泄露，请撤销续期历史中使用该密钥的最早证书。同一续期链中共享该密钥的所有固定凭据都会被撤销，包括已使用的替换凭据。请使用新密钥签发证书并手动固定。

若要同时更换密钥，请参见[使用新密钥续期](#renewal-new-key)。若要更换信任锚，或信任锚启用了 OCSP，请[手动固定证书](#pinned)。每台设备最多可以持有三个固定证书。滚动升级期间，v1.11 Pod 可以使用已固定的证书，但会拒绝尚未固定的替换证书。

使用 GraphQL 的 `deviceCredentials` 和 `deviceCertificateRenewals` 或运行 `dcctl device credentials DEVICE_TOKEN` 查看凭据和续期历史。这些查询要求 `device:write` 权限。

### 使用新密钥续期 {#renewal-new-key}

:::note 状态
预览。
:::

续期也可以让设备改用新的私钥，这样密钥就不必与设备同寿命。在配置文件中打开**允许续期时更换设备密钥**，或在变更操作的 `input` 中传入 `allowKeyChange: true`。该设置默认关闭，并且必须同时启用就地续期。

仅有证书颁发机构的签发还不够：持有设备**当前**密钥的一方必须为新证书签名。设备在一次连接中完成：

1. 生成新密钥，让 CA 在同一信任锚下签发通用名称相同、到期时间更晚的证书。
2. 用**当前**私钥对下面的声明签名。
3. 使用**新**证书和新密钥、相同的客户端 ID 和用户名通过 MQTT 连接，并把签名作为密码。

```bash
fingerprint() { openssl x509 -in "$1" -outform DER | openssl dgst -sha256 -r | cut -d' ' -f1; }

# 共五行，末尾没有换行：固定的首行、租户、通用名称，
# 以及当前证书和新证书的 SHA-256。
printf 'devicechain x509 key change v1\n%s\n%s\n%s\n%s' \
  "acme" "SN-000123" "$(fingerprint device.crt)" "$(fingerprint device-new.crt)" > statement.txt

# 使用当前密钥签名。Ed25519 密钥请使用：openssl pkeyutl -sign -rawin -inkey device.key -in statement.txt
signature=$(openssl dgst -sha256 -sign device.key statement.txt | openssl base64 -A | tr '+/' '-_' | tr -d '=')

mosquitto_pub -h mqtt.example.com -p 8883 --cafile instance-ca.crt \
  --cert device-new.crt --key device-new.key \
  -i "devicechain:acme:pv-SN-000123-06e08144e3e8" -u "acme:@x509" -P "dc-key-change-v1.$signature" \
  -t "devicechain/acme/devices/pv-SN-000123-06e08144e3e8/events" \
  -m '{"device":"pv-SN-000123-06e08144e3e8","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}'
```

RSA 密钥使用 SHA-256 和 PKCS #1 v1.5 签名，ECDSA 密钥使用 SHA-256 签名，Ed25519 密钥直接对声明签名。密码为 `dc-key-change-v1.` 加上不带填充的 base64url 签名。之后的连接不需要密码；继续发送该证明的设备不会被拒绝。

- **新密钥首次使用时，旧密钥即失效。** 无论 `retireOnFirstUse` 如何设置，旧证书都会在接纳新证书的同一步骤中移除；设备上持有旧密钥的其他固定凭据会在此之前移除。仍使用旧证书的已打开会话由下一次会话清理结束，约在 30 秒之内，随后的一次清理会再检查一遍。在首次使用之前，设备仍可使用旧证书连接，因此中断的更换可以重试。
- **被盗的旧密钥无法夺回设备。** 更换之后，只有新密钥才能为下一个密钥签名；即使 CA 又为旧密钥签发了更新的证书，也会被拒绝。
- **缺少签名或签名错误**会被拒绝，并计为 `jit_certificate_key_change_refused`。不会写入任何数据。
- **之后撤销旧证书也会停用新证书**，因为持有旧密钥的人也可能发起更换。旧证书本来就已不可用，因此只有在要停用该设备时才撤销它。

## 通过 HTTPS 发送事件（预览） {#https}

证书已注册的设备也可以用该证书通过 HTTPS 发送事件，请求体中无需令牌。此地址默认关闭，并且与实例平常的 Web 地址分开，因为平台必须自己终止 TLS 连接，才能看到设备证明其持有密钥。平台从不读取代理在请求头中转述的证书。

要开启它，请在实例的命名空间中创建一个 `kubernetes.io/tls` Secret，其中包含设备信任的服务器证书，并在[调优覆盖文件](../deployment/tuning-an-instance.md)中写上它的名称：

```yaml
eventSources:
  deviceHttps:
    secretName: device-https-tls
    loadBalancer:
      sourceRanges:
        - 203.0.113.0/24
```

这会创建 `event-sources-device-https` Service，即端口 443 上的负载均衡器。`sourceRanges` 为空时允许任何来源地址。Secret 续期后无需重启即可生效。必须等该版本完成滚动部署后，设备才能使用此地址。

这需要能够提供 `LoadBalancer` Service 的云，或集群中能为此类 Service 分配地址的其他控制器。否则该 Service 永远得不到地址，`dcctl upgrade` 会等待 10 分钟，然后因超时而失败。

```bash
curl --cert device.crt --key device.key \
  -H 'Content-Type: application/json' \
  -d '{"device":"sensor-001","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}' \
  https://devices.example.com/{instanceId}/{tenant}/events
```

请求体必须写明设备，并且证书必须正好注册给该设备。信任锚、证书链、撤销和 OCSP 的检查与 MQTT 相同。

| 响应 | 含义 |
| --- | --- |
| `202` | 已接受。 |
| `400` | 请求体没有写明设备，或带有凭据。在这里证书是唯一的凭据。 |
| `401` | 该证书不能认证此设备。响应不说明原因。 |
| `429` | 租户超出其摄取上限。请稍后重试。 |
| `503` | 无法检查证书、摄取正在施加背压，或未能确认事件已存储。请在 `Retry-After` 给出的时间后重试；没有该标头时，稍等片刻再重试。事件可能已经存储：使用相同的 `altId` 和 `occurredTime` 重试时，[只会存储一次](./connecting-a-device.md)。 |

- 已撤销或已禁用的证书会在大约 10 秒后被拒绝，即使连接一直保持打开。
- 设备不能通过 HTTPS 注册自己或续期证书。请通过 MQTT 完成这两项操作，或先固定证书。续期后，请先用新证书通过 MQTT 连接一次：在此之前 HTTPS 会拒绝它。
- 这里只提供 `/events`。命令轮询和原始负载仍使用平常的地址以及令牌或基本凭据。

## 从 C# SDK 连接 {#csharp-sdk}

C# SDK（`DeviceChain.Sdk`，以及基于它的 Unity 包）会在 TLS 握手中出示客户端证书。加载证书及其密钥，把证书交给会话，并让信任指向你的实例 CA：

```csharp
using System;
using DeviceChain.Sdk.Mqtt;
using DeviceChain.Sdk.Transport;

// PEM 证书和密钥：PKCS#8、PKCS#1 或 SEC1，或加密的 PKCS#8 密钥（把密码作为第三个参数传入）...
using var cert = MqttClientCertificate.FromPemFiles("device.crt", "device.key");
// ...或者 PFX：MqttClientCertificate.FromPfxFile("device.pfx", password)

var options = new MqttSessionOptions(
    new Uri("ssl://mqtt.example.com:8883"), "devicechain", "acme", "pv-SN-000123-06e08144e3e8", credentialId: "")
{
    ClientCertificate = cert,
    Trust = MqttTrust.PinnedCaFromFile("instance-ca.crt"),   // 如果代理的证书链到公共根，则省略
};

await using var session = new MqttDeviceSession(options);
await session.StartAsync(handler, cancellationToken);
```

设置了证书后，会话用用户名 `{tenant}:@x509`、无密码和通常的客户端 ID 连接，因此凭据 ID 参数不会被使用。设备对代理的信任与设备自己的身份是分开的：由 `Trust` 决定设备是否信任代理。

- **错误在任何连接之前就会抛出。** 证书缺少私钥、密钥与证书不匹配、CA 证书、扩展密钥用途不含客户端认证的证书，以及 PFX 或密钥密码错误，都会抛出带原因的 `MqttClientCertificateException`。明文（`tcp://`）代理地址会在构造会话时抛出 `ArgumentException`。证书变得不可用的会话会停止重试并报告 `Blind`。
- **仅支持 RSA 和 ECDSA 密钥。** .NET 无法使用 Ed25519 密钥，因此持有 Ed25519 证书的设备无法用此 SDK 出示它。
- **设备时钟。** SDK 自己不会拒绝已过期的证书，因为设备的时钟并不总是准确。可用 `cert.NotAfter` 和 `cert.IsExpired(DateTimeOffset.UtcNow)` 检查；证书按本地时钟已过期时，连接失败的信息会指出这一点。
- **只发送设备证书。** 把租户锚定在签发设备证书的 CA 上，见[将 CA 添加为信任锚](#trust-anchor)。证书旁的中间证书会提供给 TLS 栈，但是否发送取决于平台。
- **Unity。** 该包使用相同的类。证书需要原生或桌面构建；WebGL 没有 MQTT。

## 不写固件也能试用 {#simulator}

模拟器可以扮演证书设备：`dc-simulator --x509` 生成一个一次性的 CA 和若干证书（ECDSA P-256、客户端认证、CN = 外部 ID），用 `--x509-register` 通过 API 注册它们，并让每台设备连接。`--x509-jit N` 为永不注册的设备生成证书，用于演练证书配置。参数见模拟器的 README。

## 它不做什么 {#limits}

- **吊销列表由你提供；OCSP 是可选的，且有限制。** 把 CA 的吊销列表上传到信任锚，[配置获取地址](../concepts/device-certificates.md#crl-fetch)，或按指纹撤销某张证书；每种方式都会从其下一次连接起拒绝它，并结束它所影响的打开的会话。上传列表或撤销后，请查看结果中的 `sessionsEnded`；自动获取的列表不报告这一项。撤销 CA 会让该信任锚下的所有设备重新连接。要在不撤销证书的情况下停用一台设备，请禁用它的凭据（或该设备，或信任锚）。信任锚也可以在连接时询问证书的 OCSP 响应方（`ocspMode` 为 `ENFORCE_KNOWN` 或 `REQUIRE_CURRENT`；默认为 `OFF`，实例开关 `deviceManagement.callout.ocsp.enabled` 在运营方打开之前保持关闭）。已撤销的响应会拒绝该次连接，但目前还不会结束已打开的会话或更新吊销存储，也没有后台刷新。见[撤销](../concepts/device-certificates.md#revocation)。
- **带名称约束的 CA 会被拒绝。** 信任锚是身份的边界。
- **常规预配置重置后的设备接管。** 要让符合条件的设备重新注册，请用 `resetDeviceCertificates` 重置证书，再使用同一身份的有效证书重新连接。
- **HTTPS 上没有注册、续期或命令，LwM2M 上没有证书注册或续期。**

原因见[概念页](../concepts/device-certificates.md#not-supported)。消息代理一侧的内容，包括升级现有实例时会发生什么变化，见[证书认证](../deployment/device-certificates.md)。
