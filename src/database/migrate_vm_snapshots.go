package database

// vm_snapshots primary-key migration.
//
// Early builds keyed the table on the snapshot id alone. The same snapshot is cached once per owner (a
// registered host's id, or '' for the node's own local store), and a node that is both orchestrator and host
// writes it under both, so the second writer failed with "UNIQUE constraint failed: vm_snapshots.id" and the
// orchestrator never listed the snapshot. The key is now (host_id, vm_id, id).
//
// AutoMigrate never changes an existing primary key, so this runs first. It is idempotent (a table that already
// has the composite key is left alone), loses no row (the new key is a superset of the old, so every old row is
// still unique), and runs in one transaction on both engines.

import (
	"fmt"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data/models"
	"gorm.io/gorm"
)

const vmSnapshotsKeyColumns = 3 // host_id, vm_id, id

// vmSnapshotsKeyColumnCount returns how many columns make up the table's primary key, or 0 when the table is
// missing (a fresh database, which AutoMigrate creates with the right key).
func vmSnapshotsKeyColumnCount(db *gorm.DB) (int, error) {
	if !db.Migrator().HasTable("vm_snapshots") {
		return 0, nil
	}
	var n int64
	var err error
	switch db.Dialector.Name() {
	case "postgres":
		err = db.Raw(`SELECT COUNT(*) FROM information_schema.table_constraints t
			JOIN information_schema.key_column_usage k
			  ON k.constraint_name = t.constraint_name AND k.table_schema = t.table_schema AND k.table_name = t.table_name
			WHERE t.constraint_type = 'PRIMARY KEY' AND t.table_name = 'vm_snapshots' AND t.table_schema = current_schema()`).Scan(&n).Error
	default: // sqlite
		err = db.Raw(`SELECT COUNT(*) FROM pragma_table_info('vm_snapshots') WHERE pk > 0`).Scan(&n).Error
	}
	return int(n), err
}

// migrateVMSnapshotsKey moves vm_snapshots to the composite primary key when it still has the old one.
func migrateVMSnapshotsKey(ctx basecontext.ApiContext, db *gorm.DB) error {
	cols, err := vmSnapshotsKeyColumnCount(db)
	if err != nil {
		return fmt.Errorf("checking the vm_snapshots primary key: %w", err)
	}
	if cols == 0 || cols >= vmSnapshotsKeyColumns {
		return nil
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		// Key columns cannot be NULL; rows written by older code always set them, but never assume.
		if err := tx.Exec(`UPDATE vm_snapshots SET host_id = '' WHERE host_id IS NULL`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE vm_snapshots SET vm_id = '' WHERE vm_id IS NULL`).Error; err != nil {
			return err
		}
		if tx.Dialector.Name() == "postgres" {
			return rekeyVMSnapshotsPostgres(tx)
		}
		return rebuildVMSnapshotsSQLite(tx)
	})
	if err != nil {
		return fmt.Errorf("migrating the vm_snapshots primary key to (host_id, vm_id, id): %w", err)
	}
	ctx.LogInfof("[Database] vm_snapshots primary key migrated to (host_id, vm_id, id)")
	return nil
}

func rekeyVMSnapshotsPostgres(tx *gorm.DB) error {
	var name string
	if err := tx.Raw(`SELECT conname FROM pg_constraint WHERE conrelid = 'vm_snapshots'::regclass AND contype = 'p'`).Scan(&name).Error; err != nil {
		return err
	}
	if name != "" {
		if err := tx.Exec(`ALTER TABLE vm_snapshots DROP CONSTRAINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error; err != nil {
			return err
		}
	}
	return tx.Exec(`ALTER TABLE vm_snapshots ADD PRIMARY KEY (host_id, vm_id, id)`).Error
}

// SQLite cannot change a primary key in place: build the new table under the final name, copy, drop the old one.
func rebuildVMSnapshotsSQLite(tx *gorm.DB) error {
	if err := tx.Exec(`ALTER TABLE vm_snapshots RENAME TO vm_snapshots_old`).Error; err != nil {
		return err
	}
	// The old table keeps its index names until it is dropped; free them for the new table.
	if err := tx.Exec(`DROP INDEX IF EXISTS idx_vmsnapshots_host_vm`).Error; err != nil {
		return err
	}
	if err := tx.Migrator().CreateTable(&models.VMSnapshot{}); err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO vm_snapshots (id, name, date, state, current, parent, host_id, vm_id)
		SELECT id, name, date, state, current, parent, host_id, vm_id FROM vm_snapshots_old`).Error; err != nil {
		return err
	}
	return tx.Exec(`DROP TABLE vm_snapshots_old`).Error
}
