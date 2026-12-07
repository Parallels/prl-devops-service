package database

import (
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const legacySnapshotsDDL = "CREATE TABLE `vm_snapshots` (`id` text,`name` text,`date` text,`state` text,`current` numeric,`parent` text,`host_id` text,`vm_id` text,PRIMARY KEY (`id`))"

func keyColumns(t *testing.T, g *GormDatabase) int {
	t.Helper()
	n, err := vmSnapshotsKeyColumnCount(g.gormDB)
	require.NoError(t, err)
	return n
}

func TestVMSnapshotsKeyMigration_UpgradesOldTableWithoutLosingRows(t *testing.T) {
	g := newSQLDB(t)
	ctx := basecontext.NewBaseContext()
	require.NoError(t, g.gormDB.Migrator().DropTable("vm_snapshots"))
	require.NoError(t, g.gormDB.Exec(legacySnapshotsDDL).Error)
	require.NoError(t, g.gormDB.Exec("CREATE INDEX `idx_vmsnapshots_host_vm` ON `vm_snapshots`(`host_id`)").Error)
	require.NoError(t, g.gormDB.Exec("INSERT INTO vm_snapshots (id,name,date,state,current,parent,host_id,vm_id) VALUES ('s1','one','d','poweroff',1,'','h1','vm1'),('s2','two','d','poweroff',0,'s1','h1','vm1')").Error)
	require.NoError(t, g.gormDB.Exec("INSERT INTO vm_snapshots (id,name,host_id,vm_id) VALUES ('s3','legacy-null-owner',NULL,NULL)").Error)
	require.Equal(t, 1, keyColumns(t, g))

	require.NoError(t, RunAutoMigrate(ctx, g.gormDB))
	assert.Equal(t, 3, keyColumns(t, g), "composite key after the migration")
	assert.Equal(t, 3, countRows(t, g, "vm_snapshots"), "no row lost")
	assert.False(t, g.gormDB.Migrator().HasTable("vm_snapshots_old"), "scratch table removed")

	rec, err := g.GetHostVMSnapshots(ctx, "h1")
	require.NoError(t, err)
	require.Len(t, rec.VMSnapshots["vm1"], 2)
	assert.True(t, rec.VMSnapshots["vm1"][0].Current)
	assert.Equal(t, "s1", rec.VMSnapshots["vm1"][1].Parent)

	// Idempotent: a second boot changes nothing.
	require.NoError(t, RunAutoMigrate(ctx, g.gormDB))
	assert.Equal(t, 3, keyColumns(t, g))
	assert.Equal(t, 3, countRows(t, g, "vm_snapshots"))
}

func TestVMSnapshotsKeyMigration_FreshDatabaseGetsCompositeKey(t *testing.T) {
	g := newSQLDB(t)
	assert.Equal(t, 3, keyColumns(t, g))
}

// The bug this key fixes: the same snapshot cached for a registered host and for the node's own local store.
func TestSQLSnapshots_SameSnapshotIdUnderTwoOwners(t *testing.T) {
	g := newSQLDB(t)
	ctx := tplRootCtx()
	snap := []models.VMSnapshot{{ID: "610edda9", Name: "qa-snap"}}

	require.NoError(t, g.SetListVMSnapshotsByVMId("vm-x", models.VMSnapshots{VMId: "vm-x", VMSnapshot: snap}), "local store")
	require.NoError(t, g.SetHostVMSnapshots(ctx, "host-1", models.VMSnapshots{VMId: "vm-x", VMSnapshot: snap}), "registered host")
	require.NoError(t, g.SetHostVMSnapshots(ctx, "host-2", models.VMSnapshots{VMId: "vm-x", VMSnapshot: snap}), "second host with the same image")

	rec, err := g.GetHostVMSnapshots(ctx, "host-1")
	require.NoError(t, err)
	assert.Len(t, rec.VMSnapshots["vm-x"], 1)
	local, err := g.GetListVMSnapshotsByVMId("vm-x")
	require.NoError(t, err)
	assert.Len(t, local, 1, "writing for a host must not take the local copy away")
	assert.Equal(t, 3, countRows(t, g, "vm_snapshots"))
}
