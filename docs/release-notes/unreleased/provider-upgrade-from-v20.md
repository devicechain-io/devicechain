---
section: whats-new
order: 132
---

## en

- **Upgrade a provider console from v2.0.0 (Preview).** `dcctl fleet-manager provider upgrade` moves a console that v2.0.0 installed to v2.1.0. Sign-in is closed while it runs, and accounts and projects are kept. If it is interrupted, run the same command again. After a crash, dcctl first asks you to free its lock with `dcctl instances reclaim`. See [Fleet manager](./fleet-manager.md#rerun).

## es

- **Actualizar una consola del proveedor desde v2.0.0 (vista previa).** `dcctl fleet-manager provider upgrade` lleva a v2.1.0 una consola instalada con v2.0.0. El inicio de sesión permanece cerrado mientras se ejecuta, y se conservan las cuentas y los proyectos. Si se interrumpe, ejecuta de nuevo el mismo comando. Tras un cierre inesperado, dcctl pide antes que liberes su bloqueo con `dcctl instances reclaim`. Consulta [Gestor de flota](./fleet-manager.md#rerun).

## zh-CN

- **从 v2.0.0 升级提供方控制台（预览）。** `dcctl fleet-manager provider upgrade` 可将 v2.0.0 安装的控制台升级到 v2.1.0。升级期间登录会关闭，账户和项目均会保留。如果升级中断，请再次运行同一命令。如果 dcctl 意外终止，它会先要求你使用 `dcctl instances reclaim` 释放锁。请参阅[舰队管理器](./fleet-manager.md#rerun)。
