// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	cred "github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"golang.org/x/term"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ProviderEnrollment needs no database credentials, escrow or operator Secrets.
type ProviderEnrollment struct {
	Context, Namespace, Plan, Subject, BuiltinCA string
	TemporaryFile, SeedFile, RecoveryFile        string
}

const checkEnrollment = "Keep your authenticator. Try signing in with the new password and a fresh code when login is available. Ask the operator to compare provider resolve with the pre-enrollment incarnation and arrange provider recover if needed."

var (
	errEnrollConnection  = errors.New("cannot verify private enrollment connection or response. Check the cluster, identity pod, issuer name and CA")
	errEnrollRefused     = errors.New("enrollment refused. Check the supplied details. The temporary password may be expired or used, enrollment may already be complete, or the code may be wrong or expired. Check the authenticator clock. The service can also refuse while it has a fault, and its log then names the cause. " + checkEnrollment)
	errEnrollUnknown     = errors.New("confirmation outcome unknown. Do not retry blindly. If it succeeded, the recovery codes are lost and only provider recover issues new ones. " + checkEnrollment)
	errEnrollInterrupted = errors.New("enrollment interrupted before confirmation. Restart with fresh output paths and replace any pending authenticator")
	errEnrollFiles       = errors.New("use an owned private temporary file and new private output files without links (0600). Windows requires terminal mode")
)

// Run validates the public plan and cluster before collecting any credentials.
func (o ProviderEnrollment) Run(ctx context.Context) (err error) {
	defer func() {
		if recover() != nil {
			err = errEnrollUnknown
		}
	}()
	p, err := (ProviderOptions{Operation: "plan", Context: o.Context, Namespace: o.Namespace, Plan: o.Plan}).load()
	if err != nil {
		return errTarget
	}
	if subject, err := emailaddr.Canonical(o.Subject); err != nil || subject != o.Subject {
		return errors.New("provide the exact canonical email with --subject")
	}
	issuer, _ := url.Parse(p.Issuer)
	pem, err := os.ReadFile(o.BuiltinCA)
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(pem) {
		return errors.New("provide the customer's issuer CA bundle with --builtin-ca")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return errors.New("enrollment requires interactive terminal input and stderr")
	}
	port, stop, err := o.forward(ctx, p.ClusterUID)
	if err != nil {
		return errEnrollConnection
	}
	defer stop()
	debug.SetTraceback("none")
	if !protectEnrollment() {
		return errors.New("cannot protect enrollment against crash dumps")
	}
	stdin := int(os.Stdin.Fd())
	echo, err := term.GetState(stdin)
	if err != nil {
		return errors.New("cannot read the terminal's settings")
	}
	ui := enrollmentUI{
		terminal: os.Stderr,
		read:     func() ([]byte, error) { return term.ReadPassword(stdin) },
		restore:  func() { _ = term.Restore(stdin, echo) },
	}
	return o.enroll(ctx, newEnrollmentClient(issuer, roots, port), ui)
}

// client-go creates its own clients for discovery and SPDY. Block redirects
// at the transport so neither client can reattach credentials to a new hop.
type enrollmentKubeTransport struct{ http.RoundTripper }

func (t enrollmentKubeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, errEnrollConnection
	}
	return resp, err
}

func (o ProviderEnrollment) forward(ctx context.Context, uid string) (int, func(), error) {
	cfg, err := RestConfig(o.Context)
	if err != nil || cfg.Insecure {
		return 0, nil, errEnrollConnection
	}
	server, err := url.Parse(cfg.Host)
	if err != nil || server.Scheme != "https" || server.Host == "" {
		return 0, nil, errEnrollConnection
	}
	cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { return enrollmentKubeTransport{rt} })
	k, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return 0, nil, errEnrollConnection
	}
	cluster, err := k.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil || string(cluster.UID) != uid {
		return 0, nil, errEnrollConnection
	}
	pods, err := k.CoreV1().Pods(o.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=devicechain-fleet-identity"})
	if err == nil {
		for i := range pods.Items {
			pod := &pods.Items[i]
			if observeFencePod(pod, providerdb.Area, "", providerdb.Area).runningReady() {
				return forwardPortCtx(ctx, cfg, o.Namespace, pod.Name, 9443)
			}
		}
	}
	return 0, nil, errEnrollConnection
}

