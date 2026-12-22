// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// CRL upload, replace and delete against a REAL PostgreSQL: the anti-rollback mark under the
// anchor and issuer locks, concurrent uploads, delete followed by re-upload, the foreign keys when
// an anchor that held a CRL is deleted, big CRL numbers, big lists, and a mixed stress for lock
// order. The SQLite fixture drops FOR UPDATE and has no foreign keys, so none of these is visible
// there. The interleavings are FORCED (a callback pauses one side while the test waits for the
// other to be provably blocked on a lock), not raced.
//
//	docker run -d --name dc-it -e POSTGRES_PASSWORD=postgres -P postgres:16
//	DC_IT_PGPORT=$(docker port dc-it 5432/tcp | head -n1 | sed 's/.*://') \
//	  go test -tags integration -count=1 ./model/... -run 'CrlPostgres' -v
package model

import (
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func (f *pgCertFixture) replica() *Api {
	f.t.Helper()
	r := NewApi(newPostgresRdbManager(f.t))
	r.DeviceSecretKey = f.api.DeviceSecretKey
	r.SessionKicker = f.kicker
	return r
}

func (f *pgCertFixture) putVia(api *Api, crl []byte, chain ...*pkiNode) (*RevocationListPutResult, error) {
	var pemChain string
	for _, c := range chain {
		pemChain += c.pem()
	}
	return api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: crl, IssuerChainPem: pemChain})
}

func (f *pgCertFixture) activeLists() []DeviceRevocationList {
	f.t.Helper()
	var out []DeviceRevocationList
	require.NoError(f.t, f.api.RDB.DB(f.ctx).Order("id").Find(&out).Error)
	return out
}

func (f *pgCertFixture) crlSerials() map[string]bool {
	f.t.Helper()
	var rows []DeviceRevokedCertificate
	require.NoError(f.t, f.api.RDB.DB(f.ctx).Where("kind = ?", RevokedKindCRL).Find(&rows).Error)
	out := map[string]bool{}
	for _, r := range rows {
		out[*r.Serial] = true
	}
	return out
}

func hexSerial(n *big.Int) string { s, _ := x509trust.SerialHex(n); return s }

// holdList pauses the upload whose CRL number is number, right after its list row is written: the
// CRL-writers advisory lock and the issuer rows (FOR UPDATE) are held, the anchor row only through the
// implicit FOR KEY SHARE of the inserts (the upload takes it FOR UPDATE last, after the entries), and
// nothing is committed. The global order is revocationLockOrder (api_x509_revocation_kicks.go).
func (f *pgCertFixture) holdList(number string) (reached <-chan struct{}, release func()) {
	f.t.Helper()
	reachedCh, releaseCh := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	name := fmt.Sprintf("test:hold-crl-%d", time.Now().UnixNano())
	hook := func(db *gorm.DB) {
		l, ok := db.Statement.Dest.(*DeviceRevocationList)
		if !ok || db.Error != nil || l.CrlNumber != number {
			return
		}
		once.Do(func() {
			close(reachedCh)
			<-releaseCh
		})
	}
	require.NoError(f.t, f.mgr.Database.Callback().Create().After("gorm:create").Register(name, hook))
	require.NoError(f.t, f.mgr.Database.Callback().Update().After("gorm:update").Register(name, hook))
	rel := func() { releaseOnce.Do(func() { close(releaseCh) }) }
	f.t.Cleanup(func() {
		rel()
		_ = f.mgr.Database.Callback().Create().Remove(name)
		_ = f.mgr.Database.Callback().Update().Remove(name)
	})
	return reachedCh, rel
}

func nextSerial(f *pgCertFixture, t *testing.T, cn string) *big.Int {
	return f.ca.leaf(t, cn).cert.SerialNumber
}

