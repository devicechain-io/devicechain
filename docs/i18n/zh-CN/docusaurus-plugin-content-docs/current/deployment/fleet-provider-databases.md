---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
title: 准备提供商数据库
---

# 准备提供商数据库 {#fleet-provider-databases}

可选的提供商控制台是供[舰队管理器](./fleet-manager.md)运维人员使用的浏览器登录入口。它把数据保存在你创建并拥有的两个 PostgreSQL 数据库中：一个存放用户身份，一个存放舰队清单。本页说明数据库管理员如何在安装程序接手之前准备好它们。

## 检查清单 {#checklist}

- 向舰队管理器运维人员索取公开的提供商计划。
- 创建两个空的 PostgreSQL 16 或 17 数据库，以及四个专用登录角色。
- 要求使用 TLS，验证主机名，并使用密码认证。
- 按实际计划设置待处理标记。
- 在观察者所在的命名空间中提供所需的 Secret。
- 试运行安装命令。分别验证四个登录角色，并关闭测试会话。
- 商定成对备份和恢复的流程。

提供商控制台处于预览阶段。它会观察实例，仅在实例所有者和提供商双方都同意后才更改实例。
通过 `dcctl fleet-manager provider install` 安装。

## 确认计划 {#plan}

使用与安装人员相同的公开计划和发行版本对应的 `dcctl`。分别核对 `Identity` 和 `Fleet` 的 `Host`、`Port` 和 `Database`。两个数据库必须使用不同的名称，最多 43 个字符。名称以小写字母或数字开头和结尾，只使用小写字母、数字或连字符。生成的登录角色名称也必须各不相同。

```sh
dcctl fleet-manager provider plan --kube-context management --namespace dc-fleet --plan provider.json
```

在授权 Secret 中使用 `Target`。它将计划与管理集群及数据库端点绑定。在舰队数据库注释中使用 `Realm`，在身份数据库注释中使用内置签发方 `Issuer` 的准确值。安装计划须包含 `Managed`。如果没有已知的受管实例验证密钥，请写 `"Managed": []`；省略该键会被拒绝。每次修改计划后都要重新计算摘要。

## 创建数据库和登录角色 {#provision}

以 DBA 身份通过 `psql` 连接到管理数据库，再执行下列语句。每条创建数据库语句都应在事务之外执行。示例使用一台服务器。如果使用两台服务器，请在各自的服务器上执行对应的语句。
将名称替换为计划中的实际名称。所有者登录角色与其数据库同名。运行时登录角色在身份数据库中为 `<数据库>_user-management`，在舰队数据库中为 `<数据库>_fleet`。使用 `template0` 创建数据库，避免复制 `template1` 中的对象或扩展。
按 `\password` 的提示输入四个互不相关的随机密码，每个至少 16 字节。

```sql
CREATE ROLE identity LOGIN;
CREATE ROLE "identity_user-management" LOGIN;
CREATE ROLE inventory LOGIN;
CREATE ROLE inventory_fleet LOGIN;
\password identity
\password "identity_user-management"
\password inventory
\password inventory_fleet

CREATE DATABASE identity OWNER identity TEMPLATE template0;
CREATE DATABASE inventory OWNER inventory TEMPLATE template0;
REVOKE ALL ON DATABASE identity FROM PUBLIC;
REVOKE ALL ON DATABASE inventory FROM PUBLIC;
GRANT CONNECT ON DATABASE identity TO "identity_user-management";
GRANT CONNECT ON DATABASE inventory TO inventory_fleet;
```

| 登录角色 | 允许的用途 |
| --- | --- |
| `identity` | 拥有身份数据库。`dcctl` 在服务离线时使用它执行架构迁移、运行时授权和身份操作。 |
| `identity_user-management` | 只连接身份数据库。迁移后可读取身份、OAuth、身份域和审计记录。可以完成待处理的注册，并将该注册记录消费掉。可写入的数据仅限登录和 MFA 状态、密封的机密、签名密钥及审计事件。创建账户以及管理 OAuth 客户端和项目授权由离线运维人员执行。 |
| `inventory` | 拥有舰队数据库。`dcctl` 在服务离线时使用它执行架构迁移、运行时授权、项目与授权操作，以及设置接管策略。 |
| `inventory_fleet` | 只连接舰队数据库。迁移后可读取清单、项目授权、接管密钥记录和审计事件。可以写入浏览器状态、追加审计事件、锁定项目授权和集群记录行，以及设置清单中的接管标志。在行级策略约束下，可以读取、创建、使用或删除接管计划，并写入接管回执。写入观察数据的进程应使用单独的登录角色。 |