type enrollmentClient struct {
	http *http.Client
	url  string
}

func newEnrollmentClient(issuer *url.URL, roots *x509.CertPool, port int) enrollmentClient {
	// Preserve the real origin for Host and TLS. Only TCP sees loopback.
	local := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: issuer.Hostname(), MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", local)
		},
		DisableCompression: true,
		DisableKeepAlives:  true,
	}
	return enrollmentClient{&http.Client{
		Transport:     tr,
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, "https://" + issuer.Host + "/provider/enroll"}
}

// The transport can finish sending asynchronously even after Do returns.
// Clear the JSON only when it releases the body.
type enrollmentBody struct {
	mu  sync.Mutex
	raw []byte
}

func (b *enrollmentBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.raw) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.raw)
	clear(b.raw[:n])
	b.raw = b.raw[n:]
	return n, nil
}

func (b *enrollmentBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.raw)
	b.raw = nil
	return nil
}

func (c enrollmentClient) post(ctx context.Context, email string, temporary, password, code []byte) ([]byte, error) {
	failed := errEnrollConnection
	if password != nil {
		failed = errEnrollUnknown
	}
	raw, err := json.Marshal(struct {
		Email, Temporary string
		Password         string `json:",omitempty"`
		Code             string `json:",omitempty"`
	}{email, string(temporary), string(password), string(code)})
	if err != nil {
		return nil, failed
	}
	body := &enrollmentBody{raw: raw}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, body)
	if err != nil {
		body.Close()
		return nil, failed
	}
	req.ContentLength = int64(len(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, failed
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return nil, errEnrollRefused
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		return nil, failed
	}
	var reply struct {
		Seed     string
		Recovery []string
	}
	buf := make([]byte, 4097)
	defer clear(buf)
	n, err := io.ReadFull(resp.Body, buf)
	if err != io.ErrUnexpectedEOF || !json.Valid(buf[:n]) {
		return nil, failed
	}
	dec := json.NewDecoder(bytes.NewReader(buf[:n]))
	dec.DisallowUnknownFields()
	if dec.Decode(&reply) != nil {
		return nil, failed
	}
	// Only the expected, printable material may reach a terminal or file.
	if password == nil {
		seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(reply.Seed)
		defer clear(seed)
		if err != nil || len(seed) != cred.TOTPSeedBytes || cred.EncodeTOTPSeed(seed) != reply.Seed || reply.Recovery != nil {
			return nil, failed
		}
		return append([]byte(reply.Seed), '\n'), nil
	}
	if reply.Seed != "" || len(reply.Recovery) != identity.MfaRecoveryCodeCount {
		return nil, failed
	}
	out := make([]byte, 0, 20*len(reply.Recovery))
	for _, v := range reply.Recovery {
		normalized, ok := cred.NormalizeRecoveryCode(v)
		if !ok || v != normalized[:4]+"-"+normalized[4:8]+"-"+normalized[8:12]+"-"+normalized[12:] {
			clear(out)
			return nil, failed
		}
		out = append(append(out, v...), '\n')
	}
	return out, nil
}

type enrollmentUI struct {
	terminal io.Writer
	read     func() ([]byte, error)
	restore  func()
}

func (ui enrollmentUI) prompt(ctx context.Context, label string) ([]byte, error) {
	if _, err := fmt.Fprint(ui.terminal, label+" (hidden): "); err != nil || ctx.Err() != nil {
		return nil, errEnrollInterrupted
	}
	v, err := ui.hidden(ctx)
	fmt.Fprintln(ui.terminal)
	if err != nil || ctx.Err() != nil || !utf8.Valid(v) {
		clear(v)
		return nil, errEnrollInterrupted
	}
	return v, nil
}

// hidden ends on an interrupt. The read itself only ends at Enter, and the second
// interrupt of someone who sees no effect would kill dcctl with the echo still off.
func (ui enrollmentUI) hidden(ctx context.Context) ([]byte, error) {
	type answer struct {
		value []byte
		err   error
	}
	answers := make(chan answer)
	go func() {
		v, err := ui.read()
		select {
		case answers <- answer{v, err}:
		case <-ctx.Done():
			clear(v)
		}
	}()
	select {
	case a := <-answers:
		return a.value, a.err
	case <-ctx.Done():
		if ui.restore != nil {
			ui.restore()
		}
		return nil, errEnrollInterrupted
	}
}