// 🔑 TWO CONCURRENT UPLOADS N+1 AND N+2 END WITH N+2 STORED, WHICHEVER COMMITS FIRST. Both
// interleavings are forced.
func TestCrlPostgresConcurrentUploadsEndWithTheHigherNumber(t *testing.T) {
	for _, order := range []string{"N+2 commits first", "N+1 commits first"} {
		t.Run(order, func(t *testing.T) {
			f := newPgCertFixture(t)
			a, b := f.api, f.replica()
			base, one, two := nextSerial(f, t, "SN-base"), nextSerial(f, t, "SN-1"), nextSerial(f, t, "SN-2")
			_, err := f.putVia(a, f.ca.crl(t, crlSpec{number: big.NewInt(10), revoked: revokedSerials(base)}))
			require.NoError(t, err)

			crlOne := f.ca.crl(t, crlSpec{number: big.NewInt(11), revoked: revokedSerials(base, one)})
			crlTwo := f.ca.crl(t, crlSpec{number: big.NewInt(12), revoked: revokedSerials(base, two)})
			held, other, heldCrl, otherCrl := two, one, crlTwo, crlOne
			heldNumber := "12"
			heldApi, otherApi := a, b
			if order == "N+1 commits first" {
				held, other, heldCrl, otherCrl = one, two, crlOne, crlTwo
				heldNumber = "11"
			}
			_, _ = held, other
			reached, release := f.holdList(heldNumber)

			type outcome struct {
				res *RevocationListPutResult
				err error
			}
			heldDone, otherDone := make(chan outcome, 1), make(chan outcome, 1)
			go func() {
				r, e := f.putVia(heldApi, heldCrl)
				heldDone <- outcome{r, e}
			}()
			select {
			case <-reached:
			case <-time.After(30 * time.Second):
				t.Fatal("the held upload never reached its entry insert")
			}
			go func() {
				r, e := f.putVia(otherApi, otherCrl)
				otherDone <- outcome{r, e}
			}()
			waitForBlockedBackends(t, f.mgr.Database, 1)
			select {
			case <-otherDone:
				t.Fatal("the second upload finished while the first held the anchor lock")
			case <-time.After(500 * time.Millisecond):
			}
			release()
			h, o := <-heldDone, <-otherDone
			require.NoError(t, h.err)

			lists := f.activeLists()
			require.Len(t, lists, 1)
			if order == "N+2 commits first" {
				requireRule(t, o.err, RuleCrlNumberNotNewer)
				assert.Equal(t, "12", lists[0].CrlNumber)
				assert.Equal(t, map[string]bool{hexSerial(base): true, hexSerial(two): true}, f.crlSerials(), "the refused N+1 left nothing behind")
			} else {
				require.NoError(t, o.err)
				assert.Equal(t, "12", lists[0].CrlNumber)
				assert.Equal(t, map[string]bool{hexSerial(base): true, hexSerial(two): true}, f.crlSerials(),
					"N+2 replaced N+1: its entries only")
			}
			var hw string
			require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevocationIssuer{}).Select("high_water_crl_number").Scan(&hw).Error)
			assert.Equal(t, "12", hw)
			counter, _ := f.revokedRows()
			assert.EqualValues(t, 1, counter)
		})
	}
}

// The first-ever uploads for an issuer race on a missing issuer row: the anchor lock serialises
// them, and the unique indexes never fire.
func TestCrlPostgresFirstUploadsRaceOnAMissingIssuerRow(t *testing.T) {
	for round := 0; round < 8; round++ {
		f := newPgCertFixture(t)
		replicas := []*Api{f.api, f.replica(), f.replica()}
		var wg sync.WaitGroup
		errs := make([]error, 3)
		for i := range replicas {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = f.putVia(replicas[i], f.ca.crl(t, crlSpec{number: big.NewInt(int64(i + 1)), revoked: revokedSerials(big.NewInt(int64(100 + i)))}))
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				assert.Contains(t, err.Error(), RuleCrlNumberNotNewer, "the only acceptable refusal is a rollback")
				assert.NotContains(t, err.Error(), "SQLSTATE")
			}
		}
		require.NoError(t, errs[2], "the highest number is never the one refused")
		lists := f.activeLists()
		require.Len(t, lists, 1, "round %d: one list per issuer", round)
		assert.Equal(t, "3", lists[0].CrlNumber)
		var issuers int64
		require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevocationIssuer{}).Count(&issuers).Error)
		assert.EqualValues(t, 1, issuers)
		assert.Equal(t, map[string]bool{hexSerial(big.NewInt(102)): true}, f.crlSerials())
	}
}

