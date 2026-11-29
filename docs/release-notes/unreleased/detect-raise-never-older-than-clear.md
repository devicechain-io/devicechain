---
section: whats-new
---

## en

- **A rule never counts itself raised on a breach that its alarm ignores.** An alarm keeps the newest clear it received and ignores a breach stamped before it, or at the same instant. Two cases made a rule count such a breach as raised while its alarm stayed cleared, so the rule then ignored every later breach until its condition cleared and returned:
  - a delta or rate rule took a late matching reading, older than the reading that cleared it, as a new breach;
  - a threshold rule took a late breaching reading, older than its last clear, as a new breach once more than about ten minutes of event time had passed since that clear.

  A breach older than the rule's last clear is now discarded and counted as a late sample. A breach at the same instant as the clear is stamped one microsecond after it. Both hold however long ago the clear was. Each rule keeps the time of its last clear for each device so that it can do this.

## es

- **Una regla ya no se cuenta como activada por un incumplimiento que su alarma ignora.** Una alarma conserva la resolución más reciente que recibió e ignora un incumplimiento marcado antes de ella, o en el mismo instante. Dos casos hacían que una regla contara un incumplimiento así como activación mientras su alarma seguía resuelta, de modo que la regla ignoraba después todos los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse:
  - una regla de delta o de tasa tomaba como nuevo incumplimiento una lectura atrasada que cumplía la condición y era anterior a la lectura que la resolvió;
  - una regla de umbral tomaba como nuevo incumplimiento una lectura atrasada que incumplía el umbral y era anterior a su última resolución, una vez pasados unos diez minutos de tiempo de evento desde esa resolución.

  Ahora un incumplimiento anterior a la última resolución de la regla se descarta y se cuenta como muestra atrasada. Un incumplimiento en el mismo instante que la resolución se marca un microsegundo después de ella. Ambas cosas se cumplen sin importar cuánto tiempo hace de la resolución. Para ello, cada regla conserva la hora de su última resolución para cada dispositivo.

## zh-CN

- **规则不会再因一次被其告警忽略的越限而认为自己处于触发状态。** 告警会保留它收到的最新一次恢复，并忽略时间早于该恢复、或与之同一时刻的越限。有两种情况会让规则把这样的越限当作触发，而其告警仍保持已清除，于是该规则会忽略之后的所有越限，直到其条件先恢复、再次满足：
  - 差值或速率规则把一条早于使其恢复的读数、晚到且满足条件的读数当作新的越限；
  - 阈值规则在距其最近一次恢复超过约十分钟（事件时间）之后，把一条早于该恢复的晚到越限读数当作新的越限。

  现在，早于规则最近一次恢复的越限会被丢弃并计为迟到样本；与恢复处于同一时刻的越限会被标记为恢复之后一微秒。无论那次恢复发生在多久以前都是如此。为此，每条规则会为每台设备保留其最近一次恢复的时间。
