// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command dc-mqtt5-frontend is the undeployed MQTT 5 Preview listener. It authenticates
// CONNECT through device-management's sealed authorization door, applies the signed grant,
// and forwards QoS 0 uplinks and live downlinks through its dedicated APP login.
//
// It holds its own APP login, its curve seed for the sealed authorization door, and the TLS key
// of its device listener. QoS 1 uses a second login in the Preview account. The process mounts
// no instance document, opens no database and mints no service token.
//
// Configuration is the environment, read once at start, and an invalid or missing value stops
// the process:
//
//	DC_INSTANCE_ID                   the instance (required)
//	DC_NATS_URL                      the broker (default nats://dc-nats:4222)
//	DC_NATS_CA_FILE                  PEM CA for TLS to the broker (unset: plaintext)
//	DC_NATS_USER, DC_NATS_PASSWORD   the listener's own broker login (required)
//	DC_MQTT5_XKEY_SEED               the listener's curve seed (required)
//	DC_MQTT5_RESPONDER_XKEY_PUBLIC   the callout responder's curve public key (required)
//	DC_MQTT5_ISSUER_PUBLIC           the callout issuer account public key (required)
//	DC_MQTT5_PREVIEW_GENERATION      QoS 1 opt-in, with the Preview listener password
//	DC_MQTT5_LISTENER_PASSWORD       password in the Preview account, with the generation
//	DC_MQTT5_TLS_CERT_FILE, DC_MQTT5_TLS_KEY_FILE
//	                                 the device listener's TLS key pair; both or neither
//	DC_MQTT5_LISTEN                  device listener address (loopback port 8884 with TLS, 1884 without)
//	DC_MQTT5_OPS_LISTEN              /healthz, /readyz, /metrics (default 127.0.0.1:8083)
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func main() {
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnixMs
	if err := run(context.Background(), os.Getenv); err != nil {
		log.Error().Err(err).Msg("MQTT 5 Preview listener stopped.")
		os.Exit(1)
	}
}

// settings is the validated environment.
type settings struct {
	instance, natsURL, natsCAFile, natsUser, natsPassword string
	xkeySeed, responderPublic, issuerPublic               string
	certFile, keyFile, listen, opsListen                  string
	rawUplinks                                            bool
	generation, previewPassword                           string
}

func readSettings(getenv func(string) string) (settings, error) {
	s := settings{
		instance:        getenv("DC_INSTANCE_ID"),
		natsURL:         getenv("DC_NATS_URL"),
		natsCAFile:      getenv("DC_NATS_CA_FILE"),
		natsUser:        getenv("DC_NATS_USER"),
		natsPassword:    getenv("DC_NATS_PASSWORD"),
		xkeySeed:        getenv("DC_MQTT5_XKEY_SEED"),
		responderPublic: getenv("DC_MQTT5_RESPONDER_XKEY_PUBLIC"),
		issuerPublic:    getenv("DC_MQTT5_ISSUER_PUBLIC"),
		certFile:        getenv("DC_MQTT5_TLS_CERT_FILE"),
		keyFile:         getenv("DC_MQTT5_TLS_KEY_FILE"),
		listen:          getenv("DC_MQTT5_LISTEN"),
		opsListen:       getenv("DC_MQTT5_OPS_LISTEN"),
		generation:      getenv("DC_MQTT5_PREVIEW_GENERATION"),
		previewPassword: getenv("DC_MQTT5_LISTENER_PASSWORD"),
	}
	if s.natsURL == "" {
		s.natsURL = "nats://dc-nats:4222"
	}
	if s.opsListen == "" {
		s.opsListen = "127.0.0.1:8083"
	}
	if s.listen == "" {
		s.listen = "127.0.0.1:1884"
		if s.certFile != "" {
			s.listen = "127.0.0.1:8884"
		}
	}
	var errs []error
	if s.instance == "" {
		errs = append(errs, errors.New("DC_INSTANCE_ID is required"))
	}
	if s.natsUser != natsauth.MQTT5FrontendUser || s.natsPassword == "" {
		errs = append(errs, errors.New("DC_NATS_USER and DC_NATS_PASSWORD (the listener's own broker login) are required"))
	}
	if s.generation != "" || s.previewPassword != "" {
		if s.previewPassword == "" || messaging.CheckMQTT5Generation(s.generation) != nil {
			errs = append(errs, errors.New("QoS 1 requires both DC_MQTT5_PREVIEW_GENERATION and DC_MQTT5_LISTENER_PASSWORD"))
		}
		for _, broker := range strings.Split(s.natsURL, ",") {
			if u, err := url.Parse(strings.TrimSpace(broker)); err != nil || u.User != nil {
				errs = append(errs, errors.New("QoS 1 requires DC_NATS_URL without embedded user credentials"))
				break
			}
		}
	}
	if s.xkeySeed == "" {
		errs = append(errs, errors.New("DC_MQTT5_XKEY_SEED is required"))
	} else if _, err := natsauth.XKeyPublicFromSeed(s.xkeySeed); err != nil {
		errs = append(errs, fmt.Errorf("DC_MQTT5_XKEY_SEED: %w", err))
	}
	if !nkeys.IsValidPublicCurveKey(s.responderPublic) {
		errs = append(errs, errors.New("DC_MQTT5_RESPONDER_XKEY_PUBLIC must be the callout responder's curve public key (X...)"))
	}
	if !nkeys.IsValidPublicAccountKey(s.issuerPublic) {
		errs = append(errs, errors.New("DC_MQTT5_ISSUER_PUBLIC must be the callout issuer's account public key (A...)"))
	}
	if (s.certFile == "") != (s.keyFile == "") {
		errs = append(errs, errors.New("DC_MQTT5_TLS_CERT_FILE and DC_MQTT5_TLS_KEY_FILE are set together or not at all"))
	}
	parseBool := func(key string) bool {
		raw := getenv(key)
		if raw == "" {
			return false
		}
		value, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be a boolean", key))
		}
		return value
	}
	for _, bind := range []struct{ key, addr string }{
		{"DC_MQTT5_LISTEN", s.listen}, {"DC_MQTT5_OPS_LISTEN", s.opsListen},
	} {
		host, _, err := net.SplitHostPort(bind.addr)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			errs = append(errs, fmt.Errorf("%s must bind to a loopback IP address", bind.key))
		}
	}
	s.rawUplinks = parseBool("DC_MQTT5_RAW_UPLINKS")
	return s, errors.Join(errs...)
}