// 🔑 DELETE FOLLOWED BY RE-UPLOAD, on the real database: the mark outlives the list, a newer list
// is accepted, and the entries of the deleted list are gone in between.
func TestCrlPostgresDeleteThenReuploadKeepsTheMark(t *testing.T) {
	f := newPgCertFixture(t)
	a := nextSerial(f, t, "SN-A")
	_, err := f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(5), revoked: revokedSerials(a)}))
	require.NoError(t, err)
	is := x509trust.IssuerIDOfCA(f.ca.cert)
	ok, err := f.api.DeleteDeviceRevocationList(f.ctx, "maker", is.Key, is.Name)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, f.crlSerials(), "the deleted list's entries are gone")

	_, err = f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(4)}))
	requireRule(t, err, RuleCrlNumberNotNewer)
	_, err = f.putVia(f.replica(), f.ca.crl(t, crlSpec{number: big.NewInt(5)}))
	requireRule(t, err, RuleCrlNumberNotNewer)
	res, err := f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(6), revoked: revokedSerials(a)}))
	require.NoError(t, err)
	assert.Equal(t, 1, res.NewlyRevoked)

	t.Run("a delete and an older upload racing never leave the older list in force", func(t *testing.T) {
		for round := 0; round < 6; round++ {
			g := newPgCertFixture(t)
			_, err := g.putVia(g.api, g.ca.crl(t, crlSpec{number: big.NewInt(50)}))
			require.NoError(t, err)
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); _, _ = g.api.DeleteDeviceRevocationList(g.ctx, "maker", is.Key, is.Name) }()
			go func() { defer wg.Done(); _, _ = g.putVia(g.replica(), g.ca.crl(t, crlSpec{number: big.NewInt(40)})) }()
			wg.Wait()
			for _, l := range g.activeLists() {
				assert.NotEqual(t, "40", l.CrlNumber, "round %d: the rolled-back list is in force", round)
			}
			assert.Empty(t, g.crlSerials())
		}
	})
}

// CRL numbers are up to 20 octets; the mark and the comparison are exact.
func TestCrlPostgresBigCrlNumbers(t *testing.T) {
	f := newPgCertFixture(t)
	big1, _ := new(big.Int).SetString("123456789012345678901234567890123456789012345678", 10) // 48 digits, 159 bits
	big2 := new(big.Int).Add(big1, big.NewInt(1))
	_, err := f.putVia(f.api, f.ca.crl(t, crlSpec{number: big2}))
	require.NoError(t, err)
	_, err = f.putVia(f.api, f.ca.crl(t, crlSpec{number: big1}))
	requireRule(t, err, RuleCrlNumberNotNewer)
	l := f.activeLists()
	require.Len(t, l, 1)
	assert.Equal(t, big2.String(), l[0].CrlNumber, "stored exactly, not rounded")
	_, err = f.putVia(f.api, f.ca.crl(t, crlSpec{number: new(big.Int).Add(big2, big.NewInt(1))}))
	require.NoError(t, err)
}

// 🔑 CARRY-OVER (b) against the real foreign keys: an anchor that held a CRL is deletable, in the
// right order, and leaves nothing behind.
func TestCrlPostgresAnAnchorThatHeldACrlCanBeDeleted(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(big.NewInt(7), big.NewInt(8))}))
	require.NoError(t, err)
	is := x509trust.IssuerIDOfCA(f.ca.cert)
	_, err = f.api.DeleteDeviceRevocationList(f.ctx, "maker", is.Key, is.Name)
	require.NoError(t, err)
	_, err = f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(2), revoked: revokedSerials(big.NewInt(7))}))
	require.NoError(t, err)

	// The fixture's registration profile relies on the anchor; remove it first, as an operator would.
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("trust_anchor_id IS NOT NULL").Unscoped().Delete(&ProvisioningProfile{}).Error)
	deleted, err := f.api.DeleteDeviceTrustAnchor(f.ctx, "maker")
	require.NoError(t, err)
	assert.True(t, deleted)
	for _, m := range []any{&DeviceRevocationIssuer{}, &DeviceRevokedCertificate{}} {
		var n int64
		require.NoError(t, f.api.RDB.DB(f.ctx).Unscoped().Model(m).Count(&n).Error)
		assert.Zero(t, n, "%T", m)
	}
	var lists int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Unscoped().Model(&DeviceRevocationList{}).Count(&lists).Error)
	assert.Zero(t, lists, "soft-deleted lists go with the anchor")
}