安装前，运行时角色只获得 `CONNECT` 权限。不要让它们拥有对象、获得创建架构的权限，或手动获得应用权限。安装程序会配置当前发行版所需的运行时权限。四个登录角色都不得成为其他角色的成员，也不得获得 `SUPERUSER`、`BYPASSRLS`、`CREATEROLE`、`CREATEDB` 或 `REPLICATION`。通过服务器的连接规则，将每个角色限制在对应的数据库内。所有者凭据只交给负责离线操作的运维人员。

### 用于读取集群的登录角色 {#cluster-reader}

只有在[读取多个集群](./many-clusters.md)时才需要此角色。可以稍后创建，但须在添加第一个集群之前完成。其名称为 `<舰队数据库>_fleet_observer`：

```sql
CREATE ROLE inventory_fleet_observer LOGIN CONNECTION LIMIT 25;
\password inventory_fleet_observer
GRANT CONNECT ON DATABASE inventory TO inventory_fleet_observer;
```

选择一个至少 16 字节且与其他四个不同的密码，并以键 `fleet-observer` 存入 `fleet-provider-operator` Secret。不要授予其他权限。`dcctl fleet-manager provider cluster add` 会授予它记录集群上报内容所需的权限。上文针对其他登录角色的规则同样适用于它。

### 设置待处理注释 {#markers}

将示例 URL 替换为准确的 `Issuer`，将 `REPLACE_WITH_REALM_DIGEST` 替换为命令输出的 `Realm` 值。只给新建的空数据库设置待处理标记。两个数据库都应没有用户架构、扩展、public 架构中的对象或大对象。

```sql
COMMENT ON DATABASE identity IS 'pending:devicechain-provider-identity:v1:https://login.example.org';
COMMENT ON DATABASE inventory IS 'pending:devicechain-provider-fleet:v1:REPLACE_WITH_REALM_DIGEST';
```

准备期间，安装程序会先从各数据库注释中去掉 `pending:`，再迁移相应的数据库。如果安装在准备开始后中断，请保留现有注释和数据。使用相同的计划、请求 ID 和密钥托管文件重试。

## 配置 TLS 和 Secret {#tls-and-secrets}

要求四个登录角色都使用 TLS 和密码认证，例如配置 `hostssl` 和 SCRAM。计划中的主机名必须与各自的服务器证书匹配。`sslmode=verify-full` 同时验证证书链和主机名。向安装人员提供可验证两个数据库端点的 PEM 格式 CA 证书包。将 `PGSSLROOTCERT` 指向一个本地文件，其内容须与运维 Secret 中的 `db-ca.crt` 逐字节相同。安装期间，在两个数据库上禁用 SQL 参数日志，包括错误日志中的参数。将 `log_parameter_max_length` 和 `log_parameter_max_length_on_error` 都设为 `0`。

通过管理集群的机密存储，在观察者的命名空间中提供以下 Secret。按 Secret 名称限制读取权限。

| Secret | 键和值 |
| --- | --- |
| `fleet-provider-operator` | `plan` 存放 `Target` 摘要。`identity-owner`、`identity-runtime`、`fleet-owner` 和 `fleet-runtime` 存放四个密码。`db-ca.crt` 和 `broker-ca.crt` 分别存放数据库和 broker 的 CA 证书包。`adoption-keys.json` 将准确的 `Project` 映射到唯一一把密钥。密钥由 32 个独立随机字节组成，并以十六进制编码。 |
| `fleet-provider-finalizer` | `plan`、`identity-owner`、`identity-runtime`、`fleet-owner`、`fleet-runtime` 和 `db-ca.crt` 使用相同的值。为 `provider finalize` 单独授予访问权限。 |
| `fleet-identity-tls`、`fleet-tls`、`fleet-identity-broker-tls` | 不可变的 TLS Secret，包含 `tls.crt` 和 `tls.key`，分别供内置签发方、控制台和 `devicechain-fleet-identity-nats` 使用。 |

不要将运维和最终确认用的 Secret 交给工作负载。`dcctl` 会创建服务使用的 `fleet-identity-db`（`host`、`port`、`database`、`username`、`password`、`ca.crt`）和 `fleet-db`（`dsn`、`ca.crt`）。这些 Secret 中的数据库凭据仅限运行时角色。

