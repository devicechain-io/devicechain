---
title: 多个集群中的租户（预览）
---

# 多个集群中的租户（预览） {#many-clusters}

你可以在多个集群上运行 DeviceChain 实例，并用一个列表记录每个租户位于何处。该列表保存在舰队提供方中。你可以用它为新租户选择实例、为租户预留位置、在租户创建后确认，并把指向其实例的链接交给客户。

此功能在 v3.0 中处于**预览**阶段，可能在次版本中发生变化。参见[版本策略](./versioning-policy.md#preview-interfaces)。

该列表只是一个目录，并不是共享系统。每个实例保有自己的租户、账户、数据和设备。客户和设备直接连接到所属实例，从不经过舰队提供方。

不能同时出故障的实例应放在**不同的集群**上。同一集群上的两个实例会一起停机。

## 开始之前 {#before}

- 一个安装了[舰队管理器](./fleet-manager.md)和[提供方控制台](./fleet-manager.md#provider-console)的管理集群。记下你的项目 ID。
- 每个实例都启用了 TLS、有主机名，并用单独的主机名[对外暴露 MQTT](./connecting-from-outside.md)（`--mqtt-exposure gateway` 或 `loadbalancer`）。Fleet 只接受 `https://<主机>` 和 `mqtts://<MQTT 主机>:8883`。
- 每个实例运行的版本，是提供方能够[为其规划纳管](./kubernetes-operator.md#provider-inventory)的版本。
- 在放置任何租户之前就确定好这些主机名。参见[限制](#limits)。

## 接入集群 {#set-up}

每个集群执行一次以下步骤。

1. 注册集群。`EXECUTOR_IMAGE` 的含义以及注册所需条件，参见[执行器注册](./kubernetes-operator.md#in-cluster-executor)。

   ```bash
   dcctl executor enroll --kube-context <cluster-context> --owner <name> --image "$EXECUTOR_IMAGE"
   kubectl --context <cluster-context> get executorenrollments.core.devicechain.io cluster -o jsonpath='{.metadata.uid}'
   ```

2. 为 Fleet 制作一个只读 kubeconfig。其身份只需要对名为 `cluster` 的 `ExecutorEnrollment` 有 `get` 权限，对 `Instance` 有 `list` 权限，不需要更多权限。

3. 在舰队数据库中登记集群。没有对应的命令。请以数据库所有者身份执行，并使用第 1 步得到的 UID。集群 ID 由你决定。

   ```sql
   INSERT INTO fleet.provider_clusters (id, project_id, registered_enrollment_uid)
       VALUES ('west', '<project-id>', '<enrollment-uid>');
   ```

4. 运行一个读取集群的进程。**已安装的提供方控制台本身不读取集群**，也没有命令或 Chart 设置可以让它读取。你需要另外运行一个 `fleet-provider` 进程，并把 `DC_PROVIDER_CLUSTER_READERS` 设置为如下内容的文件：

   ```json
   [
     {"project": "<project-id>", "clusterId": "west", "kubeconfig": "/etc/fleet/west.kubeconfig"},
     {"project": "<project-id>", "clusterId": "east", "kubeconfig": "/etc/fleet/east.kubeconfig"}
   ]
   ```

   它的其他设置见[提供方配置说明](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider)。为它提供一个能够写入清单的数据库登录。说明中没有列出该登录需要的全部权限。该文件在启动时读取，修改后请重启进程。

5. 在控制台中打开实例，选择**查看纳管计划**，然后选择**接受并仅观测**。Fleet 只把租户放在已纳管且就绪的实例上。

## 为人员授权 {#access}

读取列表需要 `inventory:read`。修改列表需要 `placements:write`。第一位提供方管理员拥有 `inventory:read`，但**没有** `placements:write`。先将 `PGSSLROOTCERT` 指向一个本地文件，其内容须与运维 Secret 中的 `db-ca.crt` 逐字节相同，否则下面的命令都会拒绝运行。

对于提供方自有登录的账户，先读取其身份值，再用该值授权。每次授权只授予一项权限，并且需要各自的请求 ID。没有 `inventory:read` 时，控制台无法打开列表和预留页面。如果此人已有该权限，请跳过那次授权：

```bash
export PGSSLROOTCERT=<database-ca-file>

dcctl fleet-manager provider resolve --kube-context <management-context> \
  --plan provider.json --request resolve-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --subject <account>

dcctl fleet-manager provider grant --kube-context <management-context> \
  --plan provider.json --request read-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --issuer <issuer> --subject <account> \
  --incarnation <value-from-resolve> --permission inventory:read

dcctl fleet-manager provider grant --kube-context <management-context> \
  --plan provider.json --request place-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --issuer <issuer> --subject <account> \
  --incarnation <value-from-resolve> --permission placements:write
```

对于外部身份提供方的用户，跳过 `resolve`，它只能找到提供方自有的账户。只运行两条 `grant` 命令，填写外部签发者和准确的 subject，并省略 `--incarnation`。

控制台向所有能读取列表的人显示这些按钮。没有 `placements:write` 时，使用按钮会得到没有权限的回答。

## 放置新租户 {#place}

1. 在控制台中打开你的项目，选择**查看租户**，然后选择**为租户预留位置**。
2. 填写**租户名称**、**等级**和**实例上的租户 ID**（已预先填入一个新 ID）。选择实例，然后选择**预留此位置**。
3. 请该实例的操作员运行页面显示的命令。命令形式如下，按 POSIX shell 加引号：

   ```bash
   dcctl tenant create --server <host> --tls --id <tenant-id> --name '<name>' --tier <tier> \
     --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"
   ```

   如果账户使用第二因素，命令会要求输入验证码，也可以用 `--otp <code>` 传入。如果响应丢失，请在同一台机器上执行：

   ```bash
   dcctl tenant create --server <host> --tls --resume \
     --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"
   ```

4. 在实例上打开该租户。检查它是否已启用，ID、名称和等级是否一致。
5. 回到控制台，填写**实例上显示的等级**，然后选择**确认此租户**。
6. 复制**客户链接**并交给客户。像平常一样在实例上添加客户的用户。

Fleet 不会创建租户，也不会读取实例来核对。**你的确认是唯一的检查。** 预留时 Fleet 也不检查等级和租户 ID。如果实例上没有该等级，命令会失败，你必须放弃该预留。

如果控制台在预留时丢失了响应，会显示**结果未知**。请选择**重新查看**或**再次发送相同的请求**。不要在另一个实例上预留同一个租户。页面只在该浏览器标签页中记住这个请求。

### 登记已经存在的租户 {#existing}

控制台没有用于此操作的表单。请使用[提供方 API](./kubernetes-operator.md#provider-inventory) 中说明的 `POST /provider/v1/projects/{project}/placements`。这些条目没有名称和等级，因此控制台显示租户 ID 和**未知**。

## 撤销 {#undo}

| 你想要 | 操作 | 结果 |
| --- | --- | --- |
| 放弃尚未确认的预留 | 在租户页面选择**放弃此预留**，再选择**永久放弃** | 条目仍在列表中，状态为**已放弃** |
| 移除已确认的租户 | 选择**停用此租户**，再选择**永久停用** | 客户链接被移除。条目保留，状态为**已停用** |

停用条目或放弃预留后无法撤销。两者都只在 Fleet 的列表中释放租户 ID。如果租户仍存在于实例上，你可以[重新登记它](#existing)。如果在创建租户之前就放弃了预留，你可以再次预留同一个 ID。**已删除租户的 ID 永远不能在该实例上重新创建**，改变大小写也不行，即使 Fleet 接受了预留。请选择新的 ID。每个新条目都需要新的目录 ID，每次新预留都需要新的请求 ID。重试原请求会返回原来的历史条目。

两者都不会删除租户或停止其服务。如果租户已经创建，请[在实例上删除它](./tenant-deletion.md)。在实例上删除租户不会停用其条目，需要你自己停用。

## 在控制台中看到什么 {#console}

**租户**页面列出每个条目的名称、状态、实例、集群、实例健康状况、客户链接是否可用、等级和租户 ID。状态为**使用中**、**等待确认**、**已停用**或**已放弃**。列表每页显示 25 条，没有搜索功能。

租户页面显示详细信息；使用中的租户还显示客户链接。该链接是实例控制台的地址，因此同一实例上的所有租户链接相同。保存的 MQTT 地址只能通过 API 查看。

**实例健康状况**为**已就绪**、**未就绪**、**未知**、**观测已过期**或**已断开连接**。它针对的是放置该租户的那个实例本身，而不是同名的其他实例。

**只有当 Fleet 能够确认该实例时，才会显示链接。** 该实例必须已纳管且就绪，其集群必须已连接并有最近的报告，并且它报告的两个地址都必须与保存的地址一致。否则页面不显示链接，并说明原因。提供方 API 在 `home.link` 中给出同样的结论。API 仍会返回保存的地址，因此只有当 `home.link` 为 `available` 时才能使用它们。

## 出现故障时 {#failures}

### 集群暂停或无法访问 {#unreachable}

Fleet 每 15 秒读取一次每个集群，各集群互不影响。大约一分钟内，实例会显示**已断开连接**或**观测已过期**。

- 你无法在该实例上预留，也无法确认其上的预留。可以放弃预留。
- 使用中的条目不会改变。它们仍显示**使用中**，但在 Fleet 再次看到该实例就绪之前，不会显示链接。
- 该集群的客户和设备无法使用它。其他集群照常工作。不会有任何内容迁移到别的集群。
- 集群恢复后，Fleet 会重新看到它。届时再确认等待中的预留。

### Fleet 停机 {#fleet-down}

客户照常登录，设备照常发送数据。在 Fleet 恢复之前，你无法读取或修改列表。

### 集群或实例被移除 {#removed}

Fleet 不会自动清理。

- 已销毁的实例仍以过期观测的形式留在清单中。它上面使用中的条目仍显示**使用中**，其页面会说明实例已被移除，并且不显示链接。请逐个停用。
- 要移除一个集群，请停用它的条目，从读取文件中删除它，然后重启读取进程。没有命令能把它从数据库中删除。
- 以同一名称重建的实例是另一个实例。Fleet 不会把条目迁移过去。旧条目不显示链接，其页面会说明实例已重建。如果新实例使用相同的主机名，**你之前交给客户的链接仍会打开新实例**，而那里并没有这个租户。请停用旧条目。

## 限制 {#limits}

- 不支持在实例之间迁移租户，也没有自动故障转移。
- 没有跨集群的单点登录。客户在自己的实例上登录。
- 没有路由，也没有共享地址。客户和设备使用其实例的地址。
- Fleet 不会替你选择实例，不创建租户，也不检查租户是否存在。
- **更改实例的主机名或 MQTT 主机名会使其条目失效。** 等待中的预留无法再确认。只要其中任何一个发生变化，使用中的条目就不再显示链接。请放弃等待中的预留或停用原来的使用中条目。在实例上核实租户后，通过 API 用相同的租户 ID、新的目录 ID 和当前地址重新登记。
- 如果重新注册集群，其使用中的条目不再显示链接。请放弃其等待中的预留并停用原有的使用中条目。在重新注册的实例上逐一核实租户后，通过 API 用当前的 `binding` 和新的目录 ID 重新登记。
- 没有命令用于登记集群，或启动读取集群的进程。
