---
section: whats-new
---

## en

- **`dcctl bulk-change evidence` exports and verifies signed evidence (Preview).** `export TOKEN --out FILE` downloads one bulk change's signed evidence over HTTPS (it refuses plain HTTP; pass `--tls`, or use `--instance` to take the setting from the instance's declaration) and writes `--out` only once the file has arrived complete and names your tenant and that change. `verify FILE --trust TRUST.json --issuer ID --tenant ID [--change TOKEN]` checks a file offline, reading local files only, and prints what it verified only after every check passed. For the instance operator, `initialize` creates the evidence issuer and `trust --out FILE` writes the public trust document to hand to auditors; both sign in with an identity token, select no tenant and also require HTTPS. See [signed evidence](../guides/bulk-changes.md#signed-evidence).

## es

- **`dcctl bulk-change evidence` exporta y verifica evidencia firmada (Preview).** `export TOKEN --out FILE` descarga la evidencia firmada de un cambio masivo por HTTPS (rechaza HTTP sin cifrar; indique `--tls` o use `--instance` para tomar el ajuste de la declaración de la instancia) y escribe `--out` solo cuando el archivo ha llegado completo y nombra su tenant y ese cambio. `verify FILE --trust TRUST.json --issuer ID --tenant ID [--change TOKEN]` comprueba un archivo sin conexión, leyendo solo archivos locales, e imprime lo que verificó solo después de superar todas las comprobaciones. Para el operador de la instancia, `initialize` crea el emisor de evidencia y `trust --out FILE` escribe el documento de confianza público que se entrega a los auditores; ambos inician sesión con un token de identidad, no seleccionan ningún tenant y también exigen HTTPS. Consulte [evidencia firmada](../guides/bulk-changes.md#signed-evidence).

## zh-CN

- **`dcctl bulk-change evidence` 用于导出和验证签名证据（Preview）。** `export TOKEN --out FILE` 通过 HTTPS 下载（拒绝明文 HTTP；请传入 `--tls`，或使用 `--instance` 从实例的声明中获取该设置）一次批量变更的签名证据，只有当文件完整到达、并且写明了你的租户和该变更时，才会写入 `--out`。`verify FILE --trust TRUST.json --issuer ID --tenant ID [--change TOKEN]` 只读取本地文件，离线检查文件，并且只有在全部检查通过之后才打印它所验证的内容。对于实例运维人员，`initialize` 创建证据签发者，`trust --out FILE` 写出要交给审计人员的公开信任文档；两者都使用身份令牌登录，不选择租户，并且同样要求 HTTPS。参见[签名证据](../guides/bulk-changes.md#signed-evidence)。
