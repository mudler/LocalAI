package p2pgroups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// groupRow is one row of p2p_sharing_groups. Members, people and shares are
// JSON lists: a group is read and written whole.
type groupRow struct {
	ID        string `gorm:"primaryKey;size:64"`
	Name      string `gorm:"size:255;not null"`
	Members   string `gorm:"type:text"`
	People    string `gorm:"type:text"`
	Shares    string `gorm:"type:text"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TableName is the table of the groups.
func (groupRow) TableName() string { return "p2p_sharing_groups" }

type gormStore struct{ db *gorm.DB }

// NewGormStore returns a store in db, the database every frontend of a
// cluster shares.
func NewGormStore(db *gorm.DB) (Store, error) {
	if err := db.AutoMigrate(&groupRow{}); err != nil {
		return nil, fmt.Errorf("p2pgroups: migrate: %w", err)
	}
	return &gormStore{db: db}, nil
}

func toRow(g Group) (groupRow, error) {
	m, err := json.Marshal(g.Members)
	if err != nil {
		return groupRow{}, err
	}
	p, err := json.Marshal(g.People)
	if err != nil {
		return groupRow{}, err
	}
	s, err := json.Marshal(g.Shares)
	if err != nil {
		return groupRow{}, err
	}
	return groupRow{ID: g.ID, Name: g.Name, Members: string(m), People: string(p), Shares: string(s),
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}, nil
}

func (r groupRow) group() (Group, error) {
	g := Group{ID: r.ID, Name: r.Name, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Members: []string{}, People: []string{}, Shares: []ShareRef{}}
	for _, f := range []struct {
		raw string
		dst any
	}{{r.Members, &g.Members}, {r.People, &g.People}, {r.Shares, &g.Shares}} {
		if f.raw == "" {
			continue
		}
		if err := json.Unmarshal([]byte(f.raw), f.dst); err != nil {
			return Group{}, fmt.Errorf("p2pgroups: group %s: %w", r.ID, err)
		}
	}
	return g, nil
}

func (s *gormStore) List(ctx context.Context) ([]Group, error) {
	var rows []groupRow
	if err := s.db.WithContext(ctx).Order("lower(name), id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Group, 0, len(rows))
	for _, r := range rows {
		g, err := r.group()
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (s *gormStore) Get(ctx context.Context, id string) (Group, error) {
	var r groupRow
	err := s.db.WithContext(ctx).Where("id = ?", id).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Group{}, ErrNotFound
	}
	if err != nil {
		return Group{}, err
	}
	return r.group()
}

func (s *gormStore) Save(ctx context.Context, g Group) error {
	r, err := toRow(g)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Save(&r).Error
}

func (s *gormStore) Delete(ctx context.Context, id string) error {
	res := s.db.WithContext(ctx).Where("id = ?", id).Delete(&groupRow{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
