---
title: Install Terminal UI
description: Run dcctl install in a full-screen terminal UI that walks you through the checks, the choices and a review before anything is installed.
---

# Install Terminal UI {#install-terminal-ui}

`dcctl install local --ui=tui` runs the cluster install in a full-screen terminal UI. It shows
what the install will do, runs the read-only preflight checks on screen, lets you change the
cluster choices, and asks you to approve the exact plan before anything is installed. It then
shows the install's stages as they run and ends with the result and the next command to run.

```bash
dcctl install local --ui=tui
dcctl install local --ui=tui --kube-context prod
```

The terminal UI is **opt-in** in this release: without `--ui`, `dcctl install` prints, prompts
and exits exactly as it always has, on a terminal or off one. It installs the same thing either
way, with the same flags, the same checks and the same exit status; see
[Install the cluster](./bootstrap.md#install) for what the install does. An instance on the
cluster has terminal UI of its own: see
[The instance: `dcctl bootstrap --ui=tui`](#bootstrap-ui).

The screens on this page are rendered from the terminal UI's own test fixtures, so the names,
versions and paths in them are examples.

## When to use it {#when-to-use}

Use the terminal UI when you are installing by hand and want to see the plan before it runs:

- **A first install.** The preflight checks show what is missing on your machine, with the fix for
  each one, and you can switch to the Compact footprint on screen when Docker is too small.
- **An install you have not run before**, such as a new existing cluster, HA, or a long list of
  flags. The review lists what will be created or reused, every flag you passed, and the warnings,
  before anything changes.
- **Building the command for a script.** The review shows the equivalent non-interactive command,
  which you can copy into a script or a runbook.

Use the plain output (the default, or `--ui=plain`) in scripts, CI jobs and anything else that
runs without a person at the keyboard, with a screen reader, and when you want the install's output
in your terminal's scrollback or in a log file. Both install exactly the same thing.

## When the terminal UI is used {#when-used}

`--ui` takes one of three values:

| Value | What you get |
| --- | --- |
| `plain` (the default) | The text output `dcctl install` has always printed. |
| `tui` | The terminal UI when available, or plain output with a one-line notice on stderr. |
| `auto` | The terminal UI on an interactive terminal, and plain output everywhere else, including with `--yes` or `--dev`. |

Even with `--ui=tui`, you get plain output, with no escape sequences and no new prompts, when:

- stdin, stdout or stderr is redirected to a file or a pipe;
- the `CI` environment variable has a nonempty value;
- `TERM` is `dumb`, or is empty or unset on Linux and macOS;
- the Windows console cannot process virtual-terminal sequences (legacy console host);
- you pass `--dry-run`, which always prints today's rehearsal output.

For an explicit `--ui=tui` request, dcctl prints one line to stderr explaining why it is
continuing with plain output.

With `--ui=tui --yes`, or `--ui=tui --dev`, the terminal UI shows **progress only**: there are no
screens to choose or review, nothing waits for you, and it exits when the install ends.

`--ui=tui` cannot be combined with `--output json`; that is refused before anything runs.

When you run `dcctl install` or `dcctl bootstrap` at an interactive terminal without `--ui`, dcctl
prints one line to stderr before it starts:

```text
hint: run with --ui=auto for the terminal UI (--ui=plain keeps this output and silences this hint)
```

The hint is not printed when you pass `--ui` with any value, with `--yes`, `--dev` or
`--dry-run`, with `--output json`, or when the terminal UI could not be used anyway (a redirected
stream, `CI`, or `TERM` empty or `dumb`). It never goes to stdout. The rest of the output is
unchanged.

## What does and does not start an install {#what-starts-an-install}

Nothing is installed until you choose **Approve and install** on the review screen and confirm it
with `y`. Before then,
the terminal UI only reads: the welcome screen shows the plan, and the preflight checks are the
same read-only checks the plain install runs.

Leaving before you approve changes nothing. Exit, Ctrl+C, an interrupt signal, or the terminal UI
stopping before then all end the command having changed nothing, with exit status 1. If the
terminal UI stops working after the install has started, the same install carries on as plain
output; it is never started a second time.

Approving the review is your answer to everything the plan needs. In particular, if the local
kind cluster does not exist yet, approving also answers the question to create it, for that
cluster and that plan only. Going back and changing anything makes a new plan, which needs its
own checks and its own review.

## The screens {#screens}

### Splash {#splash}

The DeviceChain mark and the dcctl version. It does no work. On a capable local terminal it
animates for at most 1.2 seconds; elsewhere it is a static mark, or a one-line header. Any key
skips it, and that key is not passed on to the next screen. Ctrl+C on the splash exits. Pass
`--no-splash` to leave it out. It is never shown over SSH as an animation, and never with
`--yes`, `--dev`, `--dry-run` or `--help`.

![The splash screen: the DeviceChain mark, "Prepare a Kubernetes cluster", the dcctl version and "any key: skip".](/img/install-terminal-ui/splash.svg)

### Welcome {#welcome}

The scope of the command ("This installs shared cluster prerequisites. Create an instance later
with dcctl bootstrap."), the target, footprint, topology and image source as the command line
resolved them, and the words "No changes have been made." Continue runs the preflight checks.

![The welcome screen for a local kind cluster: provider, target, footprint, topology and images, "No changes have been made.", and the Continue and Exit actions.](/img/install-terminal-ui/welcome.svg)

### Preflight {#preflight}

The read-only checks, streaming in as they run. Every check reads as a word: `PASS`, `WARN`,
`FAIL`, `UNKNOWN`, `NOT NEEDED`, `NOT CHECKED` or `INFO`. Move to a check with the arrow keys to
see its fix.

- **Recheck** runs the checks again after you have fixed something.
- **Switch to Compact** (or back to Standard) shows what the change means, then runs every check
  again for the new footprint.
- **Choose another context** picks an existing cluster from the names in your kubeconfig.
- While any check fails, **Continue is unavailable**, and there is no way past it on screen.
  `--skip-preflight` on the command line is still the only way to skip the checks.

![The preflight screen with two failures: engine memory 6.0Gi, with its fix "give Docker >= 4 CPUs and >= 8Gi, or re-run install with --compact", and port 1883 in use. Continue is shown as unavailable.](/img/install-terminal-ui/preflight-fail.svg)

The fix is text for you to act on: the terminal UI never installs software, changes Docker's
settings or stops a process for you. Fix the cause in another window, then choose **Recheck**.

#### Existing cluster checks {#preflight-advisory}

With `--kube-context`, an "Existing cluster (advisory)" group follows the checks. It asks the
cluster read-only questions: whether the API server's name resolves, whether it answers over a TLS
certificate the context trusts, whether the context's credentials are accepted, and whether they may
create what the install creates. It also asks whether this machine reaches the provider, chart and
image registries this plan downloads from. These checks are advice: a problem reads `WARN`, anything
they cannot decide reads `UNKNOWN` or `NOT CHECKED`, and they never block Continue.

- **Credential plugins.** A context that gets its credentials from an exec plugin (as GKE, EKS and
  AKS contexts usually do) is authenticated by running the plugin, as kubectl would: never
  interactively, with no terminal and nothing on its input, for at most 10 seconds, and stopped
  together with everything it started when that time is up or you leave the screen (on macOS, a
  process the plugin starts in a session of its own is the exception: it can keep running). The credential
  it prints is sent only to the context's API server, and is never shown. A plugin that must run
  interactively (`interactiveMode: Always`) is not run and reads `NOT CHECKED`; a plugin that is not
  installed reads `WARN`; one that fails, hangs or prints no usable credential reads `UNKNOWN`. What
  the plugin prints as an error is never shown, since it can hold a token or a key: the row says
  only how the plugin failed, and `kubectl auth whoami` against the context shows its own message.
  Legacy `auth-provider` entries are never run.
- **Registries.** Only the chart repositories of the components this plan installs are checked, so
  Compact (which leaves monitoring out) and the monitoring and CloudNativePG choices in the
  Advanced drawer change the list. The ingress controllers' charts follow the cluster: Traefik's
  always, and ingress-nginx's when the cluster already runs ingress-nginx (which the install keeps
  unless `--remove-legacy-ingress` is given), read from the cluster's IngressClasses.
- **Proxies.** These checks never go through a proxy. When one is configured, for the context or in
  the environment (`HTTPS_PROXY` and the like), the rows it would carry read `NOT CHECKED`.

### Cluster choices {#cluster-choices}

The target (a managed local kind cluster, which you can rename, or an existing context), the
footprint (Standard or Compact) and the topology (Single or HA). A value you set on the command
line is marked with the flag that set it. What Compact leaves out is spelled out under it.

![The cluster choices screen: Target, Cluster, Footprint and Topology, with the Continue, Advanced, Preflight and Exit actions.](/img/install-terminal-ui/choices.svg)

**Advanced** opens a drawer with editors for the monitoring stack, the bundled CloudNativePG
operator and, on Compact, TLS. It says whether database backups will run, as the plan decides
it. Every other flag you gave on the command line is listed there by name and carried into the
install unchanged. Credentials show only as "configured (hidden)".

![The Advanced settings drawer: flags carried from the command line, the monitoring stack editor, an alert webhook shown as "configured (hidden)", and whether database backups will run.](/img/install-terminal-ui/advanced.svg)

Each change is checked the way the command line would check it, so a combination the command
line refuses is refused on screen too, and the read-only checks run again for the changed plan.

### Review {#review}

The plan as the command line would resolve it: the target and whether it is created or reused,
the release and image registry, the footprint and topology, TLS, monitoring, backups, any
warnings, and where the cluster's state will be kept. It also shows the **equivalent command**:
the non-interactive `dcctl install` command, with `--yes`, that reproduces this plan. A
credential such as an alert webhook appears in it only as a placeholder, and the command is
then marked as a template.

![The review screen for an existing cluster: the plan, two warnings, and an equivalent command marked as a template, in which the alert webhook reads "&lt;redacted: supply privately&gt;".](/img/install-terminal-ui/review-template.svg)

The equivalent command is quoted for the shell you are in: PowerShell on Windows, a POSIX shell
everywhere else. It never contains `--ui`. It holds the flags you gave and the choices you made on
screen, each with its value written out, as in `--compact=true`, and `--yes` in place of your
approval; a setting you left at its default is left out. To run a template,
replace each `<...>` placeholder with its value first; supply credentials privately, for example
from a file or your secret manager, rather than typing them where your shell history keeps them.

The review opens with **Back** focused, and keys typed before it has settled are ignored.
**Approve and install** then asks once more, *Install this plan now?* Only `y` answers yes, and
only once the question has been on screen for a moment; `n`, Esc or Enter return to the review.
`y` is not an action on any earlier screen, so an extra Enter, or a key pressed while the terminal was still
showing an earlier screen, can never approve the install.

![The review screen's confirmation: "Install this plan now? Press y to install it. n, Esc or Enter returns to the review; nothing is installed."](/img/install-terminal-ui/review-confirm.svg)

### Progress {#progress}

The install's stages, each with a status word (`DONE`, `RUN`, `WAIT`, `FAIL`, `STOP`) and its own
bar. A bar is measured only when there is something real to count, such as OpenTofu actions or
replicas ready (`2/3`); otherwise a marker shows that work is under way. The overall bar counts
completed stages out of the stages that apply. It is never a percentage of the install and
never an estimate of the time left, which always reads `Remaining: unknown`. If nothing new has
been observed for a while, the screen says the work is still running; it does not call that
hung. After the last stage it reads `Finalizing` until the install reports its outcome.

Press `l` to open the log pane, which shows the install's output with credentials removed. PgUp
and PgDn scroll it and pause it; `f` or End follows it again.

![The progress screen: three of six stages done, the cluster prerequisites stage at 41 of 63 actions, "Remaining: unknown", and the log pane open.](/img/install-terminal-ui/progress.svg)

**Ctrl+C during the install** stops it safely: the screen says "Interrupt received. Waiting for
the operation to stop safely. Nothing is being rolled back." and stays until the install has
stopped. A second Ctrl+C exits at once without waiting, as the plain install does. Esc never
stops the install.

![The progress screen after Ctrl+C: "Interrupt received. Waiting for the operation to stop safely. Nothing is being rolled back. Press Ctrl+C again to exit immediately without waiting."](/img/install-terminal-ui/stopping.svg)

### Result {#result}

- **Success** says "Shared prerequisites installed", with the cluster, its shape, TLS,
  monitoring, backups and connection budget. A cluster has no console of its own, so none is
  shown. Next is the `dcctl bootstrap … --ui=tui` command that creates an instance on it in the
  terminal UI. Done exits 0.
- **Failure** names the stage that failed and its cause, what may have been changed, whether
  the cluster's lock was released, a command to inspect the cluster, and the fix. An install
  converges, so the fix is to correct the cause and **run the same command again**; the
  re-run command is shown. **Review for re-run** takes the same request back through the review,
  once the failed run has fully stopped. Nothing is rolled back, and closing the failure screen
  never turns the result into success: dcctl exits 1.
- An install that was **recorded but whose replicas were still joining** when the readiness wait
  ran out is shown as a failure that says so, never as a success.

![The success screen: "DONE Shared prerequisites installed", with the target, shape, TLS, monitoring, backups, connections, "Console: none for a cluster", the next command and the equivalent command.](/img/install-terminal-ui/success.svg)

![The failure screen: the failed stage and its cause, with a credential shown as [redacted], what may have changed, the claim and record state, the fix, an inspect command and a re-run command marked as a template, and the Exit and Review for re-run actions.](/img/install-terminal-ui/failure.svg)

When dcctl exits, the terminal is restored and a short summary is printed: the outcome, the
target and the next command, such as
`create an instance: dcctl bootstrap local <instance> --ui=tui`. It contains no credentials.

## Keys {#keys}

| Key | Before the install | During and after the install |
| --- | --- | --- |
| Tab / Shift+Tab | Move between fields and actions | Move between the result screen's actions |
| ↑ / ↓ | Choose an option, or move between checks | — |
| Space | Toggle a choice | — |
| Enter | Activate the focused action | Activate the focused action on the result screen |
| `y` / `n` | Confirm or decline the approval the review asks for | Answer a question the install asks on screen (a progress-only run) |
| Esc | Back to the previous screen (your changes are kept) | Close help. Never stops the install |
| `?` / F1 | Help for the screen: its keys and what it does. F1 also works while you type a name | Help, on every screen. It never pauses the install |
| `l`, PgUp / PgDn, `f` / End | — | Open the log pane, scroll it, follow it |
| `q` | Move to Exit | Exit, once the install has ended |
| Ctrl+C | Exit; nothing has been changed | Stop the install safely; a second press exits at once |

The footer of every screen lists the keys that work there, and its help lists exactly the same
keys, with a few words on what the screen does. Help changes nothing: while it is open, Esc, `?`
or F1 closes it, the arrows and PgUp / PgDn scroll it, and every other key does nothing except
Ctrl+C, which keeps its meaning. On a screen whose approval starts something (the review, and
`dcctl setup local`'s hand-over and instance review), opening or closing help counts as a key
press, so the screen waits for the keyboard to be quiet again before it accepts one. Mouse reporting is off, so selecting
and copying text with the mouse works as it does in any terminal. The focused control is marked
with `›` and shown inverted, never by colour alone.

## Terminals and accessibility {#accessibility}

The terminal UI adapts to what the terminal can do. Every state is written as a word, so nothing
depends on colour:

| Terminal | What you see |
| --- | --- |
| Truecolor, Unicode | Full colour, the DeviceChain mark, block-drawn bars |
| 256 colours, Unicode | The same, with the nearest 256-colour palette |
| 16 colours, or Unicode not certain | ASCII borders and bars, a text header instead of the mark, a static `working` marker |
| `NO_COLOR` set | No colour at all, a text header instead of the mark; the words carry every state, and nothing moves |

`NO_COLOR` takes precedence over `CLICOLOR_FORCE`. Over SSH the splash is static. The layout
follows the terminal's size: a full layout from 100×30, a single column from 80 columns, a compact
layout without the outer border from 60 columns. On a terminal smaller than 60×16 the screens
before the install ask you to make the window larger or to use `--ui=plain`; during the install a
minimal status block is shown. Resizing the window never cancels or restarts anything.

**For a screen reader, use `--ui=plain`.** The terminal UI redraws the whole screen, which screen
readers do not follow well, and it is not designed for them. `--ui=plain`, the default, is the
same install as ordinary lines of text and prompts, and it is permanent: it stays available
whatever the default becomes.

On Windows the terminal UI needs a console that processes virtual-terminal sequences: Windows
Terminal, or the console host of current Windows 10 and 11, with PowerShell or `cmd`. It needs no
Bash, WSL or other tools. On a legacy console, `--ui=tui` prints one line to stderr about
missing virtual-terminal support and continues with plain output. On every exit, including
Ctrl+C and errors, the console's modes are put back as they were.

## Exit status {#exit-status}

The exit status is the same as the plain install's: 0 when the install succeeded, 1 when it
failed, was refused, or was stopped. Leaving a screen never changes it.

## Cancelling and re-running {#cancel-rerun}

- **Before you approve**, leave at any time with Exit, `q` then Enter, or Ctrl+C. Nothing has been
  changed, so there is nothing to clean up. Run the command again whenever you are ready; the
  screens start from the command line's flags again, not from the choices you made last time. To
  keep those choices, run the equivalent command the review showed, adding `--ui=tui` if you want
  the screens again.
- **After you approve**, Ctrl+C asks the install to stop at a safe point and waits for it; a
  second Ctrl+C exits at once. Either way nothing is rolled back, and the cluster may be partly
  installed.
- **To finish a stopped or failed install**, fix the cause and run the same command again. An
  install converges: what is already in place is kept and what is missing is added. On the failure
  screen, **Review for re-run** does this without leaving the terminal UI: it takes the same request
  back through the review, for a new approval. See also
  [Re-running install](./bootstrap.md#re-running-install).

## Scripts and CI {#scripts-and-ci}

Without `--ui`, or with `--ui=plain`, `dcctl install` and `dcctl bootstrap` behave exactly as they
always have: the same output, the same prompts (a `y` piped to stdin still answers the question to
create a kind cluster), and the same exit status. Keep scripts on the plain output and pass
`--yes`:

```bash
dcctl install local --ui=plain --yes
```

`--ui=auto` is also safe in a script: it chooses the terminal UI only when stdin, stdout and stderr
are all an interactive terminal, and never with `--yes` or `--dev`. `--ui=tui` with `--yes` shows the
progress screen with nothing to answer, which is useful when you watch an unattended install by
hand. `dcctl setup local` has no plain form; script its two steps with `dcctl install` and
`dcctl bootstrap` instead.

## The instance: `dcctl bootstrap --ui=tui` {#bootstrap-ui}

`dcctl bootstrap` takes the same `--ui` flag as `dcctl install`, with the same three values, the
same default (`plain`) and the same rules for when the terminal UI is used. Without `--ui`, or
off an interactive terminal, under CI, with `TERM=dumb` or with `--dry-run`, it prints, prompts
and exits exactly as it always has. The escrow passphrase is taken from the same sources in the
same order: `--escrow-passphrase-file`, then `DCCTL_ESCROW_PASSPHRASE`, then you.

```bash
dcctl bootstrap local my-instance --ui=tui
dcctl bootstrap local prod --kube-context prod --host iot.example.com --ui=tui
```

With `--ui=tui` on an interactive terminal:

1. **Instance choices.** The instance name, host, profile, extra areas, TLS and object store,
   filled in from the command line and marked with the flag that set each one. The cluster's
   footprint and topology are not chosen here: they are read from the cluster when the run starts.
2. **Root-key escrow.** Where the escrow file is written, or `--no-escrow` behind its
   permanent-loss warning. A path is checked by the bootstrap's own rule before you can continue:
   a path inside the instance's state directory, which `dcctl destroy` deletes, is refused. When a
   file or the environment supplies the passphrase, the screen says so and asks nothing.
3. **Review.** The instance the bootstrap will build, as the command line would resolve it, with
   the equivalent non-interactive command as a template. Every other flag you gave on the command
   line is listed and carried into the run unchanged. **Approve and create the instance**, confirmed
   with `y`, is the only thing that starts it; like every review, it takes no key until it has
   settled.
4. **Progress.** The bootstrap's stages, as the install's progress screen shows them. When the run
   reaches its escrow step, the passphrase is asked for on screen, twice, and nothing you type is
   shown.
5. **After the run.** The escrow receipt with its custody reminder, the one-time first-login
   password (shown only when you ask for it), and the instance summary with its console address.

![The instance choices screen: name, host, profile, extra areas, TLS, object store, and the cluster's shape shown as inherited and read-only.](/img/install-terminal-ui/bootstrap-instance.svg)

![The root-key escrow screen: what the escrow file is for, the choice to write it or not escrow the root key (--no-escrow), and the file's location.](/img/install-terminal-ui/bootstrap-escrow.svg)

![The escrow receipt: the escrow file's path, a reminder to copy it off the machine, an unchecked custody box, and the dcctl secrets escrow verify command.](/img/install-terminal-ui/bootstrap-receipt.svg)

![The instance ready screen: the console address, account, where the password is kept, profile, backups, escrow path, next steps and the equivalent command as a template.](/img/install-terminal-ui/bootstrap-success.svg)

The passphrase is never on any screen, in the log pane or in the equivalent command: a template
names a placeholder file for it, `--escrow-passphrase-file=<file holding the escrow passphrase>`.
The first-login password is shown only after you choose **Show once**, and only on that screen;
**Skip** leaves it in the Secret the screen names.

With `--ui=tui --yes`, or `--ui=tui --dev`, there are no choices and no review: the screen shows
the progress of exactly the bootstrap the command line describes and exits when it ends. The
escrow passphrase is still asked for on screen if no file or environment variable supplies it.
The first-login password is not shown: the summary printed on exit says which Secret holds it.

The exit status is the plain bootstrap's: 0 when the instance was created, 1 when it failed, was
refused or was stopped. Leaving before the approval creates nothing and exits 1.

## Cluster, then instance: `dcctl setup local` (Preview) {#setup-local}

`dcctl setup local` runs the cluster install and then the bootstrap of a first instance in one
guided session. It is in Preview. `dcctl install` and `dcctl bootstrap` are unchanged by it and
remain the way to script either step.

It has two stages, each with its own review and its own approval:

1. **The cluster.** The same screens as `dcctl install local --ui=tui`, from the welcome to the
   review, except that its welcome says the instance follows. **Approve and install**, confirmed
   with `y`, installs the cluster. When it has finished, Enter continues.
2. **The instance.** A hand-over screen says the cluster is installed and shows the
   `dcctl bootstrap … --ui=tui` command that creates an instance later. **Continue to the instance** leads to
   the instance and root-key escrow choices, then to the instance's own review.
   **Approve and create the instance**, confirmed with `y`, starts the bootstrap. The escrow passphrase is asked for on
   screen when the run reaches its escrow step, and is never shown. After a successful run come the
   escrow receipt, the one-time first-login password and the instance summary.

![The hand-over screen: "Cluster installed", no instance created yet, the command to create one later, and the Exit (the cluster stays installed) and Continue to the instance actions.](/img/install-terminal-ui/setup-handover.svg)

Nothing of the instance runs without its own approval, and the cluster's approval answers nothing
the instance run asks. Every screen that leads on (the hand-over and both reviews) takes no key
until it has been on screen for a moment, so keys typed ahead cannot approve anything, and each
approval is confirmed with `y`, which is not an action on any earlier screen.

`dcctl setup local` is guided only. It needs stdin, stdout and stderr to be an interactive terminal
(not CI, not `TERM=dumb`), and it has no `--yes`. Without a terminal it changes nothing and exits 2,
naming the two commands to run instead. Its flags (`--kube-context`, `--cluster`, `--compact`,
`--ha`, `--no-splash`) only set where the screens start; each can be changed on them. `--expose-lan`
is not on the screens: it publishes the local cluster's ports on every host interface instead of
127.0.0.1 only, and because kind fixes a cluster's ports when it creates it, the flag applies only
when setup creates the cluster.

If you leave or the instance fails after the cluster stage, the cluster stays installed. Setup says
so and prints the exact `dcctl bootstrap … --ui=tui` command that creates the instance on the same
screens: with the choices you made, once you made them.

| Exit status | Meaning |
| --- | --- |
| 0 | The cluster is installed and the instance was created |
| 1 | The cluster stage failed, or was stopped after its approval, as `dcctl install` exits 1 |
| 2 | Nothing was changed: stopped before the cluster's approval, or refused before starting |
| 3 | The cluster is installed; no instance was created (left before the instance's approval) |
| 4 | The cluster is installed; creating the instance failed, or was stopped after its approval |

## Troubleshooting {#troubleshooting}

**I asked for `--ui=tui` and got the plain output.** The terminal UI is used only when stdin, stdout
and stderr are all an interactive terminal. Check that nothing is redirected or piped (`| tee`,
`> install.log`, `< answers.txt`), that `CI` is not set in your environment, and that `TERM` is not
empty or `dumb`. `--dry-run` is always plain. dcctl does not print a message when it falls back:
the plain output is the message.

**The screen says the terminal is too small.** Before the install starts the screens need at least
60×16. Make the window larger and the screen comes back where it was; nothing is chosen or changed
while it is too small. Or press Ctrl+C and run the same command with `--ui=plain`. Once the install
is running, a smaller window only reduces the screen to a short status block, and the install
carries on.

**There is no colour, or the borders are plain ASCII.** That is the terminal UI adapting to the
terminal, not a fault: see [Terminals and accessibility](#accessibility). Check whether `NO_COLOR` is
set. On Linux and macOS, line drawing and the DeviceChain mark need a UTF-8 locale: check that
`LC_ALL`, `LC_CTYPE` or `LANG` names one, such as `en_US.UTF-8`.

**On Windows I get the plain output.** The terminal UI needs a Windows console that processes
virtual-terminal sequences. Use Windows Terminal, or PowerShell or `cmd` in the console host of
Windows 10 or 11. A terminal that connects to programs through pipes rather than a console gives
dcctl no console to draw on, so it uses the plain output.

**A key I pressed did nothing.** Each screen's footer lists the keys that work on it, and `?` or F1
opens its help. A screen that starts something, such as the review, ignores keys pressed before it
has settled; wait a moment and press the key again. Approvals are confirmed with `y` only.

**The terminal looks wrong after dcctl exits.** dcctl puts the terminal back on every exit,
including Ctrl+C and errors. If a terminal is still left in a strange state, for example after
the dcctl process was killed from outside, run `reset` (Linux and macOS) or open a new window.

**I need the output of an install that ran in the terminal UI.** The terminal UI draws on a
screen of its own, which disappears when dcctl exits; the short summary it prints is all that
stays in your terminal. During the install, press `l` for the log pane. To keep the whole
output, run the install with `--ui=plain` and redirect it to a file.
