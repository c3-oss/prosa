package handlers

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// sight is who saw whom in an organization, one pair in each place of the lists.
type sight struct {
	seen, viewers []string
	sessions      []bool
}

func sightOf(ctx context.Context, tx pgx.Tx, organization string) (sight, error) {
	var s sight
	err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(seen), '{}'), COALESCE(array_agg(viewer), '{}'), COALESCE(array_agg(sessions), '{}')
		FROM `+auth.Sight+` sight WHERE organization_id = $1`, organization).Scan(&s.seen, &s.viewers, &s.sessions)
	return s, err
}

// tell notes who sees more of someone than they saw before, and forgets what is
// no longer so. by is who made the change.
func (c change) tell(ctx context.Context, saw sight, by string) error {
	if _, err := c.Exec(ctx, `DELETE FROM new_viewers n WHERE organization_id = $1 AND NOT EXISTS (
			SELECT 1 FROM `+auth.Sight+` now WHERE now.organization_id = $1 AND now.seen = n.person_id AND now.viewer = n.viewer_id
			AND (now.sessions OR n.level = 'figures'))`, c.caller.Organization); err != nil {
		return err
	}
	_, err := c.Exec(ctx, `INSERT INTO new_viewers(organization_id, person_id, viewer_id, level, by_id)
		SELECT $1, now.seen, now.viewer, gained.level, $2
		FROM `+auth.Sight+` now
		JOIN organization_people op ON op.organization_id = $1 AND op.person_id = now.seen AND op.left_at IS NULL
		LEFT JOIN unnest($3::text[], $4::text[], $5::boolean[]) AS saw(seen, viewer, sessions) ON saw.seen = now.seen AND saw.viewer = now.viewer
		CROSS JOIN (VALUES ('figures'), ('sessions')) AS gained(level)
		WHERE now.organization_id = $1
		  AND CASE gained.level WHEN 'figures' THEN saw.seen IS NULL ELSE now.sessions AND saw.sessions IS NOT TRUE END`,
		c.caller.Organization, by, saw.seen, saw.viewers, saw.sessions)
	return err
}

// newViewers has the most that each new viewer sees of the caller. What the caller
// gave them is no news.
func newViewers(ctx context.Context, db querier, caller auth.Caller, out *prosav1.OrganizationsServiceMeResponse) error {
	name := func(id string) string { return `(SELECT ` + nameIn("$1") + ` FROM people p WHERE p.id = ` + id + `)` }
	list, err := collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.NewViewer, error) {
		var v prosav1.NewViewer
		var at time.Time
		err := row.Scan(&v.Name, &v.Level, &v.By, &v.ByThemselves, &at, &out.NewViewersUntil)
		v.At = timestamppb.New(at)
		return &v, err
	}, `
		SELECT `+name("viewer_id")+` AS name, level, `+name("by_id")+`, by_id = viewer_id, at, until
		FROM (
			SELECT DISTINCT ON (n.viewer_id) n.*, MAX(n.id) OVER () AS until
			FROM new_viewers n JOIN `+auth.Sight+` sight ON sight.organization_id = $1 AND sight.seen = $2 AND sight.viewer = n.viewer_id
			WHERE n.organization_id = $1 AND n.person_id = $2 AND (sight.sessions OR n.level = 'figures')
			ORDER BY n.viewer_id, n.level DESC
		) n
		WHERE by_id <> $2
		ORDER BY level DESC, at DESC, lower(`+name("viewer_id")+`)`, caller.Organization, caller.Person)
	out.NewViewers = list
	return err
}

func (h *OrganizationsHandler) PutAwayNewViewers(ctx context.Context, req *connect.Request[prosav1.OrganizationsServicePutAwayNewViewersRequest]) (*connect.Response[prosav1.OrganizationsServicePutAwayNewViewersResponse], error) {
	caller := auth.CallerFrom(ctx)
	if _, err := h.Pool.Exec(ctx, `DELETE FROM new_viewers WHERE organization_id = $1 AND person_id = $2 AND id <= $3`,
		caller.Organization, caller.Person, req.Msg.Until); err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(&prosav1.OrganizationsServicePutAwayNewViewersResponse{}), nil
}
