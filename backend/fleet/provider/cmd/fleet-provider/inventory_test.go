// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestInventoryDispatch(t *testing.T) {
	t.Setenv("DC_PROVIDER_MODE", "inventory")
	t.Setenv("DC_PROVIDER_DB_DSN_FILE", t.TempDir()+"/dsn")
	require.NoError(t, os.WriteFile(os.Getenv("DC_PROVIDER_DB_DSN_FILE"), []byte("mounted\n"), 0600))
	db := new(gorm.DB)
	r := serverRuntime{open: func(dsn string) (*gorm.DB, func(), error) {
		require.Equal(t, "mounted", dsn)
		return db, func() {}, nil
	}}
	require.ErrorContains(t, serve(r), "observer verifier required")
	r.verifyObserver = func(_ context.Context, pool *gorm.DB) error {
		require.Same(t, db, pool)
		return errors.New("wrong login")
	}
	require.ErrorContains(t, inventoryRevision(t.Context(), os.DirFS(t.TempDir()), r, pollInventory), "observer database unverified")
}

func inventoryDatabase(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, db.Exec(`CREATE TABLE provider_clusters(project_id text,id text,registered_enrollment_uid text,
		registration_state text,registration_generation text,current_enrollment_uid text,enrollment_verified bool,
		connected bool,checked_at datetime,executor text)`).Error)
	require.NoError(t, db.Exec("INSERT INTO provider_clusters(project_id,id,registered_enrollment_uid,registration_state,registration_generation,connected) VALUES ('first','east','uid','active','old',true)").Error)
	return db
}

// The clock went back after the last observation, so the end of the credential
// is recorded at an earlier time than that observation.
func TestInventoryEndAfterClockStep(t *testing.T) {
	db := inventoryDatabase(t)
	last := time.Now().Add(time.Minute).UTC()
	require.NoError(t, db.Exec("UPDATE provider_clusters SET checked_at = ?", last).Error)
	ended := credential{Project: "first", ID: "east", UID: "uid", Generation: "replaced", Expires: time.Now().Add(-time.Second)}
	connected := func() (value bool) {
		pollInventory(t.Context(), db, ended)
		require.NoError(t, db.Raw("SELECT connected FROM provider_clusters WHERE checked_at = ?", last).Row().Scan(&value))
		return value
	}
	require.True(t, connected(), "a replaced credential disconnected its successor")
	ended.Generation = "old"
	require.False(t, connected(), "the cluster stayed connected without a credential")
}

type blockingReader struct {
	client.Reader
	active, peak *atomic.Int32
	release      chan struct{}
}

func (r blockingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	n := r.active.Add(1)
	defer r.active.Add(-1)
	for old := r.peak.Load(); n > old && !r.peak.CompareAndSwap(old, n); old = r.peak.Load() {
	}
	<-r.release
	return errors.New("no answer")
}

func TestInventoryReadsAreBounded(t *testing.T) {
	db := inventoryDatabase(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var active, peak atomic.Int32
	release := make(chan struct{})
	var group sync.WaitGroup
	for range 3 * cap(readSlots) {
		group.Go(func() {
			pollInventory(ctx, db, credential{Project: "first", ID: "none", UID: "uid", Generation: "old",
				Expires: time.Now().Add(time.Hour), Reader: blockingReader{active: &active, peak: &peak, release: release}})
		})
	}
	require.Eventually(t, func() bool { return int(active.Load()) >= cap(readSlots) }, 5*time.Second, time.Millisecond)
	require.Never(t, func() bool { return int(peak.Load()) > cap(readSlots) }, 50*time.Millisecond, time.Millisecond, "a reader went past the bound")
	cancel()
	close(release)
	group.Wait()
	require.Empty(t, readSlots, "a slot was not given back")
}

func TestInventoryPoolBound(t *testing.T) {
	config, err := pgx.ParseConfig("host=127.0.0.1 dbname=fleet user=reader sslmode=disable")
	require.NoError(t, err)
	for mode, want := range map[string]int{"inventory": cap(readSlots) + 1, "": 0} {
		t.Setenv("DC_PROVIDER_MODE", mode)
		pool := newFleetPool(*config)
		require.Equal(t, want, pool.Stats().MaxOpenConnections)
		require.NoError(t, pool.Close())
	}
}

func TestInventoryNoUsage(t *testing.T) {
	db := inventoryDatabase(t)
	synctest.Test(t, func(t *testing.T) {
		queries := 0
		require.NoError(t, db.Callback().Row().Before("gorm:row").Register("usage", func(*gorm.DB) { queries++ }))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			pollInventory(ctx, db, credential{Project: "first", ID: "east", UID: "uid", Generation: "old",
				Expires: time.Now().Add(2 * pollInterval), Reader: fake.NewClientBuilder().Build()})
		}()
		time.Sleep(2 * pollInterval)
		synctest.Wait()
		require.Zero(t, queries, "usage collection queried the instance directory")
		select {
		case <-finished:
		default:
			t.Fatal("expired worker still polling")
		}
		var expired bool
		require.NoError(t, db.Raw("SELECT NOT connected AND checked_at = ? FROM provider_clusters", time.Now().UTC()).Scan(&expired).Error)
		require.True(t, expired)
	})
}

type replacedReader struct {
	client.Reader
	lists int
}

func (r *replacedReader) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	obj.SetUID("replacement")
	obj.SetResourceVersion("1")
	return nil
}

func (r *replacedReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	r.lists++
	return nil
}

