// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package fleet is the home of the fleet manager's data model and the exclusion protocol that
// guards each fleet cluster's single writer. It is a different instance type from the tenant
// areas under backend/services: the fleet database is scoped to provider projects and clusters.
//
// Package provider serves the read-only Provider Preview API for Instance inventory,
// adoption planning and capability discovery.
package fleet
