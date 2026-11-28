---
section: whats-new
---

## en

- **Guidance on the size of text readings.** The device guide now states the text size a busy instance sustains, separately from the 4,096-byte limit on what is accepted. At 12,000 events per second with a text reading on about one event in ten, 1 KiB of text per reading stayed within the latency targets; 4 KiB per reading raised acknowledgement latency, put writes of last-known values seconds behind and grew storage that does not shrink by itself. Nothing was lost. If your devices report long text often, see [text readings](../guides/connecting-a-device.md#text-readings).

## es

- **Orientación sobre el tamaño de las lecturas de texto.** La guía de dispositivos indica ahora el tamaño de texto que sostiene una instancia con mucha carga, aparte del límite de 4.096 bytes de lo que se acepta. A 12.000 eventos por segundo, con una lectura de texto en aproximadamente uno de cada diez eventos, 1 KiB de texto por lectura se mantuvo dentro de los objetivos de latencia; 4 KiB por lectura elevaron la latencia de confirmación, retrasaron varios segundos la escritura de los últimos valores conocidos e hicieron crecer un almacenamiento que no se reduce por sí solo. No se perdió nada. Si tus dispositivos notifican texto largo a menudo, consulta [lecturas de texto](../guides/connecting-a-device.md#text-readings).

## zh-CN

- **文本读数大小指南。** 设备指南现在除了说明可接受的 4,096 字节上限外，还说明了高负载实例能够持续承受的文本大小。在每秒 12,000 个事件、约每十个事件带一条文本读数时，每条读数 1 KiB 文本保持在延迟目标之内；每条读数 4 KiB 时，确认延迟上升，最近已知值的写入落后数秒，存储空间增长且不会自行缩小。没有数据丢失。如果你的设备经常上报长文本，请参阅[文本读数](../guides/connecting-a-device.md#text-readings)。
