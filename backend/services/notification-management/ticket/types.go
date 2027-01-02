// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package ticket builds service desk requests and interprets bounded replies.
package ticket

import "time"

type State string

const (
	New        State = "NEW"
	InProgress State = "IN_PROGRESS"
	OnHold     State = "ON_HOLD"
	Done       State = "DONE"
	Cancelled  State = "CANCELLED"
	Other      State = "OTHER"
)

type Ticket struct {
	ExternalKey string
	ID          string
	Number      string
	URL         string
	Status      State
	StatusLabel string
	UpdatedAt   time.Time
}

// ID is empty until the desk's record is known.
type Reference struct {
	Key string
	ID  string
}

type Create struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
	Alarm       Alarm  `json:"alarm"`
	Device      Device `json:"device"`
	Link        string `json:"link"`
}

type Alarm struct {
	Token    string    `json:"token"`
	Key      string    `json:"key"`
	RaisedAt time.Time `json:"raisedAt"`
}

type Device struct {
	Token string `json:"token"`
	Name  string `json:"name"`
}

type Outcome uint8

const (
	Unclear Outcome = iota
	Found
	SurelyAbsent
	Refused
	WrongRecord
)

type Result struct {
	Outcome Outcome
	Tickets []Ticket
}

// Request binds the reader to the identities and address used to build the call.
type Request struct {
	Method   string
	URL      string
	Body     []byte
	origin   string
	expected map[string]string
	batch    bool
}
