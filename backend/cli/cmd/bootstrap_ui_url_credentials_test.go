// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/internal/installtui"
)

// bootstrapURLFlagCase is one URL-valued bootstrap flag given a value that carries a
// credential: given is the flag as typed, secrets are the parts no screen or printed
// command may show, and run reads the value the run was built with.
type bootstrapURLFlagCase struct {
	name    string
	flag    string
	value   string
	secrets []string
	extra   []string
	run     func() string
}

// The URL-valued flags of dcctl bootstrap, each with a credential in every place a URL
// can carry one: a userinfo password, a bare userinfo token, and a query value.
func bootstrapURLFlagCases() []bootstrapURLFlagCase {
	registry := func() string { return bootstrapRegistry }
	tsdb := func() string { return bootstrapRestoreTsdbFrom }
	endpoint := func() string { return bootstrapObjectStore.S3Endpoint }
	s3 := []string{"--object-store=s3", "--object-store-s3-bucket=logos"}
	return []bootstrapURLFlagCase{
		{"registry userinfo password", "registry", "https://robot:Pl4ntedPw0rd@registry.example.com/org",
			[]string{"Pl4ntedPw0rd"}, nil, registry},
		{"registry userinfo without a scheme", "registry", "robot:Pl4ntedPw0rd@registry.example.com/org",
			[]string{"Pl4ntedPw0rd"}, nil, registry},
		{"registry token query", "registry", "https://registry.example.com/org?token=Pl4ntedT0ken",
			[]string{"Pl4ntedT0ken"}, nil, registry},
		// A URL the parser refuses is not shown at all: the command names a placeholder.
		{"registry unparseable userinfo", "registry", "https://robot:Pl4nted%zzPw@registry.example.com/org",
			[]string{"Pl4nted"}, nil, registry},
		{"restore-tsdb-from userinfo password", "restore-tsdb-from", "s3://AKIDPLANTED:Pl4ntedS3cret@backups/dc-tsdb",
			[]string{"Pl4ntedS3cret", "AKIDPLANTED"}, nil, tsdb},
		{"restore-tsdb-from signed query", "restore-tsdb-from", "https://backups.example.com/dc-tsdb?X-Amz-Signature=Pl4ntedSig",
			[]string{"Pl4ntedSig"}, nil, tsdb},
		{"object-store-s3-endpoint userinfo password", "object-store-s3-endpoint", "https://minio:Pl4ntedPw0rd@minio.example.com:9000",
			[]string{"Pl4ntedPw0rd"}, s3, endpoint},
		{"object-store-s3-endpoint token query", "object-store-s3-endpoint", "https://minio.example.com:9000?token=Pl4ntedT0ken",
			[]string{"Pl4ntedT0ken"}, s3, endpoint},
	}
}

// bootstrapShownText is everything the bootstrap screens and the printed command show of
// a run: the review's rows and warnings, its equivalent command, the success screen's
// command and the one printed when the terminal UI exits.
func bootstrapShownText(scr *installtui.BootstrapScreens, plan installtui.BootstrapPlan, planned installtui.BootstrapPlanned) string {
	var b strings.Builder
	for _, r := range plan.Review.Rows {
		b.WriteString(r.Label + ": " + r.Value + "\n")
	}
	for _, w := range plan.Review.Warnings {
		b.WriteString(w + "\n")
	}
	b.WriteString(plan.Command + "\n")
	b.WriteString(installtui.BootstrapCommand(planned.Instance, planned.Escrow, scr.Setup.TargetArgs) + "\n")
	b.WriteString(installtui.BootstrapContinueCommand(planned.Instance, planned.Escrow, scr.Setup.TargetArgs) + "\n")
	return b.String()
}

// 🔴 THE REVIEW SHOWS A URL FLAG WITH ITS CREDENTIALS MASKED, AND THE RUN GETS IT AS
// GIVEN. Every URL-valued flag the instance screens carry is shown on the review, in its
// equivalent command and in the command printed after the run, with the userinfo and the
// query masked; the run the person approves is built from the value exactly as typed.
func TestTheBootstrapReviewMasksURLFlagCredentials(t *testing.T) {
	for _, c := range bootstrapURLFlagCases() {
		t.Run(c.name, func(t *testing.T) {
			resetBootstrapFlags(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv(bootstrap.EscrowPassphraseEnv, "")
			os.Unsetenv(bootstrap.EscrowPassphraseEnv)
			words := append([]string{"dcctl", "bootstrap", "local", "acme", "--kube-context=prod", "--no-escrow",
				"--" + c.flag + "=" + c.value}, c.extra...)
			if _, _, err := bootstrapRunFromWords(bootstrapCmd, words, nil); err != nil {
				t.Fatal(err)
			}
			scr := bootstrapScreensFor(bootstrapCmd, []string{"local", "acme"}, &instanceFactsRecorder{}, false)
			planned := installtui.SeededChoices(scr.Setup)
			plan, err := scr.Plan(planned)
			if err != nil {
				t.Fatalf("the unchanged choices were not planned: %v", err)
			}
			shown := bootstrapShownText(scr, plan, planned)
			for _, s := range c.secrets {
				if strings.Contains(shown, s) {
					t.Errorf("--%s: the screens show %q:\n%s", c.flag, s, shown)
				}
			}
			if !strings.Contains(plan.Command, "--"+c.flag+"=") {
				t.Errorf("--%s is missing from the equivalent command: %s", c.flag, plan.Command)
			}
			if got := c.run(); got != c.value {
				t.Errorf("--%s: the run was built with %q, not the value given", c.flag, got)
			}
		})
	}
}

// A URL with no credential in it is shown exactly as it was given.
func TestTheBootstrapReviewShowsAPlainURLFlagUnchanged(t *testing.T) {
	for _, c := range []struct{ flag, value string }{
		{"registry", "registry.example.com:5000/org"},
		{"restore-tsdb-from", "dc-tsdb"},
		{"object-store-s3-endpoint", "https://minio.example.com:9000"},
	} {
		resetBootstrapFlags(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		words := []string{"dcctl", "bootstrap", "local", "acme", "--kube-context=prod", "--no-escrow", "--" + c.flag + "=" + c.value}
		if c.flag == "object-store-s3-endpoint" {
			words = append(words, "--object-store=s3", "--object-store-s3-bucket=logos")
		}
		if _, _, err := bootstrapRunFromWords(bootstrapCmd, words, nil); err != nil {
			t.Fatal(err)
		}
		scr := bootstrapScreensFor(bootstrapCmd, []string{"local", "acme"}, &instanceFactsRecorder{}, false)
		planned := installtui.SeededChoices(scr.Setup)
		plan, err := scr.Plan(planned)
		if err != nil {
			t.Fatalf("--%s: %v", c.flag, err)
		}
		want := "--" + c.flag + "=" + c.value
		if !strings.Contains(plan.Command, want) {
			t.Errorf("the equivalent command does not show %q as given: %s", want, plan.Command)
		}
		if got := installtui.BootstrapCommand(planned.Instance, planned.Escrow, scr.Setup.TargetArgs); !strings.Contains(got, want) {
			t.Errorf("the printed command does not show %q as given: %s", want, got)
		}
	}
}
