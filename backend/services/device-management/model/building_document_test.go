// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

const planDraft = `{"schemaVersion":1,"frame":{"token":"site","id":"91","revision":2,"latitude":51.1,"longitude":-1,"elevationMeters":45.25,"yawDegrees":20},"floors":[{"key":"g","name":" Ground ","short":" G ","order":0,"z":0,"height":3,"backdrop":{"pictureToken":"pic","widthPx":100,"heightPx":100,"origin":[0,100],"metresPerPixel":0.1,"turnDegrees":0},"rooms":[]}]}`
const squareRoom = `{"key":"a","name":" Office ","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]],"area":{"id":"2","token":"west"}}`

func planWith(rooms ...string) string {
	return strings.Replace(planDraft, "[]", "["+strings.Join(rooms, ",")+"]", 1)
}

func secondRoom(poly string) string {
	return `{"key":"b","name":"Lab","kind":"ROOM","polygon":` + poly + `}`
}

func checkPlan(t *testing.T, raw string, wantOK bool) {
	t.Helper()
	_, _, err := decodeBuildingPlan(t.Context(), []byte(raw), false)
	if (err == nil) != wantOK {
		t.Fatalf("want valid=%t, got %v for %.480s", wantOK, err, raw)
	}
}

func TestBuildingCrossing(t *testing.T) {
	checkPlan(t, planWith(secondRoom("[[0,0],[4,4],[0,4],[3,0]]")), false)
}

func TestBuildingOverlap(t *testing.T) {
	for _, polygon := range []string{
		"[[1,1],[2,1],[1,2]]", "[[0,0],[0,4],[4,4],[4,0]]",
		"[[3,0],[6,0],[6,4],[3,4]]", "[[0,2],[2,0],[4,2],[2,4]]",
		"[[1,5],[1,2],[6,2],[6,5]]",
	} {
		checkPlan(t, planWith(squareRoom, secondRoom(polygon)), false)
	}
}

// Overlaps that first appear at a height where walls only end, or where the
// neighbours of the overlapped room both step into it.
func TestBuildingOverlapAtStep(t *testing.T) {
	for _, polygons := range [][]string{
		{"[[0,0],[3,0],[3,3],[4,3],[4,6],[0,6]]", "[[3,0],[6,0],[6,6],[3,6]]", "[[6,0],[9,0],[9,6],[5,6],[5,3],[6,3]]"},
		{"[[4,5],[7,1],[7,0]]", "[[7,2],[7,7],[2,7]]", "[[0,1],[3,4],[4,6],[4,2]]"},
		{"[[5,4],[1,3],[1,1],[2,2],[4,2],[5,0]]", "[[3,3],[4,0],[1,1]]"},
	} {
		var rooms []string
		for i, polygon := range polygons {
			rooms = append(rooms, strings.Replace(secondRoom(polygon), `"b"`, fmt.Sprintf(`"r%d"`, i), 1))
			checkPlan(t, planWith(rooms[i]), true)
		}
		checkPlan(t, planWith(rooms...), false)
	}
}

func TestBuildingPictureEdge(t *testing.T) {
	// The picture is 9.8765 m wide, so its edge rounds to 9.877.
	edge := strings.Replace(planWith(secondRoom("[[0,0],[9.8765,0],[1,1]]")), "0.1", "0.098765", 1)
	checkPlan(t, edge, true)
	checkPlan(t, strings.Replace(edge, "9.8765,0]", "9.879,0]", 1), false)
}

func TestBuildingSharedWall(t *testing.T) {
	checkPlan(t, planWith(squareRoom, secondRoom("[[4,1],[4,4],[6,4],[6,1]]")), true)
	checkPlan(t, planWith(squareRoom, secondRoom("[[4,4],[7,4],[7,6]]")), true)
}

func TestBuildingRoundFirst(t *testing.T) {
	checkPlan(t, planWith(secondRoom("[[0,0],[0.0004,0],[1,1]]")), false)
	checkPlan(t, planWith(secondRoom("[[-0.0004,0],[1,0],[1,1]]")), true)
}

func TestBuildingUnknownField(t *testing.T) {
	checkPlan(t, strings.Replace(planWith(squareRoom), `"kind"`, `"extra":1,"kind"`, 1), false)
}

