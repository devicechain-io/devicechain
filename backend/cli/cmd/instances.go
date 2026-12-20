// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

// `dcctl instances list` — what is on this machine, and where.
//
// 🔴 WHY "INSTANCES" AND NOT "CLUSTERS". An instance is what an operator NAMES; a cluster
// is a detail of whichever provider they happen to be on. The whole reason this command
// exists is that finding out what was running meant `kind get clusters` — reaching past
// dcctl for provider knowledge the CLI is supposed to hide. Naming the command after the
// provider's noun would have reproduced that in the CLI's own vocabulary. The cluster is
// shown as a COLUMN, which is where a detail belongs.
//
// 🔴 SECURITY: THIS COMMAND READS instance.json AND THE DESTROY MARKER, AND NOTHING ELSE.
// The marker is STATTED, not read, so no byte of the instance directory beyond the record
// reaches this process. That is a property to preserve rather than an accident of the
// current implementation. Their neighbour, terraform.tfstate, holds the database superuser
// password and the broker's TLS private key in cleartext — and THIS output is the kind of
// thing an operator pastes into an issue or has on screen while sharing. A display field
// sourced from the state file would be one path away from printing a private key.
//
// 🔑 BOTH OPENS HAPPEN INSIDE bootstrap.ListInstances RATHER THAN HERE, so the test that
// pins this claim — TestListInstancesReadsTheRecordAndTheDestroyMarkerAndNothingElse,
// which plants an unreadable terraform.tfstate — covers every one of them. A stat added
// in this file would sit outside it, and the claim would go on reading as tested.

var instancesCmd = &cobra.Command{
	Use:   "instances",
	Short: "Inspect the DeviceChain instances on this machine",
}

var instancesOutput string

var instancesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the instances bootstrapped on this machine and the clusters they live in",
	Long: `Lists every instance dcctl has state for, the cluster it was bootstrapped into,
and whether that cluster is still there.

The cluster column is read from a record written at bootstrap. An instance created
before dcctl recorded that shows as "no record" — destroy still works on it, but it
falls back to guessing the cluster from the instance name, which is wrong for any
instance bootstrapped with --kube-context.

A row reading "cluster gone" is an instance whose cluster has been deleted out from
under it, leaving only local state. That is the normal end state of a validation rig
run, and clearing it is what ` + "`dcctl destroy`" + ` does.

-o json prints an array with one object per instance (instance, namespace, provider, cluster,
kubeContext, status, hasRecord) and nothing else on stdout; an empty array when there are none.`,
	Example: `  dcctl instances list
  dcctl instances list -o json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if instancesOutput != "table" && instancesOutput != "json" {
			return fmt.Errorf("--output must be table or json, not %q", instancesOutput)
		}
		if instancesOutput == "json" {
			return runInstancesListJSON(cmd.Context(), cmd.OutOrStdout())
		}
		return runInstancesList(cmd.Context(), os.Stdout)
	},
	SilenceUsage: true,
}

// listingProbes are the two questions a row cannot answer from this machine: whether the
// cluster is still there, and what the instance's declaration in it says.
//
// Passed in rather than called directly so the vocabulary below can be exercised against
// every condition an operator can be in — a cluster that is gone, an API server that does
// not answer, a CRD that is not installed. Reaching for the provider and the cluster
// inline would leave the cell that matters most, "we could not tell", the one nothing can
// reach.
type listingProbes struct {
	clusterExists   func(ctx context.Context, p bootstrap.Provider, b bootstrap.ClusterBinding) (bool, error)
	readDeclaration func(ctx context.Context, kubeContext, instance string) (*dcv1beta1.Instance, error)
}

// liveProbes are what the command runs with. TestTheLiveProbesAreTheRealReads asserts
// they are real reads: every row in the vocabulary test supplies its own, so a build
// wired to a stub would pass all of them.
var liveProbes = listingProbes{
	clusterExists: func(ctx context.Context, p bootstrap.Provider, b bootstrap.ClusterBinding) (bool, error) {
		return p.ClusterExists(ctx, b)
	},
	readDeclaration: bootstrap.ReadInstanceCR,
}

// declarationReadTimeout bounds ONE row's declaration read.
//
// 🔴 PER ROW, NOT PER COMMAND, and that is why it is not derived from the caller's
// context. The rows are read serially, so a command-wide budget would be spent entirely
// by the first instance on an unreachable cluster and every row after it would report
// "could not check" about a cluster that was fine. A var so a test can shrink it; nothing
// else assigns to it.
var declarationReadTimeout = 5 * time.Second

// partWayDestroyed is the one cell two different pieces of evidence resolve to: the local
// destroy marker, and a declaration whose phase says the same thing. One sentence for one
// state — a row that said "marker present" would name the artifact rather than the
// situation, and an operator has to act on the situation.
const partWayDestroyed = "PART-WAY DESTROYED — re-run `dcctl destroy`"

// instanceStatus is the derived half of a row: the record says where the instance should
// be, and this asks what is actually there NOW. Deliberately not stored — a cached
// "running" is a claim that rots the moment somebody runs `kind delete`.
//
// 🔴 NO FAILURE MAY READ AS HEALTHY, AND THAT IS THE ONLY RULE THIS FUNCTION HAS. It was
// written the other way round: the word came from "does the CLUSTER exist", which is a
// question about the cluster and not about the instance, so every instance on a live
// cluster printed `running` — including one whose declaration read `Failed`, measured on
// a real cluster with no interrupt and no timing involved. Every arm below that cannot
// answer says so in words, and none of them falls through to a healthy cell.
//
// 🔑 THE ORDER IS EVIDENCE-FIRST, NEAREST FIRST. The destroy marker is on THIS machine,
// so it is answerable when nothing else is — including the case it exists for, a destroy
// that could not reach the cluster at all — and a row that asked the cluster first would
// go silent exactly then.
func instanceStatus(ctx context.Context, known bootstrap.KnownInstance, probes listingProbes) string {
	if known.Destroying {
		return partWayDestroyed
	}
	if known.DestroyingErr != nil {
		// Not "absent". This machine could not say whether a teardown is part-way
		// through, and the healthy cell would be a claim nobody made.
		return "could not check: " + known.DestroyingErr.Error()
	}
	if known.Err != nil {
		return "record unreadable: " + known.Err.Error()
	}
	if !known.HasRecord {
		return "no record — destroy will guess the cluster"
	}
	provider, err := bootstrap.Get(known.Record.Provider)
	if err != nil {
		return "unknown provider " + known.Record.Provider
	}
	exists, err := probes.clusterExists(ctx, provider, known.Record.Binding())
	switch {
	case err != nil:
		return "could not check: " + err.Error()
	case !exists:
		return "cluster gone — stale local state"
	}
	status := declarationStatus(ctx, known, probes)
	if !known.Record.Managed {
		// 🔑 A QUALIFIER, NOT A STATUS. This used to BE the cell, which is how
		// `running (adopted cluster — not named by dcctl)` came to be printed over an
		// instance whose declaration read Failed: a fact about the RECORD had taken the
		// place of the only fact about the instance.
		status += " (adopted cluster — not named by dcctl)"
	}
	return status
}

// declarationStatus turns what the cluster holds into the row's words.
//
// 🔴 THE PHASE IS INTENT, NOT OBSERVATION — what the last dcctl run was TRYING to do
// (see the annotation's own comment on the Instance type). Nothing here has looked at a
// pod, so `Ready` becomes "declared ready" and never "running": `running` is a claim
// about workloads that this command has no evidence for, and the day the operator writes
// Conditions is the day a row may start making it.
//
// 🔴 AND THE WORDING IS "started, not finished", NOT "did not finish". A bootstrap running
// right now in another terminal is a LIVE run, not a stalled one, and the cell has to be
// true of both — an operator told a healthy run "did not finish" destroys it.
func declarationStatus(ctx context.Context, known bootstrap.KnownInstance, probes listingProbes) string {
	// 🔴 BOUNDED, BECAUSE THE ROWS ARE READ SERIALLY. An API server that accepts the
	// connection and never answers would otherwise hang the whole table on its first row,
	// and a command that prints nothing cannot be told from one nobody ran.
	ctx, cancel := context.WithTimeout(ctx, declarationReadTimeout)
	defer cancel()

	inst, err := probes.readDeclaration(ctx, known.Record.KubeContext, known.Instance)
	switch {
	case err != nil:
		// 🔴 ONE CELL FOR THREE THINGS, AND THAT IS CORRECT. A CRD that is not installed,
		// an API server that refuses, and a read that ran out of time are all "we could
		// not tell" — ReadInstanceCR is careful never to return nil for any of them, for
		// the same reason this never prints a healthy word for them.
		return "could not check: " + err.Error()
	case inst == nil:
		return "cluster present, no declaration"
	case inst.DeletionTimestamp != nil:
		// Kubernetes deletion is one-way, so this object is going whatever its phase
		// says. Reporting the phase over it would describe an instance that is leaving.
		return "declaration marked for deletion"
	}

	return declarationPhaseWords(inst) + alertRoutingWarning(inst) + devEgressWarning(inst)
}

// devEgressWarning is the suffix a row carries while the instance holds a development egress
// allowance (dcctl bootstrap|upgrade --dev-allow-egress). It is a warning, not a status: the
// allowance relaxes the tenant-egress boundary, and an instance that should not have it is
// found by this cell.
func devEgressWarning(inst *dcv1beta1.Instance) string {
	list := bootstrap.DevAllowEgressOf(inst)
	if len(list) == 0 {
		return ""
	}
	return "; DEV EGRESS ALLOWED: " + strings.Join(list, ", ") + " (dcctl upgrade --dev-allow-egress none)"
}

// alertRoutingWarning is the suffix a row carries when the instance's alerts go nowhere.
//
// 🔴 ONLY A PUBLISHED "none" WARNS, and a missing or unreadable value stays silent here:
// the operator's AlertsRouted condition reports those as Unknown, and a row that cried
// ALERTS NOT ROUTED over an instance nobody has looked at yet would train readers to skip
// the cell. A monitoring-less instance renders no rules, so it has nothing to warn about.
func alertRoutingWarning(inst *dcv1beta1.Instance) string {
	if !inst.Spec.Monitoring {
		return ""
	}
	raw, ok := inst.Annotations[dcv1beta1.AnnotationAlertRouting]
	if !ok {
		return ""
	}
	routing, err := dcv1beta1.ParseAlertRouting(raw)
	if err != nil || routing.Routed() {
		return ""
	}
	return "; ALERTS NOT ROUTED (dcctl upgrade --alert-webhook, --alert-email or --alert-config)"
}

// declarationPhaseWords is the phase half of a row's words.
func declarationPhaseWords(inst *dcv1beta1.Instance) string {
	switch phase := inst.Annotations[dcv1beta1.AnnotationPhase]; phase {
	case dcv1beta1.PhaseDestroying:
		return partWayDestroyed
	case dcv1beta1.PhaseBootstrapping:
		return "bootstrap started, not finished"
	case dcv1beta1.PhaseUpgrading:
		return "upgrade started, not finished"
	case dcv1beta1.PhaseFailed:
		return "last run failed"
	case dcv1beta1.PhaseReady:
		return "declared ready"
	case "":
		// An instance declared by a dcctl from before the annotation existed. Honest, and
		// distinct from every phase that IS recorded.
		return "declared, phase not recorded"
	default:
		// 🔴 PRINTED, NOT TRANSLATED. A newer dcctl wrote a phase this build has never
		// heard of; inventing a word for it would report a state this binary cannot
		// reason about as one it can, and the operator can at least search for the value.
		return fmt.Sprintf("declared, unknown phase %q", phase)
	}
}

func runInstancesList(ctx context.Context, out *os.File) error {
	known, err := bootstrap.ListInstances()
	if err != nil {
		return err
	}
	// 🔴 The empty case gets a SENTENCE, not an empty table. A header with no rows under
	// it reads identically to a command that failed to look, which is the exact ambiguity
	// this whole change exists to remove.
	//
	// It names instances/ rather than the tree above it, because those are different
	// claims and only the narrow one is true. An operator carrying an instance directory
	// from the pre-nesting layout — one sitting directly under the root — is told exactly
	// where this command looked, instead of being told the directory they can see in
	// front of them is empty.
	if len(known) == 0 {
		fmt.Fprintln(out, color.WhiteString("No DeviceChain instances on this machine (nothing under ~/.devicechain/instances)."))
		return nil
	}

	// 🔴 THE NAMESPACE EARNS A COLUMN NOW THAT IT IS NOT THE INSTANCE NAME. While the two
	// were one string this would have printed the first column twice; since an instance's
	// namespace became its id behind a prefix it is a second fact, and not one an operator
	// can derive by eye from a name they typed. This table is also what `dcctl destroy
	// --all` prints as its confirmation prompt — the last thing anybody reads before a bulk
	// teardown — and what they are approving is the removal of these namespaces.
	//
	// 🔑 DERIVED, NOT READ FROM THE CLUSTER, AND THE LIMIT OF THAT IS WORTH STATING. It is
	// the namespace THIS dcctl would act on, which is the useful thing to show beside a
	// status saying what is there — but an instance built before instance namespaces
	// carried a prefix lives in the unprefixed one, and nothing in this row would say so:
	// the status reads the local marker, the cluster probe and the declaration's phase, and
	// none of them looks at a namespace. Such a row shows a namespace that does not exist.
	// Destroy handles both names, so the teardown is right either way; it is this CELL that
	// would be wrong, and a reader must not take it for a probe.
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "INSTANCE\tNAMESPACE\tPROVIDER\tCLUSTER\tCONTEXT\tSTATUS")
	for _, k := range known {
		provider, cluster, kubeContext := "?", "?", "?"
		if k.HasRecord {
			provider = k.Record.Provider
			cluster = k.Record.Cluster
			if cluster == "" {
				cluster = "-"
			}
			kubeContext = k.Record.KubeContext
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", k.Instance, bootstrap.InstanceNamespace(k.Instance),
			provider, cluster, kubeContext, instanceStatus(ctx, k, liveProbes))
	}
	return w.Flush()
}

