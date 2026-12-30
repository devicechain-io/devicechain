// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"gorm.io/gorm"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/json"
)

func serveInventory(ctx context.Context, runtime serverRuntime) error {
	if runtime.verifyObserver == nil {
		return errors.New("fleet observer verifier required")
	}
	raw, err := os.ReadFile(os.Getenv("DC_PROVIDER_DB_DSN_FILE"))
	dsn := strings.TrimSpace(string(raw))
	if err != nil || dsn == "" {
		return errors.New("fleet observer database file unavailable")
	}
	db, closeDB, err := runtime.open(dsn)
	if err != nil {
		return errors.New("opening fleet observer database failed")
	}
	defer closeDB()
	if runtime.verifyObserver(ctx, db) != nil {
		return errors.New("fleet observer database unverified")
	}
	dir := os.Getenv("DC_PROVIDER_READER_DIR")
	if dir == "" {
		return errBundle
	}
	return watchInventory(ctx, os.DirFS(dir), func(ctx context.Context, e credential) {
		pollInventory(ctx, db, e)
	})
}

type credential struct {
	Project, ID, UID, Intent, Generation string
	Expires                              time.Time
	Kubeconfig                           []byte
	reader                               client.Reader
}

var errBundle = errors.New("invalid fleet reader bundle")

func inventorySnapshot(root fs.FS, revision string) ([]credential, error) {
	if !fs.ValidPath(revision) || strings.Contains(revision, "/") || revision == "." {
		return nil, errBundle
	}
	files, err := fs.ReadDir(root, revision)
	if err != nil {
		return nil, errBundle
	}
	var entries []credential
	for _, file := range files {
		data, err := fs.ReadFile(root, revision+"/"+file.Name())
		if err != nil {
			return nil, errBundle
		}
		var e credential
		if issues, err := json.UnmarshalStrict(data, &e); err != nil || len(issues) != 0 ||
			e.ID != file.Name() || e.Project == "" || e.UID == "" || e.Intent == "" || e.Generation == "" || e.Expires.IsZero() {
			return nil, errBundle
		}
		e.reader, err = provider.InventoryReader(e.Kubeconfig)
		if err != nil {
			return nil, errBundle
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Kubelet atomically replaces ..data. Never resolve individual key symlinks
// through it, even when a revision disappears halfway through validation.
func watchInventory(ctx context.Context, root fs.FS, run func(context.Context, credential)) error {
	revision, err := fs.ReadLink(root, "..data")
	for err == nil {
		entries, loadErr := inventorySnapshot(root, revision)
		latest, readErr := fs.ReadLink(root, "..data")
		if readErr != nil {
			return errBundle
		}
		if latest != revision {
			revision = latest
			continue
		}
		if loadErr != nil {
			return loadErr
		}
		workers, stop := context.WithCancel(ctx)
		var group sync.WaitGroup
		for _, entry := range entries {
			group.Go(func() { run(workers, entry) })
		}
		for latest == revision && err == nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(pollInterval):
				latest, err = fs.ReadLink(root, "..data")
			}
		}
		stop()
		group.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		revision = latest
	}
	return errBundle
}

func pollInventory(ctx context.Context, db *gorm.DB, e credential) {
	store := provider.NewPostgresStore(db)
	live, cancel := context.WithDeadline(ctx, e.Expires)
	defer cancel()
	for ctx.Err() == nil {
		at := time.Now()
		var enrollment *dc.ExecutorEnrollment
		var instances *dc.InstanceList
		if live.Err() == nil && at.Before(e.Expires) {
			read, done := context.WithTimeout(live, pollInterval/2)
			enrollment, instances = provider.ReadCluster(read, e.reader)
			done()
		}
		expired := !time.Now().Before(e.Expires) || live.Err() == context.DeadlineExceeded
		if expired {
			at, enrollment, instances = time.Now(), nil, nil
		}
		parent := live
		if expired {
			parent = ctx
		}
		write, done := context.WithTimeout(parent, pollInterval/2)
		err := store.ObserveInventory(write, e.Project, e.ID, e.Generation, e.UID, at.UTC(), enrollment, instances)
		done()
		if err != nil {
			log.Print("recording fleet inventory failed")
		} else if expired {
			return
		}
		select {
		case <-parent.Done():
		case <-time.After(time.Until(at.Add(pollInterval))):
		}
	}
}
