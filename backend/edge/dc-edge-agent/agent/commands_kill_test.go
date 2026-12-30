// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// The tests in this file kill a real agent process (SIGKILL) and go on with its real store.

const (
	killCloudEnv = "DC_EDGE_KILL_CLOUD"
	killStoreEnv = "DC_EDGE_KILL_STORE"
	killModeEnv  = "DC_EDGE_KILL_MODE"
)

// TestAgentProcess is the process the tests below start and kill; on its own it does nothing.
// By mode its local side says that nothing was sent ("hold") or that the device has the command
// ("deliver"). The hand-over file is what the test waits for before it kills the process.
func TestAgentProcess(t *testing.T) {
	store := os.Getenv(killStoreEnv)
	if store == "" {
		return // an ordinary run; the tests below start this process and fail without it
	}
	a := newAgent(t, cmdConfigNoListener(os.Getenv(killCloudEnv), store), func(a *Agent) {
		a.cmdAckWaitOverride = 3 * time.Second // as cmdRig's agents, which take over the store
		handedOver := func() error { return os.WriteFile(handedOverFile(store), nil, 0o600) }
		a.adapterOverride = &fakeAdapter{fn: func(_ int, _ string, env []byte) error {
			if os.Getenv(killModeEnv) != "hold" {
				return handedOver()
			}
			// The file waits until the command is back in the queue. A kill before that finds it still
			// being handed over, which the next start reports as unknown instead of trying it again.
			var cmd commandEnvelope
			if err := json.Unmarshal(env, &cmd); err != nil {
				return err
			}
			a.cmd.setTold(cmd.Token, false) // no second hand-over in this process
			go func() {
				for {
					if le, _, err := a.cmd.get(cmd.Token); err == nil && le.State == stAccepted {
						_ = handedOver()
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}()
			return errNotSubmitted
		}}
	})
	_ = a.Run(context.Background())
}

func handedOverFile(store string) string { return filepath.Clean(store) + ".handed-over" }

// killedAgent runs an agent process on its own store, gives it one command, waits until the
// command came to the hand-over, and kills the process. It returns the store and its identity.
func (r *cmdRig) killedAgent(mode, env string) (store, storeID string) {
	r.t.Helper()
	store = dctest.JetStreamStoreDir(r.t)
	reports := make(chan []byte, 16)
	sub := mqttConnect(r.t, r.cloudAddr, "cloud-kill-reports")
	if err := messaging.SubscribeMqttConfirmed(sub, "test/tenant1/device-reports/gw1", 1,
		func(_ mqtt.Client, m mqtt.Message) { reports <- m.Payload() }, 5*time.Second); err != nil {
		r.t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentProcess$")
	cmd.Env = append(os.Environ(), killCloudEnv+"="+r.cloudAddr, killStoreEnv+"="+store, killModeEnv+"="+mode)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); _ = os.Remove(handedOverFile(store)) })
	// The first report comes before the agent listens for commands; the one marked connected after.
	timeout := time.After(30 * time.Second)
	for listening := false; !listening; {
		select {
		case body := <-reports:
			var rep struct {
				Agent struct {
					StoreID   string
					Connected bool
				}
			}
			if err := json.Unmarshal(body, &rep); err != nil {
				r.t.Fatal(err)
			}
			storeID, listening = rep.Agent.StoreID, rep.Agent.Connected
		case <-timeout:
			r.t.Fatal("the agent process did not report that it is connected")
		}
	}
	sub.Disconnect(100)
	r.publish("dev1", []byte(strings.ReplaceAll(env, "STORE", storeID)))
	waitUntil(r.t, 15*time.Second, func() bool { _, err := os.Stat(handedOverFile(store)); return err == nil })
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return store, storeID
}

// cloudOnly is a rig with no agent yet.
func cloudOnly(t *testing.T) *cmdRig {
	t.Helper()
	r := &cmdRig{t: t, cloudAddr: fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))}
	r.cloud = mqttConnect(t, r.cloudAddr, "cloud-pub")
	r.subscribeResponses()
	return r
}

func platformEnvelope(token, nonce, store, incarnation, extra string) string {
	return string(cmdEnvelope(token, "dev1", nonce, fmt.Sprintf(`,"storeId":%q,"deviceIncarnation":%q%s`, store, incarnation, extra)))
}

const repeated = `,"repeated":true`

