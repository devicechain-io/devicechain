// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/fatih/color"
)

// `dcctl disable-area`: the day-2 inverse of enable-area, for the areas that can be taken out
// without taking their data away.
//
// 🔑 ONLY AN AREA-BOUND AREA CAN BE DISABLED. An area-bound area (auth.IsAreaBoundCaller) keeps its
// rows in a schema of its own, signs in as a database login of its own, mints its tokens through a
// credential of its own, and is served by nothing else; a tenant purge still reads the catalog
// and so still clears its schema while the area is off. Every other area is a part of the
// platform's surface other areas and tenants lean on, and "there is no command that disables an
// area" stays true of it: an enabled area may hold data, and taking it out of the deployment
// would leave that data with nothing serving it.
//
// 🔑 LIKE ENABLE-AREA, IT IS AN UPGRADE THAT DOES NOT MOVE THE VERSION, with the area taken out of
// the declaration's delta. Helm removes what leaves the rendering (the Deployment, the migration
// Job, user-management's mount of the area's mint Secret). What Helm never owned is removed by
// this run afterwards, in a fixed order: retained failed hook Jobs and pods, then the area's
// database login (guarded: it is refused, and nothing is deleted, when the login owns anything),
// then the four Secrets dcctl wrote for the area. The area's schema and rows are never touched,
// so enabling it again brings the same data back.

// disableAreaRefusalNotAreaBound is the reason every area that is not area-bound keeps.
const disableAreaRefusalNotAreaBound = "An enabled area may hold data, and taking it out of the deployment " +
	"would leave that data with nothing serving it. Only an area bound to its own database login and its " +
	"own mint credential can be disabled: its data stays in a schema of its own, which a tenant purge still " +
	"clears, and nothing else depends on it"

// CheckDisableAreaRequest is the part of a disable-area request that can be judged from the
// command line alone: one name, in the catalog, and an area-bound area. A name that is not
// gets today's reason; a typo gets the names that would have been accepted.
func CheckDisableAreaRequest(area string) (string, error) {
	area = strings.TrimSpace(area)
	if area == "" {
		return "", fmt.Errorf("name the functional area to disable")
	}
	if !functionalarea.Known(functionalarea.FunctionalArea(area)) {
		return "", fmt.Errorf("unknown functional area %q. Known areas: %s", area, strings.Join(knownAreaNames(), ", "))
	}
	if !isAreaBound(area) {
		return "", fmt.Errorf("area %s cannot be disabled. %s. Areas that can be: %s",
			area, disableAreaRefusalNotAreaBound, strings.Join(auth.AreaBoundCallerNames(), ", "))
	}
	return area, nil
}

// planAreaRemoval works out the declaration delta a disable-area run records, and whether the
// area was declared there at all.
//
// An area the profile itself deploys cannot leave through the delta, which records only what
// was asked for on top of the profile: taking it out would be changing the instance's profile,
// which is not a day-2 change. It is refused, naming the profile. The delta WITHOUT the area is
// then validated whole, so a set of areas that cannot be deployed without this one is refused,
// with the validation's own reason, before the cluster is read beyond the declaration.
func planAreaRemoval(profile string, delta []string, area string) (newDelta []string, declared bool, err error) {
	base, err := functionalarea.ResolveEnabled(profile, nil)
	if err != nil {
		return nil, false, err
	}
	for _, a := range base {
		if string(a) == area {
			return nil, false, fmt.Errorf("area %s is part of the %q profile this instance was bootstrapped "+
				"with, so it is deployed whether or not it is declared on top of it. disable-area takes out an "+
				"area that was added with enable-area or --enable-area; an area of the profile stays", area, profile)
		}
	}
	for _, a := range delta {
		if strings.TrimSpace(a) == area {
			declared = true
			continue
		}
		newDelta = append(newDelta, a)
	}
	if _, err := ResolveEnabledAreas(profile, newDelta); err != nil {
		return nil, false, fmt.Errorf("the areas that would be left enabled without %s cannot be deployed: %w", area, err)
	}
	return newDelta, declared, nil
}

// applyAreaRemoval settles a disable-area request against the instance's declaration, the way
// applyAreaChange settles an enable: it takes the area out of st.EnableAreas and records what
// changed on st.AreaChange, and it makes the same release refusal.
func applyAreaRemoval(st *State, inst *v1beta1.Instance, requested, provider string) error {
	// The checked name is a NEW variable: on a refusal it is empty, and the message names what
	// was asked for.
	area, err := CheckDisableAreaRequest(requested)
	if err != nil {
		return fmt.Errorf("disabling %q on instance %q: %w", requested, st.Instance, err)
	}
	newDelta, declared, err := planAreaRemoval(st.Profile, st.EnableAreas, area)
	if err != nil {
		return fmt.Errorf("disabling %s on instance %q: %w", area, st.Instance, err)
	}
	if err := refuseForeignAreaChangeRelease(st, provider, "Disabling an area applies", "disable the area"); err != nil {
		return err
	}
	st.EnableAreas = newDelta
	st.AreaChange = &AreaChange{
		Requested: []string{area},
		Removed:   area,
		// 🔴 "NOT DECLARED" IS NOT "NOT RUNNING", for the reason applyAreaChange gives the other
		// way round: the declaration is written BEFORE anything moves, so a disable that died
		// half-way leaves the area undeclared over a release that still renders it. Only a
		// declaration whose last run ended Ready is evidence the release no longer has it.
		Settled: !declared && inst.Annotations[v1beta1.AnnotationPhase] == v1beta1.PhaseReady,
	}
	return nil
}

// sayAreaRemoval is the opening line of a disable-area run.
func sayAreaRemoval(con console, st *State) {
	con.printf("  %s %s\n", color.WhiteString("Disabling:"), color.YellowString(st.AreaChange.Removed))
	con.printf("  %s %s\n", color.WhiteString("Kept:"),
		"its schema and rows in the instance's database, and every tenant's data in them")
}

// sayAreaRemovalDone closes a finished disable-area run with what changed.
func sayAreaRemovalDone(con console, st *State, actions []string) {
	con.printf("  %s %s\n", color.WhiteString("Disabled:"), color.GreenString(st.AreaChange.Removed))
	for _, a := range actions {
		con.printf("    %s\n", a)
	}
	if len(st.EnabledAreas) > 0 {
		con.printf("  %s %s\n", color.WhiteString("Areas now deployed:"), strings.Join(st.EnabledAreas, ", "))
	}
	con.printf("  %s %s\n", color.WhiteString("Enable it again with:"),
		fmt.Sprintf("dcctl enable-area %s %s %s", st.Provider, st.Instance, st.AreaChange.Removed))
}

// sayAreaRemovalSettled is the whole of a disable-area run with nothing to do.
func sayAreaRemovalSettled(con console, area, instance string) {
	con.println(color.HiGreenString("\nNothing to do: %s is not enabled on instance %q, and nothing it left "+
		"outside the release is still there. Nothing was changed.", area, instance))
}