func TestBuildingStrict(t *testing.T) {
	raw := planWith(squareRoom)
	for _, pair := range [][2]string{
		{`"id":"2"`, `"id":"2","\u0069d":"2"`}, {"yawDegrees", "YawDegrees"},
		{`"order":0,`, ""}, {"[0,0]", "[null,0]"}, {"[0,0]", "[0,0,0]"},
		{"[0,100]", "[0]"}, {"51.1", "1e500"}, {"51.1", "91"}, {"51.1", `"51"`},
		{"0.1", "0"}, {"100", "0"}, {"site", "bad/"}, {"pic", " "}, {"west", "."},
		{`"91"`, `"01"`}, {`"2"`, "2"}, {"ROOM", "room"}, {"Office", " "},
		{"Ground", strings.Repeat("x", 129)}, {" G ", strings.Repeat("x", 17)},
		{"height\":3", "height\":0.099"}, {"turnDegrees\":0", "turnDegrees\":360"},
		{"schemaVersion\":1", "schemaVersion\":2"}, {"order\":0", "order\":1"},
		{`{"id":"2","token":"west"}`, "null"}, {"[4,4]", "[11,4]"},
		{"Office", `\u0000`}, {"0.1", "0.00001"}, {"turnDegrees\":0", "turnDegrees\":90"},
	} {
		checkPlan(t, strings.Replace(raw, pair[0], pair[1], 1), false)
	}
	for _, bad := range []string{raw + "{}", raw + strings.Repeat(" ", 1<<20), planWith(squareRoom, squareRoom),
		strings.Replace(planDraft, "[]", "null", 1), strings.Replace(raw, "Office", "\x00", 1)} {
		checkPlan(t, bad, false)
	}
	checkPlan(t, planDraft, true)
	checkPlan(t, strings.Replace(raw, "[4,4]", "[4,4.0004]", 1), true)
	// Ampersands expand sixfold under the canonical JSON encoder.
	var rooms []string
	for i := range 1500 {
		room := fmt.Sprintf(`{"key":"r%d","name":"%s","kind":"ROOM","polygon":[[%d,0],[%d,0],[%d,1]]}`, i, strings.Repeat("&", 128), i, i+1, i)
		rooms = append(rooms, room)
	}
	checkPlan(t, strings.Replace(planWith(rooms...), "0.1", "20", 1), false)
	if _, _, err := decodeBuildingPlan(t.Context(), []byte(planDraft), true); err == nil {
		t.Fatal("published an empty draft")
	}
}

func TestBuildingCanonical(t *testing.T) {
	raw := strings.Replace(planWith(squareRoom), "[4,0]", "[4.0005,-0.0001]", 1)
	_, doc, err := decodeBuildingPlan(t.Context(), []byte(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"name":"Office"`, `"short":"G"`, `"metresPerPixel":0.1`, `"elevationMeters":45.25`, "[4.001,0]"} {
		if !bytes.Contains(doc, []byte(field)) {
			t.Fatalf("lost %s in %s", field, doc)
		}
	}
	if _, again, err := decodeBuildingPlan(t.Context(), doc, true); err != nil || !bytes.Equal(doc, again) {
		t.Fatal("unstable document", err)
	}
}

func TestBuildingRing(t *testing.T) {
	for _, poly := range []string{"[[0,0],[1,1]]", "[[0,0],[1,1],[2,2]]",
		"[[0,0],[2,0],[1,0],[0,3]]", "[[0,0],[2,0],[1,1],[0,0]]",
		"[[0,0],[4,0],[4,4],[2,0],[0,4]]"} {
		checkPlan(t, planWith(secondRoom(poly)), false)
	}
}

func TestBuildingPoint(t *testing.T) {
	r := buildingRoom{Polygon: []planPoint{{0, 0}, {4, 0}, {4, 2}, {2, 2}, {2, 4}, {0, 4}}}
	if !r.contains(1, 2) || !r.contains(2.0004, 3) || !r.contains(4, 2) || r.contains(2.0005, 3) || r.contains(-1, 2) {
		t.Fatal("concavity, wall or vertex classification")
	}
}

// Test geometry directly: even minimal JSON pairs plus 2000 room
// headers exceed 1 MiB. Alternate heights to keep 124,000 walls active.
func TestBuildingFullFloor(t *testing.T) {
	var rooms []buildingRoom
	for i := range 2000 {
		r := buildingRoom{Key: fmt.Sprint(i), Name: "Lab", Kind: "ROOM"}
		x := float64(1999 - i)
		r.Polygon = []planPoint{{x, 0}, {x + 1, 0}}
		for j := range 62 {
			r.Polygon = append(r.Polygon, planPoint{x + float64(61-j)/61, float64(1 + j%2)})
		}
		rooms = append(rooms, r)
	}
	b := PlanBackdrop{WidthPx: 2000, HeightPx: 2, Origin: planPoint{0, 2}, MetresPerPixel: 1}
	if err := validateRooms(rooms, b, make(map[string]bool)); err != nil {
		t.Fatal(err)
	}
	if validateRooms(append(rooms, buildingRoom{}), b, make(map[string]bool)) == nil {
		t.Fatal("accepted 2001 rooms")
	}
	rooms[0].Polygon = append(rooms[0].Polygon, planPoint{1999, 1})
	if validateRooms(rooms, b, make(map[string]bool)) == nil {
		t.Fatal("accepted 65 corners")
	}
}
