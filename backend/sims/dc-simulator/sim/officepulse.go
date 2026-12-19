// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"time"

	"github.com/rs/zerolog/log"
)

// Officepulse is the smart-office scenario: one building with two floors, eight rooms that each
// report temperature, humidity, CO2 and how many people are in them, an electricity meter and a
// water meter for the whole building. Its board is the one a facilities manager would open on a
// wall display (officepulse_dashboard.go).
//
// 🔑 THE DAY IS COMPRESSED, AND IT IS READ OFF THE WALL CLOCK. One sim day lasts
// officepulseDayLength (24 minutes, so one sim hour is one minute), and the hour of the sim day is
// a pure function of the time of day the reading is taken at. Nothing is counted since the process
// started, so a restart, a second sim process or a replay lands on the same curve at the same
// instant, and "the previous day" a chart compares against is simply the 24 minutes before.
// Harborpulse compresses its day the same way for the same reason: a demo watched for ten minutes
// has to show a whole working day, and the energy and water bars have to have bars to compare.
//
// Every curve is a smooth function of that hour. There is no random walk anywhere, so a reading
// cannot drift out of its plausible range however long the run is, and the few jitters there are
// derive from (seed, device, sim-time bucket), never from a generator that has state.
const (
	OfficepulseDayLength = 24 * time.Minute

	OfficepulseRoomProfile       = "office-room-profile"
	OfficepulseRoomType          = "office-room-sensor"
	OfficepulsePowerProfile      = "office-power-profile"
	OfficepulsePowerMeterType    = "office-power-meter"
	OfficepulseWaterProfile      = "office-water-profile"
	OfficepulseWaterMeterType    = "office-water-meter"
	OfficepulseCustomerType      = "office-workplace-owner"
	OfficepulseCustomer          = "office-fernhill"
	OfficepulseBuildingTypeToken = "office-building"
	OfficepulseFloorTypeToken    = "office-floor"
	OfficepulseBuilding          = "office-fernhill-house"
	OfficepulseFloorGround       = "office-ground-floor"
	OfficepulseFloorFirst        = "office-first-floor"
	OfficepulsePowerMeter        = "office-electricity-meter"
	OfficepulseWaterMeter        = "office-water-meter"

	// The measurements the board reads. Declared once here and used by the profiles, the model and
	// the board builder, so a rename is a compile error rather than an empty card.
	OfficepulseTemperatureKey = "temperature"
	OfficepulseHumidityKey    = "humidity"
	OfficepulseCO2Key         = "co2"
	OfficepulseOccupancyKey   = "occupancy"
	OfficepulsePowerKey       = "power"
	OfficepulseEnergyKey      = "electricity"
	OfficepulseWaterKey       = "water"

	OfficepulseAirRuleToken  = "office-air-quality"
	OfficepulseAirAlarmKey   = "poor-air-quality"
	OfficepulseHotRuleToken  = "office-room-too-hot"
	OfficepulseHotAlarmKey   = "room-too-hot"
	officepulseAirRuleName   = "Officepulse poor air quality"
	officepulseHotRuleName   = "Officepulse room too hot"
	officepulseDayLengthSecs = float64(24 * 60)
)

// The comfort bands. They are the rules' own numbers, so a gauge, a table cell and an alarm cannot
// disagree about where "poor air" or "too hot" starts: the rule raises above the band's start.
const (
	// OfficepulseCO2PoorPPM is where indoor air is poor: above it people stop concentrating, and
	// the rule raises. 800 is where it stops being fresh; 1500 is where a room needs emptying.
	OfficepulseCO2FairPPM     = 800.0
	OfficepulseCO2PoorPPM     = 1000.0
	OfficepulseCO2VeryPoorPPM = 1500.0
	// OfficepulseTooHotC is where a room is too hot to work in, and where the rule raises.
	OfficepulseTooHotC  = 27.0
	OfficepulseWarmC    = 25.0
	OfficepulseCoolC    = 18.0
	officepulseChillC   = 16.0
	officepulseSetbackC = 19.0
	officepulseWorkingC = 21.5
)

type officeKind int

const (
	officeOpen officeKind = iota
	officeReception
	officeMeeting
	officeKitchen
	officeQuiet
)

// officeBlock is one booked stretch in a meeting room: people in the room from `from` to `to` (sim hours).
type officeBlock struct{ from, to, people float64 }

