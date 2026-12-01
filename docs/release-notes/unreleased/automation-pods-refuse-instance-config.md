---
section: before-upgrade
---

## en

- **The automation area's pods refuse to start on the full instance configuration.** An automation pod loads only the reduced document in `dci-<id>-config-automation`, and only with its own database login. If that Secret holds the full instance document, or any key outside the reduced set (a shared credential, a database password, a broker login), the pod exits at startup naming the refused keys, never their values. It does not fall back to the instance configuration or to the instance's database login. An install managed by `dcctl` writes the right document; one that manages its own configuration Secret (`instance.existingSecret`) must put the reduced document there, not a copy of `dci-<id>-config`.

## es

- **Los pods del área de automatización se niegan a arrancar con la configuración completa de la instancia.** Un pod de automatización carga solo el documento reducido de `dci-<id>-config-automation`, y solo con su propia credencial de base de datos. Si ese Secret contiene el documento completo de la instancia, o cualquier clave fuera del conjunto reducido (una credencial compartida, una contraseña de base de datos, una credencial del broker), el pod termina al arrancar nombrando las claves rechazadas, nunca sus valores. No recurre a la configuración de la instancia ni a la credencial de base de datos de la instancia. Una instalación gestionada por `dcctl` escribe el documento correcto; una que gestiona su propio Secret de configuración (`instance.existingSecret`) debe poner allí el documento reducido, no una copia de `dci-<id>-config`.

## zh-CN

- **自动化区域的 Pod 拒绝使用完整的实例配置启动。** 自动化 Pod 只加载 `dci-<id>-config-automation` 中的精简文档，并且只使用该区域自己的数据库登录凭据。如果该 Secret 包含完整的实例文档，或精简集合之外的任何键（共享凭据、数据库密码、消息代理登录凭据），Pod 会在启动时退出，并指出被拒绝的键，但绝不显示其值。它不会回退到实例配置，也不会回退到实例的数据库登录凭据。由 `dcctl` 管理的安装会写入正确的文档；自行管理配置 Secret（`instance.existingSecret`）的安装必须在其中放入精简文档，而不是 `dci-<id>-config` 的副本。
