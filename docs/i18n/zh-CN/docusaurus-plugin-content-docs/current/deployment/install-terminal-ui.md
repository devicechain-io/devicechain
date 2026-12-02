---
title: 安装终端界面
description: 在全屏终端界面中运行 dcctl install，在安装任何内容之前引导你完成检查、选择选项并审核计划。
---

# 安装终端界面 {#install-terminal-ui}

`dcctl install local --ui=tui` 在全屏终端界面中运行集群安装。它会显示安装将要做什么，在屏幕上运行只读的预检，让你更改集群选项，并在安装任何内容之前请你批准确切的计划。随后它会显示正在运行的各个安装阶段，最后显示结果以及接下来要运行的命令。

```bash
dcctl install local --ui=tui
dcctl install local --ui=tui --kube-context prod
```

在此版本中，终端界面是**可选的**：不加 `--ui` 时，无论是否在终端中运行，`dcctl install` 的输出、提示和退出方式都与以往完全相同。两种方式安装的内容相同，使用相同的参数、相同的检查和相同的退出状态；安装具体做什么，请参见[安装集群](./bootstrap.md#install)。集群上的实例有自己的终端界面：请参见[实例：`dcctl bootstrap --ui=tui`](#bootstrap-ui)。

本页中的屏幕截图由终端界面自身的测试数据生成，因此其中的名称、版本和路径都只是示例。

## 何时使用 {#when-to-use}

手动安装、并希望在计划运行之前先查看它时，请使用终端界面：

- **首次安装。** 预检会显示本机缺少什么，并给出每一项的修复方法；当 Docker 资源不足时，可以在屏幕上切换到 Compact 规模。
- **以前没有运行过的安装**，例如新的现有集群、HA 或很长的参数列表。审核屏幕会在任何更改发生之前，列出将要创建或复用的内容、你传入的每个参数以及各项警告。
- **为脚本准备命令。** 审核屏幕会显示等效的非交互式命令，你可以把它复制到脚本或运维手册中。

在脚本、CI 作业以及其他无人值守运行的场景中，使用屏幕阅读器时，以及希望把安装输出保留在终端回滚历史或日志文件中时，请使用纯文本输出（默认值，或 `--ui=plain`）。两种方式安装的内容完全相同。

## 何时使用终端界面 {#when-used}

`--ui` 接受以下三个值之一：

| 值 | 效果 |
| --- | --- |
| `plain`（默认） | `dcctl install` 一直以来输出的文本。 |
| `tui` | 终端界面可用时使用该界面，否则使用纯文本输出，并在 stderr 中打印一行说明。 |
| `auto` | 在交互式终端上使用终端界面，在其他所有情况下（包括使用 `--yes` 或 `--dev` 时）使用纯文本输出。 |

即使使用 `--ui=tui`，在以下情况下也会得到纯文本输出，不含转义序列，也不会出现新的提示：

- stdin、stdout 或 stderr 被重定向到文件或管道；
- `CI` 环境变量的值非空；
- `TERM` 为 `dumb`，或在 Linux 和 macOS 上为空或未设置；
- Windows 控制台无法处理虚拟终端序列（旧版控制台主机）；
- 传入了 `--dry-run`，它始终输出原有的演练输出。

显式指定 `--ui=tui` 时，dcctl 会在 stderr 中打印一行，说明为何继续使用纯文本输出。

使用 `--ui=tui --yes` 或 `--ui=tui --dev` 时，终端界面**只显示进度**：没有用于选择或审核的屏幕，不会等待你操作，安装结束后自动退出。

`--ui=tui` 不能与 `--output json` 同时使用；这种组合会在任何操作开始之前被拒绝。

在交互式终端上不加 `--ui` 运行 `dcctl install` 或 `dcctl bootstrap` 时，dcctl 会在开始之前向 stderr 输出一行：

```text
hint: run with --ui=auto for the terminal UI (--ui=plain keeps this output and silences this hint)
```

以下情况不会输出该提示：传入了任意值的 `--ui`；使用了 `--yes`、`--dev` 或 `--dry-run`；使用了 `--output json`；或者终端界面本来就无法使用（有流被重定向、设置了 `CI`，或 `TERM` 为空或为 `dumb`）。它从不输出到 stdout，其余输出保持不变。

## 哪些操作会开始安装，哪些不会 {#what-starts-an-install}

在审核屏幕上选择 **Approve and install** 并按 `y` 确认之前，不会安装任何内容。在此之前，终端界面只进行读取：欢迎屏幕显示计划，预检与纯文本安装运行的只读检查完全相同。

在批准之前离开不会更改任何内容。在此之前选择 Exit、按 Ctrl+C、收到中断信号或终端界面停止，命令都会结束且不做任何更改，退出状态为 1。如果安装开始之后终端界面停止工作，同一次安装会以纯文本输出继续进行；安装绝不会被启动第二次。

批准审核即是对计划所需一切的回答。特别是，如果本地 kind 集群尚不存在，批准同时会回答是否创建它的问题，且仅针对该集群和该计划。返回并更改任何内容都会生成新的计划，新计划需要重新运行检查并单独审核。

## 各个屏幕 {#screens}

### 启动画面 {#splash}

显示 DeviceChain 徽标和 dcctl 版本。它不执行任何操作。在支持的本地终端上，它会显示最长 1.2 秒的动画；其他情况下显示静态徽标或一行标题。按任意键即可跳过，且该按键不会传递到下一个屏幕。在启动画面上按 Ctrl+C 会退出。传入 `--no-splash` 可不显示启动画面。通过 SSH 时它从不显示动画，使用 `--yes`、`--dev`、`--dry-run` 或 `--help` 时从不显示。

![启动画面：DeviceChain 徽标、"Prepare a Kubernetes cluster"、dcctl 版本和 "any key: skip"。](/img/install-terminal-ui/splash.svg)

### 欢迎 {#welcome}

显示命令的范围（"This installs shared cluster prerequisites. Create an instance later with dcctl bootstrap."）、命令行解析出的目标、规模、拓扑和镜像来源，以及 "No changes have been made." 字样。Continue 会运行预检。

![本地 kind 集群的欢迎屏幕：提供程序、目标、规模、拓扑和镜像，"No changes have been made."，以及 Continue 和 Exit 操作。](/img/install-terminal-ui/welcome.svg)

### 预检 {#preflight}

只读检查会在运行时逐项显示。每项检查都以文字显示：`PASS`、`WARN`、`FAIL`、`UNKNOWN`、`NOT NEEDED`、`NOT CHECKED` 或 `INFO`。用方向键移动到某项检查即可查看其修复方法。

- **Recheck** 在你修复问题后重新运行检查。
- **Switch to Compact**（或切换回 Standard）会说明这一更改意味着什么，然后针对新规模重新运行所有检查。
- **Choose another context** 从 kubeconfig 中的名称里选择一个现有集群。
- 只要有任何检查失败，**Continue 就不可用**，屏幕上也没有绕过的办法。命令行上的 `--skip-preflight` 仍然是跳过检查的唯一方式。

![有两项失败的预检屏幕：引擎内存 6.0Gi 及其修复方法 "give Docker >= 4 CPUs and >= 8Gi, or re-run install with --compact"，以及端口 1883 被占用。Continue 显示为不可用。](/img/install-terminal-ui/preflight-fail.svg)

修复方法是供你执行的文字：终端界面从不替你安装软件、更改 Docker 设置或停止进程。请在另一个窗口中修复问题，然后选择 **Recheck**。

#### 现有集群检查 {#preflight-advisory}

使用 `--kube-context` 时，检查之后会出现一组 "Existing cluster (advisory)"。它向集群提出只读问题：API 服务器的名称能否解析，它是否以该上下文信任的 TLS 证书应答，该上下文的凭据是否被接受，以及这些凭据能否创建安装所创建的资源。它还会检查本机能否访问此计划下载所用的提供程序、chart 和镜像仓库。这些检查只是建议：发现的问题显示为 `WARN`，无法判断的显示为 `UNKNOWN` 或 `NOT CHECKED`，并且从不阻止 Continue。

- **凭据插件。** 通过 exec 插件获取凭据的上下文（GKE、EKS 和 AKS 的上下文通常如此）会像 kubectl 那样运行该插件来进行身份验证：从不以交互方式运行，没有终端，输入为空，最长 10 秒；时间用完或你离开该屏幕时，插件及其启动的所有进程都会被一并停止（macOS 上的例外是插件在独立会话中启动的进程，它可能继续运行）。插件输出的凭据只会发送给该上下文的 API 服务器，并且从不显示。必须以交互方式运行的插件（`interactiveMode: Always`）不会运行，显示为 `NOT CHECKED`；未安装的插件显示为 `WARN`；运行失败、挂起或没有输出可用凭据的插件显示为 `UNKNOWN`。插件输出的错误信息从不显示，因为其中可能包含令牌或密钥：该行只说明插件是如何失败的，针对该上下文运行 `kubectl auth whoami` 可以看到插件自己的信息。旧式的 `auth-provider` 条目从不运行。
- **仓库。** 只检查此计划所安装组件的 chart 仓库，因此 Compact（不包含监控）以及 Advanced 面板中的监控和 CloudNativePG 选项都会改变检查列表。Ingress 控制器的 chart 跟随集群而定：始终检查 Traefik 的，当集群已在运行 ingress-nginx 时（除非指定 `--remove-legacy-ingress`，安装会保留它）也检查 ingress-nginx 的，依据是集群的 IngressClass。
- **代理。** 这些检查从不经过代理。当上下文或环境（`HTTPS_PROXY` 等）中配置了代理时，需要经过该代理的行显示为 `NOT CHECKED`。

### 集群选项 {#cluster-choices}

目标（可重命名的托管本地 kind 集群，或现有上下文）、规模（Standard 或 Compact）以及拓扑（Single 或 HA）。在命令行上设置的值会标明是由哪个参数设置的。Compact 会省略的内容会在其下方说明。

![集群选项屏幕：Target、Cluster、Footprint 和 Topology，以及 Continue、Advanced、Preflight 和 Exit 操作。](/img/install-terminal-ui/choices.svg)

**Advanced** 会打开一个面板，其中可编辑监控组件、内置的 CloudNativePG operator，以及在 Compact 下的 TLS。它会按计划的实际结果显示是否进行数据库备份。命令行中给出的其他所有参数都会按名称列在其中，并原样带入安装。凭据只显示为 "configured (hidden)"。

![Advanced settings 面板：从命令行带入的参数、监控组件编辑器、显示为 "configured (hidden)" 的告警 webhook，以及是否进行数据库备份。](/img/install-terminal-ui/advanced.svg)

每项更改都按命令行的方式进行校验，因此命令行会拒绝的组合在屏幕上同样会被拒绝，并且会针对更改后的计划重新运行只读检查。

### 审核 {#review}

按命令行的解析方式展示计划：目标及其是新建还是复用、版本和镜像仓库、规模和拓扑、TLS、监控、备份、各项警告，以及集群状态的保存位置。页面还会显示**等效命令**：使用 `--yes`、可重现此计划的非交互式 `dcctl install` 命令。告警 webhook 等凭据在其中只以占位符显示，此时该命令会被标记为模板。

![现有集群的审核屏幕：计划、两项警告，以及标记为模板的等效命令，其中告警 webhook 显示为 "&lt;redacted: supply privately&gt;"。](/img/install-terminal-ui/review-template.svg)

等效命令会按你所用的 shell 加引号：Windows 上为 PowerShell，其他系统上为 POSIX shell。它从不包含 `--ui`。其中包含你给出的参数和你在屏幕上做出的选择，每一项都写明取值，例如 `--compact=true`，并用 `--yes` 代替你的批准；保留默认值的设置不会出现。运行模板之前，请先把每个 `<...>` 占位符替换为实际值；请以私密方式提供凭据，例如从文件或密钥管理器读取，而不要在会被 shell 历史记录保存的地方直接输入。

审核页面打开时焦点位于 **Back**，页面稳定之前按下的键会被忽略。随后 **Approve and install** 会再询问一次：*Install this plan now?* 只有 `y` 表示同意，而且只在该问题显示片刻之后才有效；`n`、Esc 或 Enter 会返回审核页面。`y` 在之前的任何屏幕上都不是操作键，因此多按一次 Enter，或在终端仍显示之前屏幕时按下的键，永远不会批准安装。

![审核屏幕的确认："Install this plan now? Press y to install it. n, Esc or Enter returns to the review; nothing is installed."](/img/install-terminal-ui/review-confirm.svg)

### 进度 {#progress}

显示各个安装阶段，每个阶段都有一个状态词（`DONE`、`RUN`、`WAIT`、`FAIL`、`STOP`）和自己的进度条。只有存在可实际计数的内容（例如 OpenTofu 操作或已就绪的副本 `2/3`）时，进度条才表示实际度量；否则会用一个标记表示工作正在进行。总进度条统计的是适用阶段中已完成的阶段数。它从不表示安装的百分比，也从不估计剩余时间，剩余时间始终显示为 `Remaining: unknown`。如果一段时间内没有观察到新的进展，屏幕会说明工作仍在进行，而不会称其为卡住。最后一个阶段之后会显示 `Finalizing`，直到安装报告其结果。

按 `l` 打开日志面板，其中显示已去除凭据的安装输出。PgUp 和 PgDn 用于滚动并暂停日志；`f` 或 End 会重新跟随日志。

![进度屏幕：六个阶段中已完成三个，集群前置组件阶段进行到 63 项操作中的第 41 项，"Remaining: unknown"，日志面板已打开。](/img/install-terminal-ui/progress.svg)

**安装过程中按 Ctrl+C** 会安全地停止安装：屏幕会显示 "Interrupt received. Waiting for the operation to stop safely. Nothing is being rolled back."，并一直保留到安装停止。第二次按 Ctrl+C 会立即退出而不再等待，与纯文本安装相同。Esc 从不会停止安装。

![按下 Ctrl+C 之后的进度屏幕："Interrupt received. Waiting for the operation to stop safely. Nothing is being rolled back. Press Ctrl+C again to exit immediately without waiting."](/img/install-terminal-ui/stopping.svg)

### 结果 {#result}

- **成功**显示 "Shared prerequisites installed"，并列出集群、其规模、TLS、监控、备份和连接预算。集群没有自己的控制台，因此不会显示控制台。下一步是在终端界面中于该集群上创建实例的 `dcctl bootstrap … --ui=tui` 命令。Done 以 0 退出。
- **失败**会指出失败的阶段及其原因、可能已更改的内容、集群锁是否已释放、用于检查集群的命令以及修复方法。安装是收敛的，因此修复方法是纠正原因后**再次运行同一命令**；屏幕会显示用于重新运行的命令。**Review for re-run** 会在失败的运行完全停止后，将同一请求重新带回审核。不会回滚任何内容，关闭失败屏幕也绝不会把结果变为成功：dcctl 以 1 退出。
- 如果安装**已记录但在就绪等待超时时副本仍在加入**，会显示为说明这一情况的失败，绝不会显示为成功。

![成功屏幕："DONE Shared prerequisites installed"，以及目标、规模、TLS、监控、备份、连接数、"Console: none for a cluster"、下一条命令和等效命令。](/img/install-terminal-ui/success.svg)

![失败屏幕：失败的阶段及其原因（其中的凭据显示为 [redacted]）、可能已更改的内容、锁和记录的状态、修复方法、检查命令、标记为模板的重新运行命令，以及 Exit 和 Review for re-run 操作。](/img/install-terminal-ui/failure.svg)

dcctl 退出时会恢复终端并输出一段简短摘要：结果、目标和下一条命令，例如 `create an instance: dcctl bootstrap local <instance> --ui=tui`。其中不包含任何凭据。

## 按键 {#keys}

| 按键 | 安装之前 | 安装期间及之后 |
| --- | --- | --- |
| Tab / Shift+Tab | 在字段和操作之间移动 | 在结果屏幕的操作之间移动 |
| ↑ / ↓ | 选择选项，或在检查之间移动 | — |
| Space | 切换选项 | — |
| Enter | 执行选中的操作 | 在结果屏幕上执行选中的操作 |
| `y` / `n` | 确认或拒绝审核页面请求的批准 | 回答安装在屏幕上提出的问题（只显示进度的运行） |
| Esc | 返回上一个屏幕（保留你的更改） | 关闭帮助。从不会停止安装 |
| `?` / F1 | 当前屏幕的帮助：它的按键及其作用。输入名称时 F1 同样可用 | 帮助，在每个屏幕上。从不会暂停安装 |
| `l`、PgUp / PgDn、`f` / End | — | 打开日志面板、滚动、跟随 |
| `q` | 移动到 Exit | 安装结束后退出 |
| Ctrl+C | 退出；不做任何更改 | 安全地停止安装；再按一次立即退出 |

每个屏幕的底部都会列出在该屏幕上可用的按键，其帮助列出的按键与之完全相同，并简要说明该屏幕的作用。帮助不会更改任何内容：帮助打开时，Esc、`?` 或 F1 关闭帮助，方向键和 PgUp / PgDn 滚动帮助，除 Ctrl+C（保持原有含义）外，其他按键都不起作用。在批准后会启动操作的屏幕上（审阅屏幕，以及 `dcctl setup local` 的交接屏幕和实例审阅屏幕），打开或关闭帮助也算一次按键，因此该屏幕会等键盘再次安静下来后才接受按键。鼠标报告处于关闭状态，因此用鼠标选择和复制文本的方式与在任何终端中相同。选中的控件用 `›` 标记并反色显示，从不只靠颜色区分。

## 终端与无障碍 {#accessibility}

终端界面会根据终端的能力进行调整。每种状态都以文字显示，因此不依赖颜色：

| 终端 | 显示效果 |
| --- | --- |
| 真彩色，Unicode | 全彩色、DeviceChain 徽标、用色块绘制的进度条 |
| 256 色，Unicode | 同上，使用最接近的 256 色调色板 |
| 16 色，或无法确定是否支持 Unicode | ASCII 边框和进度条，用文字标题代替徽标，静态的 `working` 标记 |
| 设置了 `NO_COLOR` | 完全没有颜色，用文字标题代替徽标；由文字表示每种状态，没有任何动画 |

`NO_COLOR` 优先于 `CLICOLOR_FORCE`。通过 SSH 时启动画面为静态。布局会随终端尺寸变化：100×30 及以上为完整布局，80 列及以上为单列布局，60 列及以上为不带外边框的紧凑布局。终端小于 60×16 时，安装之前的屏幕会请你放大窗口或使用 `--ui=plain`；安装期间则显示一个最简状态块。调整窗口大小从不会取消或重新开始任何操作。

**使用屏幕阅读器时，请使用 `--ui=plain`。** 终端界面会重绘整个屏幕，屏幕阅读器难以跟随，它也不是为屏幕阅读器设计的。`--ui=plain`（默认值）以普通文本行和提示的形式执行相同的安装，并且会一直保留：无论以后默认值如何变化，它都可以使用。

在 Windows 上，终端界面需要能处理虚拟终端序列的控制台：Windows Terminal，或当前 Windows 10 和 11 的控制台主机，配合 PowerShell 或 `cmd` 使用。它不需要 Bash、WSL 或其他工具。在旧版控制台上使用 `--ui=tui` 时，dcctl 会在 stderr 中打印一行，说明控制台不支持虚拟终端序列，然后继续使用纯文本输出。每次退出时（包括按 Ctrl+C 和出错时），控制台的模式都会恢复原样。

## 退出状态 {#exit-status}

退出状态与纯文本安装相同：安装成功时为 0，安装失败、被拒绝或被停止时为 1。离开某个屏幕从不会改变退出状态。

## 取消和重新运行 {#cancel-rerun}

- **批准之前**，随时可以通过 Exit、先按 `q` 再按 Enter，或按 Ctrl+C 离开。没有做任何更改，因此无需清理。准备好后再次运行该命令即可；屏幕会重新从命令行参数开始，而不是从你上次做出的选择开始。要保留这些选择，请运行审核屏幕显示的等效命令；如果想再次看到这些屏幕，请加上 `--ui=tui`。
- **批准之后**，按 Ctrl+C 会请求安装在安全的位置停止并等待它停止；再按一次 Ctrl+C 会立即退出。无论哪种情况都不会回滚任何内容，集群可能处于部分安装的状态。
- **要完成已停止或失败的安装**，请修复原因并再次运行同一命令。安装是收敛的：已就位的内容会保留，缺少的内容会补上。在失败屏幕上，**Review for re-run** 可以在不离开终端界面的情况下完成这一操作：它把同一请求带回审核屏幕，等待新的批准。另请参见[重新运行 install](./bootstrap.md#re-running-install)。

## 脚本和 CI {#scripts-and-ci}

不加 `--ui` 或使用 `--ui=plain` 时，`dcctl install` 和 `dcctl bootstrap` 的行为与以往完全相同：相同的输出、相同的提示（通过管道向 stdin 输入的 `y` 仍会回答是否创建 kind 集群的问题），以及相同的退出状态。请让脚本使用纯文本输出，并传入 `--yes`：

```bash
dcctl install local --ui=plain --yes
```

在脚本中使用 `--ui=auto` 也是安全的：只有当 stdin、stdout 和 stderr 都是交互式终端时它才会选择终端界面，并且在使用 `--yes` 或 `--dev` 时从不选择。`--ui=tui` 与 `--yes` 一起使用时会显示没有任何需要回答的进度屏幕，适合手动观察无人值守的安装。`dcctl setup local` 没有纯文本形式；请改用 `dcctl install` 和 `dcctl bootstrap` 以脚本方式执行它的两个步骤。

## 实例：`dcctl bootstrap --ui=tui` {#bootstrap-ui}

`dcctl bootstrap` 接受与 `dcctl install` 相同的 `--ui` 标志，取值相同（三个值）、默认值相同（`plain`），何时使用终端界面的规则也相同。不加 `--ui`，或者不在交互式终端中、在 CI 中、`TERM=dumb` 或使用 `--dry-run` 时，它的输出、提示和退出方式与以往完全相同。托管口令的来源和顺序也相同：先是 `--escrow-passphrase-file`，然后是 `DCCTL_ESCROW_PASSPHRASE`，最后是你本人。

```bash
dcctl bootstrap local my-instance --ui=tui
dcctl bootstrap local prod --kube-context prod --host iot.example.com --ui=tui
```

在交互式终端上使用 `--ui=tui` 时：

1. **实例选项。** 实例名称、主机、配置文件、额外的功能区域、TLS 和对象存储，均按命令行预先填写，并标明设置每一项的标志。集群的规模和拓扑不在这里选择：运行开始时从集群读取。
2. **根密钥托管。** 托管文件写入的位置，或者带有永久丢失警告的 `--no-escrow`。继续之前，会用 bootstrap 自己的规则检查路径：位于实例状态目录（`dcctl destroy` 会删除该目录）之内的路径会被拒绝。如果由文件或环境变量提供口令，屏幕会说明这一点，不会询问任何内容。
3. **审核。** bootstrap 将要构建的实例，与命令行解析的结果一致，并附有作为模板的等效非交互式命令。你在命令行上给出的其他所有标志都会列出，并原样带入运行。只有**批准并创建实例**（再按 `y` 确认）才会开始运行；与所有审核屏幕一样，它在稳定之前不接受按键。
4. **进度。** bootstrap 的各个阶段，显示方式与安装的进度屏幕相同。运行到托管步骤时会在屏幕上询问口令两次，你输入的任何内容都不会显示。
5. **运行之后。** 托管回执及其保管提醒、一次性的首次登录密码（仅在你要求时显示），以及带有控制台地址的实例摘要。

![实例选项屏幕：名称、主机、配置文件、额外的功能区域、TLS、对象存储，以及显示为继承且只读的集群规模。](/img/install-terminal-ui/bootstrap-instance.svg)

![根密钥托管屏幕：托管文件的用途、写入托管文件或不托管根密钥（--no-escrow）的选择，以及文件位置。](/img/install-terminal-ui/bootstrap-escrow.svg)

![托管回执：托管文件的路径、把它复制到本机以外的提醒、未勾选的保管确认框，以及 dcctl secrets escrow verify 命令。](/img/install-terminal-ui/bootstrap-receipt.svg)

![实例就绪屏幕：控制台地址、账号、密码的保存位置、配置文件、备份、托管文件路径、后续步骤，以及作为模板的等效命令。](/img/install-terminal-ui/bootstrap-success.svg)

口令从不出现在任何屏幕、日志面板或等效命令中：模板会为它指定一个占位文件 `--escrow-passphrase-file=<file holding the escrow passphrase>`。首次登录密码只有在你选择 **Show once** 之后才会显示，而且只显示在该屏幕上；选择 **Skip** 则会把它留在屏幕所指明的 Secret 中。

使用 `--ui=tui --yes` 或 `--ui=tui --dev` 时，没有选项，也没有审核：屏幕只显示命令行所描述的那次 bootstrap 的进度，并在结束时退出。如果没有文件或环境变量提供托管口令，仍会在屏幕上询问。首次登录密码不会显示：退出时打印的摘要会说明保存它的 Secret。

退出状态与纯文本 bootstrap 相同：实例创建成功时为 0，失败、被拒绝或被停止时为 1。在批准之前退出不会创建任何内容，并以 1 退出。

## 先集群，后实例：`dcctl setup local`（Preview） {#setup-local}

`dcctl setup local` 在一次引导式会话中先安装集群，再为第一个实例执行 bootstrap。它处于 Preview 阶段。`dcctl install` 和 `dcctl bootstrap` 不受影响，仍是以脚本方式执行各个步骤的方式。

它分为两个阶段，每个阶段都有自己的审核和自己的批准：

1. **集群。** 与 `dcctl install local --ui=tui` 相同的屏幕，从欢迎屏幕到审核屏幕，只是欢迎屏幕会说明接下来是实例。**批准并安装**（再按 `y` 确认）会安装集群。完成后按 Enter 继续。
2. **实例。** 交接屏幕说明集群已安装，并显示以后创建实例所用的 `dcctl bootstrap … --ui=tui` 命令。**继续创建实例**进入实例和根密钥托管的选项，然后进入实例自己的审核屏幕。**批准并创建实例**（再按 `y` 确认）开始 bootstrap。运行到托管步骤时会在屏幕上询问托管口令，口令从不显示。运行成功后依次显示托管回执、一次性的首次登录密码和实例摘要。

![交接屏幕："Cluster installed"，尚未创建实例，以后创建实例的命令，以及 Exit (the cluster stays installed) 和 Continue to the instance 操作。](/img/install-terminal-ui/setup-handover.svg)

实例的任何部分都不会在没有其自身批准的情况下运行，集群的批准也不会回答实例运行提出的任何问题。每个会继续往下走的屏幕（交接屏幕和两个审核屏幕）在显示片刻之前不接受按键，因此提前输入的按键无法批准任何操作；每次批准还需按 `y` 确认，而 `y` 在之前的任何屏幕上都不是操作键。

`dcctl setup local` 只能以引导方式使用。它要求 stdin、stdout 和 stderr 都是交互式终端（不是 CI，也不是 `TERM=dumb`），并且没有 `--yes`。没有终端时它不做任何更改，以 2 退出，并给出应改为运行的两个命令。它的标志（`--kube-context`、`--cluster`、`--compact`、`--ha`、`--no-splash`）只决定屏幕的起始值，每一项都可以在屏幕上更改。`--expose-lan` 不在屏幕上：它把本地集群的端口发布到主机的所有网络接口上，而不只是 127.0.0.1；由于 kind 在创建集群时就固定了端口，该标志仅在 setup 创建集群时生效。

如果在集群阶段之后退出或实例创建失败，集群仍保持已安装状态。setup 会说明这一点，并打印在同样的屏幕上创建该实例的确切 `dcctl bootstrap … --ui=tui` 命令：如果已经做出选择，则包含你所做的选择。

| 退出状态 | 含义 |
| --- | --- |
| 0 | 集群已安装，实例已创建 |
| 1 | 集群阶段失败，或在批准后被停止，与 `dcctl install` 以 1 退出相同 |
| 2 | 未做任何更改：在集群批准之前停止，或在开始之前被拒绝 |
| 3 | 集群已安装；未创建实例（在实例批准之前退出） |
| 4 | 集群已安装；创建实例失败，或在批准后被停止 |

## 故障排除 {#troubleshooting}

**我指定了 `--ui=tui`，却得到了纯文本输出。** 只有当 stdin、stdout 和 stderr 都是交互式终端时才会使用终端界面。请检查没有任何内容被重定向或通过管道传递（`| tee`、`> install.log`、`< answers.txt`），环境中没有设置 `CI`，并且 `TERM` 不为空、也不是 `dumb`。`--dry-run` 始终使用纯文本。dcctl 回退时不会输出提示信息：纯文本输出本身就是提示。

**屏幕提示终端太小。** 安装开始之前，这些屏幕至少需要 60×16。放大窗口后，屏幕会回到原来的位置；窗口过小期间不会选择或更改任何内容。也可以按 Ctrl+C，然后使用 `--ui=plain` 运行同一命令。安装开始之后，缩小窗口只会把屏幕缩减为一个简短的状态块，安装会继续进行。

**没有颜色，或者边框是普通 ASCII。** 这是终端界面在适应终端的能力，并不是故障：请参见[终端与无障碍](#accessibility)。请检查是否设置了 `NO_COLOR`。在 Linux 和 macOS 上，线框和 DeviceChain 徽标需要 UTF-8 区域设置：请检查 `LC_ALL`、`LC_CTYPE` 或 `LANG` 是否指定了 UTF-8 区域设置，例如 `zh_CN.UTF-8`。

**在 Windows 上得到的是纯文本输出。** 终端界面需要能处理虚拟终端序列的 Windows 控制台。请使用 Windows Terminal，或在 Windows 10 或 11 的控制台主机中使用 PowerShell 或 `cmd`。通过管道而不是控制台与程序连接的终端无法为 dcctl 提供可绘制的控制台，因此会使用纯文本输出。

**按下的键没有反应。** 每个屏幕的底部都列出了在该屏幕上可用的按键，按 `?` 或 F1 可打开其帮助。会启动操作的屏幕（例如审核屏幕）会忽略在它稳定之前按下的键；请稍等片刻再按一次。批准只能用 `y` 确认。

**dcctl 退出后终端显示异常。** dcctl 在每次退出时（包括按 Ctrl+C 和出错时）都会恢复终端。如果终端仍处于异常状态（例如 dcctl 进程被外部终止之后），请运行 `reset`（Linux 和 macOS）或打开一个新窗口。

**我需要在终端界面中运行的安装的输出。** 终端界面在单独的屏幕上绘制，dcctl 退出后该屏幕就会消失；留在终端中的只有它输出的简短摘要。安装期间，按 `l` 可查看日志面板。要保留完整输出，请使用 `--ui=plain` 运行安装并将输出重定向到文件。