func run(ctx context.Context, getenv func(string) string) error {
	s, err := readSettings(getenv)
	if err != nil {
		return err
	}
	seal, err := natsauth.NewXKeyCodec(s.xkeySeed)
	if err != nil {
		return err
	}
	opts := []nats.Option{
		nats.Name("dc-mqtt5-frontend-managed"),
		nats.UserInfo(s.natsUser, s.natsPassword),
		// Every reply (JetStream publish acks, the door's answers) arrives under the login's own
		// inbox prefix: the only inbox its permissions let it read.
		nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)),
		nats.MaxReconnects(-1),
		nats.ReconnectBufSize(-1),
	}
	if s.natsCAFile != "" {
		tc, err := brokerTLS(s.natsURL, s.natsCAFile)
		if err != nil {
			return err
		}
		opts = append(opts, nats.Secure(tc))
	}
	nc, err := nats.Connect(s.natsURL, opts...)
	if err != nil {
		return fmt.Errorf("connecting to the broker: %w", err)
	}
	defer nc.Close()

	auth := &frontend.CalloutAuthorizer{NC: nc, Instance: s.instance, IssuerPublic: s.issuerPublic,
		Account: natsauth.AppAccount, Seal: seal, ResponderPublic: s.responderPublic, Stamped: s.generation != ""}
	cfg := frontend.DefaultConfig()
	cfg.Instance, cfg.RawUplinks = s.instance, s.rawUplinks
	srv, err := frontend.New(cfg, nc, auth)
	if err != nil {
		return err
	}
	closePreview, err := enableQoS1(srv, s, func() (*nats.Conn, error) {
		previewOpts := append(opts, nats.UserInfo(natsauth.MQTT5PreviewListenerUser, s.previewPassword),
			nats.Name("dc-mqtt5-preview-queue"), nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5ListenerPrincipal)))
		return nats.Connect(s.natsURL, previewOpts...)
	})
	if err != nil {
		return err
	}
	defer closePreview()
	// ServeSessionControl chains this handler before subscribing. Installing it
	// afterwards would replace the listener's permission checks.
	nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		if errors.Is(err, nats.ErrSlowConsumer) {
			srv.Stats.DownlinkSlowConsumer.Add(1)
		}
	})
	control, err := srv.ServeSessionControl()
	if err != nil {
		return fmt.Errorf("starting MQTT 5 session control: %w", err)
	}
	defer func() { _ = control.Unsubscribe() }()
	probeCtx, stopProbes := context.WithCancel(ctx)
	defer stopProbes()
	if err := srv.CheckRouteOnce(probeCtx, auth.Probe); err != nil {
		log.Warn().Err(err).Msg("Waiting for the MQTT 5 authorization door and serving lease.")
	}
	go srv.MaintainRoute(probeCtx, auth.Probe)

	ln, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	if s.certFile != "" {
		cert, err := tls.LoadX509KeyPair(s.certFile, s.keyFile)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("loading the device listener's TLS key pair: %w", err)
		}
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	}

	reg := prometheus.NewRegistry()
	registerMetrics(reg, srv)
	ops := &http.Server{Addr: s.opsListen, Handler: opsMux(reg, srv.RouteReady), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := ops.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error().Err(err).Msg("Operations listener failed.")
		}
	}()

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	log.Info().Str("listen", s.listen).Bool("tls", s.certFile != "").Msg("MQTT 5 Preview listener serving.")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	select {
	case <-sig:
		log.Info().Msg("Stopping: every session is sent DISCONNECT 0x8B (server shutting down).")
	case err = <-served:
	case <-ctx.Done():
	}
	srv.Close()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ops.Shutdown(shutdown)
	return err
}

