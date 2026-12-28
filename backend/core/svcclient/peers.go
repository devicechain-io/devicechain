// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"errors"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
)

var ErrPeerNotConfigured = errors.New("peer not configured")

type MissingError struct{ Key string }

func (e MissingError) Error() string        { return e.Key + ": " + ErrPeerNotConfigured.Error() }
func (e MissingError) Is(target error) bool { return target == ErrPeerNotConfigured }

type Peers struct {
	infra config.InfrastructureConfiguration
	area  string
	opts  []Option
}

// NewPeers accepts any non-blank functional area; service ceilings are checked by the repository guard.
func NewPeers(infra config.InfrastructureConfiguration, area string) *Peers {
	if strings.TrimSpace(area) == "" {
		panic("svcclient: blank functional area")
	}
	return &Peers{infra: infra, area: area}
}

// Area is the calling service's token subject and log identity.
func (p *Peers) Area() string { return p.area }

func (p *Peers) Ready() error {
	if err := p.mintReady(); err != nil {
		return err
	}
	if !p.infra.UserManagement.Endpoint().Configured() {
		return MissingError{Key: "infrastructure.userManagement"}
	}
	return nil
}

// BoundMintReady checks a dedicated caller's mint configuration without
// constructing a peer client or accepting a shared credential.
func BoundMintReady(infra config.InfrastructureConfiguration, subject string) error {
	if !auth.IsBoundCaller(subject) {
		return MissingError{Key: "bound caller " + strconv.Quote(subject)}
	}
	return (&Peers{infra: infra, area: subject}).Ready()
}

func (p *Peers) With(opts ...Option) *Peers {
	copy := *p
	copy.opts = append(append([]Option(nil), p.opts...), opts...)
	return &copy
}

// Client preserves New's internal mint address and creates an isolated token cache.
func (p *Peers) Client(authorities ...auth.Authority) *Client {
	grants := make([]string, len(authorities))
	for i, a := range authorities {
		grants[i] = string(a)
	}
	return New(p.infra.UserManagement, p.infra.ServiceAuth.Secret, p.area, grants, p.opts...)
}

type Seam struct {
	Client *Client
	URL    string
}

func (p *Peers) Seam(target config.ServiceEndpoint, authorities ...auth.Authority) (Seam, error) {
	if err := p.Ready(); err != nil {
		return Seam{}, err
	}
	url, err := p.URL(target)
	if err != nil {
		return Seam{}, err
	}
	return Seam{Client: p.Client(authorities...), URL: url}, nil
}
func (p *Peers) UserManagement(authorities ...auth.Authority) (Seam, error) {
	return p.Seam(p.infra.UserManagement.Endpoint(), authorities...)
}

// URL also supports existing sites that construct a client before the mint is ready.
func (p *Peers) URL(target config.ServiceEndpoint) (string, error) {
	if err := p.mintReady(); err != nil {
		return "", err
	}
	if !target.Configured() {
		return "", MissingError{Key: target.Key}
	}
	return target.GraphQLURL(), nil
}

// mintReady checks for the same credential that New uses. Bound callers
// require their own mounted credential even when a shared secret is configured.
func (p *Peers) mintReady() error {
	if _, near := areaBoundNearMiss(p.area); near {
		// Its clients can never mint (New refuses the subject), so it is not ready, whatever
		// secret the configuration holds.
		return MissingError{Key: "functional area " + strconv.Quote(p.area)}
	}
	if auth.IsBoundCaller(p.area) {
		path := auth.AreaMintCredentialFile(areaCredentialDir, p.area)
		if _, err := readAreaCredential(path); err != nil {
			return MissingError{Key: path}
		}
		return nil
	}
	if p.infra.ServiceAuth.Secret == "" {
		return MissingError{Key: "infrastructure.serviceAuth.secret"}
	}
	return nil
}

// NewFleetOTASeam is device-management's peer for the update-management tenant plane. It mints as the
// bound fleet-ota subject with its own mounted credential and asks for exactly the two OTA authorities,
// so the one place that names that subject and grant is here, inside svcclient.
func NewFleetOTASeam(um config.UserManagementConfiguration, url string) Seam {
	return Seam{
		Client: New(um, "", auth.FleetOTACaller, []string{string(auth.OTAEligibilityRead), string(auth.OTAFleetHandoff)}),
		URL:    url,
	}
}

// NewBoardReportSeam is notification-management's peer for user-management's board-report operations
// (core/boardreport). It mints as the bound board-report subject with its own mounted credential and
// asks for report:token alone. URL is the internal listener's root; each operation has a path.
func NewBoardReportSeam(um config.UserManagementConfiguration) Seam {
	return Seam{
		Client: New(um, "", auth.BoardReportCaller, []string{string(auth.ReportToken)}),
		URL:    "http://" + um.InternalAddr(),
	}
}

// NewFleetCommandsSeam is device-management's peer for command-delivery's tenant plane, under the
// bound fleet-commands subject and its single authority.
func NewFleetCommandsSeam(um config.UserManagementConfiguration, url string) Seam {
	return Seam{Client: New(um, "", auth.FleetCommandsCaller, []string{string(auth.CommandFleetHandoff)}), URL: url}
}
