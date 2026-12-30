// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Postgres observes a named physical standby. It never changes database
// roles, replication slots, synchronous_commit, or the operator's WAL policy.
type Postgres struct {
	URL, Standby string
	Collections  bool
}

func (p *Postgres) Dataset() Dataset {
	d := dataset("core.postgres", "PostgreSQL standby", false, 30)
	if p.Collections {
		d.ID = "core.collection-postgres"
		d.Name = "Collection PostgreSQL standby"
	}
	d.Adapter = "postgres"
	d.Modes = []string{Off, External}
	d.Default.Mode = Off
	if p.Standby != "" {
		d.Default.Mode = External
		d.Default.Required = true
	}
	return d
}

func (p *Postgres) Capture(context.Context, Policy, Writer) error { return ErrUnsupported }

func (p *Postgres) Check(ctx context.Context) (string, error) {
	if p.Standby == "" {
		return "", errors.New("configure the PostgreSQL standby application name")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, p.URL)
	if err != nil {
		return "", errors.New("cannot connect to PostgreSQL for replication status")
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var lsn string
	if err = conn.QueryRow(ctx, "SELECT pg_current_wal_flush_lsn()::text").Scan(&lsn); err != nil {
		return "", errors.New("cannot read the primary WAL position")
	}
	for {
		var ok bool
		err = conn.QueryRow(ctx, `SELECT count(*) = 1 AND COALESCE(bool_and(state = 'streaming' AND flush_lsn >= $2::text::pg_lsn),false)
            FROM pg_stat_replication WHERE application_name = $1`, p.Standby, lsn).Scan(&ok)
		if err != nil {
			return "", errors.New("cannot check PostgreSQL replication status")
		}
		if ok {
			return lsn, nil
		}
		select {
		case <-ctx.Done():
			return "", errors.New("PostgreSQL standby has not confirmed a durable flush")
		case <-time.After(250 * time.Millisecond):
		}
	}
}