// instanceRow is one instance in `-o json`: the table's columns, by name. An instance with
// no record has empty provider, cluster and kubeContext and hasRecord false (the table
// prints "?" there).
type instanceRow struct {
	Instance    string `json:"instance"`
	Namespace   string `json:"namespace"`
	Provider    string `json:"provider"`
	Cluster     string `json:"cluster"`
	KubeContext string `json:"kubeContext"`
	Status      string `json:"status"`
	HasRecord   bool   `json:"hasRecord"`
}

func runInstancesListJSON(ctx context.Context, out io.Writer) error {
	known, err := bootstrap.ListInstances()
	if err != nil {
		return err
	}
	return writeInstancesJSON(ctx, out, known, liveProbes)
}

func writeInstancesJSON(ctx context.Context, out io.Writer, known []bootstrap.KnownInstance, probes listingProbes) error {
	rows := make([]instanceRow, 0, len(known))
	for _, k := range known {
		r := instanceRow{
			Instance:  k.Instance,
			Namespace: bootstrap.InstanceNamespace(k.Instance),
			Status:    instanceStatus(ctx, k, probes),
			HasRecord: k.HasRecord,
		}
		if k.HasRecord {
			r.Provider = k.Record.Provider
			r.Cluster = k.Record.Cluster
			r.KubeContext = k.Record.KubeContext
		}
		rows = append(rows, r)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}

func init() {
	instancesListCmd.Flags().StringVarP(&instancesOutput, "output", "o", "table", "output format: table or json")
	instancesCmd.AddCommand(instancesListCmd)
	instancesCmd.AddCommand(newInstanceStorageRewriteCmd())
	rootCmd.AddCommand(instancesCmd)
}

func newInstanceStorageRewriteCmd() *cobra.Command {
	var kubeContext string
	cmd := &cobra.Command{
		Use:   "rewrite-storage",
		Short: "Rewrite every Instance into v1 storage and retire v1beta1 from the CRD's stored versions",
		Long: `Start or resume the cluster-wide Instance storage rewrite.

Run dcctl instances rewrite-storage --kube-context <context> after dcctl install switches
an existing CRD to v1 storage. The command uses the verified control-plane snapshot
receipt, holds the cluster lock, rewrites Instances through the v1 endpoint, checks a
fresh inventory, and removes v1beta1 from status.storedVersions. Rerun it to resume an
interrupted rewrite. If the command reports [v1] without valid rewrite proof, follow its
instruction to restore v1beta1 to the CRD's status.storedVersions, then rerun it.

A v2 upgrade requires proof of v1-only storage. For a CRD created with v1 storage, the
checkpoint written by dcctl install already provides that proof.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if kubeContext == "" {
				return fmt.Errorf("--kube-context must name the cluster to rewrite")
			}
			if err := bootstrap.RewriteInstanceStorage(cmd.Context(), kubeContext); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Instance storage rewrite complete.")
			return nil
		},
	}
	cmd.Flags().StringVar(&kubeContext, "kube-context", "", "Kubeconfig context of the cluster to rewrite (required)")
	return cmd
}
