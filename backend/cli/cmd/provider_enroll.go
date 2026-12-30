// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

const enrollHelp = `Preview. Enroll over a private port-forward to a ready provider identity pod.
Use the public plan and the customer CA for the issuer. You need permission to
read the cluster UID, list pods and forward ports. No operator Secret is needed.

Use a private, unrecorded terminal. Passwords and codes are read without echo.
The TOTP key and recovery codes appear once on the terminal unless you choose
new files in a private directory. Windows supports terminal mode only.

The temporary password lasts 15 minutes. Restarting before confirmation replaces
the pending key. Use fresh output paths. If confirmation is interrupted, keep
the authenticator and try signing in with the new password and a fresh code
when available. Ask the operator to compare the incarnation from provider resolve
before and after enrollment or arrange provider recover. Grants are separate.`

func providerEnrollCommand(kubeContext, namespace *string) *cobra.Command {
	var o bootstrap.ProviderEnrollment
	c := &cobra.Command{
		Use:          "enroll",
		Short:        "Preview. Enroll a provider account with a new password and TOTP",
		Long:         enrollHelp,
		SilenceUsage: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 0 {
				return errors.New("enrollment takes no positional arguments")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, flag := range []string{"temporary-file", "seed-file", "recovery-file"} {
				if cmd.Flags().Changed(flag) && cmd.Flags().Lookup(flag).Value.String() == "" {
					return errors.New("enrollment file paths cannot be empty")
				}
			}
			o.Context, o.Namespace = *kubeContext, *namespace
			return o.Run(cmd.Context())
		},
	}
	c.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return errors.New("invalid enrollment options. Use --help and never pass passwords or codes on the command line")
	})
	f := c.Flags()
	f.StringVar(&o.Plan, "plan", "", "Preview. Path to the public provider JSON plan")
	f.StringVar(&o.Subject, "subject", "", "Preview. Exact provider email")
	f.StringVar(&o.BuiltinCA, "builtin-ca", "", "Preview. Customer CA bundle for the issuer (PEM)")
	f.StringVar(&o.TemporaryFile, "temporary-file", "", "Preview. Private temporary password file (0400 or 0600)")
	f.StringVar(&o.SeedFile, "seed-file", "", "Preview. New private file for the TOTP key (0600)")
	f.StringVar(&o.RecoveryFile, "recovery-file", "", "Preview. New private file for recovery codes (0600)")
	return c
}

func init() {
	referenceTranslations = append(referenceTranslations, struct{ english, spanish, chinese string }{
		english: enrollHelp,
		spanish: `Vista previa. El registro usa una conexión privada mediante reenvío de puertos a un pod de identidad del proveedor que esté listo para recibir tráfico.
Usa el plan público y la CA del cliente para el emisor. Necesitas permisos para leer
el UID del clúster, listar pods y reenviar puertos. No necesitas el Secret del operador.

Usa un terminal privado sin grabación. Las contraseñas y los códigos se introducen sin eco.
La clave TOTP y los códigos de recuperación aparecen una sola vez en el terminal, salvo que
elijas archivos nuevos en un directorio privado. Windows solo admite el modo de terminal.

La contraseña temporal dura 15 minutos. Si reinicias antes de confirmar, se sustituye
la clave pendiente. Usa rutas de salida nuevas. Si se interrumpe la confirmación, conserva
el autenticador e intenta iniciar sesión con la contraseña nueva y un código reciente
cuando sea posible. Pide al operador que compare la encarnación obtenida con provider resolve
antes y después del registro o que ejecute provider recover. Los permisos se conceden por separado.`,
		chinese: `预览。通过专用端口转发连接到已就绪的提供方身份服务 Pod，完成注册。
请使用公开计划和客户提供的签发方 CA。你需要读取集群 UID、列出 Pod 和转发端口的权限，无需操作员的 Secret。

请使用不录制会话的私密终端。输入密码和验证码时不会回显。
除非指定私密目录中的新文件，否则 TOTP 密钥和恢复码只在终端显示一次。Windows 仅支持终端模式。

临时密码的有效期为 15 分钟。在确认前重新开始会替换待确认的密钥。请使用新的输出路径。
如果确认中断，请保留验证器，待登录可用时用新密码和新的验证码尝试登录。
请操作员比较注册前后 provider resolve 返回的身份实例标识，或安排执行 provider recover。授权需单独进行。`,
	})
}
