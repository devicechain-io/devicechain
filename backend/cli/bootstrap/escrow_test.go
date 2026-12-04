// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/secrets/escrow"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/devicechain-io/dcctl/dcdir"
)

func TestDeployedRootKeyRequiresAgreement(t *testing.T) {
	const instance = "escrow"
	ns := InstanceNamespace(instance)
	want := bytes.Repeat([]byte{1}, 32)
	matching := base64.StdEncoding.EncodeToString(want)
	different := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct {
		name, dedicated, legacy string
	}{
		{"mismatch", matching, different},
		{"agreement", matching, matching},
		{"legacy only", "", matching},
		{"dedicated only", matching, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			secrets := client.CoreV1().Secrets(ns)
			for _, entry := range []struct {
				name, key, value string
			}{
				{rootKeySecretName(instance), rootKeySecretKey, tc.dedicated},
				{instanceConfigSecretName(instance), "instance", fmt.Sprintf(`{"infrastructure":{"secrets":{"rootKey":%q}}}`, tc.legacy)},
			} {
				if entry.value == "" || entry.key == "instance" && tc.legacy == "" {
					continue
				}
				_, err := secrets.Create(t.Context(), &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: entry.name, Namespace: ns},
					Data:       map[string][]byte{entry.key: []byte(entry.value)},
				}, metav1.CreateOptions{})
				if err != nil {
					t.Fatal(err)
				}
			}
			key, err := deployedRootKeyVia(t.Context(), client, instance)
			if tc.name == "mismatch" {
				var mismatch *RootKeyMismatchError
				if key != nil || !errors.As(err, &mismatch) || !strings.Contains(err.Error(), rootKeySecretName(instance)) ||
					!strings.Contains(err.Error(), instanceConfigSecretName(instance)) {
					t.Fatalf("mismatch must refuse and name both Secrets, got %v", err)
				}
				return
			}
			if err != nil || !bytes.Equal(key, want) {
				t.Fatalf("expected the existing key, got error %v", err)
			}
		})
	}
}

func TestDeployedRootKeyResolvesInstanceNamespace(t *testing.T) {
	const instance = "escrow"
	want := bytes.Repeat([]byte{1}, 32)
	encoded := base64.StdEncoding.EncodeToString(want)
	for _, tc := range []struct {
		name, namespace string
		labelled, found bool
	}{
		{"prefixed", InstanceNamespace(instance), false, true},
		{"legacy", instance, true, true},
		{"unclaimed", instance, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tc.namespace}}
			if tc.labelled {
				ns.Labels = map[string]string{instanceNamespaceLabel: instance}
			}
			legacy := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(instance), Namespace: tc.namespace},
				Data:       map[string][]byte{"instance": fmt.Appendf(nil, `{"infrastructure":{"secrets":{"rootKey":%q}}}`, encoded)},
			}
			client := fake.NewSimpleClientset(ns, legacy)
			key, err := deployedRootKeyVia(t.Context(), client, instance)
			if !tc.found {
				if key != nil || err == nil || !strings.Contains(err.Error(), "rootKey is not configured") {
					t.Fatalf("unclaimed namespace must be ignored, got %v", err)
				}
				return
			}
			if err != nil || !bytes.Equal(key, want) {
				t.Fatalf("expected the existing key in %s, got error %v", tc.namespace, err)
			}
		})
	}
}

func TestDeployedRootKeyRefusesBrokenCopies(t *testing.T) {
	const instance = "escrow"
	ns := InstanceNamespace(instance)
	encoded := base64.StdEncoding.EncodeToString(make([]byte, 32))
	legacy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(instance), Namespace: ns},
		Data:       map[string][]byte{"instance": fmt.Appendf(nil, `{"infrastructure":{"secrets":{"rootKey":%q}}}`, encoded)},
	}
	dedicated := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: rootKeySecretName(instance), Namespace: ns},
		Data:       map[string][]byte{rootKeySecretKey: []byte(encoded)},
	}
	badLegacy := legacy.DeepCopy()
	badLegacy.Data["instance"] = []byte("{")
	badDedicated := dedicated.DeepCopy()
	delete(badDedicated.Data, rootKeySecretKey)

	for _, tc := range []struct {
		name, message string
		secrets       []runtime.Object
	}{
		{"malformed legacy JSON", "decoding the configuration of the existing instance", []runtime.Object{badLegacy, dedicated}},
		{"missing dedicated entry", "invalid instance root key in Secret " + ns + "/" + dedicated.Name, []runtime.Object{legacy, badDedicated}},
		{"both copies absent", "rootKey is not configured", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(tc.secrets...)
			key, err := deployedRootKeyVia(t.Context(), client, instance)
			if key != nil || err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected refusal mentioning %q, got %v", tc.message, err)
			}
		})
	}
}

