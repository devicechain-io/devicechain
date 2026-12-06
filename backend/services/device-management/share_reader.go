// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/shareaccess"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

// shareReaderServer is the share listener (sharelink.InternalPort): the ownership reader a
// public dashboard share link reads through (Preview). It is a separate server from the public
// one, so no ingress route reaches it, and it answers only dashboard-management's service token
// with share-link:read. It runs whether or not any tenant uses share links: without a link
// nothing asks it anything.
var shareReaderServer *core.HttpServer

// shareReaderPort is the share listener's port: sharelink.InternalPort, which the chart's
// Service targets. A variable only so a test that starts the service binds an ephemeral one.
var shareReaderPort int32 = sharelink.InternalPort

// shareReaderMux registers the ownership reader. A function of its own so a test drives the
// production registration rather than a copy of it.
func shareReaderMux() *http.ServeMux {
	reader := shareaccess.Reader{
		RDB:           Api.RDB,
		MaxFutureSkew: time.Duration(Configuration.MaxEventFutureSkewSeconds) * time.Second,
	}
	mux := http.NewServeMux()
	mux.Handle(sharelink.EligibilityPath, sharelink.Peer(sharelink.ServiceValidator(Microservice.Readiness),
		auth.ShareLinkRead, sharelink.EligibilityDocument, "eligibility", sharelink.EligibilityInput.Valid,
		reader.Eligibility))
	return mux
}

// startShareReader builds the listener and starts it. It is called on every start, never from
// initialize: an HttpServer cannot be restarted after Shutdown.
func startShareReader() error {
	shareReaderServer = core.NewHttpServerForHandler(shareReaderPort, shareReaderMux())
	return shareReaderServer.Start()
}
