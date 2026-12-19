// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type brokerRecording struct {
	nats.JetStreamContext
	info nats.StreamInfo
	msgs map[uint64]*nats.RawStreamMsg
}

func (*brokerRecording) StreamNameBySubject(string, ...nats.JSOpt) (string, error) {
	return "commands", nil
}

func (r *brokerRecording) StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error) {
	return &r.info, nil
}

func (r *brokerRecording) GetMsg(_ string, seq uint64, _ ...nats.JSOpt) (*nats.RawStreamMsg, error) {
	if msg := r.msgs[seq]; msg != nil {
		return msg, nil
	}
	return nil, nats.ErrMsgNotFound
}

func TestBrokerCapture(t *testing.T) {
	const subject = "inst.east.device-commands.pump"
	rec := &brokerRecording{info: nats.StreamInfo{
		Created: time.Unix(1, 0), Config: nats.StreamConfig{Retention: nats.LimitsPolicy},
		State: nats.StreamState{LastSeq: 4},
	}, msgs: map[uint64]*nats.RawStreamMsg{
		// The first copy predates the window. The middle one is peer traffic.
		4: {Subject: subject, Data: []byte("previous")},
		5: {Subject: "inst.west.device-commands.pump", Data: []byte("peer")},
		6: {Subject: subject, Data: []byte("current")},
	}}
	broker := Broker{JS: rec, Stream: "commands", Subject: subject}
	start, err := broker.Cursor(t.Context())
	require.NoError(t, err)
	rec.info.State.LastSeq = 6
	got, err := broker.Read(t.Context(), start)
	require.NoError(t, err)
	require.NoError(t, JudgeWire(MQTT, got, []Frame{Fingerprint(subject, 0, []byte("current"))}))

	delete(rec.msgs, 6)
	got, err = broker.Read(t.Context(), start)
	require.ErrorIs(t, err, nats.ErrMsgNotFound)
	require.Error(t, JudgeWire(MQTT, got, nil))
	rec.info.Created = time.Unix(2, 0)
	_, err = broker.Read(t.Context(), start)
	require.ErrorContains(t, err, "cursor")
}

func TestCoAPReceiver(t *testing.T) {
	for _, site := range []Site{LwM2MLive, LwM2MWake} {
		t.Run(string(site), func(t *testing.T) {
			peer, err := NewPeer(site)
			require.NoError(t, err)
			require.NoError(t, peer.ReceiveCoAP("GET", "/3/0/0", nil))
			require.NoError(t, peer.ReceiveCoAP("GET", "/3/0/1", nil))
			got, err := peer.Read()
			require.NoError(t, err)
			want := []Frame{Fingerprint("GET /3/0/0", 0, nil), Fingerprint("GET /3/0/1", 0, nil)}
			require.NoError(t, JudgeWire(site, got, want))
			require.Error(t, JudgeWire(site, got, []Frame{want[1], want[0]}))
		})
	}
}

func TestReceivingHTTPPeers(t *testing.T) {
	lora, err := NewPeer(LPWAN)
	require.NoError(t, err)
	pull, err := NewPeer(HTTPPull)
	require.NoError(t, err)
	const first = `{"commands":[{"token":"c1","attempt":1},{"token":"c2","attempt":1}]}`
	const second = `{"commands":[{"token":"c1","attempt":2}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/commands" {
			if r.URL.Query().Has("repull") {
				_, _ = w.Write([]byte(second))
				return
			}
			_, _ = w.Write([]byte(first))
			return
		}
		lora.ChirpStack(w, r)
	}))
	defer server.Close()
	client := server.Client()
	const body = `{"queueItem":{"data":"Kg=="}}`
	const queue = "/api/devices/aabb001122334455/queue"
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+queue, strings.NewReader(body))
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusOK, response.StatusCode)
	witness, err := lora.Read()
	require.NoError(t, err)
	require.NoError(t, JudgeWire(LPWAN, witness, []Frame{Fingerprint("POST "+queue, 0, []byte(body))}))

	for _, path := range []string{"/commands", "/commands?repull=1"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
		require.NoError(t, err)
		require.NoError(t, pull.Pull(client, req))
	}
	witness, err = pull.Read()
	require.NoError(t, err)
	require.NoError(t, JudgeWire(HTTPPull, witness, []Frame{
		Fingerprint("GET /commands", 200, []byte(first)), Fingerprint("GET /commands", 200, []byte(second)),
	}))
}

func TestOwnerRead(t *testing.T) {
	cd, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	dm, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	pool, err := cd.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	poolDM, err := dm.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, poolDM.Close()) })
	require.NoError(t, cd.AutoMigrate(&Gate{}, &Command{}, &Receipt{}, &Reservation{}))
	require.NoError(t, dm.AutoMigrate(&Intent{}, &Receipt{}))
	require.NoError(t, cd.Create([]Gate{
		{Binding: Binding{Tenant: "east"}, State: "DRAINED"},
		{Binding: Binding{Tenant: "west"}, State: "OPEN"},
	}).Error)
	require.NoError(t, dm.Create(&Intent{Binding: Binding{Tenant: "east"}, State: "PENDING"}).Error)
	stores := Stores{CD: cd, DM: dm, Queries: Queries{
		Gates:        "SELECT * FROM gates WHERE tenant = @tenant",
		Reservations: "SELECT * FROM reservations WHERE tenant = @tenant",
		CDReceipts:   "SELECT * FROM receipts WHERE tenant = @tenant",
		Commands:     "SELECT * FROM commands WHERE tenant = @tenant",
		Intents:      "SELECT * FROM intents WHERE tenant = @tenant",
		DMReceipts:   "SELECT * FROM receipts WHERE tenant = @tenant",
	}}
	snapshot, err := stores.Read(t.Context(), "east")
	require.NoError(t, err)
	require.Equal(t, "DRAINED", requireOne(t, snapshot.Gates).State)
	require.Equal(t, "PENDING", requireOne(t, snapshot.Intents).State)

	stores.Queries.Intents = "SELECT * FROM intents WHERE tenant = @tenant OR tenant = 'east'"
	snapshot, err = stores.Read(t.Context(), "west")
	require.ErrorContains(t, err, "different tenant")
	require.Empty(t, snapshot)
	stores.Queries.Intents = "SELECT tenant, state FROM intents WHERE tenant = @tenant"
	snapshot, err = stores.Read(t.Context(), "west")
	require.ErrorContains(t, err, "projection omitted column")
	require.Empty(t, snapshot)
	stores.Queries.Intents = "SELECT tenant FROM missing_schema WHERE tenant = @tenant"
	snapshot, err = stores.Read(t.Context(), "east")
	require.ErrorContains(t, err, "read DM decisions")
	require.Empty(t, snapshot)
}

func requireOne[T any](t *testing.T, rows []T) T {
	t.Helper()
	require.Len(t, rows, 1)
	return rows[0]
}