func TestDeployedInstanceConfigRefusesRootKeyInRuntime(t *testing.T) {
	const instance = "runtime"
	for _, tc := range []struct {
		name, runtime string
		refuse        bool
	}{
		{"key-free", `{"infrastructure":{"secrets":{}}}`, false},
		{"legacy only", "", false},
		{"copied legacy", `{"infrastructure":{"secrets":{"rootKey":"present"}}}`, true},
		{"alternate case", `{"Infrastructure":{"Secrets":{"ROOTKEY":""}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(instance), Namespace: InstanceNamespace(instance)},
				Data:       map[string][]byte{"instance": []byte(`{}`)},
			}
			if tc.runtime != "" {
				secret.Data[instanceRuntimeConfigKey] = []byte(tc.runtime)
			}
			_, err := deployedInstanceConfigVia(t.Context(), fake.NewSimpleClientset(secret), instance)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "instance-runtime") || !strings.Contains(err.Error(), "rootKey") {
					t.Fatalf("expected the runtime root-key refusal, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// fakeHome points os.UserHomeDir (and therefore instanceRoot and
// DefaultEscrowPath) at a temp directory, so path decisions are exercised against
// a real layout without touching the developer's ~/.devicechain.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// noTerminal makes the passphrase resolver take the non-interactive branch and
// makes any attempt to prompt a loud test failure rather than a hang.
func noTerminal(t *testing.T) {
	t.Helper()
	origTerm, origPrompt := stdinIsTerminal, promptPassphrase
	t.Cleanup(func() { stdinIsTerminal, promptPassphrase = origTerm, origPrompt })
	stdinIsTerminal = func() bool { return false }
	promptPassphrase = func(string, bool) (string, error) {
		t.Error("the resolver reached the interactive prompt with no terminal available")
		return "", nil
	}
}

// withPrompt simulates a terminal that answers with the given passphrase.
func withPrompt(t *testing.T, answer string, err error) *int {
	t.Helper()
	calls := 0
	origTerm, origPrompt := stdinIsTerminal, promptPassphrase
	t.Cleanup(func() { stdinIsTerminal, promptPassphrase = origTerm, origPrompt })
	stdinIsTerminal = func() bool { return true }
	promptPassphrase = func(string, bool) (string, error) {
		calls++
		return answer, err
	}
	return &calls
}

// clearEscrowEnv removes any DCCTL_ESCROW_PASSPHRASE the developer's shell carries,
// so the environment branch is only ever taken when a test asks for it.
func clearEscrowEnv(t *testing.T) {
	t.Helper()
	if _, ok := os.LookupEnv(EscrowPassphraseEnv); ok {
		t.Setenv(EscrowPassphraseEnv, "")
		os.Unsetenv(EscrowPassphraseEnv)
	}
}

const testRootKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=" // 32 bytes, 0x00..0x1f

// ---------------------------------------------------------------------------
// Where the artifact goes
// ---------------------------------------------------------------------------

// The default path must not be inside the directory `dcctl destroy` deletes.
//
// This is the one assertion the whole file exists for. An escrow written into
// ~/.devicechain/instances/<instance>/ would be removed by the command whose entire premise
// is that the cluster is disposable — and the operator would find out on the day
// they restored a database backup they could no longer read.
func TestDefaultEscrowPathSurvivesDestroy(t *testing.T) {
	fakeHome(t)

	path, err := DefaultEscrowPath("prod")
	if err != nil {
		t.Fatalf("DefaultEscrowPath: %v", err)
	}
	root, err := instanceRoot("prod")
	if err != nil {
		t.Fatalf("instanceRoot: %v", err)
	}
	within, err := pathIsWithin(path, root)
	if err != nil {
		t.Fatalf("pathIsWithin: %v", err)
	}
	if within {
		t.Fatalf("the default escrow path %s is inside %s, which dcctl destroy removes", path, root)
	}
}

// An explicit --escrow-file inside the instance state directory is refused, and
// the refusal names both the reason and the default.
func TestEscrowPathInsideTheStateDirectoryIsRefused(t *testing.T) {
	fakeHome(t)
	root, err := instanceRoot("prod")
	if err != nil {
		t.Fatalf("instanceRoot: %v", err)
	}

	for _, name := range []string{
		filepath.Join(root, "rootkey.escrow"),
		filepath.Join(root, "tofu", "nested", "rootkey.escrow"),
		// Spelled to LOOK outside while landing inside — the check normalizes, so a
		// path is judged on where it lands rather than on how it was typed.
		filepath.Join(root, "..", "prod", "rootkey.escrow"),
	} {
		_, err := resolveEscrowPath("prod", name)
		if err == nil {
			t.Errorf("%s was accepted, but dcctl destroy deletes it", name)
			continue
		}
		if !strings.Contains(err.Error(), "destroy") {
			t.Errorf("error for %s does not say what deletes it: %v", name, err)
		}
	}
}

// A path outside the state directory is accepted and returned absolute.
func TestEscrowPathOutsideTheStateDirectoryIsAccepted(t *testing.T) {
	home := fakeHome(t)
	want := filepath.Join(home, "backups", "prod.escrow")

	got, err := resolveEscrowPath("prod", want)
	if err != nil {
		t.Fatalf("resolveEscrowPath: %v", err)
	}
	if got != want {
		t.Fatalf("resolveEscrowPath = %q, want %q", got, want)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("resolveEscrowPath returned a relative path %q", got)
	}
}

// pathIsWithin must not mistake a sibling with a shared prefix for a child.
// ~/.devicechain/instances/prod-backups is NOT inside ~/.devicechain/instances/prod,
// and a naive
// string-prefix check would say it is — refusing a path that is perfectly safe.
func TestSiblingWithASharedPrefixIsNotInside(t *testing.T) {
	fakeHome(t)
	root, err := instanceRoot("prod")
	if err != nil {
		t.Fatalf("instanceRoot: %v", err)
	}
	sibling := root + "-backups"

	within, err := pathIsWithin(filepath.Join(sibling, "k.escrow"), root)
	if err != nil {
		t.Fatalf("pathIsWithin: %v", err)
	}
	if within {
		t.Fatalf("%s was judged inside %s on a shared name prefix", sibling, root)
	}
	if _, err := resolveEscrowPath("prod", filepath.Join(sibling, "k.escrow")); err != nil {
		t.Fatalf("a sibling directory was refused: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Acquiring the passphrase
// ---------------------------------------------------------------------------

func TestPassphraseFileStripsOnlyTheTrailingNewline(t *testing.T) {
	clearEscrowEnv(t)
	noTerminal(t)
	dir := t.TempDir()

	// `echo 'hunter2' > pass.txt` is how this file gets made, and a passphrase that
	// silently carried the "\n" would open nothing when typed by hand later.
	for _, tc := range []struct{ written, want string }{
		{"hunter2\n", "hunter2"},
		{"hunter2\r\n", "hunter2"},
		{"hunter2", "hunter2"},
		// Interior and leading whitespace may genuinely be part of the passphrase.
		{"  two words \n", "  two words "},
	} {
		p := filepath.Join(dir, "pass.txt")
		if err := os.WriteFile(p, []byte(tc.written), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := resolveEscrowPassphrase(EscrowFlags{PassphraseFile: p}, escrowQuestion{purpose: "test", confirm: true})
		if err != nil {
			t.Fatalf("resolveEscrowPassphrase(%q): %v", tc.written, err)
		}
		if got != tc.want {
			t.Errorf("passphrase from %q = %q, want %q", tc.written, got, tc.want)
		}
	}
}

func TestEmptyPassphraseFileIsRefusedAndNamed(t *testing.T) {
	clearEscrowEnv(t)
	noTerminal(t)
	p := filepath.Join(t.TempDir(), "pass.txt")
	if err := os.WriteFile(p, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := resolveEscrowPassphrase(EscrowFlags{PassphraseFile: p}, escrowQuestion{purpose: "test", confirm: true})
	if err == nil {
		t.Fatal("an empty passphrase file was accepted")
	}
	// The primitive also refuses an empty passphrase, but it cannot know WHICH of
	// three sources was empty. Naming the file is the only thing this layer adds,
	// so it is the thing worth asserting.
	if !strings.Contains(err.Error(), p) {
		t.Errorf("error %q does not name the empty file", err)
	}
}

// An empty DCCTL_ESCROW_PASSPHRASE is a broken pipeline, not a choice.
//
// An unset CI secret expands to the empty string. Falling through to the next
// source would take a job with no terminal to the "no passphrase anywhere" error,
// which sends the operator looking for a flag they already set.
func TestEmptyPassphraseEnvIsRefusedRatherThanIgnored(t *testing.T) {
	noTerminal(t)
	t.Setenv(EscrowPassphraseEnv, "")

	_, err := resolveEscrowPassphrase(EscrowFlags{}, escrowQuestion{purpose: "test", confirm: true})
	if err == nil {
		t.Fatal("an empty $" + EscrowPassphraseEnv + " was ignored instead of refused")
	}
	// Assert the DISTINGUISHING phrase, not the variable name.
	//
	// The fall-through this test forbids ends at the "no passphrase and no terminal"
	// error, whose text also names the variable — so an assertion on the name alone
	// was satisfied by the exact behaviour the test exists to prevent. Review proved
	// it: swapping LookupEnv for Getenv left this green.
	if !strings.Contains(err.Error(), "set but empty") {
		t.Errorf("error %q does not distinguish an empty variable from an absent one, so it would "+
			"also pass if the empty value silently fell through to the next source", err)
	}
}

func TestPassphraseSourcesArePreferredInOrder(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "pass.txt")
	if err := os.WriteFile(p, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("a file beats the environment", func(t *testing.T) {
		noTerminal(t)
		t.Setenv(EscrowPassphraseEnv, "from-env")
		got, err := resolveEscrowPassphrase(EscrowFlags{PassphraseFile: p}, escrowQuestion{purpose: "test", confirm: true})
		if err != nil {
			t.Fatal(err)
		}
		if got != "from-file" {
			t.Fatalf("got %q, want the file's value", got)
		}
	})

	t.Run("the environment beats a prompt", func(t *testing.T) {
		calls := withPrompt(t, "from-prompt", nil)
		t.Setenv(EscrowPassphraseEnv, "from-env")
		got, err := resolveEscrowPassphrase(EscrowFlags{}, escrowQuestion{purpose: "test", confirm: true})
		if err != nil {
			t.Fatal(err)
		}
		if got != "from-env" {
			t.Fatalf("got %q, want the environment's value", got)
		}
		if *calls != 0 {
			t.Errorf("prompted %d time(s) with the environment already supplying a passphrase", *calls)
		}
	})

	t.Run("a prompt is the last resort", func(t *testing.T) {
		clearEscrowEnv(t)
		calls := withPrompt(t, "from-prompt", nil)
		got, err := resolveEscrowPassphrase(EscrowFlags{}, escrowQuestion{purpose: "test", confirm: true})
		if err != nil {
			t.Fatal(err)
		}
		if got != "from-prompt" {
			t.Fatalf("got %q, want the prompt's value", got)
		}
		if *calls != 1 {
			t.Errorf("prompted %d time(s), want exactly 1", *calls)
		}
	})
}

// With no passphrase and no terminal, bootstrap must FAIL — and the error must
// name the way out, including --no-escrow.
//
// This is the branch that decides whether an automated bootstrap silently produces
// an unrecoverable instance. An error that did not name --no-escrow would leave a
// CI job with no legal move at all.
func TestNoPassphraseAndNoTerminalFailsWithEveryWayOut(t *testing.T) {
	clearEscrowEnv(t)
	noTerminal(t)

	_, err := resolveEscrowPassphrase(EscrowFlags{}, escrowQuestion{purpose: "test", confirm: true})
	if err == nil {
		t.Fatal("a non-interactive run with no passphrase was allowed to proceed")
	}
	for _, want := range []string{"--escrow-passphrase-file", EscrowPassphraseEnv, "--no-escrow"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s, leaving a non-interactive caller with no route:\n%v", want, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Writing and reading the artifact
// ---------------------------------------------------------------------------

func TestWriteEscrowProducesAnArtifactThatOpensTheKey(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)
	path := filepath.Join(t.TempDir(), "prod.escrow")
	plan := EscrowPlan{Path: path, Passphrase: "correct horse battery staple"}

	if err := WriteEscrow(plan, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatalf("WriteEscrow: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	art, err := escrow.Decode(raw)
	if err != nil {
		t.Fatalf("the artifact dcctl just wrote does not parse: %v", err)
	}
	if art.Instance != "prod" {
		t.Errorf("artifact instance = %q, want prod", art.Instance)
	}
	key, err := escrow.Open(art, plan.Passphrase)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := base64.StdEncoding.EncodeToString(key); got != testRootKey {
		t.Fatalf("recovered key = %q, want the key that was escrowed", got)
	}
}

// The file must not be readable by other users on the box. It is not the
// protection — the passphrase is — but a world-readable key file hands an attacker
// unlimited offline guesses at that passphrase.
func TestEscrowArtifactIsNotWorldReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("escrow artifact mode is %04o, want no group/other access", perm)
	}
}

// Re-bootstrapping an instance of the same name must not silently overwrite the
// previous instance's escrow — that artifact is the only copy of the key that opens
// the database backups the operator still has.
func TestWriteEscrowRefusesToOverwriteAnExistingArtifact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prod.escrow")
	plan := EscrowPlan{Path: path, Passphrase: "pw"}
	if err := WriteEscrow(plan, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// A different key, so a successful overwrite is detectable in the bytes.
	other := base64.StdEncoding.EncodeToString([]byte("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!"))
	err = WriteEscrow(plan, other, "prod", time.Now().UTC())
	if err == nil {
		t.Fatal("WriteEscrow overwrote an existing escrow artifact")
	}
	// The refusal has to describe the file it is protecting ACCURATELY. The first
	// version asserted that any bytes at this path were "the only copy of ITS root
	// key" — which is false in the commonest way to get here, a bootstrap that failed
	// after step 1 and left an artifact for a cluster that was never built. It then
	// sent the operator hunting for an instance that never existed.
	//
	// So: name the key it actually holds, and name the flag that REUSES it, since a
	// retry after a failed bootstrap almost always wants exactly that key.
	for _, want := range []string{"--restore-root-key", "escrow show"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s, so it names no way forward:\n%v", want, err)
		}
	}
	if !strings.Contains(err.Error(), "281a2419") {
		t.Errorf("error does not identify WHICH key the blocking artifact holds:\n%v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("the existing artifact was modified by the refused write")
	}
}

// 🔴 TWO WRITERS, ONE ARTIFACT. Two runs for the same instance name share the escrow
// path, and both can pass the existence check before either publishes: the write and
// the verify between them take two Argon2id passes. Both are held at the publish here,
// so both have passed the check. Exactly one may win; the other must fail with the
// refusal a sequential retry gets, and the artifact must be the winner's, whole. It is
// run on both publish paths: the hard link, and the O_EXCL create a filesystem without
// hard links falls back to.
func TestWriteEscrowConcurrentWritersNeverReplaceEachOther(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noLinks  bool
		wantLink bool
	}{{name: "hard link", wantLink: true}, {name: "no hard links on the filesystem", noLinks: true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "prod.escrow")
			var linked atomic.Int32
			orig := linkFile
			linkFile = func(oldname, newname string) error {
				if tc.noLinks {
					return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errors.New("operation not supported")}
				}
				linked.Add(1)
				return orig(oldname, newname)
			}
			var arrived sync.WaitGroup
			arrived.Add(2)
			escrowBeforePublish = func() {
				arrived.Done()
				arrived.Wait()
			}
			t.Cleanup(func() { linkFile, escrowBeforePublish = orig, nil })

			keys := []string{testRootKey, base64.StdEncoding.EncodeToString([]byte("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!"))}
			errs := make([]error, len(keys))
			var done sync.WaitGroup
			for i, k := range keys {
				done.Add(1)
				go func() {
					defer done.Done()
					errs[i] = WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, k, "prod", time.Now().UTC())
				}()
			}
			done.Wait()

			winner := -1
			for i, err := range errs {
				if err == nil {
					if winner >= 0 {
						t.Fatal("both writers reported success: one replaced the other's escrow artifact")
					}
					winner = i
				}
			}
			if winner < 0 {
				t.Fatalf("neither writer published: %v", errs)
			}
			lost := errs[1-winner]
			if !strings.Contains(lost.Error(), "will not overwrite") || !strings.Contains(lost.Error(), "--restore-root-key") {
				t.Errorf("the losing writer's error is not the refusal a retry gets:\n%v", lost)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			art, err := escrow.Decode(raw)
			if err != nil {
				t.Fatalf("the published artifact does not parse: %v", err)
			}
			key, err := escrow.Open(art, "pw")
			if err != nil {
				t.Fatal(err)
			}
			if got := base64.StdEncoding.EncodeToString(key); got != keys[winner] {
				t.Errorf("the artifact holds the losing writer's key")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Errorf("the directory holds %v, want the artifact alone", names)
			}
			if tc.wantLink && linked.Load() != 2 {
				t.Errorf("%d publishes went through the hard link, want 2", linked.Load())
			}
		})
	}
}

// Every publish, by link or by rename, is serialised by a lock file. A lock another
// writer holds is waited for and, when it outlives the wait, reported by name: the
// artifact is not published past it, on either path.
func TestWriteEscrowHonoursAHeldPublishLock(t *testing.T) {
	for _, noLinks := range []bool{false, true} {
		t.Run(fmt.Sprintf("no hard links %t", noLinks), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "prod.escrow")
			lock := path + ".publishing"
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			origLink, origWait := linkFile, escrowLockWait
			if noLinks {
				linkFile = func(oldname, newname string) error {
					return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errors.New("operation not supported")}
				}
			}
			escrowLockWait = 100 * time.Millisecond
			t.Cleanup(func() { linkFile, escrowLockWait = origLink, origWait })

			err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
			if err == nil || !strings.Contains(err.Error(), lock) {
				t.Fatalf("a held publish lock was not reported: %v", err)
			}
			if _, serr := os.Stat(path); !os.IsNotExist(serr) {
				t.Errorf("the artifact was published past a held lock (%v)", serr)
			}
			if _, serr := os.Stat(lock); serr != nil {
				t.Errorf("another writer's lock was removed: %v", serr)
			}
		})
	}
}

// 🔴 MIXED PATHS, ONE ARTIFACT. Whether a hard link works can differ between two
// writers. Writer A is refused the link, checks that the artifact is absent, and is
// held just before its rename; writer B, whose link works, tries to publish then. B
// must not get in between A's check and A's rename — otherwise A's rename replaces
// B's artifact and both report success. Exactly one may win, the other must refuse
// loudly, and the artifact must hold the winner's key with no temp file left.
func TestWriteEscrowMixedLinkAndRenameWritersNeverReplaceEachOther(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prod.escrow")
	var mu sync.Mutex
	noLink := ""
	linked := make(chan struct{})
	var linkedOnce sync.Once
	orig := linkFile
	linkFile = func(oldname, newname string) error {
		mu.Lock()
		if noLink == "" {
			noLink = oldname // the first writer to try a link is the one refused it
		}
		refused := noLink == oldname
		mu.Unlock()
		if refused {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errors.New("operation not supported")}
		}
		err := orig(oldname, newname)
		if err == nil {
			linkedOnce.Do(func() { close(linked) })
		}
		return err
	}
	var arrived sync.WaitGroup
	arrived.Add(2)
	escrowBeforePublish = func() {
		arrived.Done()
		arrived.Wait()
	}
	// The renaming writer waits here for the linking writer to publish — which it can
	// only do by getting past the lock — and goes on after a bound when it cannot.
	escrowBeforeRename = func() {
		select {
		case <-linked:
		case <-time.After(2 * time.Second):
		}
	}
	t.Cleanup(func() { linkFile, escrowBeforePublish, escrowBeforeRename = orig, nil, nil })

	keys := []string{testRootKey, base64.StdEncoding.EncodeToString([]byte("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!"))}
	errs := make([]error, len(keys))
	var done sync.WaitGroup
	for i, k := range keys {
		done.Add(1)
		go func() {
			defer done.Done()
			errs[i] = WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, k, "prod", time.Now().UTC())
		}()
	}
	done.Wait()

	winner := -1
	for i, err := range errs {
		if err == nil {
			if winner >= 0 {
				t.Fatal("both writers reported success: one replaced the other's escrow artifact")
			}
			winner = i
		}
	}
	if winner < 0 {
		t.Fatalf("neither writer published: %v", errs)
	}
	if lost := errs[1-winner]; !strings.Contains(lost.Error(), "will not overwrite") {
		t.Errorf("the losing writer's error is not the refusal a retry gets:\n%v", lost)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	art, err := escrow.Decode(raw)
	if err != nil {
		t.Fatalf("the published artifact does not parse: %v", err)
	}
	key, err := escrow.Open(art, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.StdEncoding.EncodeToString(key); got != keys[winner] {
		t.Errorf("the artifact holds the losing writer's key")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("the directory holds %v, want the artifact alone", names)
	}
}

func TestWriteEscrowCreatesTheDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deep", "nested", "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatalf("WriteEscrow: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// The plan
// ---------------------------------------------------------------------------

func TestNoEscrowPlanWritesNothing(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)

	plan, err := ResolveEscrowPlan("prod", EscrowFlags{NoEscrow: true})
	if err != nil {
		t.Fatalf("--no-escrow was refused: %v", err)
	}
	if plan.Path != "" {
		t.Fatalf("--no-escrow still resolved a path: %q", plan.Path)
	}
}

// The zero EscrowPlan must be inert THROUGH THE PIPELINE. State is constructed in a
// dozen tests with no opinion about escrow, and a zero value that meant "write one"
// would send every one of them at an empty path.
//
// Asserted by running the step, not by reading the struct back: the first version of
// this test was `var plan EscrowPlan; if plan.Path != ""`, which restates Go's zero
// value for a string and cannot fail under any mutation of this package.
func TestZeroPlanWritesNothingThroughTheStep(t *testing.T) {
	home := fakeHome(t)
	st := &State{Instance: "prod", BuildImages: true, DryRun: true, Values: map[string]string{}}

	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}
	if st.Values["secretsRootKey"] == "" {
		t.Fatal("no root key was established at all")
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a zero escrow plan wrote %d entries into the home directory", len(entries))
	}
}

func TestPlanResolvesTheDefaultPathAndPassphrase(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	withPrompt(t, "typed", nil)

	plan, err := ResolveEscrowPlan("prod", EscrowFlags{})
	if err != nil {
		t.Fatalf("ResolveEscrowPlan: %v", err)
	}
	want, err := DefaultEscrowPath("prod")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path != want {
		t.Errorf("plan path = %q, want %q", plan.Path, want)
	}
	if plan.Passphrase != "typed" {
		t.Errorf("plan passphrase = %q, want the prompted value", plan.Passphrase)
	}
}

// ResolveEscrowPlan must not touch the filesystem: it runs before the cluster
// exists and may be followed by a validation failure that aborts the whole run.
func TestPlanResolutionWritesNothing(t *testing.T) {
	home := fakeHome(t)
	clearEscrowEnv(t)
	withPrompt(t, "typed", nil)

	if _, err := ResolveEscrowPlan("prod", EscrowFlags{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".devicechain")); !os.IsNotExist(err) {
		t.Fatalf("resolving the plan created state under %s", home)
	}
}

// ---------------------------------------------------------------------------
// Restore — the direction the whole feature exists for
// ---------------------------------------------------------------------------

// Write an artifact, then plan a bootstrap that restores from it, and check the
// key that comes back out is the key that went in. This is the DR path end to end
// through the CLI surface.
func TestRestoreRoundTripsTheKeyThroughThePlan(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)
	path := filepath.Join(t.TempDir(), "prod.escrow")
	passFile := filepath.Join(t.TempDir(), "pass.txt")
	if err := os.WriteFile(passFile, []byte("recovery-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "recovery-pass"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	plan, err := ResolveEscrowPlan("prod", EscrowFlags{RestoreFile: path, PassphraseFile: passFile})
	if err != nil {
		t.Fatalf("restoring: %v", err)
	}
	if plan.RestoredRootKey != testRootKey {
		t.Fatalf("restored key = %q, want the escrowed key", plan.RestoredRootKey)
	}
	if plan.RestoredFrom != path {
		t.Errorf("RestoredFrom = %q, want %q", plan.RestoredFrom, path)
	}
	// A restore writes no new artifact: the one it read IS the second copy, and
	// writing another would demand a passphrase decision in the middle of a
	// recovery.
	if plan.Path != "" {
		t.Errorf("a restore also resolved a write path %q", plan.Path)
	}
}

// The restored key must reach the pipeline instead of a freshly minted one.
// stepRenderConfig is where the two paths meet, and picking the wrong one there
// produces a perfectly healthy cluster that cannot read the restored database.
func TestRenderConfigUsesTheRestoredRootKey(t *testing.T) {
	st := &State{
		Instance: "prod",
		DryRun:   true,
		// BuildImages, only so the step's image-source resolution has something to
		// settle on: an untagged dev build names no published image and the step
		// refuses to go on. Nothing here is about images.
		BuildImages: true,
		Escrow:      EscrowPlan{RestoredRootKey: testRootKey, RestoredFrom: "prod.escrow"},
		Values:      map[string]string{},
	}
	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}
	if got := st.Values["secretsRootKey"]; got != testRootKey {
		t.Fatalf("the instance was configured with %q, not the restored key — a fresh cluster "+
			"built this way cannot decrypt anything restored from backup", got)
	}
}

// A bootstrap carrying a plan must actually write the artifact — and the key in
// the file must be the key the instance was configured with.
//
// The two halves are asserted together on purpose. An escrow that is written but
// holds a different key is indistinguishable from a correct one until a restore,
// which is the same class of silent failure as writing no file at all.
func TestBootstrapWritesTheEscrowArtifact(t *testing.T) {
	// Stub the deployed-instance lookup. Without it this test reaches the REAL
	// one, and then its result depends on the machine: a developer box with a
	// kubeconfig gets a NotFound and passes, while CI has no kubeconfig at all,
	// gets "no configuration has been provided", and fails closed — correctly,
	// since minting on a "cannot tell" is the destructive branch. A test about
	// writing an artifact should not be asking a cluster anything.
	withExistingInstance(t, "", nil)

	path := filepath.Join(t.TempDir(), "prod.escrow")
	st := &State{
		Instance:    "prod",
		BuildImages: true,
		Escrow:      EscrowPlan{Path: path, Passphrase: "bootstrap-pass"},
		Values:      map[string]string{},
	}
	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("bootstrap reported success but wrote no escrow artifact: %v", err)
	}
	art, err := escrow.Decode(raw)
	if err != nil {
		t.Fatalf("decoding the artifact bootstrap wrote: %v", err)
	}
	key, err := escrow.Open(art, "bootstrap-pass")
	if err != nil {
		t.Fatalf("opening the artifact bootstrap wrote: %v", err)
	}
	if got := base64.StdEncoding.EncodeToString(key); got != st.Values["secretsRootKey"] {
		t.Fatal("the escrowed key is not the key the instance was configured with; " +
			"this artifact would open nothing")
	}
}

// The summary line must describe the PLAN, and it must be right in every branch.
//
// This exists because the first version keyed it on a value the write step left
// behind, so a --dry-run — which writes nothing — announced "none (--no-escrow)"
// for a run that had a passphrase, a path, and every intention of escrowing. Unit
// tests were green throughout: they checked the file, and the file was the one
// thing --dry-run legitimately does not produce. The line an operator actually
// reads was the only place the lie appeared, so that is what this reads.
func TestTheSummaryTellsTheTruthAboutTheEscrow(t *testing.T) {
	for _, tc := range []struct {
		name         string
		st           *State
		want, unwant string
	}{
		{
			name:   "a planned escrow names the file",
			st:     &State{Escrow: EscrowPlan{Path: "/keys/prod.escrow"}},
			want:   "/keys/prod.escrow",
			unwant: "--no-escrow",
		},
		{
			name:   "a dry run says it wrote nothing without claiming there is no escrow",
			st:     &State{DryRun: true, Escrow: EscrowPlan{Path: "/keys/prod.escrow"}},
			want:   "dry run",
			unwant: "--no-escrow",
		},
		{
			name:   "a restore points at the artifact it came from",
			st:     &State{Escrow: EscrowPlan{RestoredFrom: "/keys/old.escrow"}},
			want:   "/keys/old.escrow",
			unwant: "--no-escrow",
		},
		{
			name:   "--no-escrow says so, and says what it costs",
			st:     &State{Escrow: EscrowPlan{}},
			want:   "permanently unreadable",
			unwant: "/keys/",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.st.Values = map[string]string{}
			out := captureStdout(t, func() {
				if err := stepReport(t.Context(), tc.st); err != nil {
					t.Fatalf("stepReport: %v", err)
				}
			})
			if !strings.Contains(out, tc.want) {
				t.Errorf("summary does not contain %q:\n%s", tc.want, out)
			}
			if strings.Contains(out, tc.unwant) {
				t.Errorf("summary wrongly contains %q:\n%s", tc.unwant, out)
			}
		})
	}
}

// captureStdout collects what fn prints. The escrow summary is a print, so this is
// the only way to assert what it actually tells the operator.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	// Deferred, not restored inline: fn may call t.Fatalf, which is a runtime.Goexit,
	// and an inline restore is then never reached — leaving os.Stdout pointed at this
	// pipe for the rest of the test binary. One failing assertion would swallow every
	// later test's output and present as a confusing cascade.
	defer func() { os.Stdout = orig }()
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var sb strings.Builder
		io.Copy(&sb, r)
		done <- sb.String()
	}()
	fn()
	w.Close()
	out := <-done
	r.Close()
	return out
}

// Under --dry-run nothing is written. A dry run that produced a real artifact
// would claim an instance's key exists on disk when no instance was ever built.
func TestDryRunWritesNoEscrowArtifact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prod.escrow")
	st := &State{
		Instance:    "prod",
		DryRun:      true,
		BuildImages: true,
		Escrow:      EscrowPlan{Path: path, Passphrase: "pw"},
		Values:      map[string]string{},
	}
	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("--dry-run wrote an escrow artifact at %s", path)
	}
}

// --dry-run must not demand a passphrase, because it writes nothing.
//
// The first version resolved the plan unconditionally, so a script running
// `bootstrap --dry-run` as a validation step hard-failed with "no escrow passphrase
// and no terminal", and an operator at a terminal was prompted — twice, ignoring
// --yes — for the real escrow passphrase by a run that then discarded it. Training
// someone to type that into a no-op is its own harm.
func TestDryRunDoesNotDemandAPassphrase(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t) // fails the test loudly if anything tries to prompt

	plan, err := ResolveEscrowPlan("prod", EscrowFlags{DryRun: true})
	if err != nil {
		t.Fatalf("a dry run demanded an escrow passphrase: %v", err)
	}
	if plan.Path == "" {
		t.Error("a dry run resolved no path, so it cannot report what a real run would write")
	}
	if plan.Passphrase != "" {
		t.Error("a dry run acquired a passphrase it has no use for")
	}
}

// A restore under --dry-run parses the artifact but does not open it — same rule.
func TestDryRunRestoreDoesNotDemandAPassphrase(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)
	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	plan, err := ResolveEscrowPlan("prod", EscrowFlags{RestoreFile: path, DryRun: true})
	if err != nil {
		t.Fatalf("a dry-run restore demanded a passphrase: %v", err)
	}
	if plan.RestoredFrom != path {
		t.Errorf("RestoredFrom = %q, want %q", plan.RestoredFrom, path)
	}
	if plan.RestoredRootKey != "" {
		t.Error("a dry run decrypted the artifact; it should only have parsed it")
	}
}

// A dry run must predict what the real run does. Reporting a clean plan for a
// bootstrap that dies at step 1 is the same class of lie as the summary bug: the
// operator's only preview of the run says it will work when it will not.
func TestDryRunNoticesAnArtifactThatWouldBlockTheRealRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	st := &State{
		Instance:    "prod",
		DryRun:      true,
		BuildImages: true,
		Escrow:      EscrowPlan{Path: path},
		Values:      map[string]string{},
	}

	out := captureStdout(t, func() {
		if err := stepRenderConfig(t.Context(), st); err != nil {
			t.Fatalf("stepRenderConfig: %v", err)
		}
	})
	if !strings.Contains(out, "already exists") {
		t.Fatalf("the dry run predicted a clean bootstrap that would in fact stop at step 1:\n%s", out)
	}
}

// Flag combinations that ask for two different things are refused rather than
// silently resolved.
//
// --dev sets --no-escrow implicitly, and --no-escrow used to discard --escrow-file
// and --escrow-passphrase-file without a word — including a passphrase file that did
// not exist, which was never even opened. That contradicts how every other --dev
// interaction works: the preset refuses a contradictory flag precisely so it cannot
// mask a mistake.
func TestContradictoryEscrowFlagsAreRefused(t *testing.T) {
	for name, f := range map[string]EscrowFlags{
		"--no-escrow with --escrow-file":            {NoEscrow: true, File: "/tmp/x.escrow"},
		"--no-escrow with --escrow-passphrase-file": {NoEscrow: true, PassphraseFile: "/tmp/pass"},
		"--no-escrow with --restore-root-key":       {NoEscrow: true, RestoreFile: "/tmp/x.escrow"},
		"--restore-root-key with --escrow-file":     {RestoreFile: "/tmp/in.escrow", File: "/tmp/out.escrow"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolveEscrowPlan("prod", f); err == nil {
				t.Fatalf("%s was accepted; one of the two flags is being silently discarded", name)
			}
		})
	}
}

// The ordinary path still mints a fresh key, so the restore branch cannot have
// swallowed it.
func TestRenderConfigMintsAKeyWhenNotRestoring(t *testing.T) {
	st := &State{Instance: "prod", DryRun: true, BuildImages: true, Values: map[string]string{}}
	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(st.Values["secretsRootKey"])
	if err != nil {
		t.Fatalf("the minted root key is not base64: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("the minted root key is %d bytes, want 32", len(raw))
	}
}

func TestRestoreWithTheWrongPassphraseFails(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)
	path := filepath.Join(t.TempDir(), "prod.escrow")
	passFile := filepath.Join(t.TempDir(), "pass.txt")
	if err := os.WriteFile(passFile, []byte("wrong\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "right"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	_, err := ResolveEscrowPlan("prod", EscrowFlags{RestoreFile: path, PassphraseFile: passFile})
	if err == nil {
		t.Fatal("a restore with the wrong passphrase produced a plan")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q does not name the artifact it failed on", err)
	}
}

func TestRestoreOfAMissingFileFails(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)

	_, err := ResolveEscrowPlan("prod", EscrowFlags{RestoreFile: filepath.Join(t.TempDir(), "nope.escrow")})
	if err == nil {
		t.Fatal("a restore from a nonexistent artifact produced a plan")
	}
	// The error must be about the FILE. With noTerminal active, "no passphrase and no
	// terminal" would also satisfy a bare err != nil — and would mean the artifact is
	// only read after a passphrase has been demanded, which is the wrong order: a
	// typo'd path should be reported before anyone is asked for a secret.
	if !strings.Contains(err.Error(), "no such file") {
		t.Errorf("error %q is not about the missing artifact; the file is being read after the "+
			"passphrase is demanded rather than before", err)
	}
}

// A relative --escrow-file must be resolved against the working directory, not
// stored as typed. Nothing else in the suite passes a relative path, so the
// filepath.Abs call had no coverage at all.
func TestARelativeEscrowPathIsMadeAbsolute(t *testing.T) {
	fakeHome(t)

	got, err := resolveEscrowPath("prod", filepath.Join("relative", "prod.escrow"))
	if err != nil {
		t.Fatalf("resolveEscrowPath: %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("resolveEscrowPath returned %q, which is still relative; where the artifact lands "+
			"would then depend on the working directory at write time", got)
	}
}

// A symlinked path whose TARGET is inside the instance state directory must be
// refused too. The guard is described as a refusal, and a check that can be stepped
// around with a symlink is advisory.
func TestASymlinkIntoTheStateDirectoryIsAlsoRefused(t *testing.T) {
	fakeHome(t)
	root, err := instanceRoot("prod")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "innocent")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := resolveEscrowPath("prod", filepath.Join(link, "k.escrow")); err == nil {
		t.Fatal("a symlink whose target is the instance state directory was accepted; " +
			"dcctl destroy would delete the artifact anyway")
	}
}

// --restore-root-key and --escrow-file ask for opposite things; honouring one
// silently would leave the operator believing a fresh artifact had been written.
func TestRestoreCombinedWithEscrowFileIsRefused(t *testing.T) {
	fakeHome(t)
	clearEscrowEnv(t)
	noTerminal(t)

	_, err := ResolveEscrowPlan("prod", EscrowFlags{
		RestoreFile: filepath.Join(t.TempDir(), "in.escrow"),
		File:        filepath.Join(t.TempDir(), "out.escrow"),
	})
	if err == nil {
		t.Fatal("--restore-root-key with --escrow-file was accepted")
	}
	// Refused before the file is even read, so the error is about the combination
	// rather than about a missing input file.
	if strings.Contains(err.Error(), "no such file") {
		t.Errorf("the combination was not checked before the read: %v", err)
	}
}

// ---------------------------------------------------------------------------
// A re-run must not rotate the key out from under a live instance
// ---------------------------------------------------------------------------

// withDeployedInstance makes the deployed-instance lookup return a fixed answer.
// A nil cfg means no such instance — the fresh-install branch.
func withDeployedInstance(t *testing.T, cfg *config.InstanceConfiguration, err error) {
	t.Helper()
	orig := lookupDeployedInstance
	t.Cleanup(func() { lookupDeployedInstance = orig })
	lookupDeployedInstance = func(context.Context, string, string) (*config.InstanceConfiguration, error) {
		return cfg, err
	}
	// The OTHER thing stepRenderConfig asks the cluster: what the instance's event
	// store is already archiving under. Stubbed HERE, with this, because it
	// answers the same question ("what is already deployed") and every caller of
	// this helper drives stepRenderConfig.
	//
	// 🔴 Without it these tests reach a real API server. They stayed green on a
	// developer's desk — where a kubeconfig exists and the Clusters do not — and
	// failed in CI, where building the config is the first thing that errors. A test
	// that only passes next to a cluster is testing the cluster.
	// TestDeployedInstanceStubCoversEveryOutsideRead is the standing check that
	// this line is still here.
	withArchiveState(t, clusterArchiveState{}, nil)
	// And the THIRD cluster read: the broker's existing password hashes. Defaults to
	// "none deployed", which is the honest answer for a fake instance that has no
	// broker — and which exercises the fallback, so the tests below assert against a
	// re-run that had to hash for itself unless they say otherwise.
	withDeployedBrokerHashes(t, natsauth.DeployedHashes{})
	// And the broker's callout xkey, asked of a LIVE instance's broker by the same re-run. Defaults
	// to "the broker is not encrypting", the answer for every instance built before the key.
	withDeployedBrokerXKey(t, "")
	// And the FOURTH read, which is a FILE rather than a cluster call and is the more
	// dangerous of the two for exactly that reason.
	//
	// 🔴 EVERY TEST HERE RUNS WITH Instance "prod", so an unstubbed record resolves
	// ~/.devicechain/instances/prod on whoever is running the suite — read AND written. Measured
	// before this line existed: one `go test ./...` created that directory and left a
	// real credential record in it, and a later test in the same run then reported
	// "reused from this machine's bootstrap record". On a machine that has a prod
	// instance, the suite would have overwritten its bridge copy. Defaults to "no
	// record", which is the fresh-install answer.
	withBrokerRecord(t, nil)
	// And the FIFTH: which credentials this instance is already running on. Defaults
	// to a freshly minted set, which is the fresh-install answer — reuse has its own
	// tests, and a test about the root key should not have to say anything about a
	// database password to keep working.
	//
	// 🔴 Unstubbed, this one does not degrade quietly like the others: resolving it
	// BUILDS a kube client, so every test driving stepRenderConfig fails outright
	// where there is no kubeconfig. That is the better failure of the two, but it is
	// still not this suite's business to have a cluster.
	withSettledCredentials(t, nil)
}

// withSettledCredentials stubs the credential decision. A nil set means "mint a
// fresh one", which is what a first bootstrap gets.
func withSettledCredentials(t *testing.T, set *credentialSet) {
	t.Helper()
	orig := settleCredentials
	t.Cleanup(func() { settleCredentials = orig })
	settleCredentials = func(_ context.Context, st *State, _ liveArchiveState) (*credentialSet, error) {
		if set != nil {
			return set, nil
		}
		return mintNewCredentials(st)
	}
}

// withBrokerRecord stubs the local bootstrap record. A nil rec means there is none;
// the write is captured rather than performed, so the suite never touches a real
// instance's directory. The returned pointer sees what a run stored.
func withBrokerRecord(t *testing.T, rec *brokerRecord) *[]brokerRecord {
	t.Helper()
	origRead, origStore := readDeployedBrokerRecord, storeBrokerRecord
	t.Cleanup(func() { readDeployedBrokerRecord, storeBrokerRecord = origRead, origStore })
	stored := &[]brokerRecord{}
	readDeployedBrokerRecord = func(string) *brokerRecord { return rec }
	storeBrokerRecord = func(_ string, r brokerRecord) error {
		*stored = append(*stored, r)
		return nil
	}
	return stored
}

// withDeployedBrokerHashes stubs what the running broker's config already holds.
func withDeployedBrokerHashes(t *testing.T, h natsauth.DeployedHashes) {
	t.Helper()
	orig := lookupDeployedBrokerHashes
	t.Cleanup(func() { lookupDeployedBrokerHashes = orig })
	lookupDeployedBrokerHashes = func(context.Context, string, string, string) natsauth.DeployedHashes {
		return h
	}
}

// withDeployedBrokerXKey stubs the curve key the running broker's config encrypts its callout to.
func withDeployedBrokerXKey(t *testing.T, key string) {
	t.Helper()
	orig := lookupDeployedBrokerXKey
	t.Cleanup(func() { lookupDeployedBrokerXKey = orig })
	lookupDeployedBrokerXKey = func(context.Context, string, string, string) string { return key }
}

// withArchiveState stubs what the instance's event store is currently archiving under.
// The zero state is a cluster where it does not exist — the disaster case, and the
// right default for a test that is not about backups.
func withArchiveState(t *testing.T, live clusterArchiveState, err error) {
	t.Helper()
	orig := readLiveArchiveState
	t.Cleanup(func() { readLiveArchiveState = orig })
	readLiveArchiveState = func(context.Context, string, string) (clusterArchiveState, error) {
		return live, err
	}
}

// deployedWithRootKey is a plausible config for an instance that is already running:
// the given root key, plus REAL broker credentials.
//
// Real ones matter — the reuse path derives the issuer public key from the seed, so
// a placeholder seed would fail the run for a reason that has nothing to do with what
// the caller is testing. Generating them the way bootstrap does keeps that honest.
func deployedWithRootKey(t *testing.T, rootKey string) *config.InstanceConfiguration {
	t.Helper()
	creds, err := existingCredentials()
	if err != nil {
		t.Fatalf("generating credentials for the fake deployed instance: %v", err)
	}
	cfg := &config.InstanceConfiguration{}
	cfg.Infrastructure.Nats.Auth.User = natsauth.ServiceUser
	cfg.Infrastructure.Nats.Auth.Password = creds.ServicePassword
	cfg.Infrastructure.Nats.Auth.CalloutIssuerSeed = creds.IssuerSeed
	cfg.Infrastructure.ServiceAuth.Secret = "deployed-service-auth-secret"
	cfg.Infrastructure.Secrets.RootKey = rootKey
	return cfg
}

// withExistingInstance is the root-key-centric shorthand the escrow tests use: an
// empty key means no instance at all.
func withExistingInstance(t *testing.T, key string, err error) {
	t.Helper()
	if key == "" {
		withDeployedInstance(t, nil, err)
		return
	}
	withDeployedInstance(t, deployedWithRootKey(t, key), err)
}

// THE test for the most destructive bug in this area, and it predates the escrow
// work entirely.
//
// stepRenderConfig minted a fresh root key on every non-restore run, and helmInstall
// UPGRADES an existing release with that value — so re-running `dcctl bootstrap`
// against a live instance rewrote the KEK and made every secret it had stored
// permanently undecryptable. Silently, on a run that reported success, of a pipeline
// that documents itself as idempotent and that the docs tell operators to re-run to
// change the host.
func TestRerunReusesTheDeployedRootKey(t *testing.T) {
	const deployed = "3q2+796tvu/erb7v3q2+796tvu/erb7v3q0="
	withExistingInstance(t, deployed, nil)
	st := &State{Instance: "prod", BuildImages: true, Values: map[string]string{}}

	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}
	if got := st.Values["secretsRootKey"]; got != deployed {
		t.Fatalf("a re-run configured the instance with a NEW root key (%q, want the deployed %q).\n"+
			"helm upgrades the release with this value, so every secret the instance has stored "+
			"would become permanently undecryptable.", got, deployed)
	}
}

// A fresh install still mints, so the reuse branch cannot have swallowed the normal
// path.
func TestAFreshInstallStillMintsAKey(t *testing.T) {
	withExistingInstance(t, "", nil)
	st := &State{Instance: "prod", BuildImages: true, Values: map[string]string{}}

	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("stepRenderConfig: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(st.Values["secretsRootKey"])
	if err != nil || len(raw) != 32 {
		t.Fatalf("no fresh 256-bit key was minted: %q (%v)", st.Values["secretsRootKey"], err)
	}
}

// "I could not tell whether the instance exists" must STOP the run, not mint.
//
// Minting is the destructive branch, so it must never be the fallback for an
// unknown. EnsureCluster has already run by this point, so an unreachable API here
// is an anomaly worth halting for rather than guessing past.
func TestBootstrapStopsWhenItCannotTellIfTheInstanceExists(t *testing.T) {
	withExistingInstance(t, "", fmt.Errorf("connection refused"))
	st := &State{Instance: "prod", BuildImages: true, Values: map[string]string{}}

	err := stepRenderConfig(t.Context(), st)
	if err == nil {
		t.Fatal("bootstrap continued after failing to determine whether the instance already " +
			"exists; if it does, it just had its root key rotated out from under it")
	}
	if st.Values["secretsRootKey"] != "" {
		t.Error("a root key was established despite the lookup failing")
	}
}

// ---------------------------------------------------------------------------
// A RESTORE must not rotate the key out from under a live instance either
// ---------------------------------------------------------------------------

// restoreState builds a State on the recovery path, restoring the given key.
func restoreState(key string) *State {
	return &State{
		Instance:    "prod",
		BuildImages: true,
		Escrow:      EscrowPlan{RestoredRootKey: key, RestoredFrom: "prod.escrow"},
		Values:      map[string]string{},
	}
}

// The re-run guard above was applied to the branch that MINTS and left off the
// branch that RESTORES, which reaches the same helm upgrade with the same
// consequence. Point --restore-root-key at the wrong artifact, or at the right
// artifact under the wrong instance name, and a live instance's KEK is rewritten
// with something else — every secret it holds unreadable, no error, no undo.
func TestARestoreRefusesToOverwriteALiveInstancesDifferentKey(t *testing.T) {
	const deployed = "3q2+796tvu/erb7v3q2+796tvu/erb7v3q0="
	withExistingInstance(t, deployed, nil)
	st := restoreState(testRootKey) // a DIFFERENT key from the one deployed

	err := stepRenderConfig(t.Context(), st)
	if err == nil {
		t.Fatal("a restore overwrote the root key of a live instance running a different one; " +
			"every secret that instance had stored is now permanently unreadable")
	}
	// The operator has to be able to tell this from an ordinary failure, because the
	// recovery action is specific: destroy first, or recover under another name.
	for _, want := range []string{"DIFFERENT", "dcctl destroy", "prod.escrow"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q, so it does not tell the operator what to do:\n%v", want, err)
		}
	}
	if st.Values["secretsRootKey"] != "" {
		t.Error("a root key was established despite the refusal")
	}
}

// Re-running a restore is as ordinary as re-running a bootstrap, so an artifact
// carrying the key the instance is ALREADY running must not be refused. Without
// this the guard would be indistinguishable from "restores are not idempotent".
func TestARestoreOfTheKeyAlreadyDeployedIsAllowed(t *testing.T) {
	withExistingInstance(t, testRootKey, nil)
	st := restoreState(testRootKey)

	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("re-running a restore against the instance it already recovered was refused: %v", err)
	}
	if got := st.Values["secretsRootKey"]; got != testRootKey {
		t.Fatalf("the instance was configured with %q, not the restored key", got)
	}
}

// The ordinary recovery — a cluster where the instance does not exist yet — must
// still work, or the guard has broken the only path it was meant to protect.
func TestARestoreIntoAFreshClusterIsUnaffected(t *testing.T) {
	withExistingInstance(t, "", nil)
	st := restoreState(testRootKey)

	if err := stepRenderConfig(t.Context(), st); err != nil {
		t.Fatalf("restoring into a cluster with no such instance was refused: %v", err)
	}
	if got := st.Values["secretsRootKey"]; got != testRootKey {
		t.Fatalf("the instance was configured with %q, not the restored key", got)
	}
}

// "Could not tell" must stop a restore for the same reason it stops a re-run:
// overwriting on an unknown is the branch with no way back.
func TestARestoreStopsWhenItCannotTellIfTheInstanceExists(t *testing.T) {
	withExistingInstance(t, "", fmt.Errorf("connection refused"))
	st := restoreState(testRootKey)

	if err := stepRenderConfig(t.Context(), st); err == nil {
		t.Fatal("a restore continued after failing to determine whether the instance already exists")
	}
	if st.Values["secretsRootKey"] != "" {
		t.Error("a root key was established despite the lookup failing")
	}
}

// The same rule at the source: only a genuine NotFound may be read as "no instance".
func TestDeployedInstanceConfigFailsClosedWhenItCannotTell(t *testing.T) {
	// A kubeconfig that names a server nothing is listening on: reachable config,
	// unreachable API — which is exactly the "cannot tell" case, as distinct from a
	// NotFound.
	dir := t.TempDir()
	kubeconfig := filepath.Join(dir, "config")
	const cfg = `apiVersion: v1
kind: Config
clusters:
- name: dead
  cluster:
    server: https://127.0.0.1:1
contexts:
- name: dead
  context: {cluster: dead, user: dead}
current-context: dead
users:
- name: dead
  user: {token: x}
`
	if err := os.WriteFile(kubeconfig, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)

	// Bounded, because client-go's default retry/backoff against an unreachable
	// endpoint takes tens of seconds and this test only needs the first refusal.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	got, err := DeployedInstanceConfig(ctx, "dead", "prod")
	if err == nil {
		t.Fatal("an unreachable API was reported as 'no such instance', which is the branch that " +
			"mints fresh credentials over a live instance's")
	}
	if got != nil {
		t.Errorf("a configuration was returned alongside the error: %+v", got)
	}
}

// ReconcileEscrow is what a re-run does instead of refusing. Each branch tells the
// operator something different, and one of them is a refusal.
func TestReconcileEscrowOnARerun(t *testing.T) {
	t.Parallel()
	t.Run("an artifact holding the running key is verified, not rewritten", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "prod.escrow")
		plan := EscrowPlan{Path: path, Passphrase: "pw"}
		if err := WriteEscrow(plan, testRootKey, "prod", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		outcome, err := ReconcileEscrow(plan, testRootKey, "prod", time.Now().UTC())
		if err != nil {
			t.Fatalf("a re-run over a correct escrow failed: %v", err)
		}
		if outcome != "verified" {
			t.Errorf("outcome = %q, want verified", outcome)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Error("the artifact was rewritten; a re-run must leave a correct escrow alone")
		}
	})

	t.Run("an orphaned artifact is refused, not silently left in place", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "prod.escrow")
		plan := EscrowPlan{Path: path, Passphrase: "pw"}
		// Escrowed for one key; the instance is now running a different one.
		if err := WriteEscrow(plan, testRootKey, "prod", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		other := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))

		_, err := ReconcileEscrow(plan, other, "prod", time.Now().UTC())
		if err == nil {
			t.Fatal("a re-run accepted an escrow artifact that does not hold the instance's key; " +
				"the operator would keep a file they believe is their recovery path and is not")
		}
		if !strings.Contains(err.Error(), "orphan") {
			t.Errorf("error %q does not say the artifact is orphaned", err)
		}
	})

	t.Run("a missing artifact is written, so an instance can gain an escrow later", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "prod.escrow")
		plan := EscrowPlan{Path: path, Passphrase: "pw"}

		outcome, err := ReconcileEscrow(plan, testRootKey, "prod", time.Now().UTC())
		if err != nil {
			t.Fatalf("ReconcileEscrow: %v", err)
		}
		if outcome != "written" {
			t.Errorf("outcome = %q, want written", outcome)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("no artifact was written: %v", err)
		}
	})
}

// WriteEscrow must leave nothing behind that blocks its own retry.
//
// A partial write used to leave a zero-length stub at the destination, and the
// overwrite guard then refused every subsequent attempt while calling the stub "the
// only copy of ITS root key" — a message that was false, about a file dcctl's own
// reader could not parse. A single full disk bricked that instance name permanently.
func TestAPartialArtifactDoesNotBlockItsOwnReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prod.escrow")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
	if err == nil {
		// Overwriting the stub would also end the trap, but only if what replaced it is a real
		// artifact. This branch used to SKIP, so a change that started accepting stubs would have
		// turned this test into a skip instead of checking the file it wrote.
		if verr := verifyWrittenArtifact(path, "pw", testRootKey); verr != nil {
			t.Fatalf("the stub was replaced by something that does not open with its passphrase: %v", verr)
		}
		return
	}
	// It refuses today: it must describe what is actually there, and tell the operator how
	// to get out of it.
	if strings.Contains(err.Error(), "only copy") {
		t.Errorf("the refusal calls an unreadable stub the only copy of a root key:\n%v", err)
	}
	if !strings.Contains(err.Error(), "Move it aside") {
		t.Errorf("the refusal names no way forward:\n%v", err)
	}
}

// A successful write leaves the artifact and nothing else.
func TestAWrittenArtifactLeavesNoTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatalf("WriteEscrow: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a temporary file survived the write: %s", e.Name())
		}
	}
}

// An artifact that does not open must never be published, and bootstrap must not
// continue past it.
//
// The condition is unreachable by ordinary means — the artifact is encoded and
// immediately re-read by the same code — which is exactly why the check is here and
// why the test needs a seam to reach it. It guards against a defect in the FORMAT,
// and the format has had precisely that defect: a header whose bytes did not survive
// the round trip produced a file that verified in memory and opened from disk never.
//
// (Found by mutation: the first version of this test passed with the whole
// verification deleted, because it only ever exercised artifacts that were fine.)
func TestAnArtifactThatDoesNotOpenIsNeverPublished(t *testing.T) {
	orig := encodeArtifact
	t.Cleanup(func() { encodeArtifact = orig })
	encodeArtifact = func(a *escrow.Artifact) ([]byte, error) {
		raw, err := a.Encode()
		if err != nil {
			return nil, err
		}
		// Corrupt the sealed body while leaving a perfectly well-formed file: this is
		// what a format-level round-trip defect looks like from here.
		return bytes.Replace(raw, []byte("eyJoZHIi"), []byte("eyJoZHJk"), 1), nil
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "prod.escrow")
	err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
	if err == nil {
		t.Fatal("WriteEscrow accepted an artifact that cannot be opened; bootstrap would go on to " +
			"build an instance whose only escrow opens nothing")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("the unopenable artifact was published to %s anyway; the overwrite guard would then "+
			"refuse every retry", path)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("the failed write left a temporary file behind: %s", e.Name())
		}
	}
}

// ---------------------------------------------------------------------------
// destroy must not eat the artifact
// ---------------------------------------------------------------------------

func TestDestroyRemovesStateButSparesEscrowArtifacts(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel string) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tfstate := mustWrite("tofu/terraform.tfstate")
	mustWrite("tofu/modules/main.tf")
	topLevel := mustWrite("rootkey" + EscrowFileExt)
	nested := mustWrite("keys/deep/prod" + EscrowFileExt)

	kept, err := removeStatePreservingEscrow(dir)
	if err != nil {
		t.Fatalf("removeStatePreservingEscrow: %v", err)
	}

	for _, p := range []string{topLevel, nested} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("escrow artifact %s was deleted with the state: %v", p, err)
		}
		if !containsPath(kept, p) {
			t.Errorf("%s survived but was not reported, so nothing tells the operator it is there", p)
		}
	}
	if _, err := os.Stat(tfstate); !os.IsNotExist(err) {
		t.Errorf("ordinary state %s survived: %v", tfstate, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tofu")); !os.IsNotExist(err) {
		t.Error("a subdirectory holding no escrow artifact was left behind")
	}
}

// With nothing to spare, the directory goes entirely — the escrow rule must not
// turn every teardown into a half-teardown that leaves empty directories behind.
func TestDestroyRemovesEverythingWhenThereIsNoEscrow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "prod")
	if err := os.MkdirAll(filepath.Join(dir, "tofu"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tofu", "terraform.tfstate"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	kept, err := removeStatePreservingEscrow(dir)
	if err != nil {
		t.Fatalf("removeStatePreservingEscrow: %v", err)
	}
	if len(kept) != 0 {
		t.Fatalf("kept %v, want nothing", kept)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("%s survived a teardown with no escrow artifact in it", dir)
	}
}

// The spare rule matches the spellings an operator actually produces, not just the
// exact suffix dcctl writes.
//
// A directory called `backups.escrow` used to be descended into and emptied, because
// the switch asked "is it a directory?" before "is it escrow material?". And the
// realistic hand-made names — an encrypted copy, a dated backup, a plainly-named
// key file — were all deleted, while the function's own doc claimed to exist for
// exactly those.
func TestDestroySparesEscrowMaterialWhateverItIsCalled(t *testing.T) {
	dir := t.TempDir()
	mk := func(rel string, isDir bool) string {
		p := filepath.Join(dir, rel)
		if isDir {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(p, "inner.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(p, "inner.txt")
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	survive := []string{
		mk("backups.escrow", true),           // a DIRECTORY of escrow material
		mk("prod-rootkey.escrow.gpg", false), // encrypted copy
		mk("prod.escrow.bak", false),         // dated backup
		mk("rootkey.txt", false),             // plainly named
		mk("ROOT-KEY-COPY", false),           // shouted
	}
	doomed := mk("tofu/terraform.tfstate", false)

	kept, err := removeStatePreservingEscrow(dir)
	if err != nil {
		t.Fatalf("removeStatePreservingEscrow: %v", err)
	}
	for _, p := range survive {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was deleted: %v", p, err)
		}
	}
	if _, err := os.Stat(doomed); !os.IsNotExist(err) {
		t.Errorf("ordinary state survived: %v", err)
	}
	if len(kept) == 0 {
		t.Error("nothing was reported as kept, so the operator is told none of this survived")
	}
}

// A failure part-way through must still name what it spared. A half-removed tree is
// exactly when an operator needs to know what is left in it, and reporting only on
// the success path meant the failure case said nothing at all.
func TestDestroyReportsWhatItSparedEvenWhenItFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: an unreadable directory cannot be simulated")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prod-rootkey"+EscrowFileExt), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "zz-locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	kept, err := removeStatePreservingEscrow(dir)
	if err == nil {
		t.Skip("the walk succeeded despite the unreadable directory; nothing to assert")
	}
	if len(kept) == 0 {
		t.Fatal("the walk failed and reported nothing spared, so the surviving escrow artifact " +
			"is invisible to the operator staring at a half-destroyed instance")
	}
}

func TestDestroyOnAMissingStateDirectoryIsNotAnError(t *testing.T) {
	kept, err := removeStatePreservingEscrow(filepath.Join(t.TempDir(), "never-existed"))
	if err != nil {
		t.Fatalf("removeStatePreservingEscrow on a missing directory: %v", err)
	}
	if len(kept) != 0 {
		t.Fatalf("kept %v from a directory that does not exist", kept)
	}
}

// 🔴 THIS TEST HAS NOW HELD THREE POSITIONS, AND THE THIRD IS THE ONLY STRUCTURAL ONE.
// It first asserted an instance named "escrow" was TOLERATED — its escrow could not use
// the default path, but the name was allowed. It then asserted the name was REFUSED,
// because ~/.devicechain/escrow was the shared escrow directory AND that instance's state
// root: the same path, and they could not both be it.
//
// Instances now live under ~/.devicechain/instances/, so the two are
// ~/.devicechain/instances/escrow and ~/.devicechain/escrow — different paths, and the
// collision the refusal existed for cannot occur. The refusal is therefore gone, not
// softened: a guard kept after its reason has been removed teaches the next reader that
// the reason still applies.
//
// What survives unchanged is the half that was never about the name at all —
// removeStatePreservingEscrow's care for artifacts belonging to OTHER instances, which is
// reachable however the instance is called.
func TestAnInstanceNamedEscrowIsNoLongerACollision(t *testing.T) {
	home := fakeHome(t)

	if err := ValidateInstanceName("escrow"); err != nil {
		t.Errorf("an instance named \"escrow\" was refused, but nesting removed the collision: %v", err)
	}
	if err := WriteInstanceRecord(InstanceRecord{Instance: "escrow", Provider: "local"}); err != nil {
		t.Errorf("a record could not be written for an instance named \"escrow\": %v", err)
	}
	// Where it actually landed is the assertion that matters. Spelled out rather than
	// composed from the helpers, so it still fails if the layout moves under it.
	rec := filepath.Join(home, ".devicechain", "instances", "escrow", instanceRecordFile)
	if _, err := os.Stat(rec); err != nil {
		t.Errorf("the record is not at %s: %v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".devicechain", "escrow", instanceRecordFile)); err == nil {
		t.Error("the record landed among the escrow artifacts, where destroy spares everything")
	}
	// The default escrow path is no longer inside that instance's state directory, so
	// the containment check has nothing to object to.
	if _, err := resolveEscrowPath("escrow", ""); err != nil {
		t.Errorf("the default escrow path for an instance named \"escrow\" was refused: %v", err)
	}
	// instanceRoot must stay lenient: its callers read an error from it as "no home
	// directory", and resolveEscrowPath returns the path as ACCEPTABLE on one — so
	// validating in there silently disarms the containment check.
	if _, err := instanceRoot("escrow"); err != nil {
		t.Errorf("instanceRoot must not validate; resolveEscrowPath depends on it not doing so: %v", err)
	}

	// Names that are merely awkward must still be allowed, and the plainly broken ones
	// still refused — a validator that accepted everything would "pass" every check
	// above for the wrong reason.
	for _, ok := range []string{"devicechain", "harig", "dc-prod-2", "a1", "escrow", "sims", "instances"} {
		if err := ValidateInstanceName(ok); err != nil {
			t.Errorf("ValidateInstanceName(%q) refused a legitimate name: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "../etc", "a b",
		// Not DNS-1123 labels: the name is also a namespace, a login and a database.
		"dc-prod.2", "a_b", "Acme", "-a", "a-",
		// Names PostgreSQL already owns.
		"postgres", "template1", "public"} {
		if err := ValidateInstanceName(bad); err == nil {
			t.Errorf("ValidateInstanceName(%q) was accepted", bad)
		}
	}

	// The surviving half: another instance's artifact in the SHARED escrow directory,
	// which a teardown walking that directory would otherwise remove wholesale.
	shared, err := dcdir.Sibling(dcdir.Escrow)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(shared, "prod-rootkey"+EscrowFileExt)
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := removeStatePreservingEscrow(shared); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a teardown deleted another instance's escrow artifact: %v", err)
	}
}

func containsPath(list []string, want string) bool {
	for _, p := range list {
		if p == want {
			return true
		}
	}
	return false
}