func brokerTLS(rawURL, caFile string) (*tls.Config, error) {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s holds no PEM certificate", caFile)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	return &tls.Config{RootCAs: pool, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}, nil
}

func opsMux(reg *prometheus.Registry, ready func() bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	return mux
}

// registerMetrics exposes the listener's counters as devicechain_mqtt5_*.
func registerMetrics(reg *prometheus.Registry, srv *frontend.Server) {
	st := &srv.Stats
	counter := func(name, help string, read func() int64) {
		reg.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{Namespace: "devicechain", Subsystem: "mqtt5",
			Name: name, Help: help}, func() float64 { return float64(read()) }))
	}
	counter("connects_total", "CONNECTs authorized.", st.Connects.Load)
	counter("connects_refused_total", "CONNECTs refused.", st.Refused.Load)
	counter("auth_unavailable_total", "CONNECTs refused because no authorization answer arrived.", st.AuthUnavailable.Load)
	counter("connection_limit_total", "Sockets closed at accept because the replica holds its maximum.", st.ConnectionLimit.Load)
	counter("published_qos0_total", "QoS 0 PUBLISHes forwarded.", st.Published0.Load)
	counter("publish_qos0_failed_total", "QoS 0 PUBLISHes the broker connection refused.", st.Publish0Failed.Load)
	counter("publish_qos1_quota_refused_total", "QoS 1 PUBLISHes refused because a quota was exhausted.", st.QoS1QuotaRefused.Load)
	counter("denied_total", "PUBLISHes and SUBSCRIBE filters outside the device's grant.", st.Denied.Load)
	counter("downlink_too_large_total", "Downlinks dropped as larger than the client's Maximum Packet Size.", st.DownlinkTooLarge.Load)
	counter("downlink_queue_full_total", "Downlinks dropped because the connection's queue was full.", st.DownlinkQueueFull.Load)
	counter("downlink_ack_dropped_total", "Live QoS 1 downlinks discarded when a PUBACK deadline expired.", st.DownlinkAckDropped.Load)
	counter("downlink_slow_consumer_total", "NATS slow consumer errors indicating dropped live downlinks.", st.DownlinkSlowConsumer.Load)
	counter("downlink_invalid_total", "Downlinks dropped because their headers could not be forwarded.", st.DownlinkInvalid.Load)
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Namespace: "devicechain", Subsystem: "mqtt5",
		Name: "connections", Help: "Sockets the replica holds open."}, func() float64 { return float64(srv.Connections()) }))
}

type qos1Enabler interface {
	EnableQoS1(preview *nats.Conn, generation string) error
}

// enableQoS1 binds the listener to its Preview queue when the settings opt in. Without the
// opt-in it opens no Preview connection and the listener stays QoS 0 only.
func enableQoS1(srv qos1Enabler, s settings, connect func() (*nats.Conn, error)) (func(), error) {
	if s.generation == "" {
		return func() {}, nil
	}
	preview, err := connect()
	if err != nil {
		return nil, fmt.Errorf("connecting to the MQTT 5 Preview account: %w", err)
	}
	if err := srv.EnableQoS1(preview, s.generation); err != nil {
		preview.Close()
		return nil, err
	}
	return preview.Close, nil
}