// A large list: batched insert, then a replacement that shares most of it. The diff touches only the
// difference.
func TestCrlPostgresALargeListIsMaterialisedAndDiffed(t *testing.T) {
	f := newPgCertFixture(t)
	const n = 30_000
	serials := make([]*big.Int, n)
	for i := range serials {
		serials[i] = big.NewInt(int64(1_000_000 + i))
	}
	started := time.Now()
	res, err := f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(serials...)}))
	require.NoError(t, err)
	t.Logf("upload of %d entries: %s", n, time.Since(started))
	assert.Equal(t, n, res.NewlyRevoked)
	assert.Len(t, f.crlSerials(), n)

	// Drop the first 10 000, keep 20 000, add 5 000 new ones.
	next := append([]*big.Int{}, serials[10_000:]...)
	for i := 0; i < 5_000; i++ {
		next = append(next, big.NewInt(int64(9_000_000+i)))
	}
	// A kept entry is not rewritten: its row id survives the replacement.
	keptSerial := hexSerial(serials[10_000])
	var keptId uint
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevokedCertificate{}).Select("id").Where("serial = ?", keptSerial).Scan(&keptId).Error)
	res, err = f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(2), revoked: revokedSerials(next...)}))
	require.NoError(t, err)
	assert.Equal(t, 5_000, res.NewlyRevoked)
	assert.Equal(t, 10_000, res.Removed)
	var keptAfter uint
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevokedCertificate{}).Select("id").Where("serial = ?", keptSerial).Scan(&keptAfter).Error)
	assert.Equal(t, keptId, keptAfter, "a kept entry is not rewritten")
	assert.Len(t, f.crlSerials(), 25_000)
	assert.EqualValues(t, 25_000, f.activeLists()[0].EntryCount)
}

// A mixed stress for lock order: uploads, deletes, manual revokes and unrevokes, mode changes and
// anchor updates from three replicas. No deadlock, no aborted transaction, and the counter equals
// what is stored.
func TestCrlPostgresMixedWritesNeitherDeadlockNorDriftTheCounter(t *testing.T) {
	f := newPgCertFixture(t)
	replicas := []*Api{f.api, f.replica(), f.replica()}
	is := x509trust.IssuerIDOfCA(f.ca.cert)
	var number atomic.Int64
	var bad atomic.Int64
	var problems sync.Map
	record := func(err error) {
		if err == nil {
			return
		}
		msg := err.Error()
		ok := strings.Contains(msg, "revocation list refused") || strings.Contains(msg, "REQUIRE_CURRENT") ||
			strings.Contains(msg, "limit exceeded")
		if !ok {
			bad.Add(1)
			problems.Store(msg, true)
		}
	}
	// A busy refusal wrote nothing and is tried again, as a client would; anything else is judged by record.
	try := func(run func() error) { record(retryWhileBusy(run)) }
	stop := time.Now().Add(6 * time.Second)
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			api := replicas[w%len(replicas)]
			for i := 0; time.Now().Before(stop); i++ {
				switch (w + i) % 5 {
				case 0, 1:
					n := number.Add(1)
					body := f.ca.crl(t, crlSpec{number: big.NewInt(n), revoked: revokedSerials(big.NewInt(n), big.NewInt(n+1000))})
					try(func() error { _, err := f.putVia(api, body); return err })
				case 2:
					try(func() error { _, err := api.DeleteDeviceRevocationList(f.ctx, "maker", is.Key, is.Name); return err })
				case 3:
					fp := strings.Repeat(fmt.Sprintf("%x", (w*7+i)%15), 64)
					if i%2 == 0 {
						try(func() error { return f.revokeFingerprint(api, fp) })
					} else {
						try(func() error { _, err := api.UnrevokeDeviceCertificate(f.ctx, "maker", fp); return err })
					}
				case 4:
					mode := []string{"ENTRIES", "REQUIRE_CURRENT"}[i%2]
					try(func() error {
						_, err := api.UpdateDeviceTrustAnchor(f.ctx, "maker", &DeviceTrustAnchorUpdateRequest{RevocationMode: modeOf(mode)})
						return err
					})
				}
			}
		}()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(120 * time.Second):
		t.Fatal("the mixed writes never finished: a deadlock the database did not break")
	}
	problems.Range(func(k, _ any) bool { t.Logf("unexpected error: %v", k); return true })
	assert.Zero(t, bad.Load())

	a, err := f.api.trustAnchorByToken(f.ctx, "maker")
	require.NoError(t, err)
	var manual, lists int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevokedCertificate{}).Where("kind = ?", RevokedKindManual).Count(&manual).Error)
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevocationList{}).Count(&lists).Error)
	assert.Equal(t, manual+lists, a.RevocationRows.Int64, "the counter equals the lists plus the manual entries")
	var orphans int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceRevokedCertificate{}).
		Where("kind = ? AND revocation_list_id NOT IN (SELECT id FROM \"device-management\".device_revocation_lists WHERE deleted_at IS NULL)", RevokedKindCRL).
		Count(&orphans).Error)
	assert.Zero(t, orphans, "no entry outlives its list")
}

