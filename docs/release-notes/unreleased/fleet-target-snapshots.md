---
section: whats-new
---

## en

- **Fleet target snapshots (Preview).** `createFleetTargetSnapshot` freezes the devices of a device
  group into a list that `fleetTargetSnapshotMembers` pages through, so everything reading it later
  sees the same devices. Each device is stored with its id, incarnation and token. A group with
  more than 100,000 devices is refused rather than cut short, and a snapshot expires after 24
  hours. See [Fleet target snapshots](../reference/graphql-api.md#fleet-target-snapshots).

## es

- **Instantáneas de destino de flota (Preview).** `createFleetTargetSnapshot` congela los
  dispositivos de un grupo de dispositivos en una lista que `fleetTargetSnapshotMembers` recorre por
  páginas, de modo que todo lo que la lea después ve los mismos dispositivos. Cada dispositivo se
  guarda con su id, su encarnación y su token. Un grupo con más de 100.000 dispositivos se rechaza
  en lugar de recortarse, y una instantánea caduca a las 24 horas. Consulta
  [Instantáneas de destino de flota](../reference/graphql-api.md#fleet-target-snapshots).

## zh-CN

- **设备群目标快照（Preview）。** `createFleetTargetSnapshot` 将设备组中的设备冻结为一个列表，
  `fleetTargetSnapshotMembers` 可分页读取该列表，因此之后读取它的一切功能看到的都是同一批设备。
  每台设备都与其 id、版本标记（incarnation）和令牌一起保存。设备超过 100,000 台的组会被拒绝而不是被截短，
  快照在 24 小时后过期。参见[设备群目标快照](../reference/graphql-api.md#fleet-target-snapshots)。
