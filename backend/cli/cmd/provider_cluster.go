// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"io"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

const (
	clusterShort = "Preview. Manage cluster inventory access"
	clusterAdd   = "Preview. Add a cluster or renew its read-only credential"
	clusterDrop  = "Preview. Disconnect a cluster and revoke reader access"
	clusterHelp  = `Run dcctl executor enroll on the remote cluster first.
Use --claim for a legacy registration. Fleet stops using the token after
90 days. The cluster accepts it until its account is deleted there.
Renew with add --renew, the current --generation and a fresh --request.
After an interruption, repeat the same --request.`
	removeHelp = `Omit --generation to see the current generation and state.
Removal keeps inventory, adoptions and placement history.
If the remote cluster is unreachable, local access stops. The remote token
still works until you delete its account. Repeat the same --request after
an interruption or run the printed command on the enrolled cluster.`
)

func providerClusterCommand(kubeContext, namespace *string, run func(context.Context, bootstrap.ProviderClusterOptions, io.Writer) error) *cobra.Command {
	group := &cobra.Command{Use: "cluster", Short: clusterShort, Args: cobra.NoArgs}
	for _, op := range []string{"add", "remove"} {
		var o bootstrap.ProviderClusterOptions
		var claim, renew bool
		sub := &cobra.Command{Use: op, Short: clusterDrop, Long: removeHelp, SilenceUsage: true,
			RunE: func(cmd *cobra.Command, _ []string) error {
				o.Context, o.Namespace, o.Operation = *kubeContext, *namespace, op
				if op == "add" {
					if claim && renew || renew != cmd.Flags().Changed("generation") || renew && o.ExpectedGeneration == "" {
						return errors.New("--claim and --renew are mutually exclusive. Use --generation with --renew only")
					}
					if claim {
						o.Operation = "claim"
					}
					if renew {
						o.Operation = "renew"
					}
				}
				return run(cmd.Context(), o, cmd.OutOrStdout())
			}}
		providerFileArguments(sub)
		flags := sub.Flags()
		addProviderPlanFlag(flags, &o.ProviderOptions)
		addProviderRequestFlags(flags, &o.ProviderOptions)
		flags.StringVar(&o.RemoteContext, "remote-context", "", "Preview. Remote cluster context")
		flags.StringVar(&o.ClusterID, "cluster-id", "", "Preview. Cluster ID in this project")
		flags.StringVar(&o.ExpectedGeneration, "generation", "", "Preview. Current registration generation")
		_ = sub.MarkFlagRequired("remote-context")
		_ = sub.MarkFlagRequired("cluster-id")
		if op == "add" {
			sub.Short, sub.Long = clusterAdd, clusterHelp
			flags.BoolVar(&claim, "claim", false, "Preview. Claim a legacy registration")
			flags.BoolVar(&renew, "renew", false, "Preview. Replace the reader credential")
		}
		group.AddCommand(sub)
	}
	return group
}

func init() {
	referenceTranslations = append(referenceTranslations, []struct{ english, spanish, chinese string }{
		{clusterShort, "Vista previa. Gestionar el acceso al inventario de clústeres", "预览。管理集群清单访问权限"},
		{clusterAdd, "Vista previa. Añadir un clúster o renovar su credencial de solo lectura", "预览。添加集群或续订其只读凭据"},
		{clusterDrop, "Vista previa. Desconectar un clúster y revocar el acceso de lectura", "预览。断开集群连接并撤销读取权限"},
		{"Preview. Remote cluster context", "Vista previa. Contexto del clúster remoto", "预览。远程集群的上下文"},
		{"Preview. Cluster ID in this project", "Vista previa. ID del clúster en este proyecto", "预览。集群在此项目中的 ID"},
		{"Preview. Current registration generation", "Vista previa. Generación actual del registro", "预览。当前的注册代次"},
		{"Preview. Claim a legacy registration", "Vista previa. Asumir un registro antiguo", "预览。接管旧注册"},
		{"Preview. Replace the reader credential", "Vista previa. Sustituir la credencial de lectura", "预览。替换读取凭据"},
		{clusterHelp, `Ejecuta primero dcctl executor enroll en el clúster remoto.
Usa --claim para un registro antiguo. Fleet deja de usar el token a los
90 días. El clúster lo acepta hasta que se elimine allí su cuenta.
Para renovarla, usa add --renew con la --generation actual y un --request nuevo.
Tras una interrupción, repite el mismo --request.`, `先在远程集群上运行 dcctl executor enroll。
使用 --claim 接管旧注册。Fleet 在 90 天后停止使用令牌。
在该集群上删除对应账号之前，集群仍会接受该令牌。
续订时使用 add --renew、当前的 --generation 和新的 --request。
中断后请使用相同的 --request 重试。`},
		{removeHelp, `Omite --generation para ver la generación y el estado actuales.
Se conservan el inventario, las adopciones y el historial de ubicaciones.
Si el clúster remoto no responde, se corta el acceso local. El token remoto
sigue funcionando hasta que elimines su cuenta. Tras una interrupción, repite
el mismo --request o ejecuta el comando indicado en el clúster inscrito.`, `省略 --generation 可查看当前代次和状态。
移除后会保留清单、接管记录和放置历史。
如果远程集群无法访问，本地会断开连接。远程令牌在删除其账号前仍然有效。
中断后请使用相同的 --request 重试，或在原登记集群上运行输出的命令。`},
	}...)
}
