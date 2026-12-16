// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestReParentingAnAssetWithMoreChildrenThanOneStatementCanBind: the depth check walks the
// moved asset's subtree a level at a time, and one level is every child. Read as one IN over the
// level, a level wider than the driver's limit failed the move; read in key batches it is
// measured, deepest branch included when it hangs off a child in a later batch.
func TestReParentingAnAssetWithMoreChildrenThanOneStatementCanBind(t *testing.T) {
	api, ctx := hierarchyTestApi(t)
	seeded := seedAssets(t, api, ctx, "plant-a", "plant-b", "line", "first-child", "grandchild")
	_, err := api.SetAssetParent(ctx, "line", "plant-a")
	require.NoError(t, err)
	_, err = api.SetAssetParent(ctx, "first-child", "line")
	require.NoError(t, err)

	db := api.RDB.DB(ctx)
	var edge EntityRelationship
	require.NoError(t, db.Where("target_id = ?", seeded["first-child"].ID).Take(&edge).Error)
	const prefix = "wide-"
	assets := cloneRows(t, db, "assets", seeded["first-child"].ID, bulkFleetSize-1, map[string]string{
		"token": fmt.Sprintf("'%s' || seq.n", prefix),
	})
	cloneRows(t, db, "entity_relationships", edge.ID, bulkFleetSize-1, map[string]string{
		"token":     fmt.Sprintf("'%sedge-' || seq.n", prefix),
		"target_id": fmt.Sprintf("%d + seq.n", assets),
	})
	// The one grandchild hangs off the child with the highest id, in the last batch.
	_, err = api.SetAssetParent(ctx, "grandchild", fmt.Sprintf("%s%d", prefix, bulkFleetSize-1))
	require.NoError(t, err)

	err = db.Transaction(func(tx *gorm.DB) error {
		height, err := api.assetSubtreeHeight(tx, seeded["line"].ID, MaxAssetHierarchyDepth)
		require.Equal(t, 2, height, "the grandchild under the last batch's child is a second level")
		return err
	})
	require.NoError(t, err)

	_, err = api.SetAssetParent(ctx, "line", "plant-b")
	require.NoError(t, err, "re-parent a line with %d children", bulkFleetSize)
	parent, err := api.AssetParent(ctx, "line")
	require.NoError(t, err)
	require.Equal(t, "plant-b", parent.Token)
}
