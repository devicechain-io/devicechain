// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Pattern: keep a standalone JetStream store across worker restarts
// Use: StartJetStream
// Replaces: local embedded broker setup and store teardown code
// Example: backend/services/device-management/processor/resolved_envelope_cluster_test.go checks resolved sends against a retained broker stream
// Not for: replicated stream and route fault tests, which use StartJetStreamCluster
package test

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"
)

// StartJetStream runs a standalone JetStream server with an isolated store.
func StartJetStream(t testing.TB) *natsserver.Server {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second), "embedded nats server not ready")
	t.Cleanup(srv.Shutdown)
	return srv
}

// JetStreamStoreDir returns an empty directory for an embedded nats-server's JetStream
// store, removed when tb finishes. Use it wherever a test would have written
// StoreDir: t.TempDir(), or put a store_dir in a server config file.
//
// 🔴 t.TempDir() ALONE IS NOT SAFE FOR A JETSTREAM STORE. The server writes a consumer's
// state from a flusher goroutine that Shutdown does not wait for, so a write can land in
// obs/<consumer>/ after Shutdown has returned. TempDir's cleanup removes the tree once —
// off Windows it retries nothing — and a file created between its unlink pass and its
// rmdir fails the test with "unlinkat …/obs/<consumer>: directory not empty", in a test
// that passed. WaitForShutdown does not help: Shutdown closes the channel it waits on as
// its own last statement, so called after Shutdown it returns at once.
//
// This removes the store first, retrying while a directory in it was not empty. The
// retry terminates: the flusher writes files but never creates a directory, so once the
// tree is gone its next write fails and it stops.
//
// Call it before the server's Shutdown is registered with tb.Cleanup (cleanups run last
// in, first out), or shut the server down in the test body — the ordering t.TempDir()
// already needed.
func JetStreamStoreDir(tb testing.TB) string {
	tb.Helper()
	// Built on TempDir, so the store keeps Go's per-test naming and location and is
	// still swept by TempDir's own cleanup, which runs after this one and finds nothing.
	dir := tb.TempDir()
	tb.Cleanup(func() {
		if err := RemoveJetStreamStoreDir(dir); err != nil {
			tb.Errorf("remove JetStream store dir %s: %v", dir, err)
		}
	})
	return dir
}

// JetStreamMemoryStoreDir is JetStreamStoreDir on a memory-backed filesystem where the
// machine has one (a tmpfs /dev/shm on Linux with memoryStoreMinFree free), and exactly
// JetStreamStoreDir where it does not. Both cluster fixtures put every server's store here.
//
// 🔴 A CLUSTERED SERVER'S RAFT LAYER FSYNCS, AND ON A SLOW DISK THAT IS THE WHOLE TEST.
// nats-server writes a raft group's term and vote, its peer state and every snapshot with
// an fsync (writeFileWithSync in its raft.go), whatever the server's sync settings. Placing
// one R3 stream creates three groups and fsyncs on every server; an election fsyncs too.
// A CI runner's disk is shared and sometimes throttled: on one merge-group run the cache
// restore that takes 8 s took 4 min, a 182-byte meta snapshot took 2 s to install, and for
// several minutes clusters could not place a stream within the fixture's whole forming
// budget, or started their services past their own deadlines. The tests assert placement,
// leadership and delivery, never durability, so the store is kept off the disk. A tmpfs
// fsync returns at once and nothing in the server's behaviour depends on it: a store
// survives a server restart in-process exactly as it would on disk.
//
// A store here is reserved against the server's JetStreamMaxStore, which by default is 75%
// of the free space under it, now a tmpfs: set JetStreamMaxStore as that constant's doc
// says for any server that creates the platform's streams.
func JetStreamMemoryStoreDir(tb testing.TB) string {
	tb.Helper()
	root := memoryStoreRoot()
	if root == "" {
		return JetStreamStoreDir(tb)
	}
	dir, err := os.MkdirTemp(root, "dctest-js-")
	if err != nil {
		tb.Fatalf("make a JetStream store under %s: %v", root, err)
	}
	// No TempDir sweep follows this one, so its Errorf is the only report of a store left
	// behind in memory.
	tb.Cleanup(func() {
		if err := RemoveJetStreamStoreDir(dir); err != nil {
			tb.Errorf("remove JetStream store dir %s: %v", dir, err)
		}
	})
	return dir
}

// memoryStoreMinFree is the free space a memory-backed filesystem needs before a store is
// put on it. A container's default /dev/shm (64 MiB) is below it, and is left alone: a
// store that filled it would fail its writes, which the disk never does to these tests.
const memoryStoreMinFree = 1 << 30

// RemoveJetStreamStoreDir removes an embedded server's JetStream store directory,
// retrying while the server's consumer flusher can still land a write in it (see
// JetStreamStoreDir). It is the removal JetStreamStoreDir registers, for a store that
// outlives any single test — one server shared by a whole test binary, shut down from
// TestMain where there is no testing.TB to hand. Call it after the server's Shutdown.
func RemoveJetStreamStoreDir(dir string) error {
	return removeStoreDir(dir, os.RemoveAll, storeDirRemovalBudget, time.Sleep)
}

// JetStreamMaxStore is the JetStream file-store ceiling for a test broker that creates
// the platform's streams. Pass it as natsserver.Options.JetStreamMaxStore.
//
// 🔴 LEAVE IT UNSET AND THE BROKER'S CEILING IS THE RUNNER'S FREE DISK. The server
// defaults the store to 75% of the free space under StoreDir, and JetStream reserves every
// stream's MaxBytes UP FRONT, so creating all of streams.All at the default ceilings
// (about 9.5 GiB: 1 GiB per Hot stream, 128 MiB per Cold one) needs a disk with ~13 GiB
// free at that instant. CI's runner has little more than that and the other modules'
// tests share it, so a run that started a few GiB short failed every stream-creating
// test with "insufficient storage resources available" after the 30-attempt retry: 58 s,
// three tests, no relation to the change under test.
//
// The reservation is accounting, not allocation: nothing is written until a message is,
// and these tests write kilobytes. So the ceiling is a fixed number well above the sum
// instead of a measurement of the machine.
const JetStreamMaxStore int64 = 64 << 30

// storeDirRemovalBudget bounds the retry. A consumer's flush is one small file write,
// and the server makes at most one after its consumers have been stopped.
const storeDirRemovalBudget = 5 * time.Second

// storeDirRemovalStep is the pause between attempts.
const storeDirRemovalStep = 10 * time.Millisecond

// removeStoreDir removes dir, retrying only while the failure is a directory that was
// not empty when rmdir reached it (POSIX allows either ENOTEMPTY or EEXIST for that).
// Any other error is returned at once, and the last error is returned when the budget
// is spent, so JetStreamStoreDir fails the test naming the store. That Errorf is not the
// only line of defence: TempDir's own cleanup runs after it and would report a store
// still on disk too, as a plain removal failure. Nothing tests the Errorf for that
// reason; it is there to say which directory and why.
//
// The budget is counted in the pauses taken rather than in wall-clock time, so a test
// can drive it with a fake sleep and get the same answer on any machine.
func removeStoreDir(dir string, remove func(string) error, budget time.Duration, sleep func(time.Duration)) error {
	var waited time.Duration
	for {
		err := remove(dir)
		if err == nil || !(errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST)) {
			return err
		}
		if waited >= budget {
			return err
		}
		sleep(storeDirRemovalStep)
		waited += storeDirRemovalStep
	}
}
