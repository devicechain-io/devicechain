---
section: before-upgrade
---

## en

- **dcctl refuses an ambiguous instance configuration document.** dcctl commands that read the running instance's configuration, `dcctl bootstrap` and `dcctl upgrade` among them, now read the instance configuration Secret's `instance` and `instance-runtime` entries key by key before anything is written, and stop with no change made when either entry repeats a key within one object, spells `infrastructure.messaging.failedEventReplay` more than one way (the services match keys without regard to case), or gives that setting a value other than `true` or `false`. A document dcctl wrote never has any of these; only a hand-edited or externally supplied Secret can. Remove the repeated key or the extra spelling and run the command again.

## es

- **dcctl rechaza un documento de configuración de instancia ambiguo.** Los comandos de dcctl que leen la configuración de la instancia en ejecución, entre ellos `dcctl bootstrap` y `dcctl upgrade`, ahora leen clave por clave las entradas `instance` e `instance-runtime` del Secret de configuración de la instancia antes de escribir nada, y se detienen sin hacer ningún cambio cuando alguna de ellas repite una clave dentro de un mismo objeto, escribe `infrastructure.messaging.failedEventReplay` de más de una forma (los servicios comparan las claves sin distinguir mayúsculas y minúsculas) o da a ese ajuste un valor distinto de `true` o `false`. Un documento escrito por dcctl nunca tiene ninguno de estos casos; solo puede tenerlos un Secret editado a mano o suministrado externamente. Quite la clave repetida o la grafía sobrante y vuelva a ejecutar el comando.

## zh-CN

- **dcctl 拒绝含义不明确的实例配置文档。** 读取运行中实例配置的 dcctl 命令（包括 `dcctl bootstrap` 和 `dcctl upgrade`）现在会在写入任何内容之前，逐个键读取实例配置 Secret 的 `instance` 和 `instance-runtime` 条目；当任一条目在同一对象内重复某个键、以不止一种写法拼写 `infrastructure.messaging.failedEventReplay`（服务匹配键时不区分大小写），或为该设置赋予 `true` 或 `false` 以外的值时，命令会停止且不做任何更改。dcctl 写入的文档从不会出现这些情况，只有手工编辑或外部提供的 Secret 才可能出现。请删除重复的键或多余的写法，然后重新运行命令。
