---
section: whats-new
---

## en

- **Relinking a single sign-on account no longer revives the sessions an unlink ended.** Removing a person's link to an identity provider has always ended the sign-ins made through it. Until now, linking the person on the same connection again, to the same external account or a different one, let a sign-in from before the unlink refresh and count as an open session again while its token had not expired. A single sign-on is now tied to the specific link it was made through, so after an unlink the person must sign in again through the new link. Sign-ins made before the upgrade keep the earlier check until they expire.

## es

- **Volver a vincular una cuenta de inicio de sesión único ya no reactiva las sesiones que una desvinculación terminó.** Quitar el vínculo de una persona con un proveedor de identidad siempre ha terminado los inicios de sesión hechos a través de él. Hasta ahora, vincular de nuevo a la persona en la misma conexión, con la misma cuenta externa o con otra, permitía que un inicio de sesión anterior a la desvinculación se renovara y volviera a contar como sesión abierta mientras su token no hubiera caducado. Ahora un inicio de sesión único queda ligado al vínculo concreto por el que se hizo, así que después de una desvinculación la persona debe iniciar sesión de nuevo a través del nuevo vínculo. Los inicios de sesión hechos antes de la actualización conservan la comprobación anterior hasta que caducan.

## zh-CN

- **重新关联单点登录账户不再恢复因解除关联而结束的会话。** 解除某人与身份提供方的关联，一直会结束通过该关联进行的登录。此前，如果在同一连接上再次关联此人（无论是同一外部账户还是另一个），解除关联之前的登录会话在其令牌尚未过期时仍可刷新，并再次被视为有效会话。现在，单点登录会话与其所使用的具体关联绑定，因此解除关联后，此人必须通过新的关联重新登录。升级前建立的登录会话在过期前仍沿用原来的检查。