func TestInventoryStopsOnReplacedEnrollment(t *testing.T) {
	db := inventoryDatabase(t)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reader, finished := &replacedReader{}, make(chan struct{})
		go func() {
			defer close(finished)
			pollInventory(ctx, db, credential{Project: "first", ID: "east", UID: "uid", Generation: "old",
				Expires: time.Now().Add(time.Hour), Reader: reader})
		}()
		time.Sleep(2 * pollInterval)
		synctest.Wait()
		select {
		case <-finished:
		default:
			t.Error("the worker still polls a cluster that was enrolled again")
		}
		require.Zero(t, reader.lists, "the replacement's instances were listed")
		var recorded bool
		require.NoError(t, db.Raw("SELECT NOT connected AND checked_at IS NOT NULL FROM provider_clusters").Scan(&recorded).Error)
		require.True(t, recorded)
	})
}

func credentialFor(t *testing.T, s *httptest.Server) credential {
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	data, err := clientcmd.Write(provider.ReaderConfig(s.URL, ca, t.Name()))
	require.NoError(t, err)
	return credential{Project: "first", ID: "east", UID: "uid", Intent: "request", Generation: "old", Expires: time.Now().Add(time.Hour), Kubeconfig: data}
}

func observerRuntime(t *testing.T) serverRuntime {
	t.Helper()
	file := t.TempDir() + "/dsn"
	t.Setenv("DC_PROVIDER_DB_DSN_FILE", file)
	require.NoError(t, os.WriteFile(file, []byte("first"), 0600))
	return serverRuntime{
		open:           func(string) (*gorm.DB, func(), error) { return new(gorm.DB), func() {}, nil },
		verifyObserver: func(context.Context, *gorm.DB) error { return nil },
	}
}

func TestInventoryRetriesMalformedBundle(t *testing.T) {
	r := observerRuntime(t)
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"..data": {Mode: fs.ModeSymlink, Data: []byte("bad")}, "other": {Mode: fs.ModeDir}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- watchInventory(ctx, files, r, func(context.Context, *gorm.DB, credential) { panic("unvalidated reader") })
		}()
		time.Sleep(2 * pollInterval)
		synctest.Wait()
		require.Empty(t, done, "malformed bundle ended the process")
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestInventoryBadEntryStopsOneCluster(t *testing.T) {
	r := observerRuntime(t)
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	good, err := json.Marshal(credentialFor(t, server))
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"..data": {Mode: fs.ModeSymlink, Data: []byte("one")}, "one/east": {Data: good},
			"one/damaged": {Data: []byte("broken")}, "one/west": {Data: good}} // west holds the entry of east
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started := make(chan string, 3)
		go watchInventory(ctx, files, r, func(ctx context.Context, _ *gorm.DB, e credential) {
			started <- e.ID
			<-ctx.Done()
		})
		synctest.Wait()
		require.Len(t, started, 1)
		require.Equal(t, "east", <-started)
	})
}

func TestInventoryReconnects(t *testing.T) {
	r := observerRuntime(t)
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"..data": {Mode: fs.ModeSymlink, Data: []byte("ok")}, "ok": {Mode: fs.ModeDir}}
		checks, closed := 0, 0
		r.open = func(string) (*gorm.DB, func(), error) {
			return new(gorm.DB), func() { closed++ }, nil
		}
		r.verifyObserver = func(context.Context, *gorm.DB) error {
			checks++
			if checks == 2 {
				return errors.New("connection lost")
			}
			return nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go watchInventory(ctx, files, r, pollInventory)
		time.Sleep(2 * pollInterval)
		synctest.Wait()
		require.Equal(t, 3, checks)
		require.Equal(t, 1, closed)
	})
}

func TestInventoryParallelReplacement(t *testing.T) {
	r := observerRuntime(t)
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"..data": {Mode: fs.ModeSymlink, Data: []byte("one")}, "empty": {Mode: fs.ModeDir}}
		entry := credentialFor(t, server)
		put := func(dir, id string) {
			entry.ID = id
			data, err := json.Marshal(entry)
			require.NoError(t, err)
			files[dir+"/"+id] = &fstest.MapFile{Data: data}
		}
		put("one", "east")
		put("one", "west")
		entry.Generation = "next"
		put("two", "east")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started := make(chan string, 4)
		stopped := make(chan string, 4)
		var opened, closed, verified []string
		r.open = func(dsn string) (*gorm.DB, func(), error) {
			opened = append(opened, dsn)
			return new(gorm.DB), func() { closed = append(closed, dsn) }, nil
		}
		r.verifyObserver = func(context.Context, *gorm.DB) error {
			verified = append(verified, opened[len(opened)-1])
			return nil
		}
		go watchInventory(ctx, files, r, func(ctx context.Context, db *gorm.DB, e credential) {
			started <- e.ID + e.Generation
			<-ctx.Done()
			stopped <- e.ID
		})
		synctest.Wait()
		require.Len(t, started, 2, "blocked reader stalled its peer")
		require.NoError(t, os.WriteFile(os.Getenv("DC_PROVIDER_DB_DSN_FILE"), []byte("renewed"), 0600))
		files["..data"].Data = []byte("two")
		time.Sleep(pollInterval)
		synctest.Wait()
		require.Len(t, stopped, 2)
		require.Equal(t, []string{"first", "renewed"}, opened)
		require.Equal(t, opened, verified)
		require.Equal(t, []string{"first"}, closed)
		require.Len(t, started, 3)
		require.ElementsMatch(t, []string{"eastold", "westold", "eastnext"}, []string{<-started, <-started, <-started})
		files["..data"].Data = []byte("empty")
		time.Sleep(pollInterval)
		synctest.Wait()
		require.Len(t, stopped, 3)
		require.Empty(t, started)
		files["empty/east"] = &fstest.MapFile{Data: append([]byte(`{"Operate":true,`), files["two/east"].Data[1:]...)}
		entries, err := inventorySnapshot(files, "empty")
		require.NoError(t, err)
		require.Empty(t, entries, "an entry with an unknown field was accepted")
	})
}