// officeRoom is one room sensor and what happens in the room around it.
type officeRoom struct {
	token, externalId, name, floor string
	kind                           officeKind
	capacity                       int
	// blocks are the bookings of a meeting or quiet room; the other kinds follow the working day.
	blocks []officeBlock
	// ppmPerPerson is how much CO2 each person adds once the air has caught up: a small room fills
	// faster than a large one, which is the whole difference between the rooms.
	ppmPerPerson float64
	// heatPerPerson is the degrees one person adds to a room.
	heatPerPerson float64
	// offsetC is the room's own offset from the building's setpoint (a corner by the door is cooler).
	offsetC float64
	// westGainC is the afternoon sun, at its peak, on a west-facing room, in degrees.
	westGainC float64
}

// officeRooms is the building: four rooms on each floor. Two have a story: Meeting room 3 is booked
// for eleven people on a Thursday all-hands in a room for eight, so its air turns poor mid-afternoon
// and clears when they leave; Open plan B faces west and is too hot through the late afternoon.
func officeRooms() []officeRoom {
	return []officeRoom{
		{token: "office-reception", externalId: "OP-RM-101", name: "Reception", floor: OfficepulseFloorGround,
			kind: officeReception, capacity: 4, ppmPerPerson: 45, heatPerPerson: 0.15, offsetC: -0.7},
		{token: "office-open-plan-a", externalId: "OP-RM-102", name: "Open plan A", floor: OfficepulseFloorGround,
			kind: officeOpen, capacity: 16, ppmPerPerson: 28, heatPerPerson: 0.10, offsetC: 0.1},
		{token: "office-meeting-room-1", externalId: "OP-RM-103", name: "Meeting room 1", floor: OfficepulseFloorGround,
			kind: officeMeeting, capacity: 8, ppmPerPerson: 70, heatPerPerson: 0.30, offsetC: 0.2,
			blocks: []officeBlock{{9.5, 10.5, 6}, {11, 12, 4}, {14, 15.5, 7}}},
		{token: "office-kitchen", externalId: "OP-RM-104", name: "Kitchen", floor: OfficepulseFloorGround,
			kind: officeKitchen, capacity: 8, ppmPerPerson: 40, heatPerPerson: 0.20, offsetC: 0.4},
		{token: "office-open-plan-b", externalId: "OP-RM-201", name: "Open plan B", floor: OfficepulseFloorFirst,
			kind: officeOpen, capacity: 14, ppmPerPerson: 28, heatPerPerson: 0.10, offsetC: 0.2, westGainC: 5.4},
		{token: "office-meeting-room-2", externalId: "OP-RM-202", name: "Meeting room 2", floor: OfficepulseFloorFirst,
			kind: officeMeeting, capacity: 6, ppmPerPerson: 70, heatPerPerson: 0.30, offsetC: 0.0,
			blocks: []officeBlock{{10, 11, 5}, {13.5, 14.5, 4}, {16, 17, 5}}},
		{token: "office-meeting-room-3", externalId: "OP-RM-203", name: "Meeting room 3", floor: OfficepulseFloorFirst,
			kind: officeMeeting, capacity: 8, ppmPerPerson: 85, heatPerPerson: 0.30, offsetC: 0.1,
			blocks: []officeBlock{{9, 10, 3}, {11.5, 12.25, 4}, {14, 16, 11}}},
		{token: "office-quiet-room", externalId: "OP-RM-204", name: "Quiet room", floor: OfficepulseFloorFirst,
			kind: officeQuiet, capacity: 2, ppmPerPerson: 60, heatPerPerson: 0.25, offsetC: -0.2,
			blocks: []officeBlock{{10, 11.25, 1}, {15, 16.5, 2}}},
	}
}

// ---- Pure curves ------------------------------------------------------------------------------

// officeHour is the hour of the sim day, in [0, 24), for a wall-clock instant: the position within the
// current 24 minutes of the epoch. 24 minutes divide a day exactly, so sim midnight falls on a
// wall-clock hour mark every 24 minutes, whatever the zone.
func officeHour(at time.Time) float64 {
	return math.Mod(float64(at.Unix()), officepulseDayLengthSecs) / officepulseDayLengthSecs * 24
}

// officeDay numbers the 24-minute days since the epoch, which keys the jitter so two days differ a little.
func officeDay(at time.Time) int64 { return at.Unix() / int64(officepulseDayLengthSecs) }

// bump is a smooth peak of the given width centred on c.
func bump(h, c, width float64) float64 {
	d := (h - c) / width
	return math.Exp(-d * d)
}

