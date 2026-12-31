// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package resolvedevent

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/dynamicpb"
)

func TestAverageWire(t *testing.T) {
	e := legacyResolvedEvents()["measurement"]
	e.Averages = []*PWindowAverage{{
		Key: "temp_avg", Expression: `window.avg(temp, "15m")`, DataType: "DOUBLE",
		Classifier: 99, Unit: strp("Cel"), Min: proto.Float64(0), Max: proto.Float64(100),
		MetricUnit: strp("Cel"), Inputs: []*PWindowAverage_Input{{Key: "temp", DataType: "DOUBLE"}},
		Constants: []*PWindowAverage_Constant{{Key: "gain", Value: 1.25}},
	}}
	e.AverageOf = &PAverageOf{EventId: []byte{1, 2, 3}, StreamSeq: 12345}
	for _, format := range []eventtime.WireFormat{eventtime.WireCompact, eventtime.WireLegacy} {
		want, err := referenceMarshalResolvedEvent(e, format)
		require.NoError(t, err)
		got, err := MarshalResolvedEventAs(e, format)
		require.NoError(t, err)
		require.Equal(t, want, got)
		for _, wire := range [][]byte{want, got} {
			decoded, err := UnmarshalResolvedEvent(wire)
			require.NoError(t, err)
			require.Len(t, decoded.Averages, 1)
			require.True(t, proto.Equal(e.Averages[0], decoded.Averages[0]), "%v", decoded.Averages)
			require.True(t, proto.Equal(e.AverageOf, decoded.AverageOf))
		}
	}
}

func TestAverageWireOldReader(t *testing.T) {
	// Rebuild the pre-L2 descriptor so neither field has a registered decoder.
	file := protodesc.ToFileDescriptorProto(File_resolvedevent_dc_resolved_events_proto)
	file.MessageType = file.MessageType[:len(file.MessageType)-2]
	for _, m := range file.MessageType {
		if m.GetName() == "PResolvedEvent" {
			require.Equal(t, int32(26), m.Field[len(m.Field)-2].GetNumber())
			require.Equal(t, int32(27), m.Field[len(m.Field)-1].GetNumber())
			m.Field = m.Field[:len(m.Field)-2]
		}
	}
	old, err := protodesc.NewFile(file, nil)
	require.NoError(t, err)
	e := v023DerivedEvent()
	base, err := MarshalResolvedEventAs(e, eventtime.WireCompact)
	require.NoError(t, err)
	require.Equal(t, mustHex(t, v023CompactResolvedHex["derived measurement"]), base)
	e.AverageOf = &PAverageOf{EventId: []byte("parent"), StreamSeq: 10}
	e.Averages = []*PWindowAverage{{Key: "mean"}}
	wire, err := MarshalResolvedEventAs(e, eventtime.WireCompact)
	require.NoError(t, err)
	reader := dynamicpb.NewMessage(old.Messages().ByName("PResolvedEvent"))
	require.NoError(t, proto.Unmarshal(wire, reader))
	require.NotEmpty(t, reader.GetUnknown())
	reader.SetUnknown(nil)
	known, err := proto.MarshalOptions{Deterministic: true}.Marshal(reader)
	require.NoError(t, err)
	require.Equal(t, base, known)
}

func TestAverageWireCost(t *testing.T) {
	e := legacyResolvedEvents()["measurement"]
	for i := 1; i <= 8; i++ {
		e.Averages = append(e.Averages, &PWindowAverage{
			Key: fmt.Sprintf("temp_avg%d", i), Expression: fmt.Sprintf(`window.avg(temp, "%dm")`, i*10),
			DataType: "DOUBLE", Classifier: uint64(1000 + i), Unit: strp("Cel"), MetricUnit: strp("Cel"),
			Inputs: []*PWindowAverage_Input{{Key: "temp", DataType: "DOUBLE"}},
		})
		if i == 1 || i == 8 {
			wire, err := MarshalResolvedEventAs(e, eventtime.WireCompact)
			require.NoError(t, err)
			require.Equal(t, i*76, len(wire)-currentResolvedSize["measurement"])
		}
	}
}
