---
section: whats-new
---

## en

- **Relinking a single sign-on account no longer revives the sessions an unlink ended.** Removing a person's link to an identity provider has always ended the sign-ins made through it. Until now, linking the person on the same connection again, to the same external account or a different one, let a sign-in from before the unlink refresh and count as an open session again while its token had not expired. A single sign-on is now tied to the specific link it was made through, so after an unlink the person must sign in again through the new link. Sign-ins made before the upgrade are ended by a relink as well. Two other effects follow once every pod is upgraded. A single sign-on whose link is removed, or whose connection is deleted or becomes unusable, while it is updating the person's managed memberships is refused as link-required or connection-unusable and changes no membership; the person signs in again once the connection is usable. And a sign-in that has ended can no longer confirm a second-factor enrollment; the person signs in again first.

## es

- **Volver a vincular una cuenta de inicio de sesión único ya no reactiva las sesiones que una desvinculación terminó.** Quitar el vínculo de una persona con un proveedor de identidad siempre ha terminado los inicios de sesión hechos a través de él. Hasta ahora, vincular de nuevo a la persona en la misma conexión, con la misma cuenta externa o con otra, permitía que un inicio de sesión anterior a la desvinculación se renovara y volviera a contar como sesión abierta mientras su token no hubiera caducado. Ahora un inicio de sesión único queda ligado al vínculo concreto por el que se hizo, así que después de una desvinculación la persona debe iniciar sesión de nuevo a través del nuevo vínculo. Los inicios de sesión hechos antes de la actualización también terminan con una nueva vinculación. Cuando todos los pods están actualizados se producen otros dos efectos. Un inicio de sesión único cuyo vínculo se elimina, o cuya conexión se borra o deja de ser utilizable, mientras actualiza las membresías gestionadas de la persona se rechaza como vínculo requerido o conexión no utilizable y no cambia ninguna membresía; la persona inicia sesión de nuevo cuando la conexión vuelve a ser utilizable. Y un inicio de sesión que ya terminó no puede confirmar el alta de un segundo factor; la persona debe iniciar sesión de nuevo antes.

## zh-CN

- **重新关联单点登录账户不再恢复因解除关联而结束的会话。** 解除某人与身份提供方的关联，一直会结束通过该关联进行的登录。此前，如果在同一连接上再次关联此人（无论是同一外部账户还是另一个），解除关联之前的登录会话在其令牌尚未过期时仍可刷新，并再次被视为有效会话。现在，单点登录会话与其所使用的具体关联绑定，因此解除关联后，此人必须通过新的关联重新登录。升级前建立的登录会话同样会因重新关联而结束。所有 Pod 都升级完成后还会出现另外两个效果。单点登录在更新此人的受管成员关系期间，如果其关联被移除，或其连接被删除或变得不可用，会被以需要关联或连接不可用为由拒绝，并且不会更改任何成员关系；待连接恢复可用后，此人重新登录即可。此外，已结束的登录会话不能再确认第二因素注册；此人需要先重新登录。
