---
section: before-upgrade
---

## en

- **A rule that v1.9 or v1.10 left raised over a cleared alarm is repaired on restart when its checkpoint still records the clear. If it does not, publish a new profile version.** v1.9 and v1.10 could record a rule as raised while its alarm was cleared, and the rule then ignored every later breach until its condition cleared and returned. This happened in three ways:
  - v1.9 stamped a breach at the same instant as the clear before it, for any rule kind.
  - v1.9 and v1.10 took a late threshold or delta reading, older than a clear, as a new breach.
  - v1.9 and v1.10 stamped a connectivity rule's disconnect at its own clock even when that clock read earlier than the connect it followed. The disconnect still came from a newer connection session.

  What happens to such a rule after the upgrade:
  - **When the checkpoint still records the clear,** event-processing repairs the rule as it starts from that checkpoint. A checkpoint records a clear for about ten minutes of event time after it, and the repair works however long ago the checkpoint was written.
    - A same-instant breach is published again one microsecond after the clear, so the alarm becomes active. So is a connectivity disconnect, unless the checkpoint records the device as connected again. If the checkpoint holds no connection record for the device, the disconnect is published again too, and the device's next connect clears it.
    - A late reading is discarded, so the next breach raises the alarm.
  - **A repaired breach can run its action again.** A `send-command` or connector action on that rule can run once more for the republished breach. This happens even when every pod stopped gracefully, because the repair comes from the checkpoint itself. It applies to a v1.10.0 checkpoint as well when that checkpoint still carries a breach a v1.9 pod latched.
  - **When the checkpoint no longer records the clear,** the rule cannot be told apart from one that is correctly raised, and it stays quiet until its condition clears and returns.
  - **During the rolling upgrade,** a v1.9 or v1.10 pod can still create this condition until it is replaced. One sequence cannot be repaired afterwards: an old pod restores a checkpoint that this release wrote, does not keep the record of the last clear in it, and then takes a reading older than that clear as a new breach. The checkpoint it writes no longer holds any evidence of the clear. Let the DETECT pods of event-processing finish rolling before you check for quiet alarms.
  - **Remedy for any rule that stays quiet:** if a device stays in breach after the upgrade and its alarm is not active, publish a new version of its device profile. The new version's rules start with no inherited state, and the next breach raises the alarm.

## es

- **Una regla que v1.9 o v1.10 dejó activada sobre una alarma resuelta se repara al reiniciar si su punto de control aún registra la resolución. Si no la registra, publique una nueva versión del perfil.** v1.9 y v1.10 podían registrar una regla como activada mientras su alarma estaba resuelta, y la regla ignoraba entonces todos los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse. Ocurría de tres maneras:
  - v1.9 marcaba un incumplimiento en el mismo instante que la resolución anterior, en cualquier tipo de regla.
  - v1.9 y v1.10 tomaban como nuevo incumplimiento una lectura atrasada de umbral o de delta, anterior a una resolución.
  - v1.9 y v1.10 marcaban la desconexión de una regla de conectividad con su propio reloj, aunque ese reloj fuera anterior a la conexión a la que seguía. La desconexión seguía procediendo de una sesión de conexión más reciente.

  Qué ocurre con una regla así tras la actualización:
  - **Cuando el punto de control aún registra la resolución,** event-processing repara la regla al arrancar desde ese punto de control. Un punto de control registra una resolución durante unos diez minutos de tiempo de evento después de ella, y la reparación funciona sin importar cuánto tiempo hace que se escribió el punto de control.
    - Un incumplimiento en el mismo instante se publica de nuevo un microsegundo después de la resolución, de modo que la alarma pasa a estar activa. Lo mismo ocurre con una desconexión de conectividad, salvo que el punto de control registre el dispositivo como conectado de nuevo. Si el punto de control no contiene ningún registro de conexión del dispositivo, la desconexión también se publica de nuevo, y la siguiente conexión del dispositivo la resuelve.
    - Una lectura atrasada se descarta, de modo que el siguiente incumplimiento levanta la alarma.
  - **Un incumplimiento reparado puede volver a ejecutar su acción.** Una acción `send-command` o de conector de esa regla puede ejecutarse una vez más por el incumplimiento publicado de nuevo. Ocurre aunque todos los pods se hayan detenido de forma ordenada, porque la reparación procede del propio punto de control. También se aplica a un punto de control de v1.10.0 que aún conserve un incumplimiento que activó un pod de v1.9.
  - **Cuando el punto de control ya no registra la resolución,** la regla no se puede distinguir de una que está activada correctamente, y permanece en silencio hasta que su condición se resuelve y vuelve a cumplirse.
  - **Durante la actualización progresiva,** un pod de v1.9 o v1.10 todavía puede crear esta situación hasta que se sustituya. Una secuencia no se puede reparar después: un pod antiguo restaura un punto de control escrito por esta versión, no conserva el registro de la última resolución que contiene y luego toma como nuevo incumplimiento una lectura anterior a esa resolución. El punto de control que escribe ya no contiene ninguna prueba de la resolución. Deje que los pods DETECT de event-processing terminen el despliegue antes de buscar alarmas silenciosas.
  - **Remedio para cualquier regla que permanezca en silencio:** si un dispositivo sigue incumpliendo tras la actualización y su alarma no está activa, publique una nueva versión de su perfil de dispositivo. Las reglas de la nueva versión empiezan sin estado heredado, y el siguiente incumplimiento levanta la alarma.

