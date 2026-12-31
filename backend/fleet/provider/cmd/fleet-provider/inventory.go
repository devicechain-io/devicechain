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
)

func serveInventory(ctx context.Context, runtime serverRuntime) error {
	if runtime.verifyObserver == nil {
		return errors.New("fleet observer verifier required")
	}
	return watchInventory(ctx, os.DirFS(os.Getenv("DC_PROVIDER_READER_DIR")), runtime, pollInventory)
}

type credential = provider.ReaderCredential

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
		// One damaged entry stops its own cluster, never the others.
		e, err := provider.DecodeReader(file.Name(), data)
		if err != nil {
			log.Printf("skipping the invalid fleet reader entry %q", file.Name())
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Kubelet atomically replaces ..data. Never resolve individual key symlinks
// through it, even when a revision disappears halfway through validation.
func watchInventory(ctx context.Context, root fs.FS, runtime serverRuntime, run func(context.Context, *gorm.DB, credential)) error {
	for ctx.Err() == nil {
		if err := inventoryRevision(ctx, root, runtime, run); err != nil && ctx.Err() == nil {
			log.Print(err)
			select {
			case <-ctx.Done():
			case <-time.After(pollInterval):
			}
		}
	}
	return ctx.Err()
}

// Own the verified pool for exactly one projection. Join its readers before
// closing it so a new revision can pick up a renewed database password.
func inventoryRevision(ctx context.Context, root fs.FS, runtime serverRuntime, run func(context.Context, *gorm.DB, credential)) error {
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
	revision, err := fs.ReadLink(root, "..data")
	if err != nil {
		return errBundle
	}
	entries, err := inventorySnapshot(root, revision)
	if err != nil {
		return errBundle
	}
	latest, err := fs.ReadLink(root, "..data")
	if err != nil {
		return errBundle
	}
	if latest != revision {
		return nil
	}
	workers, stop := context.WithCancel(ctx)
	var group sync.WaitGroup
	defer group.Wait()
	defer stop()
	for _, entry := range entries {
		group.Go(func() { run(workers, db, entry) })
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
		latest, err := fs.ReadLink(root, "..data")
		if err != nil {
			return errBundle
		}
		if latest != revision {
			return nil
		}
		if runtime.verifyObserver(ctx, db) != nil {
			return errors.New("fleet observer database connection unverified")
		}
	}
}

// readSlots bounds how many clusters are read and stored at once. The container's
// memory limit is chosen for this many answers of the largest accepted size.
var readSlots = make(chan struct{}, 8)

func pollInventory(ctx context.Context, db *gorm.DB, e credential) {
	store := provider.NewPostgresStore(db)
	live, cancel := context.WithDeadline(ctx, e.Expires)
	defer cancel()
	for ctx.Err() == nil {
		select {
		case readSlots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		at := time.Now()
		var enrollment *dc.ExecutorEnrollment
		var instances *dc.InstanceList
		if live.Err() == nil && at.Before(e.Expires) {
			read, done := context.WithTimeout(live, pollInterval/2)
			enrollment, instances = provider.ReadPinnedCluster(read, e.Reader, e.UID)
			done()
		}
		expired := !time.Now().Before(e.Expires) || live.Err() == context.DeadlineExceeded
		parent := live
		if expired {
			parent = ctx
		}
		write, done := context.WithTimeout(parent, pollInterval/2)
		var err error
		if expired {
			at = time.Now()
			err = store.EndInventory(write, e.Project, e.ID, e.Generation, e.UID, at.UTC())
		} else {
			err = store.ObserveInventory(write, e.Project, e.ID, e.Generation, e.UID, at.UTC(), enrollment, instances)
		}
		done()
		<-readSlots
		if err != nil {
			log.Print("recording fleet inventory failed")
		} else if expired {
			return
		} else if enrollment != nil && string(enrollment.UID) != e.UID {
			// The cluster was enrolled again. This credential must not read it.
			log.Printf("stopped reading cluster %q: its enrollment was replaced", e.ID)
			return
		}
		select {
		case <-parent.Done():
		case <-time.After(time.Until(at.Add(pollInterval))):
		}
	}
}
