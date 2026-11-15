package brands

// FORK(hcm): brand-scoped public pages and the list-scoped unsubscribe route.
// Plan: email-infra docs/plans/2026-11-15-creator-welcome-and-brand-pages.md (Part B).
//
// A request whose Host is a brand's link host is a "brand host" request. On a
// brand host the public pages show and change only that brand's lists: no
// global preferences, blocklist, export, wipe, public form, public lists API or
// archive. Every other host keeps upstream behavior.

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/lib/pq"
)

// HostName returns the lowercase host of a Host header value, without a port
// or a trailing dot.
func HostName(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.TrimSuffix(h, ".")
}

// BrandForHost returns the brand whose link host is host (a Host header
// value). It reads the brands fresh, like LinkResolver. An empty host or a host
// no brand uses returns false.
func (s *Service) BrandForHost(host string) (Brand, bool, error) {
	h := HostName(host)
	if h == "" {
		return Brand{}, false, nil
	}
	b, _, err := s.loadAll()
	if err != nil {
		return Brand{}, false, err
	}
	var found []Brand
	for _, x := range b {
		if x.LinkHost != "" && x.LinkHost == "https://"+h {
			found = append(found, x)
		}
	}
	switch len(found) {
	case 0:
		return Brand{}, false, nil
	case 1:
		return found[0], true, nil
	}
	// The unique index prevents this; fail closed if it ever happens.
	return Brand{}, false, fmt.Errorf("link host %s is set on %d brands", h, len(found))
}

// ListsOfBrand returns the ids, in input order, whose list belongs to brand
// slug without ambiguity. A deleted list (no tags row) belongs to no brand.
func (s *Service) ListsOfBrand(slug string, ids []int) ([]int, error) {
	b, t, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		tags, ok := t[id]
		if !ok {
			continue
		}
		if lb := BrandOfList(tags, b); !lb.Ambiguous && lb.Slug == slug {
			out = append(out, id)
		}
	}
	return out, nil
}

// ListIDByUUID returns the id of the list with this UUID. A missing list
// returns false. uuid must already be a valid UUID string.
func (s *Store) ListIDByUUID(uuid string) (int, bool, error) {
	var id int
	err := s.db.Get(&id, `SELECT id FROM lists WHERE uuid = $1`, uuid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// CampaignListIDs returns the id and current list ids of the campaign with
// this UUID (lists that still exist). A missing campaign returns false.
func (s *Store) CampaignListIDs(campUUID string) (int, []int, bool, error) {
	var campID int
	err := s.db.Get(&campID, `SELECT id FROM campaigns WHERE uuid = $1`, campUUID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	var ids []int
	if err := s.db.Select(&ids, `SELECT list_id FROM campaign_lists WHERE campaign_id = $1 AND list_id IS NOT NULL ORDER BY list_id`, campID); err != nil {
		return 0, nil, false, err
	}
	return campID, ids, true, nil
}

// UnsubscribeFromLists sets status 'unsubscribed' and updated_at = NOW() on the
// subscriber's rows for listIDs, in one statement. Rows already unsubscribed
// keep their updated_at (the email-infra gateway reads it as the withdrawal
// time). It never blocklists. With campaignID > 0 and at least one row changed,
// it also records the unsubscribe in campaign_unsubs, like upstream
// unsubscribe-by-campaign (the unique index dedupes repeats). It returns the
// number of rows changed.
func (s *Store) UnsubscribeFromLists(subID int, listIDs []int, campaignID int) (int64, error) {
	if len(listIDs) == 0 {
		return 0, nil
	}
	var n int64
	err := s.db.Get(&n, `WITH updated AS (
			UPDATE subscriber_lists SET status = 'unsubscribed', updated_at = NOW()
			WHERE subscriber_id = $1 AND list_id = ANY($2::INT[]) AND status != 'unsubscribed'
			RETURNING subscriber_id
		), attributed AS (
			INSERT INTO campaign_unsubs (campaign_id, subscriber_id)
			SELECT $3, $1 WHERE $3 > 0 AND EXISTS (SELECT 1 FROM updated)
			ON CONFLICT DO NOTHING
		)
		SELECT COUNT(*) FROM updated`, subID, pq.Array(listIDs), campaignID)
	return n, err
}