// officeWorkday is 1 through the working day, ramping up from 07:30 and down to 18:30.
func officeWorkday(h float64) float64 { return window(7.5, 9.25, 16.75, 18.5, h) }

// officeNoise is a deterministic jitter in [-amp, amp] for (seed, device, bucket).
func officeNoise(seed int64, token string, bucket int64, amp float64) float64 {
	f := fnv.New64a()
	fmt.Fprintf(f, "%d|%s|%d", seed, token, bucket)
	return amp * (2*float64(f.Sum64()%10001)/10000 - 1)
}

// officeBucket is a five-minute stretch of sim time within a sim day, so a jitter holds for ten
// seconds of wall time instead of changing at every reading.
func officeBucket(at time.Time) int64 {
	return officeDay(at)*1000 + int64(officeHour(at)*12)
}

// officeOccupancyAt is how many people the room holds at sim hour h before the count is rounded.
func officeOccupancyAt(r officeRoom, h float64) float64 {
	capacity := float64(r.capacity)
	var n float64
	switch r.kind {
	case officeOpen:
		lunch := window(11.75, 12.25, 13.0, 13.75, h)
		n = capacity * 0.78 * officeWorkday(h) * (1 - 0.4*lunch)
	case officeReception:
		n = 1.4*window(7.75, 8.5, 17.25, 18.0, h) + 1.5*bump(h, 8.7, 0.5) + 1.2*bump(h, 13.2, 0.6)
	case officeKitchen:
		n = 1.0*officeWorkday(h) + 4.5*bump(h, 12.4, 0.55) + 2.5*bump(h, 9.7, 0.4) + 2.2*bump(h, 15.4, 0.4)
	case officeMeeting, officeQuiet:
		for _, b := range r.blocks {
			n += b.people * window(b.from, b.from+0.2, b.to-0.1, b.to+0.1, h)
		}
	}
	return n
}

// officeLaggedOccupancy is the occupancy the room's AIR remembers: CO2 follows people with a delay,
// so it is read off the last hour's occupancy, weighted to the present.
func officeLaggedOccupancy(r officeRoom, h float64) float64 {
	weights := [...]float64{0.4, 0.3, 0.2, 0.1}
	var n float64
	for i, w := range weights {
		past := math.Mod(h-0.2*float64(i)+24, 24)
		n += w * officeOccupancyAt(r, past)
	}
	return n
}

// officeSetpoint is the building's heating setpoint: set back overnight, pre-heated from 05:30 so
// the rooms are warm when people arrive, set back again from 18:00.
func officeSetpoint(h float64) float64 {
	return officepulseSetbackC + (officepulseWorkingC-officepulseSetbackC)*window(5.5, 7.5, 18.0, 20.5, h)
}

// officeRoomReading is every measurement a room sensor reports at sim hour h.
func officeRoomReading(seed int64, r officeRoom, h float64, bucket int64) map[string]float64 {
	people := math.Round(math.Max(0, officeOccupancyAt(r, h)+officeNoise(seed, r.token, bucket, 0.35)))
	if cap := float64(r.capacity + 4); people > cap {
		people = cap
	}
	exact := officeOccupancyAt(r, h)

	temp := officeSetpoint(h) + r.offsetC + r.heatPerPerson*exact +
		r.westGainC*window(10.5, 14.5, 18.0, 20.5, h) +
		officeNoise(seed, r.token, bucket+7, 0.12)
	if r.kind == officeKitchen {
		temp += 0.8 * window(11.75, 12.25, 13.0, 13.75, h)
	}

	humidity := 47 - 0.9*(temp-21) + 0.35*exact + 3*(1-officeWorkday(h)) + officeNoise(seed, r.token, bucket+13, 0.5)
	humidity = math.Min(65, math.Max(30, humidity))

	co2 := 425 + r.ppmPerPerson*officeLaggedOccupancy(r, h) + officeNoise(seed, r.token, bucket+19, 6)

	return map[string]float64{
		OfficepulseTemperatureKey: round1(temp),
		OfficepulseHumidityKey:    round1(humidity),
		OfficepulseCO2Key:         math.Round(co2),
		OfficepulseOccupancyKey:   people,
	}
}

// officePowerKW is the building's electrical demand: a night base load, the working day on top,
// cooling through the afternoon and the kitchen at lunch.
func officePowerKW(seed int64, h float64, bucket int64) float64 {
	kw := 15.5 + 31*window(5.5, 8.5, 17.5, 21.0, h) + 7.5*window(11.5, 14.0, 17.0, 19.5, h) + 3.5*bump(h, 12.5, 0.8)
	// a day busier or quieter than the one before, so the comparison beside it has something to say
	day := officeNoise(seed, "power-day", bucket/1000, 0.08)
	return kw * (1 + day + officeNoise(seed, OfficepulsePowerMeter, bucket, 0.012))
}

