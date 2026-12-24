// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
)

// publisherPod plays the kubelet for one pod: a volume that outlives its
// containers, and one new termination file for each container.
type publisherPod struct {
	t                *testing.T
	volume, messages string
	shown            string // the termination message of the container that ended last
}

func newPublisherPod(t *testing.T) *publisherPod {
	return &publisherPod{t: t, volume: t.TempDir(), messages: filepath.Join(t.TempDir(), "log")}
}

// mount points NewOwner at this pod's files.
func (p *publisherPod) mount() {
	dir, termination := publisherKeyDir, publisherTermination
	p.t.Cleanup(func() { publisherKeyDir, publisherTermination = dir, termination })
	publisherKeyDir, publisherTermination = p.volume, p.messages
}

// run starts a container, lets it record its key, and ends it. The status then
// shows what it left.
func (p *publisherPod) run(key string) (previous string, accepted bool) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(p.messages, nil, 0o666))
	previous, err := recordPublisherKey(p.volume, p.messages, key)
	accepted = err == nil && previous == p.shown
	left, _ := os.ReadFile(p.messages)
	p.shown = string(left)
	return previous, accepted
}

func publisherKeys() (a, b, c, d string) {
	return strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
}

func TestPublisherKeyFollowsEachRestart(t *testing.T) {
	p := newPublisherPod(t)
	a, b, c, _ := publisherKeys()
	for _, step := range []struct{ key, previous string }{{a, ""}, {b, a}, {c, b}} {
		previous, accepted := p.run(step.key)
		require.Equal(t, step.previous, previous)
		require.True(t, accepted)
		require.Equal(t, step.key, p.shown)
	}
}

// A crash after any step costs at most one more restart. The next process never
// expects what an older status shows.
func TestPublisherKeyCrashBetweenSteps(t *testing.T) {
	a, b, c, d := publisherKeys()
	for name, crash := range map[string]struct {
		leave func(*testing.T, *publisherPod)
		next  string // what the process after the crash reads
	}{
		"before any write": {func(*testing.T, *publisherPod) {}, a},
		"before the rename": {func(t *testing.T, p *publisherPod) {
			require.NoError(t, os.WriteFile(filepath.Join(p.volume, "key.new"), []byte(b[:20]), 0o600))
		}, a},
		"between the writes": {func(t *testing.T, p *publisherPod) {
			// The real order: a termination file that cannot be opened stops it there.
			_, err := recordPublisherKey(p.volume, filepath.Join(p.volume, "absent"), b)
			require.ErrorIs(t, err, os.ErrNotExist)
			require.NoFileExists(t, filepath.Join(p.volume, "absent"), "a file made here never reaches the status")
		}, b},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPublisherPod(t)
			_, accepted := p.run(a)
			require.True(t, accepted)
			lagging := p.shown // a status that still shows the crashed container running
			crash.leave(t, p)
			p.shown = "" // it left no message
			previous, accepted := p.run(c)
			require.Equal(t, crash.next, previous)
			require.False(t, accepted, "the crashed container cannot be confirmed as the previous one")
			if name == "between the writes" {
				require.NotEqual(t, lagging, previous, "the crashed container's ID was accepted for the next process")
			}
			previous, accepted = p.run(d)
			require.Equal(t, c, previous)
			require.True(t, accepted, "one more restart must clear it")
		})
	}
}

func TestPublisherKeyFaultsRefuseRegistration(t *testing.T) {
	a, b, c, _ := publisherKeys()
	t.Run("unreadable previous key", func(t *testing.T) {
		p := newPublisherPod(t)
		require.NoError(t, os.WriteFile(filepath.Join(p.volume, "key"), []byte("short"), 0o600))
		require.NoError(t, os.WriteFile(p.messages, nil, 0o666))
		_, err := recordPublisherKey(p.volume, p.messages, a)
		require.ErrorContains(t, err, "does not hold a key ID")
		p.shown = a
		previous, accepted := p.run(b)
		require.Equal(t, a, previous)
		require.True(t, accepted, "a damaged file must not block every later process")
	})
	t.Run("no volume", func(t *testing.T) {
		p := newPublisherPod(t)
		require.NoError(t, os.WriteFile(p.messages, nil, 0o666))
		_, err := recordPublisherKey(filepath.Join(p.volume, "absent"), p.messages, c)
		require.Error(t, err)
		left, err := os.ReadFile(p.messages)
		require.NoError(t, err)
		require.Empty(t, left, "the volume comes first")
	})
}

// The process records its key when it makes it, before it can register.
func TestNewOwnerRecordsThePublisherKey(t *testing.T) {
	p := newPublisherPod(t)
	p.mount()
	owner := func(pod, area string) *OwnerProcess {
		t.Setenv("DC_OWNER_POD_NAME", pod)
		return NewOwner(&core.Microservice{InstanceId: "acme", FunctionalArea: area}, area)
	}
	key := filepath.Join(p.volume, "key")

	// The volume and the termination file are absent for these two in the chart.
	require.NoError(t, owner("", CommandDelivery).recordErr)
	require.NoError(t, owner("pod", DeviceManagement).recordErr)
	require.NoFileExists(t, key)
	require.NoFileExists(t, p.messages)

	require.NoError(t, os.WriteFile(p.messages, nil, 0o666))
	first := owner("pod", CommandDelivery)
	require.NoError(t, first.recordErr)
	require.Empty(t, first.previous)
	left, err := os.ReadFile(p.messages)
	require.NoError(t, err)
	require.Equal(t, first.KeyID(), string(left))
	second := owner("pod", CommandDelivery)
	require.Equal(t, first.KeyID(), second.previous)

	require.NoError(t, os.Remove(p.messages))
	third := owner("pod", CommandDelivery)
	require.Error(t, third.recordErr)
	third.hello.PodUID = "uid"
	ms := &core.Microservice{FunctionalArea: CommandDelivery, BrokerBootID: third.KeyID()}
	ms.InstanceConfiguration.Infrastructure.Nats.Port = 4222
	_, err = third.PinPublisher(t.Context(), ms, "pod", "uid", "node")
	require.ErrorIs(t, err, third.recordErr, "a process that left no key must not register")
}
