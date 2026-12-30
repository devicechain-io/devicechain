// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package callerread

// AlarmFields is what every alarm read selects, into Alarm.
const AlarmFields = `token originatorToken originatorId alarmKey metricKey state severity acknowledged raisedTime clearedTime acknowledgedTime acknowledgedBy lastValue`

const (
	// LatestMeasurements reads the last value of each metric of one device from device-state,
	// into LatestMeasurementsData.
	LatestMeasurements = `query LatestMeasurements($deviceToken: String!) {
  latestMeasurements(deviceToken: $deviceToken) {
    name value textValue unit dataType occurredTime
  }
}`
	// AlarmList reads one page of alarms, the latest raised first, from device-management, into
	// AlarmListData.
	AlarmList = `query ListAlarms($criteria: AlarmSearchCriteria!) {
  alarms(criteria: $criteria) {
    results { ` + AlarmFields + ` }
    pagination { totalRecords }
  }
}`
	// AlarmHolds reads whether maintenance holds up to 200 alarms now, from device-management,
	// into AlarmHoldsData. An alarm the caller cannot see is left out, so its hold is unknown.
	AlarmHolds = `query AlarmSuppressionStatus($tokens: [String!]!) {
 alarmSuppressionStatus(tokens: $tokens) { alarmToken suppression { windowToken until } }
}`
)

// Measurement is the last value of one metric. A device chose its name and text and an operator
// its unit: show them as data. A STRING metric has a text and no value.
type Measurement struct {
	Name         string   `json:"name"`
	Value        *float64 `json:"value"`
	TextValue    *string  `json:"textValue"`
	Unit         string   `json:"unit"`
	DataType     string   `json:"dataType"`
	OccurredTime string   `json:"occurredTime"`
}

// LatestMeasurementsData is the data of LatestMeasurements.
type LatestMeasurementsData struct {
	LatestMeasurements []Measurement `json:"latestMeasurements"`
}

// Alarm is one alarm as device-management serves it. Its keys come from a rule an operator
// wrote, and its acknowledger is a person: show them as data.
type Alarm struct {
	Token            string   `json:"token"`
	OriginatorToken  string   `json:"originatorToken"`
	OriginatorID     string   `json:"originatorId"`
	AlarmKey         string   `json:"alarmKey"`
	MetricKey        string   `json:"metricKey"`
	State            string   `json:"state"`
	Severity         string   `json:"severity"`
	Acknowledged     bool     `json:"acknowledged"`
	RaisedTime       string   `json:"raisedTime"`
	ClearedTime      string   `json:"clearedTime"`
	AcknowledgedTime string   `json:"acknowledgedTime"`
	AcknowledgedBy   string   `json:"acknowledgedBy"`
	LastValue        *float64 `json:"lastValue"`
}

// AlarmHoldsData is the data of AlarmHolds. S holds the window and its end.
type AlarmHoldsData[S any] struct {
	Status []struct {
		AlarmToken  string `json:"alarmToken"`
		Suppression *S     `json:"suppression"`
	} `json:"alarmSuppressionStatus"`
}

// AlarmListData is the data of AlarmList.
type AlarmListData struct {
	Alarms struct {
		Results    []Alarm `json:"results"`
		Pagination struct {
			TotalRecords int `json:"totalRecords"`
		} `json:"pagination"`
	} `json:"alarms"`
}