// officeWaterLPH is the building's water draw in litres per hour: washrooms and the kitchen peak
// when people arrive, at lunch and when they leave; the night draw is a few taps and a cistern.
func officeWaterLPH(seed int64, h float64, bucket int64) float64 {
	lph := 22 + 310*bump(h, 8.6, 0.9) + 460*bump(h, 12.6, 0.8) + 240*bump(h, 15.3, 0.9) + 300*bump(h, 17.2, 0.8)
	day := officeNoise(seed, "water-day", bucket/1000, 0.10)
	return lph * (1 + day + officeNoise(seed, OfficepulseWaterMeter, bucket, 0.03))
}

// officeIntervalHours is how much SIM time one reading interval covers, which is what turns a rate
// into the amount used since the last reading: the energy and water measurements are per interval,
// so the bars on the board sum a bucket of them to "used this hour".
func officeIntervalHours(interval time.Duration) float64 {
	return interval.Seconds() / officepulseDayLengthSecs * 24
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// ---- The scenario ---------------------------------------------------------------------------------

type officepulse struct {
	seed int64
	load Load
	// now is the clock, replaced in tests.
	now func() time.Time
}

// NewOfficepulse returns the officepulse reference Sim seeded from the handshake. Prefer NewSim.
func NewOfficepulse(seed int64, load Load) Sim {
	return &officepulse{seed: seed, load: load, now: time.Now}
}

func (s *officepulse) Manifest() SimManifest {
	rooms := officeRooms()
	roomInstances := make([]InstanceSpec, 0, len(rooms))
	for _, r := range rooms {
		roomInstances = append(roomInstances, InstanceSpec{
			Token: r.token, ExternalId: r.externalId, Name: r.name,
			Areas: []string{r.floor, OfficepulseBuilding},
		})
	}
	meter := func(token, externalId, name string) []InstanceSpec {
		return []InstanceSpec{{Token: token, ExternalId: externalId, Name: name}}
	}

	manifest := resize(s.load, SimManifest{
		Name: "officepulse",
		Seed: s.seed,
		// A composed fixture: the board binds named rooms and the two stories above belong to named
		// rooms, which a device-count override could not reproduce.
		FixedTopology: true,
		CustomerTypes: []CustomerTypeSpec{{Token: OfficepulseCustomerType, Name: "Workplace owner"}},
		Customers:     []CustomerSpec{{Token: OfficepulseCustomer, Name: "Fernhill Offices", CustomerTypeToken: OfficepulseCustomerType}},
		AreaTypes: []AreaTypeSpec{
			{Token: OfficepulseBuildingTypeToken, Name: "Building"},
			{Token: OfficepulseFloorTypeToken, Name: "Floor"},
		},
		Areas: []AreaSpec{
			{Token: OfficepulseBuilding, Name: "Fernhill House", AreaTypeToken: OfficepulseBuildingTypeToken},
			{Token: OfficepulseFloorGround, Name: "Ground floor", AreaTypeToken: OfficepulseFloorTypeToken},
			{Token: OfficepulseFloorFirst, Name: "First floor", AreaTypeToken: OfficepulseFloorTypeToken},
		},
		Profiles: []ProfileSpec{
			officepulseRoomProfile(),
			{
				Token: OfficepulsePowerProfile, Name: "Officepulse Electricity Meter Profile", Category: "energy",
				Metrics: []MetricSpec{
					{Key: OfficepulsePowerKey, Name: "Power", DataType: "DOUBLE", Unit: "kW"},
					{Key: OfficepulseEnergyKey, Name: "Energy used", DataType: "DOUBLE", Unit: "kWh"},
				},
			},
			{
				Token: OfficepulseWaterProfile, Name: "Officepulse Water Meter Profile", Category: "water",
				Metrics: []MetricSpec{
					{Key: OfficepulseWaterKey, Name: "Water used", DataType: "DOUBLE", Unit: "L"},
				},
			},
		},
		DeviceTypes: []DeviceTypeSpec{
			{Token: OfficepulseRoomType, Name: "Room Sensor", ProfileToken: OfficepulseRoomProfile},
			{Token: OfficepulsePowerMeterType, Name: "Electricity Meter", ProfileToken: OfficepulsePowerProfile},
			{Token: OfficepulseWaterMeterType, Name: "Water Meter", ProfileToken: OfficepulseWaterProfile},
		},
		Populations: []PopulationSpec{
			{OfType: OfficepulseRoomType, Count: len(roomInstances), FixedCount: true, Instances: roomInstances},
			{OfType: OfficepulsePowerMeterType, Count: 1, FixedCount: true, Instances: meter(OfficepulsePowerMeter, "OP-MTR-E1", "Main electricity meter")},
			{OfType: OfficepulseWaterMeterType, Count: 1, FixedCount: true, Instances: meter(OfficepulseWaterMeter, "OP-MTR-W1", "Main water meter")},
		},
	})
	definition, err := buildOfficepulseDashboard()
	if err != nil {
		// Static, well-typed Go structs: a failure is a programming error in the builder.
		panic(fmt.Sprintf("officepulse: build dashboard definition: %v", err))
	}
	manifest.Dashboards = []DashboardSpec{{
		Token:       OfficepulseDashboardToken,
		Name:        "Smart office",
		Description: "Room comfort and air quality by floor, the building's electricity and water by the hour against the day before, and the alarms to open.",
		Definition:  definition,
	}}
	return manifest
}

func officepulseRoomProfile() ProfileSpec {
	return ProfileSpec{
		Token: OfficepulseRoomProfile, Name: "Officepulse Room Sensor Profile", Category: "sensor",
		Metrics: []MetricSpec{
			{Key: OfficepulseTemperatureKey, Name: "Temperature", DataType: "DOUBLE", Unit: "°C"},
			{Key: OfficepulseHumidityKey, Name: "Humidity", DataType: "DOUBLE", Unit: "%"},
			{Key: OfficepulseCO2Key, Name: "CO2", DataType: "DOUBLE", Unit: "ppm"},
			{Key: OfficepulseOccupancyKey, Name: "People", DataType: "DOUBLE", Unit: "people"},
		},
		DetectionRules: []DetectionRuleSpec{
			ThresholdAlarmRule{
				Token: OfficepulseAirRuleToken, Name: officepulseAirRuleName, Metric: OfficepulseCO2Key,
				Op: OpGt, Threshold: OfficepulseCO2PoorPPM, Severity: SeverityMinor,
				AlarmKey: OfficepulseAirAlarmKey, Enabled: true,
			}.Spec(),
			ThresholdAlarmRule{
				Token: OfficepulseHotRuleToken, Name: officepulseHotRuleName, Metric: OfficepulseTemperatureKey,
				Op: OpGt, Threshold: OfficepulseTooHotC, Severity: SeverityMajor,
				AlarmKey: OfficepulseHotAlarmKey, Enabled: true,
			}.Spec(),
		},
	}
}

func (s *officepulse) Bootstrap(ctx context.Context, rt *Runtime) error {
	return Provision(ctx, rt, s.Manifest())
}

// Tick emits every device's readings for the sim hour the wall clock is at.
func (s *officepulse) Tick(ctx context.Context, rt *Runtime) error {
	at := s.now()
	h := officeHour(at)
	bucket := officeBucket(at)
	dt := officeIntervalHours(rt.Load.Interval())
	rooms := map[string]officeRoom{}
	for _, r := range officeRooms() {
		rooms[r.token] = r
	}

	err := EmitAll(ctx, rt, rt.Load.Workers(len(rt.Devices)),
		func(_ int, d DeviceInstance) map[string]float64 {
			return officeReading(s.seed, d.Token, rooms, h, bucket, dt)
		})
	if err != nil {
		log.Error().Err(err).Msg("emit officepulse measurements failed")
	}
	return err
}

// officeReading is what a device reports at a sim hour: nil for a token the scenario does not know,
// so a stray device is silent rather than given somebody else's numbers.
func officeReading(seed int64, token string, rooms map[string]officeRoom, h float64, bucket int64, dtHours float64) map[string]float64 {
	switch token {
	case OfficepulsePowerMeter:
		kw := officePowerKW(seed, h, bucket)
		return map[string]float64{OfficepulsePowerKey: round1(kw), OfficepulseEnergyKey: math.Round(kw*dtHours*100) / 100}
	case OfficepulseWaterMeter:
		return map[string]float64{OfficepulseWaterKey: math.Round(officeWaterLPH(seed, h, bucket)*dtHours*10) / 10}
	}
	if r, ok := rooms[token]; ok {
		return officeRoomReading(seed, r, h, bucket)
	}
	return nil
}
