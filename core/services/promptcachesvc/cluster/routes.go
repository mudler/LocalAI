package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/promptcachesvc"
)

const (
	// RouteTTL is how long after the last request of a user on a node the node
	// may upload entries of that user. It covers a backlog on a slow link and a
	// worker that restarts.
	RouteTTL = 24 * time.Hour
	// routeStep is the precision of Route.LastAt. It spares a write for each
	// request of a busy conversation.
	routeStep = time.Minute
	// routeGrace is how long after the last request a use of an entry still
	// counts: the answer takes time, and a backend writes its last entry when
	// the model unloads.
	routeGrace = 10 * time.Minute
)

// Route records that a frontend sent a request of one namespace and model to a
// node. The name of an entry carries its namespace, so without this record a
// node could upload an entry for any user, and another node would load it. It
// is in the database because the upload can reach another frontend.
type Route struct {
	NodeID  string    `gorm:"primaryKey;size:36"`
	Model16 string    `gorm:"primaryKey;size:16"`
	NSID    string    `gorm:"column:nsid;primaryKey;size:16"`
	LastAt  time.Time `gorm:"not null;index"`
}

// TableName names the table of the routes.
func (Route) TableName() string { return "prompt_cache_cluster_routes" }

// Routed records that a request goes to nodeID now. Call it before the
// inference, so that the entry the request leaves can be uploaded, and only for
// a request whose content may be kept.
func (s *Service) Routed(ctx context.Context, nodeID, model16, nsid string) error {
	if !s.enabled() {
		return nil
	}
	now := s.now()
	if err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}, {Name: "model16"}, {Name: "nsid"}},
		DoUpdates: clause.AssignmentColumns([]string{"last_at"}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Lt{Column: clause.Column{Table: Route{}.TableName(), Name: "last_at"}, Value: dbTime(now.Add(-routeStep))},
		}},
	}).Create(&Route{NodeID: nodeID, Model16: model16, NSID: nsid, LastAt: dbTime(now)}).Error; err != nil {
		return fmt.Errorf("storing the route of a request: %w", err)
	}
	return nil
}

// lastRoute is the time of the last request of the namespace and model of e
// that went to the node, or ErrNotRouted.
func (s *Service) lastRoute(ctx context.Context, nodeID string, e Entry) (time.Time, error) {
	var r Route
	err := s.DB.WithContext(ctx).Where("node_id = ? AND model16 = ? AND nsid = ? AND last_at > ?",
		nodeID, e.Model16, e.NSID, dbTime(s.now().Add(-RouteTTL))).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, ErrNotRouted
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("reading the routes of a node: %w", err)
	}
	return r.LastAt, nil
}

// lastRoutes gives lastRoute of every model and namespace that the node served.
func (s *Service) lastRoutes(ctx context.Context, nodeID string) (map[[2]string]time.Time, error) {
	var rows []Route
	if err := s.DB.WithContext(ctx).Where("node_id = ? AND last_at > ?", nodeID, dbTime(s.now().Add(-RouteTTL))).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("reading the routes of a node: %w", err)
	}
	out := make(map[[2]string]time.Time, len(rows))
	for _, r := range rows {
		out[[2]string{r.Model16, r.NSID}] = r.LastAt
	}
	return out, nil
}

// forgetRoutes ends the right to upload what a purge covers: a node needs a new
// request of the user first.
func (s *Service) forgetRoutes(ctx context.Context, sc promptcachesvc.Scope) error {
	q := s.DB.WithContext(ctx).Where("last_at <= ?", dbTime(s.now()))
	switch {
	case sc.All:
	case sc.Model16 != "":
		q = q.Where("model16 = ?", sc.Model16)
	default:
		q = q.Where("nsid IN ?", sc.NSIDs)
	}
	if err := q.Delete(&Route{}).Error; err != nil {
		return fmt.Errorf("deleting the routes of a purge: %w", err)
	}
	return nil
}

// ForgetNode takes from a node what the frontends allowed it so far: its
// routes, its grants and its open tickets. The registry calls it when another
// holder takes the name of a node and, with it, the id. The entries stay.
func (s *Service) ForgetNode(ctx context.Context, nodeID string) error {
	db := s.DB.WithContext(ctx)
	if err := errors.Join(
		db.Where("node_id = ?", nodeID).Delete(&Route{}).Error,
		db.Where("node_id = ?", nodeID).Delete(&Grant{}).Error,
		// The sweep deletes the objects.
		db.Model(&Entry{}).Where("origin_node = ? AND state = ?", nodeID, StatePending).Update("state", StatePurged).Error,
	); err != nil {
		return fmt.Errorf("ending the prompt cache rights of a node: %w", err)
	}
	return nil
}

// notAfter bounds the last use that a worker claims by the last request that a
// frontend sent it.
func notAfter(claimed, route time.Time) time.Time {
	if limit := route.Add(routeGrace); claimed.After(limit) {
		return limit
	}
	return claimed
}
