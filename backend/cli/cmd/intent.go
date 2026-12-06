// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/devicechain-io/dcctl/intent"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var intentSession = newIntentSession

func newIntentSession(cmd *cobra.Command) (intent.Client, string, error) {
	tenant, _ := cmd.Flags().GetString("tenant")
	email, _ := cmd.Flags().GetString("email")
	password, _ := cmd.Flags().GetString("password")
	if strings.TrimSpace(tenant) == "" {
		return nil, "", fmt.Errorf("--tenant is required: intents are per-tenant, and there is no default")
	}
	if strings.TrimSpace(email) == "" || strings.TrimSpace(password) == "" {
		return nil, "", fmt.Errorf("--email and --password are required: intents are authorized as the signed-in tenant member")
	}
	sessions, endpoint, err := tenantSessions(cmd)
	if err != nil {
		return nil, "", err
	}
	endpoint = strings.TrimSuffix(endpoint, "/api/device-management/graphql") + "/api/automation/graphql"
	return intent.NewClient(sessions(otpFunc(otpFlag(cmd)))), endpoint, nil
}

func newIntentCommand() *cobra.Command {
	parent := &cobra.Command{Use: "intent", Short: "Preview. Read and change tenant intents", Long: "Preview. Read and change tenant intents using your own tenant identity. Reading requires intent:read and changing requires intent:write; scoped members and service tokens are refused. Intents observe the desired record and never act on devices in this release."}
	flags := parent.PersistentFlags()
	flags.StringP("tenant", "t", "", "tenant whose intents to read or change (required)")
	flags.StringP("server", "s", "localhost", "instance host for platform API calls")
	addInstanceTargetFlags(parent)
	flags.Bool("tls", false, "use https for platform endpoints")
	flags.String("email", "", "tenant member sign-in identity (required)")
	flags.String("password", "", "password for the identity (required)")
	flags.String("otp", "", otpFlagHelp)
	flags.BoolP("help", "h", false, "help for intents")
	flags.VisitAll(func(f *pflag.Flag) { f.Usage = "Preview. " + f.Usage })
	for _, name := range []string{"list", "get", "versions"} {
		c := &cobra.Command{Use: name + " TOKEN", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runIntentRead}
		switch name {
		case "list":
			c.Use, c.Args = "list", cobra.NoArgs
			c.Short = "Preview. List every page of tenant intents"
			c.Flags().String("lifecycle", "", "Preview. Filter by DRAFT, SHADOW, ACTIVE, SUSPENDED or RETIRED")
		case "get":
			c.Short = "Preview. Read an intent and its draft spec and digest"
		case "versions":
			c.Short = "Preview. Read every page of an intent's published versions"
		}
		c.Long = c.Short + ". Requires intent:read; scoped members and service tokens are refused.\n\nUse -o table or -o json. Unsupported instances and clusters still upgrading return an error; retry after the upgrade. Server refusal codes are preserved. Version numbers and epoch are identifiers, not device counts."
		c.Flags().StringP("output", "o", "table", "Preview. Output format: table or json")
		parent.AddCommand(c)
	}
	addIntentShadowReadCommands(parent)
	counts := &cobra.Command{
		Use: "counts TOKEN", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runIntentRead,
		Short: "Preview. Read desired and reported configuration counts for an intent",
		Long:  "Preview. Read configuration counts for a published intent's frozen group or one current profile within it. Requires tenant-wide intent:read and device:read. Use -o table or -o json.",
	}
	counts.Flags().String("profile", "", "Preview. Limit the count to a current device profile in the group")
	counts.Flags().StringP("output", "o", "table", "Preview. Output format: table or json")
	parent.AddCommand(counts)
	addIntentWriteCommands(parent)
	parent.AddCommand(newIntentPreviewCommand())
	return parent
}

func addIntentShadowReadCommands(parent *cobra.Command) {
	for _, read := range []struct{ name, short, detail string }{
		{"status", "Preview. Read an intent's current evaluation status",
			"Shows the evaluation state, code and timestamp, and the intent's epoch. The table prints no status when the evaluation status is absent."},
		{"plans", "Preview. Read one page of an intent's recorded plans",
			"Plans are ordered newest first across published versions. The output includes the page bounds and total."},
		{"shadow-report", "Preview. Summarize an intent's shadow evaluations over a window",
			"Use RFC 3339 timestamps. The start is inclusive and the end is exclusive. Omitting --to uses the server's current time. Counts come from the desired record DeviceChain holds for each device."},
	} {
		c := &cobra.Command{Use: read.name + " TOKEN", Short: read.short, Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runIntentRead}
		c.Long = c.Short + ". " + read.detail + "\n\nRequires intent:read. Scoped members and service tokens are refused. Use -o table or -o json. When a cluster is still upgrading, retry after the upgrade."
		c.Flags().StringP("output", "o", "table", "Preview. Output format: table or json")
		switch read.name {
		case "status":
			c.Flags().Bool("watch", false, "Preview. Pull new events after printing the current snapshot")
			c.Flags().String("after", "", "Preview. Resume a watch after this saved cursor")
		case "plans":
			c.Flags().Int("page-number", 1, "Preview. Page to read (starting at 1)")
			c.Flags().Int("page-size", 100, "Preview. Plans per page")
		case "shadow-report":
			c.Flags().String("from", "", "Preview. Window start (inclusive, RFC 3339, required)")
			c.Flags().String("to", "", "Preview. Window end (exclusive, RFC 3339, defaults to now)")
			_ = c.MarkFlagRequired("from")
		}
		parent.AddCommand(c)
	}
}

