---
section: before-upgrade
---

## en

- **A rule that v1.9 or v1.10 left raised over a cleared alarm is repaired on restart when its checkpoint still records the clear. If it does not, publish a new profile version.** v1.9 and v1.10 could record a rule as raised while its alarm was cleared. v1.9 did this when it stamped a breach at the same instant as the clear before it, for any rule kind. v1.9 and v1.10 did it when they took a late threshold or delta reading, older than a clear, as a new breach. The rule then ignored every later breach until its condition cleared and returned.
  - **When the checkpoint still records the clear,** event-processing repairs the rule as it starts from that checkpoint. A checkpoint records a clear for about ten minutes of event time after it, and the repair works however long ago the checkpoint was written. A same-instant breach is published again, one microsecond after the clear, so the alarm becomes active; a `send-command` or connector action on that rule can run once more for it. A late reading is discarded, so the next breach raises the alarm.
  - **When the checkpoint no longer records the clear,** the rule cannot be told apart from one that is correctly raised, and it stays quiet until its condition clears and returns. If a device stays in breach after the upgrade and its alarm is not active, publish a new version of its device profile: the new version's rules start with no inherited state, and the next breach raises the alarm.
  - **During the rolling upgrade,** a v1.9 or v1.10 pod can still create this condition until it is replaced, and it drops the record of a clear when it rewrites a checkpoint. Let the DETECT pods of event-processing finish rolling before you check for quiet alarms.

## es

- **Una regla que v1.9 o v1.10 dejó activada sobre una alarma resuelta se repara al reiniciar si su punto de control aún registra la resolución. Si no la registra, publique una nueva versión del perfil.** v1.9 y v1.10 podían registrar una regla como activada mientras su alarma estaba resuelta. v1.9 lo hacía al marcar un incumplimiento en el mismo instante que la resolución anterior, en cualquier tipo de regla. v1.9 y v1.10 lo hacían al tomar como nuevo incumplimiento una lectura atrasada de umbral o de delta, anterior a una resolución. La regla ignoraba entonces todos los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse.
  - **Cuando el punto de control aún registra la resolución,** event-processing repara la regla al arrancar desde ese punto de control. Un punto de control registra una resolución durante unos diez minutos de tiempo de evento después de ella, y la reparación funciona sin importar cuánto tiempo hace que se escribió el punto de control. Un incumplimiento en el mismo instante se publica de nuevo, un microsegundo después de la resolución, de modo que la alarma pasa a estar activa; una acción `send-command` o de conector de esa regla puede ejecutarse una vez más por él. Una lectura atrasada se descarta, de modo que el siguiente incumplimiento levanta la alarma.
  - **Cuando el punto de control ya no registra la resolución,** la regla no se puede distinguir de una que está activada correctamente, y permanece en silencio hasta que su condición se resuelve y vuelve a cumplirse. Si un dispositivo sigue incumpliendo tras la actualización y su alarma no está activa, publique una nueva versión de su perfil de dispositivo: las reglas de la nueva versión empiezan sin estado heredado, y el siguiente incumplimiento levanta la alarma.
  - **Durante la actualización progresiva,** un pod de v1.9 o v1.10 todavía puede crear esta situación hasta que se sustituya, y descarta el registro de una resolución cuando reescribe un punto de control. Deje que los pods DETECT de event-processing terminen el despliegue antes de buscar alarmas silenciosas.

## zh-CN

- **v1.9 或 v1.10 留下的、在已清除告警上仍处于触发状态的规则，如果其检查点仍记录着那次恢复，会在重启时得到修复；如果没有记录，请发布新的设备配置文件版本。** v1.9 和 v1.10 可能把某条规则记为已触发，而其告警已清除。v1.9 会在把一次越限标记在与之前恢复相同的时刻时出现这种情况，适用于任何规则类型。v1.9 和 v1.10 会在把一条早于恢复时间的晚到阈值读数或差值读数当作新的越限时出现这种情况。此后该规则会忽略之后的所有越限，直到其条件先恢复、再次满足。
  - **当检查点仍记录着那次恢复时，** event-processing 从该检查点启动时会修复这条规则。检查点会在一次恢复之后约十分钟（事件时间）内记录它，而无论检查点是多久以前写入的，修复都会生效。同一时刻的越限会被重新发布，时间为恢复之后一微秒，因此告警会变为触发状态；该规则上的 `send-command` 或连接器动作可能会因此再执行一次。晚到的读数会被丢弃，因此下一次越限会触发告警。
  - **当检查点已不再记录那次恢复时，** 无法把这条规则与正确处于触发状态的规则区分开，它会保持静默，直到其条件先恢复、再次满足。如果升级后某个设备仍处于越限状态而其告警未触发，请为其设备配置文件发布一个新版本：新版本的规则不带任何继承状态，下一次越限即会触发告警。
  - **在滚动升级期间，** v1.9 或 v1.10 的 Pod 在被替换之前仍可能造成这种情况，并且在重写检查点时会丢弃对恢复的记录。请等 event-processing 的 DETECT Pod 完成滚动升级后，再检查是否有保持静默的告警。