## zh-CN

- **v1.9 或 v1.10 留下的、在已清除告警上仍处于触发状态的规则会在重启时得到修复，前提是其检查点仍记录着那次恢复；如果没有记录，请发布新的设备配置文件版本。** v1.9 和 v1.10 可能把某条规则记为已触发，而其告警已清除；此后该规则会忽略之后的所有越限，直到其条件先恢复、再次满足。这有三种成因：
  - v1.9 会把一次越限标记在与之前恢复相同的时刻，适用于任何规则类型。
  - v1.9 和 v1.10 会把一条早于恢复时间的晚到阈值读数或差值读数当作新的越限。
  - v1.9 和 v1.10 会按连接性规则的断开事件自身的时钟为其标记时间，即使该时钟早于在它之前的那次连接。该断开事件仍来自一个更新的连接会话。

  升级后此类规则的处理方式：
  - **当检查点仍记录着那次恢复时，** event-processing 从该检查点启动时会修复这条规则。检查点会在一次恢复之后约十分钟（事件时间）内记录它，而无论检查点是多久以前写入的，修复都会生效。
    - 同一时刻的越限会在恢复之后一微秒重新发布，因此告警会变为触发状态。连接性规则的断开也是如此，除非检查点记录该设备已重新连接。如果检查点中没有该设备的连接记录，该断开同样会被重新发布，设备的下一次连接会将其恢复。
    - 晚到的读数会被丢弃，因此下一次越限会触发告警。
  - **被修复的越限可能会再次执行其动作。** 该规则上的 `send-command` 或连接器动作可能会因重新发布的越限再执行一次。即使所有 Pod 都已正常停止也会如此，因为修复来自检查点本身。如果 v1.10.0 的检查点仍保留着由 v1.9 Pod 留下的越限，同样适用。
  - **当检查点已不再记录那次恢复时，** 无法把这条规则与正确处于触发状态的规则区分开，它会保持静默，直到其条件先恢复、再次满足。
  - **在滚动升级期间，** v1.9 或 v1.10 的 Pod 在被替换之前仍可能造成这种情况。有一种序列事后无法修复：旧 Pod 恢复了由本版本写入的检查点，没有保留其中对最近一次恢复的记录，随后又把一条早于该恢复时间的读数当作新的越限。它写入的检查点中已不再有任何关于那次恢复的证据。请等 event-processing 的 DETECT Pod 完成滚动升级后，再检查是否有保持静默的告警。
  - **对任何保持静默的规则的补救方法：** 如果升级后某个设备仍处于越限状态而其告警未触发，请为其设备配置文件发布一个新版本。新版本的规则不带任何继承状态，下一次越限即会触发告警。