## 安装前检查 {#preflight}

为运行 `dcctl` 的 Kubernetes 身份授予集群范围内对核心 API 组中 `nodes` 资源的 `get` 权限。Operator 的 ClusterRole 不会将此权限授予安装者。请使用相同的凭据运行 `kubectl --context management auth can-i get nodes` 进行检查。安装、轮换、中止轮换和升级都需要此权限来验证特定平台的镜像。即使当前 Pod 仅报告索引摘要，替换它们的 Pod 也可能在其他节点上运行。

安装[舰队管理器观察者](./fleet-manager.md#install)后，执行安装试运行。与集群运维人员一起配置[控制台 Gateway](./fleet-manager.md#provider-console)。使用限制访问的文件保存密钥托管口令和一次性注册密码。一次性密码使用 24 至 72 个随机 ASCII 字符。密钥托管文件的目标目录必须已经存在。

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request initial-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --temporary-file /private/first \
  --builtin-ca /private/login-ca.crt --console-ca /private/console-ca.crt --dry-run
```

试运行会检查计划、管理集群、必需文件以及提供的外部身份提供方的端点固定值。它在内存中渲染四个安装阶段。它不会读取 Secret，也不会连接数据库。kubeconfig 中配置的凭据助手仍可能写入自己的缓存。

| 试运行拒绝原因 | 处理方法 |
| --- | --- |
| 公开计划、身份域、客户端、HTTPS 源、回调或受管密钥清单 | 使用计划规定的字段。为 `First` 提供规范化电子邮箱，为 `Project` 使用小写名称，提供有效的 `Client` 和不同的 HTTPS 源。回调地址使用准确的控制台源加 `/auth/callback/builtin`。控制台主机使用 DNS 名称。包含 `Managed`。 |
| 数据库目标无效或冲突 | 检查两个目标的主机、端口和名称。使用两个不同的数据库名称和四个不同的登录角色名称。 |
| 管理上下文、集群 UID、命名空间或观察者归属 | 选用正确的 kube-context。使计划与实际的 `kube-system` 命名空间 UID 和处于活动状态的观察者命名空间一致。核对集群读取权限及观察者归属记录。 |
| NetworkPolicy、存储或 Gateway | 确认 NetworkPolicy 生效，再为命名空间添加注解 `devicechain.io/network-policy-enforced=true`。提供一个可用的动态默认 StorageClass，以及处于 Programmed 状态的 `fleet-login-gateway`。其 `fleet-console` TLS 透传监听器须使用准确的控制台主机和端口，并允许 v1 TLSRoute。 |
| 请求、密钥托管或必需文件 | 首次尝试时使用唯一的小写请求 ID，重试时保留该 ID。使用有效的密钥托管文件路径和非空且可读的输入文件。使用外部登录时，设置 `ExternalIssuer` 和 `ExternalClient`，并提供 `--external-ca` 和 `--external-pins`，配置正确的 HTTPS 端点和 `/auth/callback/external` 回调。 |
| 正式发行版、镜像或 chart | 使用正式发布的 `dcctl`，并确保发行清单、镜像和内置 chart 与其匹配且完整。 |

另从安装主机分别以四个角色连接数据库。按计划和角色表替换主机、端口、数据库和登录角色。按照提示输入各自的密码。

```sh
psql -X -W "host=postgres.example.org port=5432 dbname=identity user=identity sslmode=verify-full sslrootcert=/private/db-ca.crt"
```

```sql
SELECT current_database(), session_user, shobj_description(oid, 'pg_database') AS marker
FROM pg_database WHERE datname = current_database();
```

核对返回的数据库、登录角色和待处理标记。关闭所有测试会话，并让提供商工作负载和使用运行时角色的其他客户端保持离线。正式安装会在准备数据库前验证四个登录角色、标记和角色隔离。

## 排查正式安装中的数据库拒绝 {#refusals}

安装程序可能报告 `provider database preflight failed: check TLS, role isolation, database markers and grants`。该消息不包含数据库诊断信息或连接详情。按下表定位原因。

| 情况 | 处理方法 |
| --- | --- |
| 服务器、数据库或登录角色错误，或 PostgreSQL 版本不受支持 | 检查端点以及返回的数据库和登录角色。使用 PostgreSQL 16 或 17。如果运行时登录角色无法连接，请只授予它对自身数据库的 `CONNECT`。如果角色无法读取 PostgreSQL 系统目录，请检查连接和标准系统目录的读取权限。 |
| CA、TLS 或密码认证无效 | 检查网络访问、证书是否有效、证书链及主机名。Secret 和 `PGSSLROOTCERT` 须使用同一 PEM 证书包。核对各角色的密码，并确认服务器要求密码认证。替换缺失、过短或重复的密码。 |
| 所有者错误、权限过高、存在角色成员关系，或运行时角色具有 `CREATE`、`TEMP` 或所有权 | 将各数据库交给对应的专用所有者。撤销高权限属性、直接或间接的角色成员关系和多余的授权，包括通过 `PUBLIC` 获得的权限。确保两个运行时角色都不拥有数据库对象。迁移后，检查架构权限是否与发行版要求一致。 |
| 标记错误，或待处理数据库中有对象 | 核对注释中的签发方和 Realm 是否完全匹配。首次安装时使用新建的空数据库。如果待处理标记已被消耗，请先找回原始计划、请求和密钥托管文件，再重试。保留变更后的标记。已完成的初始化不能作为新的初始化继续。 |
| 存在并行会话、无法获得激活锁，或提供商写入进程仍在运行 | 停止运行时客户端和其他安装程序。确保离线准备期间不存在提供商 Deployment、ReplicaSet 或 Pod。重试前确认失败的进程及其数据库操作都已停止。 |
| 授权、Secret 或密钥托管文件被拒绝 | 检查集群 UID、命名空间、Secret 的读取权限和 `plan` 值。检查 CA、TLS 输入和计划中项目唯一的接管密钥。如果操作中断，请找回绑定到原始请求的密钥托管文件。保留安装意向记录。 |
| 迁移或接管隔离失败，或接管验证仍待完成 | 检查标记、所有者权限、架构前提、发行版要求的授权、行级策略和原始接管密钥。让工作负载保持离线。排除原因后，用相同的请求和密钥托管文件重复安装。 |

## 轮换凭据 {#rotate}

开始之前，停止所有 v1.18 dcctl 任务。从 dcctl 在回执中开启轮换之前，到它记录
完成之后，dcctl 会让提供方最新的 Helm 修订版保持在 `pending-upgrade` 状态，
因此在此期间启动的 v1.18 卸载会被拒绝。此前的检查阶段不受保护，已经通过
Helm 检查的卸载仍可能删除提供方。

如果运行被中断，请使用相同的请求和输入重试。若 Kubernetes 已创建路由或暂存 Secret，
而 dcctl 未收到创建响应，可能需要手动清理。如果涉及路由，请先从外部阻断流量。
通过 Kubernetes API 审计日志核对对象的 UID 和归属，确认可安全移除该对象后再清理，
然后重试原请求。切勿自行重建路由：UID 不同会导致恢复停止。

回执显示完成后，重试仅核对并更新 Helm 状态。如果 Helm 状态更新的响应丢失，
请重复同一请求。请另行验证服务可用性，并让 dcctl 处理 Helm 的待定状态。

若轮换或中止后报告路由缺失，请在升级前再安排一次暂停登录的维护窗口。使用新的
请求 ID 和当前输入执行正常轮换。例如，若打算替换签名密钥和浏览器密钥，可使用
`--credential signing`。轮换会撤下剩余路由，验证工作负载和输入，再重新发布两条
路由。完成后请检查登录是否正常。

**升级或轮换前**，请为 Fleet 所有者和运行时登录角色以及要轮换密码的运行时角色设置
`log_parameter_max_length = 0` 和 `log_parameter_max_length_on_error = 0`。
将 `debug_print_parse`、`debug_print_rewritten` 和 `debug_print_plan` 设为 `off`。
如果已加载 auto_explain 模块，请设置 `auto_explain.log_min_duration = -1`。
请将这些角色排除在参数审计之外，确保提供方和 dcctl 均不经过记录 SQL 的代理。
dcctl 会指出不安全的 PostgreSQL 设置，但无法检查所有扩展和代理。

请在现有服务会话（包括 v1.18 连接池）中用 `SHOW` 验证实际值。角色默认值仅在
登录时生效。若无法逐一验证，请暂停接管，排空连接池，重新连接并验证新会话，
然后再让新旧 Pod 同时提供服务。请持续保留这些保护措施。

如果回执过旧或创建响应丢失，新轮换会列出缺少创建确认的 Secret，并在写入前停止。
请在 Kubernetes API 审计日志中核对每个 UID。仅在开启请求时使用
`--confirm-origin 名称=dcctl` 或 `--confirm-origin 名称=foreign`。恢复已开启的请求
或使用 `--abort` 时请省略此选项。两种回答都会在替换后保留旧 Secret，并将其从
回执中移除。请视其内容已为创建者所知。手动清理前，请独立验证 UID、所有者及
是否已无使用者。无法确认时应继续保留。

为通过 dcctl 发布的控制台安排暂停登录的维护窗口。使用匹配版本的 dcctl、
原计划和原托管文件，每个凭据使用新的请求 ID。禁止其他写入。观察器继续运行，
不会写入受管实例。通过 chart 安装的 v1.18 提供方继续按文档执行 `helm upgrade`。

```sh
dcctl fleet-manager provider rotate --kube-context management --namespace dc-fleet \
  --plan provider.json --request rotate-01 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt --credential identity-db \
  --candidate-file /private/next-password
```

提供当前 CA 文件。启用外部登录时还需提供 `--external-ca` 和 `--external-pins`。
保持 `PGSSLROOTCERT` 指向运维方的数据库 CA。

- `identity-db` 和 `fleet-db` 分别更改对应运行时账号的密码。独立随机生成至少
  24 个不含空格的可打印 ASCII 字符。关闭正常和错误语句的 SQL 参数日志。
  dcctl 在更改密码时会结束该运行时账号的其他所有会话。更改提交后，它会在服务器的
  `authentication_timeout`（默认一分钟）加上余量的时间内持续结束这些会话，使以旧密码
  开始的登录无法完成，然后证明已无剩余会话。
  所有者密码仍由数据库管理员保管。
- PostgreSQL 拒绝更改密码时，dcctl 会避免在错误信息中显示 SCRAM 校验值。
  审计扩展、记录 SQL 的代理仍可能记录该值，在执行嵌套的 `ALTER ROLE` 时强行终止会话
  也可能导致该值写入日志。请将运行时账号排除在这些日志之外，并将记录的校验值视为凭据。
- `adoption` 使用与 `adoption-keys.json` 相同的单项目 JSON 格式，密钥为新生成的
  32 个随机字节，采用十六进制编码。保留原文件用于恢复。
- 以上三项可使用 Unix 私有文件（0400 或 0600），也可将 `--candidate-file`
  换成 `--candidate-secret NAME`。管理命名空间内的不可变 Secret 仅包含
  `plan`（Target 摘要）、`request` 和 `candidate`。切勿将密码或密钥放在命令行中。
- `trust` 通过对应文件替换签发方 CA 或外部端点固定值，无需候选参数。
  请独立核实新信任，保持签发方、客户端和回调地址不变。完整替换受影响的
  CA 包，移除旧根。先在外围阻断流量，协调客户管理的 PKI 和 Gateway 变更。
  新 CA 必须已能验证服务端 Secret，且与后端策略相符。dcctl 从运维主机验证
  外部发现文档和 JWKS。
- `signing` 无需候选参数。它离线生成密封密钥，删除旧验证密钥并结束浏览器会话，
  用户需重新登录。

如怀疑泄露，请立即在客户边界阻断两个公共主机，并在轮换时加上 `--compromised`。
该选项还会更换签名密钥和浏览器密钥，结束会话，使待完成的注册失效并更改内置账号
的身份版本。要求重新登录。复核权限后对批准的账号使用 `resolve` 和 `grant`。
验证完成前保持外围阻断，允许运维主机上的 dcctl 探测 Gateway。

持有泄露凭据的人无法在泄露后的轮换中悄然保留访问。如果你已删除控制台的路由，dcctl 接受它们
不存在，但任何同名且并非由它创建的路由仍会使其停止。如果数据库管理员已将运行时
账号的密码设为候选值，dcctl 会接受并使用该密码。如果数据库同时拒绝当前密码和候选
密码（例如持有者抢先改了密码），dcctl 会在任何更改之前停止。请由数据库管理员将
运行时账号的密码设为候选值并结束该账号的会话，然后使用相同请求重试。运行时账号可以结束自己的会话，因此已持有会话的人可以不断结束
dcctl 的会话。此时 dcctl 会停止并说明原因，不会认定更改已完成。请由数据库管理员以超级
用户身份结束该运行时账号的会话，然后使用相同请求重试。Gateway 必须
保持已编程状态：dcctl 在切换前通过它证明控制台已关闭。

轮换和升级共用同一份安装记录，因此两者可以按任意顺序先后执行。任一操作用过的
请求 ID 都不能再次使用。

在 dcctl 报告完成之前，请保持候选文件或 Secret 不变。重试与其绑定；在切换之前，
除非再次提供相同的候选值或[中止轮换](#rotate-abort)，否则控制台会一直离线。如果在准备阶段之后
丢失数据库候选密码，生命周期回执中记录的已准备替换 Secret 保存着相同的密码。请在运维主机上
据此重新创建候选值，切勿留在 shell 历史或日志中。成功后删除候选 Secret 或文件，
此时已准备的 Secret 已保存该凭据。

dcctl 撤下两条路由，准备不可变 Secret，停止两个工作负载，验证新凭据后再移除
上一代并重新开放。请允许更新两个 Deployment 和删除退役 Secret。失败时保持关闭，
使用相同请求和输入重试。成功后先更新单独管理的运维和最终授权输入及备份，再进行其他操作。
保留生命周期回执中的当前 Secret 名称。切勿回滚到旧 Helm 修订版。

### 中止未完成的轮换 {#rotate-abort}

中止 `trust` 之前，先在外部阻断流量。如有需要，恢复签发方的服务证书和 Gateway
`BackendTLSPolicy`，使两者都能使用原 CA。中止可能会重启控制台，因此对于外部
登录，无论撤销哪种凭据，在任何中止写入内容之前，在线 IdP 都必须能够从运维主机
使用原 CA 和原端点固定值通过发现和 JWKS 检查。

在任何凭据切换之前，可以撤销轮换而不是完成它。使用 `--abort` 再次运行同一命令：

```sh
dcctl fleet-manager provider rotate --kube-context management --namespace dc-fleet \
  --plan provider.json --request rotate-01 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt --abort
```

使用同一请求、计划和托管文件，以及当前的 CA 和端点固定文件，而不是替换后的文件。
不要提供候选值参数，`--credential` 可省略。请保持设置 `PGSSLROOTCERT`：在记录任何内容之前，
dcctl 会证明两个运行时账号仍接受当前密码、当前接管密钥仍可验证、签名密钥未被替换。
它在持有数据库锁期间记录中止；dcctl 更改密码或接管密钥时会持有同一把锁直到提交，
因此在此期间其他 dcctl 运行无法切换该凭据。该锁无法阻止 dcctl 之外的更改，例如运行时账号自行修改密码，
因此 dcctl 在删除任何内容之前会再次验证凭据。随后它只删除生命周期回执中记录的已准备 Secret，
用当前凭据重启两个工作负载并重新开放两条路由。如被中断，请按上文的恢复步骤处理，然后重复同一条中止命令。

一旦有凭据已切换，或 dcctl 无法证明没有凭据切换，它都会拒绝中止。不再接受当前凭据的数据库会导致这种拒绝，
且拒绝信息不会说明原因。此时请使用同一请求和候选值完成轮换。如果其他数据库会话持有切换锁，中止会明确说明。
可能有 dcctl 的切换正在提交，请重试。如果拒绝持续存在，请在 `pg_locks` 中找到持有该锁的会话。
对于运行时密码，该会话在相应的提供方数据库中持有一个 `advisory` 锁；对于接管密钥，
它在提供方 fleet 数据库中持有 `provider_projects` 表上的锁，通常来自一个未结束的事务
（可在 `pg_stat_activity` 中查看状态为 `idle in transaction` 的会话）。确认该会话不是仍在运行的 dcctl，
用 `pg_terminate_backend` 结束它，然后重试。

该锁只约束 dcctl。在中止报告成功之前，请勿在 dcctl 之外更改这些凭据：不要对运行时账号执行 `ALTER ROLE`，
也不要手动修改接管密钥。dcctl 在记录中止之后会再次验证凭据，但如果更改发生在这最后一次验证之后、
dcctl 删除已准备 Secret 或恢复工作负载期间，就无法被发现。此时工作负载无法连接，中止和正向运行都无法完成。
恢复方法：请数据库管理员将被更改的凭据改回当前值（即本次中止使用的值），然后重复同一条 `--abort` 命令。

对于创建回复丢失的已准备 Secret，dcctl 无法证明是它创建的，因此绝不会删除：中止操作会指出该 Secret。
请查看 Kubernetes 审计日志，仅当确认由 dcctl 创建时才删除它，然后重复该命令。
一次未完成的轮换应自始至终使用同一个 dcctl 版本，不支持混用版本。如果轮换由较早的版本发起，
中止会以同样方式指出所有已准备的 Secret，且不删除任何一个。已被他人删除的已准备 Secret 会被忽略；
如原位置出现其他对象，中止会停止。如果数据库密码或接管密钥的切换已经生效，中止会被拒绝，
此时不带 `--abort` 运行同一请求会用同一候选值重新准备缺失的 Secret；如果该运行也被中断，重复运行即可。
签名密钥轮换若在结束浏览器会话之后、替换密钥之前被中断，仍可中止，但这些会话不会恢复，
用户需要重新登录。泄露后的轮换无法中止。中止后该请求仍视为已使用，
请使用新的请求 ID 开始下一次轮换。中止尚未完成时，不带 `--abort` 的同一请求只有在 dcctl
发现切换确实已经生效时才会继续，此时它会重新准备 Secret 并完成轮换。

## 成对备份和恢复 {#backup-and-restore}

将两个数据库备份为一套恢复集。暂停对两个数据库的写入，或采用能为两者保留同一恢复点的协调备份。保留数据库注释、角色定义及授权、密封的机密、审计记录、接管授权和回执。单独保护密钥托管文件、口令、提供商凭据、接管密钥、公开计划、PKI 和发行清单。

暂停写入后，由数据库管理员保存现有模式注释。将身份数据库的 `user-management` 模式和 Fleet 数据库的 `fleet` 模式注释设为相同的 `dcctl-backup-v1:REALM:PAIR`。将 REALM 替换为准确的 Realm 摘要，PAIR 替换为本次新生成的 16 个随机字节，用 32 位小写十六进制数表示。分别以模式所有者身份使用 `COMMENT ON SCHEMA`，模式名用双引号括起。备份两个数据库并包含模式注释，在恢复写入前还原源端原有注释。保留数据库本身的注释。不得重复使用配对 ID 或在还原后补写。标记证明执行了协调备份流程，dcctl 无法独立确认备份时间一致。

在隔离主机上验证备份和标记。新观察者命名空间中不得有提供商工作负载、路由、生成的 Secret 或卷。标记缺失或不匹配、托管文件错误或重试时更换备份对，都会在记录操作前停止恢复。恢复之后的每次安装（包括之后的重新连接）都会在私有部署前和发布前再次检查两个标记以及 Fleet 的恢复记录，重试时也一样。如果任一数据库不再匹配，例如又从其他备份恢复过，安装会在私有部署或发布前停止。不要修改标记，先查明每个数据库对应哪份备份。标记是数据库管理员写入的标签，不能证明备份来源。任何能修改任一模式注释的人都能让两份无关的备份看起来匹配，因此请依据备份系统自身的记录和完整性校验选择这两份备份，不要只依据标记。

在服务离线时将两份备份恢复到隔离的数据库环境。保留数据库名称、所有者、权限和已去除待处理前缀的注释。使用新的管理集群和观察者，配备新的 broker 存储和浏览器凭据。保留原命名空间的名称。更新计划中的集群 UID 和数据库端点。重新计算 Target 摘要，并在新集群中提供输入 Secret。保留身份域字段，确认 Realm 摘要匹配。

数据库恢复后，由运维人员使用原始密钥托管文件和新的请求 ID 执行[提供商离线恢复命令](../reference/dcctl.md#dcctl-fleet-manager-provider-restore)。中断后重试时沿用该 ID。该命令会验证两个数据库、轮换签名者、使内置授权、会话和待完成的注册失效，并隔离外部授权。批准任何访问之前，检查备份后发生的变更和撤销。离线恢复后，让浏览器登录和外部登录继续保持关闭。

```sh
dcctl fleet-manager provider restore --kube-context management --namespace dc-fleet \
  --plan provider.json --request recover-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase
```

复核完成前保持访问关闭。内置账户通过 `resolve` 和 `grant` 重新批准访问，外部权限经审核后使用 `regrant`。然后按[私有安装步骤](./fleet-manager.md#provider-uninstall)操作，使用更新后的计划、信任文件和**同一个 restore 请求 ID**（本例为 `recover-1`），省略 `--temporary-file`。注册尚未完成时，使用 `recover`，在私有环境中完成注册，执行 finalize 后再发布。