// intentWrites are the commands that change an intent. Each sends one mutation and
// prints the intent as the server returned it; a refusal is printed with the server's
// code and nothing is retried.
var intentWrites = []struct{ use, short, long string }{
	{"create", "Preview. Create a DRAFT intent from a file",
		"Reads the intent file strictly and creates the intent as a DRAFT owned by you. A file with an unknown key, a missing key, another apiVersion or kind, or a spec the platform refuses is rejected before anything is sent. A token the tenant has ever used is refused CONFLICT."},
	{"edit TOKEN", "Preview. Replace an intent's draft spec from a file",
		"Reads the intent, then replaces its draft spec with the file's, naming the draft digest it read. If the draft changed in between the server refuses CONFLICT; the command prints that and does not try again. Read the intent again and decide. Only the spec is replaced: a file whose token, name or description differs from the intent's is rejected before anything is changed."},
	{"publish TOKEN", "Preview. Publish an intent's draft as a new version",
		"Publishes the draft as a new version and puts the intent in SHADOW, where it is observed and reported on. Also requires device:read. With --draft-digest the server publishes only that draft and refuses CONFLICT if the draft is another; without it the command reads the intent and publishes the draft held at that moment. An intent with no draft digest is rejected before anything is sent. Refused DEPENDENCY_UNAVAILABLE whenever the instance cannot check the target."},
	{"rollback TOKEN", "Preview. Publish an earlier version of an intent again",
		"Publishes the version named by --version again, as the next version, with the same checks as publish. Also requires device:read. Allowed for a SHADOW intent only."},
	{"suspend TOKEN", "Preview. Suspend a SHADOW intent",
		"Stops a SHADOW intent, recording an optional note. Allowed with alarm:write instead of intent:write: stopping needs less than starting."},
	{"resume TOKEN", "Preview. Return a SUSPENDED intent to SHADOW", "Returns a SUSPENDED intent to SHADOW."},
	{"retire TOKEN", "Preview. Retire an intent for good",
		"Ends an intent for good. There is no delete and no way back: a retired intent's token is never reused in the tenant."},
}

func addIntentWriteCommands(parent *cobra.Command) {
	for _, w := range intentWrites {
		c := &cobra.Command{Use: w.use, Short: w.short, Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runIntentWrite}
		c.Long = w.short + ". " + w.long + " Requires intent:write unless stated; scoped members, agents and service tokens are refused.\n\nUse -o table or -o json; the intent is printed as the server returned it. Server refusal codes are preserved. Unsupported instances and clusters still upgrading return an error; retry after the upgrade."
		switch c.Name() {
		case "create":
			c.Args = cobra.NoArgs
			fallthrough
		case "edit":
			c.Flags().StringP("file", "f", "", "Preview. Intent file, YAML or JSON (required)")
			_ = c.MarkFlagRequired("file")
		case "publish":
			c.Flags().String("draft-digest", "", "Preview. Publish only the draft with this digest, as printed by get, create or edit")
		case "rollback":
			c.Flags().Int("version", 0, "Preview. Number of the published version to publish again (required)")
			_ = c.MarkFlagRequired("version")
		case "suspend":
			c.Flags().String("note", "", "Preview. Why the intent is suspended, in at most 1000 bytes")
		}
		c.Flags().StringP("output", "o", "table", "Preview. Output format: table or json")
		parent.AddCommand(c)
	}
}