func (ui enrollmentUI) deliver(file *os.File, label string, value []byte) bool {
	defer clear(value)
	if file != nil {
		if !privateEnrollmentFile(file) {
			return false
		}
		_, err := file.Write(value)
		return err == nil && file.Sync() == nil && privateEnrollmentFile(file)
	}
	if _, err := fmt.Fprintln(ui.terminal, label); err != nil {
		return false
	}
	n, err := ui.terminal.Write(value)
	return err == nil && n == len(value)
}

func (o ProviderEnrollment) enroll(ctx context.Context, client enrollmentClient, ui enrollmentUI) error {
	temporary, err := o.temporary(ctx, ui)
	defer clear(temporary)
	if err != nil {
		return err
	}
	if len(temporary) < 24 || len(temporary) > 72 || !utf8.Valid(temporary) {
		return errors.New("the temporary password must be 24–72 UTF-8 bytes")
	}
	// Reserve both destinations before replacing a pending seed or consuming
	// the temporary password. Never reopen by name or fall back to printing.
	var seedFile, recoveryFile *os.File
	if o.SeedFile != "" {
		seedFile = openEnrollmentFile(o.SeedFile, true)
		if seedFile == nil {
			return errEnrollFiles
		}
		defer seedFile.Close()
	}
	if o.RecoveryFile != "" {
		recoveryFile = openEnrollmentFile(o.RecoveryFile, true)
		if recoveryFile == nil {
			return errEnrollFiles
		}
		defer recoveryFile.Close()
	}
	seed, err := client.post(ctx, o.Subject, temporary, nil, nil)
	if err != nil {
		return err
	}
	if !ui.deliver(seedFile, "TOTP key (shown once)", seed) {
		return errEnrollInterrupted
	}
	fmt.Fprintln(ui.terminal, "Save the key in your authenticator (SHA1, 6 digits, 30 seconds). Finish within 10 minutes.")
	password, err := ui.prompt(ctx, "New password")
	defer clear(password)
	if err != nil {
		return err
	}
	if len(password) < 12 || len(password) > 72 || bytes.Equal(password, temporary) {
		return errors.New("restart with a different new password of 12–72 UTF-8 bytes")
	}
	repeated, err := ui.prompt(ctx, "Repeat new password")
	match := bytes.Equal(password, repeated)
	clear(repeated)
	if err != nil {
		return errEnrollInterrupted
	}
	if !match {
		return errors.New("new passwords do not match. Restart with fresh output paths")
	}
	code, err := ui.prompt(ctx, "Current six-digit code")
	defer clear(code)
	if err != nil {
		return errEnrollInterrupted
	}
	if !cred.IsTOTPCodeShape(string(code)) {
		return errors.New("enter exactly six digits. Restart with fresh output paths")
	}
	if recoveryFile != nil && !privateEnrollmentFile(recoveryFile) {
		return errEnrollFiles
	}
	codes, err := client.post(ctx, o.Subject, temporary, password, code)
	if err != nil {
		return err
	}
	if !ui.deliver(recoveryFile, "Recovery codes (shown once, save privately)", codes) {
		return errors.New("enrollment completed but recovery codes could not be saved. Keep the authenticator and contact the operator for recovery")
	}
	fmt.Fprintln(ui.terminal, "Enrollment complete. Secure the recovery codes and remove the temporary password from custody.")
	return nil
}

func (o ProviderEnrollment) temporary(ctx context.Context, ui enrollmentUI) ([]byte, error) {
	if o.TemporaryFile == "" {
		return ui.prompt(ctx, "Temporary password")
	}
	f := openEnrollmentFile(o.TemporaryFile, false)
	if f == nil {
		return nil, errEnrollFiles
	}
	defer f.Close()
	buf := make([]byte, 75)
	n, err := io.ReadFull(f, buf)
	if err != io.ErrUnexpectedEOF || !privateEnrollmentFile(f) {
		clear(buf)
		return nil, errEnrollFiles
	}
	return bytes.TrimSuffix(bytes.TrimSuffix(buf[:n], []byte("\n")), []byte("\r")), nil
}
