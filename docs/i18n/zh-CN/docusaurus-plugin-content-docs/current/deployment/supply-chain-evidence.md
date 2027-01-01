---
sidebar_position: 14
title: 供应链证据
---

# 供应链证据 {#supply-chain-evidence}

DeviceChain 的每个版本都会发布关于其自身文件的证据：签名、内容清单和构建声明。本页列出每种文件有哪些证据、如何保存以备存档，以及缺少什么。签名的工作原理见[验证发布版本](./verifying-releases.md)。

本页的命令已针对版本 `v2.1.0` 运行过。请把 `TAG` 设为你使用的版本。

## 每种文件有哪些证据 {#what-exists}

| 发布的文件 | 签名 | 内容清单（SBOM） | 构建溯源 |
| --- | --- | --- | --- |
| 容器镜像 | 有，Sigstore | 有，SPDX 2.3，已签名 | 有，SLSA，已签名 |
| Helm chart | 有，Sigstore | 无 | 有，SLSA，已签名 |
| `dcctl`、边缘代理和模拟器压缩包 | 没有单独的签名；溯源已签名 | 无 | 有，SLSA，已签名 |
| 压缩包的校验和文件 | 无 | 无 | 无 |
| npm 包 | 由 npm 签名 | 无 | 有，npm 溯源 |
| NuGet 上的 C# 包 | 本项目未签名 | 无 | 无 |

**SBOM**（软件物料清单）是一个文件所含软件包的清单。**溯源**是一份已签名的声明，指明构建该文件的源提交和工作流。本页不声明任何 SLSA 级别。

## 开始之前 {#tools}

你需要 [`cosign`](https://docs.sigstore.dev/cosign/system_config/installation/) 3 或更高版本、`jq`，以及已登录的 [GitHub CLI](https://cli.github.com/)。验证整个版本的脚本还需要 [`oras`](https://oras.land/docs/installation) 和 `sha256sum`。在 Windows 的 Git Bash 中，请先阅读[关于路径的说明](./verifying-releases.md#script)。

## 验证整个版本 {#whole-release}

以下命令检查每个镜像和两个 chart，并证明检查确实能够失败：

```bash
TAG=v2.1.0
COMMIT=$(gh api "repos/devicechain-io/devicechain/commits/$TAG" --jq .sha)
curl -fsSLO "https://raw.githubusercontent.com/devicechain-io/devicechain/$TAG/hack/verify-release-signatures.sh"
bash verify-release-signatures.sh "$TAG" --source-digest "$COMMIT" | tee "verification-$TAG.txt"
```

输出的最后是每个已验证文件的摘要。请把它与你的采购或审批记录一起保存，并部署这些摘要。如果某项检查因网络错误而失败，请重新运行脚本：只有整次运行全部通过，结果才算数。

## 保存 SBOM {#save-sboms}

以下命令验证每个镜像的 SBOM，并各保存一个 SPDX 文件。它使用上一步的脚本获取镜像列表：

```bash
IDENTITY="https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG"
ISSUER=https://token.actions.githubusercontent.com
mkdir -p sbom
for image in $(bash verify-release-signatures.sh --list-images "$TAG"); do
  cosign verify-attestation --type spdxjson "ghcr.io/devicechain-io/$image:$TAG" \
    --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
    | jq -r '.payload | @base64d | fromjson | .predicate' > "sbom/$image.spdx.json"
done
```

要查看哪些镜像包含某个软件包及其版本，请搜索这些文件：

```bash
jq -r --arg name github.com/nats-io/nats.go \
  '.packages[] | select(.name == $name) | "\(input_filename) \(.versionInfo)"' sbom/*.spdx.json
```

你的漏洞扫描器很可能也能读取这些文件。

## 验证下载的压缩包 {#archives}

压缩包有校验和以及已签名的溯源。校验和用于发现损坏的下载。溯源证明文件来自哪里：

```bash
VERSION=${TAG#v}
FILE=dcctl_${VERSION}_linux_amd64.tar.gz
gh release download "$TAG" --repo devicechain-io/devicechain \
  --pattern "$FILE" --pattern checksums.txt --pattern "devicechain_${VERSION}_provenance.sigstore.json"

sha256sum --ignore-missing -c checksums.txt

gh attestation verify "$FILE" --repo devicechain-io/devicechain \
  --signer-workflow devicechain-io/devicechain/.github/workflows/release.yml \
  --source-ref "refs/tags/$TAG"
```

如需使用版本附带的溯源文件而不是 GitHub 的存储，请在最后一条命令中添加 `--bundle "devicechain_${VERSION}_provenance.sigstore.json"`。

`checksums.txt` 涵盖 `dcctl` 压缩包。边缘代理和模拟器有各自的文件：`dc-edge-agent_checksums.txt` 和 `dc-simulator_checksums.txt`。

## 检查 npm 包 {#npm}

```bash
npm view "@devicechain/client@${TAG#v}" dist.attestations --json
```

返回结果给出溯源类型和证明的地址。此命令只表明溯源存在，并不验证它。

## 证据的限制 {#limits}

- **控制台的 SBOM 缺少 JavaScript 库。**`frontend` 镜像的清单包含其操作系统软件包，但不列出构建到网页中的库。这些库见发布标签下的 [`frontend/package-lock.json`](https://github.com/devicechain-io/devicechain/blob/main/frontend/package-lock.json)。
- **SBOM 中大多没有注明许可证。**大多数软件包的许可证值为 `NOASSERTION`。如果你需要许可证清单，请使用自己的许可证扫描器。
- **SBOM 描述的是 `amd64` 镜像。**参见“验证发布版本”中的[限制](./verifying-releases.md#limits)。
- **不涵盖第三方组件。**`dcctl` 还会安装其他项目的软件，例如数据库 operator、证书管理器、网关和监控组件。它们的镜像没有由 DeviceChain 签名，也不在其 SBOM 中。请像评估其他供应商一样评估它们。
- **不检查镜像和 chart 是否为可复现构建。**`dcctl` 和边缘代理会接受检查。参见[可复现构建](./security-process.md#reproducible)。
- **签名表明来源，而不是质量。**它并不说明软件没有缺陷。

## 证据包 {#evidence-pack}

仓库中有一个工作流，可以为候选版本把 SBOM、已知漏洞声明、验证输出和测试结果收集到一个已签名的文件中。参见[安全策略](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md#evidence-for-security-reviews)。它由人工启动，并非每个版本都有这样的文件：`v2.1.0` 就没有。如果存在，它会附在 GitHub Release 上。

## 相关文档 {#related}

- [验证发布版本](./verifying-releases.md)
- [安全流程](./security-process.md)
- [控制项对照](./security-control-mapping.md)
