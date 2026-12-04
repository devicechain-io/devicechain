// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/stretchr/testify/require"
)

func TestAbsentStatusRendersNoStatus(t *testing.T) {
	var out strings.Builder
	require.NoError(t, Print(&out, &StatusResult{Epoch: 8}, "table"))
	require.Equal(t, "no status\n", out.String())
}

func TestShadowReportTooLargePreservesRefusalAndSuggestsShorterWindow(t *testing.T) {
	refused := &userclient.GraphQLError{
		Messages: []string{"this window holds too many recorded changes"},
		Codes:    []string{"WINDOW_TOO_LARGE"},
	}
	client := &fakeClient{queryErr: refused}
	report, err := (&API{Client: client}).ShadowReport(t.Context(), "lamps", "2026-01-01T00:00:00Z", nil)
	require.Nil(t, report)
	require.ErrorIs(t, err, refused)
	require.ErrorContains(t, err, "WINDOW_TOO_LARGE:")
	require.ErrorContains(t, err, "Choose a shorter window with --from and --to")
	require.Equal(t, 1, client.queries)
}
