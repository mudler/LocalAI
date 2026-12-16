// SPDX-License-Identifier: MIT
package store

import (
	"context"
	"database/sql"
)

// ChangedRows is what a change of rows did, read back to report it: the
// database and the table, and the rows that are still there with their values.
type ChangedRows struct {
	Database DatabaseInfo
	Table    TableSchema
	// Rows are {"id": int64, "values": {column name: value}}, in the order of
	// their IDs. A row that is gone is not in it.
	Rows []map[string]any
}

// RowsByID reads at most limit of the rows ids of the table (a name, as the
// tools take it) in one snapshot of the database.
func (s *Store) RowsByID(ctx context.Context, resourceID, table string, ids []int64, limit int) (ChangedRows, error) {
	var out ChangedRows
	err := s.readTx(ctx, resourceID, func(ctx context.Context, tx *sql.Tx, m meta, cat []catalogTable) error {
		tbl, err := findTable(cat, table)
		if err != nil {
			return err
		}
		out.Database = DatabaseInfo{ResourceID: m.ResourceID, Name: m.Name, Revision: m.Revision}
		out.Table = tbl.TableSchema
		if len(ids) == 0 || limit <= 0 {
			return nil
		}
		out.Rows, err = snapshotN(ctx, tx, tbl, ids, allColumns(tbl), limit)
		return err
	})
	return out, err
}
