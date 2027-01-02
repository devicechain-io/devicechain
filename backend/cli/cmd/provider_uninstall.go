// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	uninstallProviderShort = "Preview. Return the provider console release to observer only"
	uninstallProviderHelp  = `Use a new request ID and the original plan, escrow and trust files.
Withdraw both routes, remove the owned provider workloads and verify their absence.
Keep both databases, broker volume, escrow, generated Secrets and receipts.
Repeat with the same request after interruption. Full removal is manual.`
	attachProviderHelp = `After provider uninstall, use a new request ID and the original escrow and trust files.
After offline restore, reuse the restore request ID. Omit --temporary-file in both cases.
Install verifies retained state privately and requires fresh sign-in.`
	restoreProviderShort = "Preview. Verify paired provider backups and restore offline"
	restoreProviderHelp  = `Restore both databases from the same marked recovery point before running this command.
Use a fresh cluster, the authorized plan and the original escrow. Reuse one request ID
for retries and the subsequent provider install. Review revocations and quarantined
grants before publishing. See https://docs.devicechain.io/deployment/fleet-provider-databases#backup-and-restore`
)

func providerUninstallCommand(kubeContext, namespace *string) *cobra.Command {
	var o bootstrap.ProviderInstallOptions
	sub := &cobra.Command{Use: "uninstall", Short: uninstallProviderShort, Long: uninstallProviderHelp, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context, o.Namespace = *kubeContext, *namespace
			return bootstrap.UninstallProvider(cmd.Context(), o, cmd.OutOrStdout())
		}}
	providerFileArguments(sub)
	flags := sub.Flags()
	addProviderPlanFlag(flags, &o.ProviderOptions)
	addProviderRequestFlags(flags, &o.ProviderOptions)
	addProviderTrustFlags(flags, &o)
	return sub
}

func addProviderTrustFlags(flags *pflag.FlagSet, o *bootstrap.ProviderInstallOptions) {
	flags.StringVar(&o.ConsoleCA, "console-ca", "", "Preview. Path to the independent console CA bundle")
	flags.StringVar(&o.BuiltinCA, "builtin-ca", "", "Preview. Path to the built-in issuer CA bundle")
	flags.StringVar(&o.ExternalPins, "external-pins", "", "Preview. Path to the external OIDC endpoint and callback pins")
	flags.StringVar(&o.ExternalCA, "external-ca", "", "Preview. Path to the external issuer CA bundle")
}

func init() {
	referenceTranslations = append(referenceTranslations, []struct{ english, spanish, chinese string }{
		{uninstallProviderShort, "Vista previa. Volver a dejar solo el observador en la versión de la consola del proveedor", "预览。将提供商控制台版本恢复为仅运行观察者"},
		{uninstallProviderHelp, `Usa un ID de solicitud nuevo y el plan, el archivo de custodia y los archivos de confianza originales.
Retira ambas rutas, elimina las cargas propias del proveedor y comprueba su ausencia.
Conserva las dos bases de datos, el volumen del broker, el archivo de custodia, los Secrets generados y los comprobantes.
Tras una interrupción, repite la misma solicitud. La retirada completa es manual.`, `使用新的请求 ID 和原来的计划、密钥托管文件及信任文件。
撤下两条路由，移除所属的提供商工作负载，并确认这些工作负载均已删除。
保留两个数据库、消息代理卷、密钥托管文件、生成的 Secret 和回执。
中断后使用同一请求重试。彻底移除需手动操作。`},
		{attachProviderHelp, `Después de provider uninstall, usa un ID nuevo y los archivos originales de custodia y confianza.
Después de la restauración sin conexión, reutiliza el ID de restore. Omite --temporary-file en ambos casos.
La instalación verifica el estado conservado en privado y exige iniciar sesión de nuevo.`, `执行 provider uninstall 后，使用新请求 ID 和原来的托管文件及信任文件。
离线恢复后，沿用 restore 的请求 ID。两种情况均省略 --temporary-file。
安装时会在私有环境中验证保留的状态，用户需重新登录。`},
		{restoreProviderShort, "Vista previa. Verificar copias emparejadas del proveedor y restaurar sin conexión", "预览。验证提供商配对备份并离线恢复"},
		{restoreProviderHelp, `Antes de ejecutar el comando, restaura ambas bases de datos desde el mismo punto marcado.
Usa un clúster nuevo, el plan autorizado y el archivo de custodia original. Mantén el mismo ID para los reintentos
y para provider install. Revisa las revocaciones y los permisos en cuarentena antes de publicar.
Consulta https://docs.devicechain.io/deployment/fleet-provider-databases#backup-and-restore`, `运行此命令前，从带有相同恢复点标记的备份还原两个数据库。
使用新集群、已授权的计划和原始密钥托管文件。重试和后续 provider install 均沿用同一请求 ID。
发布前请复核撤销记录和隔离的授权。参见 https://docs.devicechain.io/deployment/fleet-provider-databases#backup-and-restore`},
	}...)
}

// Cobra's default parse errors repeat the offending argument.
func providerFileArguments(sub *cobra.Command) {
	sub.Args = func(_ *cobra.Command, args []string) error {
		if len(args) != 0 {
			return errors.New("provider lifecycle commands take no positional arguments")
		}
		return nil
	}
	sub.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return errors.New("invalid provider options. Use --help and supply credentials only through files and Secrets")
	})
}