// ─── memory and lock hold at the DEFAULT bounds ─────────────────────────────

// lockProbe watches the anchor row from another connection: it tries FOR SHARE NOWAIT (what a
// certificate registration takes) every few milliseconds and records the longest stretch during
// which it was refused, i.e. how long a CRL write held the anchor FOR UPDATE.
type lockProbe struct {
	stop    chan struct{}
	done    chan struct{}
	longest atomic.Int64 // nanoseconds
	bad     atomic.Value // the first error that was NOT a refused NOWAIT (55P03)
}

func (f *pgCertFixture) probeAnchorLock() *lockProbe {
	p := &lockProbe{stop: make(chan struct{}), done: make(chan struct{})}
	db := f.mgr.Database.WithContext(f.ctx)
	go func() {
		defer close(p.done)
		var since time.Time
		for {
			select {
			case <-p.stop:
				// Still refused when told to stop: the stretch so far counts.
				if !since.IsZero() {
					if d := time.Since(since); int64(d) > p.longest.Load() {
						p.longest.Store(int64(d))
					}
				}
				return
			default:
			}
			err := db.Transaction(func(tx *gorm.DB) error {
				return tx.Exec(`SELECT id FROM device_trust_anchors WHERE id = ? FOR SHARE NOWAIT`, f.anchor.ID).Error
			})
			now := time.Now()
			// A probe that fails for any reason but "lock not available" measures nothing; it must
			// not read as "never refused".
			if err != nil && !strings.Contains(err.Error(), "55P03") {
				p.bad.CompareAndSwap(nil, err)
			}
			switch {
			case err != nil && since.IsZero():
				since = now
			case err == nil && !since.IsZero():
				if d := now.Sub(since); int64(d) > p.longest.Load() {
					p.longest.Store(int64(d))
				}
				since = time.Time{}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return p
}

func (p *lockProbe) finish(t *testing.T) time.Duration {
	t.Helper()
	close(p.stop)
	<-p.done
	if err, _ := p.bad.Load().(error); err != nil {
		t.Fatalf("the lock probe failed for a reason other than a refused NOWAIT, so its reading means nothing: %v", err)
	}
	return time.Duration(p.longest.Load())
}

// peakLiveHeap measures the largest sampled increase in live heap during fn.
func peakLiveHeap(fn func()) uint64 {
	base := sampleCrlLiveHeap()
	peak := base
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				peak = max(peak, sampleCrlLiveHeap())
			}
		}
	}()
	fn()
	close(stop)
	<-done
	return peak - base
}

