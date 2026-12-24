package mcpconns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type connectorRow struct {
	ID         string `gorm:"primaryKey;size:64"`
	Owner      string `gorm:"index;size:255;not null;uniqueIndex:idx_studio_mcp_owner_name"`
	Name       string `gorm:"size:255;uniqueIndex:idx_studio_mcp_owner_name"`
	Transport  string `gorm:"size:16"`
	URL        string
	Command    string
	Args       string
	Secrets    []byte
	OAuth      bool
	HasToken   bool
	HasHeaders bool
	HasEnv     bool
	Enabled    bool
	AgentsOnly bool
	Created    time.Time
	Updated    time.Time
	// The plugin columns came later: empty for the connectors a user made,
	// so AutoMigrate is their migration.
	PluginInstallID string `gorm:"index;size:64"`
	PluginServer    string `gorm:"size:255"`
	PluginDigest    string `gorm:"size:80"`
	PluginRevision  string `gorm:"size:32"`
}

func (connectorRow) TableName() string { return "studio_mcp_connectors" }

type gormStore struct{ db *gorm.DB }

// NewGORM returns a Store on db (SQLite or PostgreSQL) and creates its table.
func NewGORM(db *gorm.DB) (Store, error) {
	if db == nil {
		return nil, errors.New("mcpconns: nil *gorm.DB")
	}
	if err := db.AutoMigrate(&connectorRow{}); err != nil {
		return nil, fmt.Errorf("mcpconns: migrate: %w", err)
	}
	return &gormStore{db: db}, nil
}

func (r connectorRow) connector() (Connector, error) {
	c := Connector{ID: r.ID, Owner: r.Owner, Name: r.Name, Transport: r.Transport, URL: r.URL, Command: r.Command,
		OAuth: r.OAuth, Secrets: append([]byte(nil), r.Secrets...), HasToken: r.HasToken, HasHeaders: r.HasHeaders, HasEnv: r.HasEnv,
		Enabled: r.Enabled, AgentsOnly: r.AgentsOnly, Created: r.Created.UTC(), Updated: r.Updated.UTC(),
		PluginInstallID: r.PluginInstallID, PluginServer: r.PluginServer, PluginDigest: r.PluginDigest,
		PluginRevision: r.PluginRevision}
	if r.Args != "" {
		if err := json.Unmarshal([]byte(r.Args), &c.Args); err != nil {
			return c, err
		}
	}
	return c, nil
}

func (s *gormStore) Put(ctx context.Context, c Connector) error {
	return s.put(ctx, nil, c)
}

func (s *gormStore) Replace(ctx context.Context, old, next Connector) error {
	return s.put(ctx, &old, next)
}

func (s *gormStore) put(ctx context.Context, old *Connector, c Connector) error {
	args := ""
	if len(c.Args) > 0 {
		raw, _ := json.Marshal(c.Args)
		args = string(raw)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&connectorRow{}).Where("owner = ? AND name = ? AND id <> ?", c.Owner, c.Name, c.ID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrNameTaken
		}
		row := &connectorRow{OAuth: c.OAuth, ID: c.ID, Owner: c.Owner, Name: c.Name, Transport: c.Transport, URL: c.URL, Command: c.Command,
			Args: args, Secrets: c.Secrets, HasToken: c.HasToken, HasHeaders: c.HasHeaders, HasEnv: c.HasEnv, Enabled: c.Enabled,
			AgentsOnly: c.AgentsOnly, Created: c.Created, Updated: c.Updated,
			PluginInstallID: c.PluginInstallID, PluginServer: c.PluginServer, PluginDigest: c.PluginDigest,
			PluginRevision: c.PluginRevision}
		if old == nil {
			return tx.Save(row).Error
		}
		// Save would insert again after a concurrent deletion.
		q := tx.Model(&connectorRow{}).Where("id = ? AND updated = ?", old.ID, old.Updated)
		if old.Secrets == nil {
			q = q.Where("secrets IS NULL")
		} else {
			q = q.Where("secrets = ?", old.Secrets)
		}
		result := q.Select("*").Updates(row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrChanged
		}
		return nil
	})
}

func (s *gormStore) Get(ctx context.Context, id string) (Connector, error) {
	var r connectorRow
	err := s.db.WithContext(ctx).Where("id = ?", id).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Connector{}, ErrNotFound
	}
	if err != nil {
		return Connector{}, err
	}
	return r.connector()
}

func (s *gormStore) List(ctx context.Context, owner string) ([]Connector, error) {
	var rows []connectorRow
	if err := s.db.WithContext(ctx).Where("owner = ?", owner).Order("name, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Connector, 0, len(rows))
	for _, r := range rows {
		c, err := r.connector()
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *gormStore) Delete(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Where("id = ?", id).Delete(&connectorRow{}).Error
}

func (s *gormStore) ListPlugin(ctx context.Context, installID string) ([]Connector, error) {
	if installID == "" {
		return nil, nil
	}
	var rows []connectorRow
	if err := s.db.WithContext(ctx).Where("plugin_install_id = ?", installID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Connector, 0, len(rows))
	for _, r := range rows {
		c, err := r.connector()
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
