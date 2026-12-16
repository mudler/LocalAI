// SPDX-License-Identifier: MIT
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/addons/tables"
	"github.com/mudler/LocalAI/addons/tables/internal/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// The event types of the rows. The manifest declares them under
// capabilities.events, with the fields every row has; the columns of a table
// are its dynamic fields, which describe lists.
const (
	EventRowCreated = "tables.row.created"
	EventRowUpdated = "tables.row.updated"
	EventRowDeleted = "tables.row.deleted"
)

// The setup items of the row events: the database (a resource the host
// lists) and the table in it (from describe).
const (
	setupDatabase = "database"
	setupTable    = "table"
)

// MaxRowEvents bounds the rows one change reports: a change of more rows
// reports the first ones only, so a bulk insert does not flood the owner's
// automations.
const MaxRowEvents = 50

// rowEventTypes maps a row change to the type of its events.
var rowEventTypes = map[string]string{
	store.KindRowInsert: EventRowCreated,
	store.KindRowUpdate: EventRowUpdated,
	store.KindRowDelete: EventRowDeleted,
}

// Emitter reports a change to the host (the events.emit host operation) for
// the live call operationID.
type Emitter interface {
	Emit(ctx context.Context, operationID, typ string, payload any, dedupe string) error
}

// fieldTypes maps a column type to the type of its event field.
var fieldTypes = map[string]string{
	store.TypeText:     contract.FieldText,
	store.TypeInteger:  contract.FieldNumber,
	store.TypeReal:     contract.FieldNumber,
	store.TypeBoolean:  contract.FieldYesNo,
	store.TypeDateTime: contract.FieldTime,
}

// Watcher returns the handler of the /events route: the describe of the row
// events.
func Watcher() (*events.Watcher, error) {
	m, err := contract.ParseManifest(tables.Manifest)
	if err != nil {
		return nil, err
	}
	w := events.NewWatcher(m.Capabilities.Events)
	return w, nil
}

// Events answers the /events route. It is set up on first use.
func (t *Tables) Events(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	t.watchOnce.Do(func() {
		w, err := Watcher()
		if err == nil {
			for _, typ := range []string{EventRowCreated, EventRowUpdated, EventRowDeleted} {
				if err = w.Handle(typ, events.Source{Describe: t.describe}); err != nil {
					break
				}
			}
		}
		t.watcher, t.watchErr = w, err
	})
	if t.watchErr != nil {
		return contract.EventsResponse{}, t.watchErr
	}
	return t.watcher.Events(ctx, req)
}

var _ contract.EventsRuntime = (*Tables)(nil)

// describe lists the tables of the chosen database and, once a table is
// chosen, its columns as the fields of the row values. The host checked that
// the database is one the person may use before it asked.
func (t *Tables) describe(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	db := req.Setup[setupDatabase]
	if db == "" {
		return contract.EventsResponse{Choices: map[string][]contract.EventChoice{setupTable: {}}}, nil
	}
	s, err := t.Store.Inspect(ctx, db)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInvalidID) {
			return contract.EventsResponse{}, fmt.Errorf("%w: no such database", protocol.ErrBadRequest)
		}
		return contract.EventsResponse{}, err
	}
	choices := []contract.EventChoice{}
	var chosen *store.TableSchema
	for i, tb := range s.Detail {
		if len(choices) == contract.MaxEventChoices {
			break
		}
		choices = append(choices, contract.EventChoice{ID: tb.ID, Label: contract.Localized{Text: shortLabel(tb.Name)}})
		if tb.ID == req.Setup[setupTable] {
			chosen = &s.Detail[i]
		}
	}
	out := contract.EventsResponse{Choices: map[string][]contract.EventChoice{setupTable: choices}}
	if chosen != nil {
		out.Fields = columnFields(chosen.Columns)
	}
	return out, nil
}

// columnFields are the fields of the values of a row of a table with these
// columns, under row.values. A column whose name is not a path segment has no
// field: its value is still in the payload.
func columnFields(cols []store.ColumnSchema) []contract.EventField {
	out := []contract.EventField{}
	for _, c := range cols {
		if len(out) == contract.MaxEventFields {
			break
		}
		typ, ok := fieldTypes[c.Type]
		path := "row.values." + c.Name
		if !ok || !contract.ValidEventPath(path) {
			continue
		}
		out = append(out, contract.EventField{Path: path, Type: typ, Label: contract.Localized{Text: shortLabel(c.Name)}})
	}
	return out
}

