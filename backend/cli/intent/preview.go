// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// PreviewDeclaration is a row of a preview's declarations: how many members declare
// the key as this type. A nil DeclaredValueType is the row of members whose profile
// does not declare the key.
type PreviewDeclaration struct {
	DeclaredValueType *string `json:"declaredValueType"`
	Count             int     `json:"count"`
}

// Preview is the server's answer, unchanged. A nil count, or nil Declarations, means
// the target was not observed: that is "unknown", never zero.
type Preview struct {
	Eligibility      string               `json:"eligibility"`
	Reason           *string              `json:"reason"`
	TargetCode       *string              `json:"targetCode"`
	OtherIntentToken *string              `json:"otherIntentToken"`
	MemberCount      *int                 `json:"memberCount"`
	Declarations     []PreviewDeclaration `json:"declarations"`
	PresentCount     *int                 `json:"presentCount"`
	OversizeCount    *int                 `json:"oversizeCount"`
}

// Preview asks what the file's target holds now and whether the document is eligible
// to be published. Nothing is stored. A non-empty token names the intent the document
// is a draft of, so that intent's own published version is not counted as an overlap.
func (a *API) Preview(ctx context.Context, file *File, token string) (*Preview, error) {
	if file == nil {
		return nil, errors.New("an intent file is required")
	}
	vars := map[string]any{"spec": file.Spec}
	if token != "" {
		vars["token"] = token
	}
	out := map[string]*Preview{}
	if err := a.query(ctx, previewQuery, vars, &out); err != nil {
		return nil, err
	}
	if out["previewIntent"] == nil {
		return nil, errors.New("intent preview response is missing")
	}
	return out["previewIntent"], nil
}

const unknownCount = "unknown (the target was not observed)"

func count(n *int) string {
	if n == nil {
		return unknownCount
	}
	return fmt.Sprint(*n)
}

func orDash(s *string) string {
	if s == nil || *s == "" {
		return "-"
	}
	return *s
}

// printPreview renders the table form. The verdict is worded as eligibility for
// publishing, never as a promise: publishing also checks the observed-devices quota.
func printPreview(w io.Writer, p *Preview) error {
	var b strings.Builder
	if p.Eligibility == "ELIGIBLE" {
		b.WriteString("eligibility: ELIGIBLE (eligible to publish as far as the target, declarations and overlap go; publishing also checks the observed-devices quota and may still refuse. This is a snapshot.)\n")
	} else {
		fmt.Fprintf(&b, "eligibility: %s (not eligible to publish)\n", p.Eligibility)
	}
	fmt.Fprintf(&b, "reason: %s\ntargetCode: %s\notherIntentToken: %s\n", orDash(p.Reason), orDash(p.TargetCode), orDash(p.OtherIntentToken))
	fmt.Fprintf(&b, "memberCount: %s\npresentCount: %s\noversizeCount: %s\n", count(p.MemberCount), count(p.PresentCount), count(p.OversizeCount))
	switch {
	case p.Declarations == nil:
		fmt.Fprintf(&b, "declarations: %s\n", unknownCount)
	case len(p.Declarations) == 0:
		b.WriteString("declarations: none (the target has no members)\n")
	default:
		b.WriteString("declaredValueType\tmembers\n")
		for _, d := range p.Declarations {
			kind := "not declared"
			if d.DeclaredValueType != nil {
				kind = *d.DeclaredValueType
			}
			fmt.Fprintf(&b, "%s\t%d\n", kind, d.Count)
		}
	}
	b.WriteString("Counts are from the desired record, not from device reports.\n")
	_, err := io.WriteString(w, b.String())
	return err
}
