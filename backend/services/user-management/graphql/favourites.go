// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"regexp"
	"strconv"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/iam"
)

type favouriteTarget struct {
	Kind string
	Key  string
}

type favouriteResolver struct{ row iam.Favourite }

func (r favouriteResolver) Kind() string { return r.row.Kind }
func (r favouriteResolver) Key() string {
	if r.row.Kind == "PAGE" {
		return r.row.PageKey
	}
	return strconv.FormatInt(r.row.RecordID, 10)
}

var favouritePage = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)

func (r *SchemaResolver) MyFavourites(ctx context.Context) ([]*favouriteResolver, error) {
	return r.favourites(ctx, nil, false)
}

func (r *SchemaResolver) SetFavourite(ctx context.Context, args struct {
	Target favouriteTarget
	Pinned bool
}) ([]*favouriteResolver, error) {
	target := &iam.Favourite{Kind: args.Target.Kind}
	key := args.Target.Key
	switch target.Kind {
	case "PAGE":
		if !favouritePage.MatchString(key) {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid page key")
		}
		target.PageKey = key
	case "DEVICE", "DASHBOARD":
		id, err := deviceidentity.ParseID(key)
		if err != nil || strconv.FormatUint(id, 10) != key {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "expected a positive decimal record ID")
		}
		target.RecordID = int64(id)
	default:
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid favourite kind")
	}
	return r.favourites(ctx, target, args.Pinned)
}

func (r *SchemaResolver) favourites(ctx context.Context, target *iam.Favourite, pinned bool) ([]*favouriteResolver, error) {
	rows, err := r.getIdentityManager(ctx).Favourites(ctx, target, pinned)
	if err != nil {
		return nil, err
	}
	out := make([]*favouriteResolver, len(rows))
	for i, row := range rows {
		out[i] = &favouriteResolver{row}
	}
	return out, nil
}
