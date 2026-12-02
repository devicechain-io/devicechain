---
section: whats-new
---

## en

- **Writes to a device's shared attributes record where they came from (Preview).** Every write to a
  device's `SHARED` attributes (set, unset, restore, copy, facet import, and a fleet operation line)
  now records its origin beside the attribute's generation: the class (`MANUAL`, `SCHEDULE` or
  `OPTIMIZATION`), a reference to the writer, and the generation the record was written for. A
  fleet operation line is classed by the approval kind of the contract version it runs under. The
  origin is recorded only: nothing in this release acts on it, it is not served over GraphQL, and it
  is deleted with the device and with the tenant. The upgrade appends three nullable columns to the
  attribute generation table, and no existing row is rewritten. A write made by a server of the
  previous release, including while the upgrade rolls out, moves the generation and leaves the
  origin empty, so such a value reads as having no recorded origin. An origin counts only while it
  was written for the attribute's current generation, so a stale origin never describes a newer
  value. No action is needed before upgrading.

## es

- **Las escrituras en los atributos compartidos de un dispositivo registran su procedencia (Preview).** Toda escritura en los atributos `SHARED` de un dispositivo (establecer, eliminar, restaurar, copiar, importar facetas y una línea de operación de flota) registra ahora su origen junto a la generación del atributo: la clase (`MANUAL`, `SCHEDULE` u `OPTIMIZATION`), una referencia al autor y la generación para la que se escribió el registro. Una línea de operación de flota se clasifica según el tipo de aprobación de la versión del contrato bajo la que se ejecuta. El origen solo se registra: nada en esta versión actúa a partir de él, no se sirve por GraphQL y se elimina junto con el dispositivo y con el tenant. La actualización añade tres columnas anulables a la tabla de generaciones de atributos y no reescribe ninguna fila existente. Una escritura hecha por un servidor de la versión anterior, también mientras la actualización se despliega, mueve la generación y deja el origen vacío, de modo que ese valor figura sin origen registrado. Un origen solo cuenta mientras se haya escrito para la generación actual del atributo, así que un origen obsoleto nunca describe un valor más reciente. No hace falta ninguna acción antes de actualizar.

## zh-CN

- **对设备共享属性的写入会记录其来源（Preview）。** 对设备 `SHARED` 属性的每一次写入（设置、取消设置、恢复、复制、分面导入以及舰队操作行）现在都会在属性的代次旁记录其来源：类别（`MANUAL`、`SCHEDULE` 或 `OPTIMIZATION`）、写入者的引用，以及该记录所对应的代次。舰队操作行按其所运行合约版本的批准类型归类。来源仅作记录：此版本中没有任何功能依据它行动，它不会通过 GraphQL 提供，并会随设备和租户一并删除。升级会为属性代次表追加三个可为空的列，不会改写任何现有行。上一版本的服务器所做的写入（包括升级滚动期间）会推进代次，但保持来源为空，因此该值显示为没有记录来源。只有在来源是针对属性当前代次写入时才有效，所以过期的来源绝不会描述更新的值。升级前无需任何操作。