func runIntentWrite(cmd *cobra.Command, args []string) error {
	format, _ := cmd.Flags().GetString("output")
	if format != "table" && format != "json" {
		return fmt.Errorf("unknown output format %q: expected table or json", format)
	}
	// The file is read and refused before signing in: a file that cannot be sent
	// costs no session.
	var file *intent.File
	if cmd.Flags().Lookup("file") != nil {
		path, _ := cmd.Flags().GetString("file")
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if file, err = intent.DecodeFile(raw); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	client, endpoint, err := intentSession(cmd)
	if err != nil {
		return err
	}
	api := &intent.API{Client: client, Endpoint: endpoint}
	var value *intent.Intent
	switch cmd.Name() {
	case "create":
		value, err = api.Create(cmd.Context(), file)
	case "edit":
		value, err = api.Edit(cmd.Context(), args[0], file)
	case "publish":
		digest, _ := cmd.Flags().GetString("draft-digest")
		value, err = api.Publish(cmd.Context(), args[0], digest)
	case "rollback":
		version, _ := cmd.Flags().GetInt("version")
		value, err = api.Rollback(cmd.Context(), args[0], version)
	case "suspend":
		var note *string
		if cmd.Flags().Changed("note") {
			text, _ := cmd.Flags().GetString("note")
			note = &text
		}
		value, err = api.Suspend(cmd.Context(), args[0], note)
	case "resume":
		value, err = api.Resume(cmd.Context(), args[0])
	case "retire":
		value, err = api.Retire(cmd.Context(), args[0])
	default:
		return fmt.Errorf("unknown intent command %q", cmd.Name())
	}
	if err != nil {
		return err
	}
	return intent.Print(cmd.OutOrStdout(), value, format)
}

func runIntentRead(cmd *cobra.Command, args []string) error {
	format, _ := cmd.Flags().GetString("output")
	if format != "table" && format != "json" {
		return fmt.Errorf("unknown output format %q: expected table or json", format)
	}
	watch, after := false, ""
	if cmd.Name() == "status" {
		watch, _ = cmd.Flags().GetBool("watch")
		after, _ = cmd.Flags().GetString("after")
		if cmd.Flags().Changed("after") && (!watch || after == "") {
			return fmt.Errorf("--after requires --watch and a nonempty cursor")
		}
	}
	client, endpoint, err := intentSession(cmd)
	if err != nil {
		return err
	}
	api := &intent.API{Client: client, Endpoint: endpoint}
	if watch {
		err := api.Watch(cmd.Context(), args[0], after, format, cmd.OutOrStdout(), cmd.ErrOrStderr())
		if err != nil && err == cmd.Context().Err() {
			return nil
		}
		return err
	}
	var value any
	switch cmd.Name() {
	case "list":
		lifecycle, _ := cmd.Flags().GetString("lifecycle")
		value, err = api.List(cmd.Context(), lifecycle)
	case "get":
		value, err = api.Get(cmd.Context(), args[0])
	case "versions":
		value, err = api.Versions(cmd.Context(), args[0])
	case "status":
		value, err = api.Status(cmd.Context(), args[0])
	case "plans":
		number, _ := cmd.Flags().GetInt("page-number")
		size, _ := cmd.Flags().GetInt("page-size")
		value, err = api.Plans(cmd.Context(), args[0], number, size)
	case "shadow-report":
		from, _ := cmd.Flags().GetString("from")
		var to *string
		if cmd.Flags().Changed("to") {
			end, _ := cmd.Flags().GetString("to")
			to = &end
		}
		value, err = api.ShadowReport(cmd.Context(), args[0], from, to)
	case "counts":
		var profile *string
		if cmd.Flags().Changed("profile") {
			token, _ := cmd.Flags().GetString("profile")
			profile = &token
		}
		value, err = api.ConfigurationCounts(cmd.Context(), args[0], profile)
	default:
		return fmt.Errorf("unknown intent command %q", cmd.Name())
	}
	if err != nil {
		return err
	}
	return intent.Print(cmd.OutOrStdout(), value, format)
}

func init() { rootCmd.AddCommand(newIntentCommand()) }

func newIntentPreviewCommand() *cobra.Command {
	c := &cobra.Command{Use: "preview", Args: cobra.NoArgs, SilenceUsage: true, RunE: runIntentPreview,
		Short: "Preview. Show what an intent file's target holds and whether it is eligible to publish"}
	c.Long = c.Short + ". Reads the intent file strictly and asks the server what its target holds now: the member count, the members by the value type their profile declares for the key (a 'not declared' row for the rest) and how many hold a value. Nothing is stored. Requires intent:write and device:read; scoped members, agents and service tokens are refused.\n\nThe verdict is eligibility to publish, not a promise: it covers the target, the declarations and overlap with other intents, while publishing also checks the observed-devices quota and may still refuse. The answer is a snapshot. A count shown as unknown means the target was not observed; it is never zero. Counts are from the desired record, not from device reports. One preview runs per tenant at a time; a second is refused CONFLICT and may be retried. Use -o table or -o json."
	c.Flags().StringP("file", "f", "", "Preview. Intent file, YAML or JSON (required)")
	_ = c.MarkFlagRequired("file")
	c.Flags().String("token", "", "Preview. Token of the intent the file is a draft of, so its own published version is not counted as an overlap")
	c.Flags().StringP("output", "o", "table", "Preview. Output format: table or json")
	return c
}

func runIntentPreview(cmd *cobra.Command, _ []string) error {
	format, _ := cmd.Flags().GetString("output")
	if format != "table" && format != "json" {
		return fmt.Errorf("unknown output format %q: expected table or json", format)
	}
	path, _ := cmd.Flags().GetString("file")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	file, err := intent.DecodeFile(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	token, _ := cmd.Flags().GetString("token")
	client, endpoint, err := intentSession(cmd)
	if err != nil {
		return err
	}
	api := &intent.API{Client: client, Endpoint: endpoint}
	value, err := api.Preview(cmd.Context(), file, token)
	if err != nil {
		return err
	}
	return intent.Print(cmd.OutOrStdout(), value, format)
}