// shortLabel cuts a name to the length of a label.
func shortLabel(s string) string {
	if utf8.RuneCountInString(s) <= contract.MaxEventLabelChars {
		return s
	}
	r := []rune(s)
	return string(r[:contract.MaxEventLabelChars-1]) + "…"
}

// rowEvent is the payload of a row event.
type rowEvent struct {
	Database named    `json:"database"`
	Table    named    `json:"table"`
	Row      rowValue `json:"row"`
}

type named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type rowValue struct {
	ID int64 `json:"id"`
	// Key names the row in all of the person's tables.
	Key    string         `json:"key"`
	Title  string         `json:"title"`
	Values map[string]any `json:"values,omitempty"`
}

// emitRows reports the rows a committed change made, added or deleted, under
// the live call of the change. A failure is logged and never fails the change.
func (t *Tables) emitRows(ctx context.Context, env contract.Envelope, r contract.Receipt) {
	if t.Emitter == nil || r.State != contract.ReceiptCommitted || env.Request.OperationID == "" {
		return
	}
	var done struct {
		Kind string `json:"kind"`
		// Rows is what an undo did to the rows.
		Rows  string  `json:"rows"`
		Table string  `json:"table"`
		IDs   []int64 `json:"ids"`
	}
	if json.Unmarshal(r.Result.Payload, &done) != nil || len(done.IDs) == 0 {
		return
	}
	if done.Kind == "undo" {
		done.Kind = done.Rows
	}
	typ, ok := rowEventTypes[done.Kind]
	if !ok {
		return
	}
	ids := done.IDs
	if len(ids) > MaxRowEvents {
		xlog.Debug("tables: a change of many rows reports the first ones only", "rows", len(ids), "reported", MaxRowEvents)
		ids = ids[:MaxRowEvents]
	}
	limit := len(ids)
	if typ == EventRowDeleted {
		limit = 0 // the rows are gone; their IDs are what is left
	}
	got, err := t.Store.RowsByID(ctx, env.Request.ResourceID, done.Table, ids, limit)
	if err != nil {
		xlog.Debug("tables: the change was not reported", "error", err)
		return
	}
	values := map[int64]map[string]any{}
	for _, row := range got.Rows {
		id, _ := row["id"].(int64)
		v, _ := row["values"].(map[string]any)
		values[id] = v
	}
	db := named{ID: got.Database.ResourceID, Name: got.Database.Name}
	tb := named{ID: got.Table.ID, Name: got.Table.Name}
	// The operation makes the change unique: a replay of the same operation
	// reports nothing new.
	sum := sha256.Sum256([]byte(env.Request.OperationID))
	change := hex.EncodeToString(sum[:12])
	for _, id := range ids {
		row := rowValue{ID: id, Key: db.ID + "/" + tb.ID + "/" + strconv.FormatInt(id, 10), Title: "Row " + strconv.FormatInt(id, 10)}
		if typ != EventRowDeleted {
			v, ok := values[id]
			if !ok {
				continue // changed again since
			}
			row.Values = v
			row.Title = rowTitle(got.Table.Columns, v, row.Title)
		}
		payload := rowEvent{Database: db, Table: tb, Row: row}
		dedupe := row.Key + "@" + typ[len("tables.row."):] + "@" + change
		if err := t.Emitter.Emit(ctx, env.Request.OperationID, typ, payload, dedupe); err != nil {
			xlog.Debug("tables: the change was not reported", "type", typ, "error", err)
			return
		}
	}
}

// rowTitle is the first text value of a row, in the order of the columns.
func rowTitle(cols []store.ColumnSchema, v map[string]any, fallback string) string {
	for _, c := range cols {
		if c.Type != store.TypeText {
			continue
		}
		if s, ok := v[c.Name].(string); ok && s != "" {
			return shortLabel(s)
		}
	}
	return fallback
}