// 🔑 AT THE DEFAULT BOUNDS an upload stays within the live heap budget and holds the anchor lock
// briefly: device-management serves the auth callout in the same process, and a registration
// waits on that lock.
func TestCrlPostgresDefaultBoundUploadStaysUnderTheMemoryAndLockCeilings(t *testing.T) {
	const (
		heapCeiling = 64 << 20
		// The anchor row is held for one UPDATE and the commit, a small FRACTION of the upload. A
		// ratio, not a wall-clock ceiling, so a slow host does not loosen it. With the anchor locked
		// right after the advisory lock (the negative control) the fraction is ~1.
		lockFraction = 0.25
	)
	t.Run("live heap", func(t *testing.T) {
		checkDefaultBoundCrlUploads(t, func(f *pgCertFixture, name string, crl []byte) {
			var err error
			extra := peakLiveHeap(func() { _, err = f.putVia(f.api, crl) })
			require.NoError(t, err, name)
			t.Logf("%s: +%.1f MiB live heap", name, float64(extra)/(1<<20))
			assert.Less(t, extra, uint64(heapCeiling), "%s: live heap exceeded the upload budget", name)
		})
	})
	// Measure lock hold on a fresh fixture so forced collections cannot affect the timing.
	t.Run("anchor lock", func(t *testing.T) {
		checkDefaultBoundCrlUploads(t, func(f *pgCertFixture, name string, crl []byte) {
			probe := f.probeAnchorLock()
			began := time.Now()
			_, err := f.putVia(f.api, crl)
			took := time.Since(began)
			held := probe.finish(t)
			require.NoError(t, err, name)
			t.Logf("%s: anchor lock refused a registration for %s of a %s upload", name, held, took)
			assert.Less(t, float64(held), lockFraction*float64(took), "%s: the anchor was held for the entries' sake", name)
		})
	})
}

func checkDefaultBoundCrlUploads(t *testing.T, check func(*pgCertFixture, string, []byte)) {
	t.Helper()
	f := newPgCertFixture(t)
	const n = 80_000
	serials := make([]*big.Int, n)
	for i := range serials {
		serials[i] = big.NewInt(int64(1_000_000_000 + i))
	}
	first := f.ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(serials...)})
	// Half of the first list stays, the other half goes, and 20 000 entries are new.
	next := append([]*big.Int{}, serials[n/2:]...)
	for i := 0; i < 20_000; i++ {
		next = append(next, big.NewInt(int64(2_000_000_000+i)))
	}
	second := f.ca.crl(t, crlSpec{number: big.NewInt(2), revoked: revokedSerials(next...)})
	require.LessOrEqual(t, len(first), defaultCrlBytesForTest, "the test list must fit the default byte bound")
	require.LessOrEqual(t, len(second), defaultCrlBytesForTest)
	t.Logf("CRL sizes: first %d bytes (%d entries), second %d bytes (%d entries)", len(first), n, len(second), len(next))

	for _, step := range []struct {
		name string
		crl  []byte
	}{{"first upload", first}, {"replacement", second}} {
		check(f, step.name, step.crl)
	}
	assert.Len(t, f.crlSerials(), len(next))
}

const defaultCrlBytesForTest = 2 << 20

// 🔴 AN ANCHOR DELETED WHILE AN UPLOAD WAITS FOR THE WRITERS' LOCK is refused in words ("trust anchor
// changed"), not by the foreign-key error (23503) of the first insert. The interleaving is built: a
// transaction holds the anchor's CRL-writers lock, the upload blocks on it, the anchor is deleted and
// the holder commits.
func TestCrlPostgresUploadToAnAnchorDeletedMidWaitIsRefusedInWords(t *testing.T) {
	f := newPgCertFixture(t)
	ca := newRootCA(t, "Doomed Root")
	doomed, err := f.api.CreateDeviceTrustAnchor(f.ctx, &DeviceTrustAnchorCreateRequest{Token: "doomed", CertificatePem: ca.pem()})
	require.NoError(t, err)
	crl := ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(big.NewInt(77))})

	holder := f.mgr.Database.WithContext(f.ctx).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, identity.LockCrlWriters(holder, f.tenant, doomed.ID))

	done := make(chan error, 1)
	go func() {
		_, perr := f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "doomed", Crl: crl})
		done <- perr
	}()
	waitForBlockedBackend(t, f.mgr.Database)
	require.NoError(t, holder.Exec(`DELETE FROM device_trust_anchors WHERE id = ?`, doomed.ID).Error)
	require.NoError(t, holder.Commit().Error)

	select {
	case perr := <-done:
		require.Error(t, perr)
		assert.NotContains(t, perr.Error(), "23503", "a raw foreign-key error leaked: %v", perr)
		assert.Contains(t, perr.Error(), "changed while the list was being checked", "refused in words: %v", perr)
	case <-time.After(30 * time.Second):
		t.Fatal("the upload never returned")
	}
}
