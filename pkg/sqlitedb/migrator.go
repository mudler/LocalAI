// SPDX-License-Identifier: MIT

package sqlitedb

import (
	"math"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type dialector struct{ sqlite.Dialector }

func (d dialector) Migrator(db *gorm.DB) gorm.Migrator {
	return migrator{d.Dialector.Migrator(db)}
}

type migrator struct{ gorm.Migrator }

// For populated TEXT and BLOB columns modernc reports MaxInt64 for an
// unbounded length. GORM compares it with the model's size tag and rebuilds
// unchanged tables, losing their triggers. Preserve actual declared lengths.
func (m migrator) ColumnTypes(value any) ([]gorm.ColumnType, error) {
	cols, err := m.Migrator.ColumnTypes(value)
	if err != nil {
		return nil, err
	}
	for i, col := range cols {
		if n, ok := col.Length(); ok && n == math.MaxInt64 {
			cols[i] = unboundedColumn{col}
		}
	}
	return cols, nil
}

// Embedding gorm.ColumnType directly would hide its ColumnType method.
type columnMetadata = gorm.ColumnType
type unboundedColumn struct{ columnMetadata }

func (unboundedColumn) Length() (int64, bool) { return 0, false }