// GUARD: kills handing over a stored command after a power cut without asking the platform.
func TestAStoredCommandWaitsForThePlatformAfterAKill(t *testing.T) {
	r := cloudOnly(t)
	var id string
	r.storeDir, id = r.killedAgent("hold", platformEnvelope("cmd-1", "n1", "STORE", "5", ""))
	fa := &fakeAdapter{}
	r.boot(fa, nil)
	// Two more tries of the stored command: the first of them was finished without handing it over.
	tries := func() uint64 {
		info, err := r.a.cmd.inbox.ConsumerInfo()
		if err != nil {
			t.Fatal(err)
		}
		return info.Delivered.Consumer
	}
	before := tries()
	waitUntil(t, 20*time.Second, func() bool { return tries() >= before+2 || fa.count() > 0 })
	if fa.count() != 0 {
		t.Fatal("the stored command was handed over although the platform had not spoken since the restart")
	}
	r.publish("dev1", []byte(platformEnvelope("cmd-1", "n1", id, "5", repeated)))
	waitUntil(t, 15*time.Second, func() bool { return fa.count() == 1 })
	r.waitInboxEmpty()
	if fa.count() != 1 {
		t.Fatalf("handed over %d times", fa.count())
	}
}

// GUARD: kills giving a stored command to another device that was created under the same token.
func TestAStoredCommandIsNotForTheDeviceThatTookTheToken(t *testing.T) {
	r := cloudOnly(t)
	var id string
	r.storeDir, id = r.killedAgent("hold", platformEnvelope("cmd-1", "n1", "STORE", "5", ""))
	fa := &fakeAdapter{}
	r.boot(fa, nil)
	r.publish("dev1", []byte(platformEnvelope("cmd-2", "n2", id, "9", "")))
	waitUntil(t, 15*time.Second, func() bool { return fa.count() > 0 })
	if cr, _ := r.nextResponse(15 * time.Second); cr.CommandToken != "cmd-1" || cr.Reach != reachUnsent {
		t.Errorf("answer = %+v, want cmd-1 UNSENT", cr)
	}
	r.waitInboxEmpty()
	for _, call := range fa.snapshot() {
		if !strings.Contains(call, `"cmd-2"`) {
			t.Errorf("handed over %s", call)
		}
	}
}

// GUARD: kills a second agent under the same identity, or a box with a new store, acting on a
// command the first one was given and may have carried out.
func TestAnAgentRefusesACommandGivenToAnotherStore(t *testing.T) {
	r := cloudOnly(t)
	_, first := r.killedAgent("deliver", platformEnvelope("cmd-1", "n1", "STORE", "5", ""))
	r.storeDir = dctest.JetStreamStoreDir(t)
	fa := &fakeAdapter{}
	r.boot(fa, nil)
	r.publish("dev1", []byte(platformEnvelope("cmd-1", "n1", first, "5", repeated)))
	r.noResponse(3 * time.Second)
	if fa.count() != 0 {
		t.Fatal("a second agent handed over a command the first one already had")
	}
	// Its own commands are not affected.
	r.publish("dev1", []byte(platformEnvelope("cmd-2", "n2", r.storeID(), "5", "")))
	waitUntil(t, 15*time.Second, func() bool { return fa.count() == 1 })
}

// GUARD: kills acting again when the platform repeats a dispatch to an agent that was killed after it
// handed the command over. Only the record on disk can say that it did.
func TestARepeatAfterAKillDoesNotActAgain(t *testing.T) {
	r := cloudOnly(t)
	var id string
	r.storeDir, id = r.killedAgent("deliver", platformEnvelope("cmd-1", "n1", "STORE", "5", ""))
	fa := &fakeAdapter{}
	r.boot(fa, nil)
	r.publish("dev1", []byte(platformEnvelope("cmd-1", "n1", id, "5", repeated)))
	waitUntil(t, 15*time.Second, func() bool { return r.a.cmd.duplicates.Load() >= 1 })
	// A command given after the repeat is handed over, so the repeat had its turn.
	r.publish("dev1", []byte(platformEnvelope("cmd-2", "n2", id, "5", "")))
	waitUntil(t, 15*time.Second, func() bool { return fa.count() > 0 })
	r.waitInboxEmpty()
	if calls := fa.snapshot(); len(calls) != 1 || !strings.Contains(calls[0], `"cmd-2"`) {
		t.Fatalf("handed over after the restart: %q, want cmd-2 alone", calls)
	}
}

// GUARD: kills forgetting, over a restart, the answer to a command: the repeat gets that answer again
// and the device is left alone.
func TestARepeatAfterARestartIsAnsweredFromTheRecord(t *testing.T) {
	r := newCmdRig(t, nil, nil)
	child := r.child("dev1")
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	<-r.childGot
	respond(child, t, "dev1", `{"commandToken":"cmd-1","success":true,"dispatchNonce":"n1"}`)
	r.nextResponse(15 * time.Second)
	waitUntil(t, 5*time.Second, func() bool { return r.ledger("cmd-1").State == stAnswered })

	fa := &fakeAdapter{}
	r.restart(fa, nil)
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", repeated))
	if cr, _ := r.nextResponse(15 * time.Second); !cr.Success || cr.CommandToken != "cmd-1" || cr.DispatchNonce != "n1" {
		t.Errorf("answer to the repeat = %+v, want the first answer again", cr)
	}
	r.waitInboxEmpty()
	if fa.count() != 0 {
		t.Fatalf("handed over %d times after the restart", fa.count())
	}
}
