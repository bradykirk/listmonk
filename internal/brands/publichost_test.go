package brands

import (
	"errors"
	"testing"
	"time"
)

func hostSvc(loadErr error) *Service {
	b := guardBrands()
	b[1].LinkHost = "https://news.tacticaladvisor.net"
	b[2].LinkHost = "https://news.civtac.club"
	b[2].Name = "Civilian Tactical"
	tags := map[int][]string{3: {"ri"}, 17: {"ta"}, 56: {"ct"}, 68: {"ct", "seed"}, 70: {"ct", "ta"}, 40: {"misc"}}
	return &Service{load: func() ([]Brand, map[int][]string, error) { return b, tags, loadErr }}
}

func TestHostName(t *testing.T) {
	for in, want := range map[string]string{
		"News.CivTac.Club":       "news.civtac.club",
		"news.civtac.club:443":   "news.civtac.club",
		" news.civtac.club. ":    "news.civtac.club",
		"[::1]:9000":             "::1",
		"":                       "",
		"news.rangeinsiders.com": "news.rangeinsiders.com",
	} {
		if got := HostName(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestBrandForHost(t *testing.T) {
	s := hostSvc(nil)
	b, ok, err := s.BrandForHost("News.CivTac.Club:443")
	if err != nil || !ok || b.Slug != "ct" || b.Name != "Civilian Tactical" {
		t.Fatalf("ct host: %+v %v %v", b, ok, err)
	}
	for _, h := range []string{"news.rangeinsiders.com", "", "civtac.club", "evil.news.civtac.club", "localhost:9000"} {
		if _, ok, err := s.BrandForHost(h); ok || err != nil {
			t.Errorf("%q: must not match (ok=%v err=%v)", h, ok, err)
		}
	}
	// A brand without a link host never matches an empty host.
	if _, ok, _ := s.BrandForHost("https://"); ok {
		t.Error("empty host matched")
	}
	dup := hostSvc(nil)
	dupLoad := dup.load
	dup.load = func() ([]Brand, map[int][]string, error) {
		b, t, err := dupLoad()
		b[0].LinkHost = "https://news.civtac.club"
		return b, t, err
	}
	if _, ok, err := dup.BrandForHost("news.civtac.club"); ok || err == nil {
		t.Fatalf("duplicate host must fail closed: ok=%v err=%v", ok, err)
	}
	boom := errors.New("db down")
	if _, ok, err := hostSvc(boom).BrandForHost("news.civtac.club"); ok || !errors.Is(err, boom) {
		t.Fatalf("load error: ok=%v err=%v", ok, err)
	}
}

func TestListsOfBrand(t *testing.T) {
	s := hostSvc(nil)
	// 70 is ambiguous (ct and ta), 99 is a deleted list, 3 is RI.
	got, err := s.ListsOfBrand("ct", []int{3, 56, 68, 70, 99, 17})
	if err != nil || len(got) != 2 || got[0] != 56 || got[1] != 68 {
		t.Fatalf("ct: %v %v", got, err)
	}
	if got, _ := s.ListsOfBrand("ta", []int{56, 3}); len(got) != 0 {
		t.Fatalf("ta: %v", got)
	}
}

// The unsubscribe write changes only the given lists, sets updated_at on a
// change, keeps it on a repeat, and never blocklists.
func TestUnsubscribeFromListsDB(t *testing.T) {
	db := testDB(t)
	if err := Bootstrap(db); err != nil {
		t.Fatal(err)
	}
	db.MustExec(`INSERT INTO lists (id, uuid, name, type, tags) VALUES
		(1, '11111111-1111-1111-1111-111111111111', 'RI', 'public', '{ri}'),
		(56, '56565656-5656-5656-5656-565656565656', 'CT', 'private', '{ct}'),
		(65, '65656565-6565-6565-6565-656565656565', 'TA', 'private', '{ta}');
		INSERT INTO subscribers (id, uuid, email, status) VALUES (7, gen_random_uuid(), 's@example.com', 'enabled');
		INSERT INTO subscriber_lists (subscriber_id, list_id, status, updated_at) VALUES
		(7, 1, 'confirmed', now() - interval '1 day'),
		(7, 56, 'confirmed', now() - interval '1 day'),
		(7, 65, 'confirmed', now() - interval '1 day');
		INSERT INTO campaigns (id, uuid, name, subject, from_email, body, messenger, status) VALUES
		(9, '99999999-9999-9999-9999-999999999999', 'C', 'S', 'a@b.c', 'b', 'email-ct', 'finished');
		INSERT INTO campaign_lists (campaign_id, list_id, list_name) VALUES (9, 56, 'CT'), (9, 1, 'RI')`)
	s := NewStore(db)

	// The unique index: one brand per link host.
	db.MustExec(`INSERT INTO ext.brands (slug, name, link_host) VALUES ('ct', 'CT', 'https://news.civtac.club'), ('ta', 'TA', ''), ('ri', 'RI', '')`)
	db.MustExec(`UPDATE ext.brands SET link_host = 'https://news.tacticaladvisor.net' WHERE slug = 'ri'`)
	db.MustExec(`UPDATE ext.brands SET link_host = '' WHERE slug = 'ri'`)
	if _, err := db.Exec(`UPDATE ext.brands SET link_host = 'https://news.civtac.club' WHERE slug = 'ta'`); err == nil {
		t.Fatal("two brands with one link host must be refused")
	}

	id, ok, err := s.ListIDByUUID("56565656-5656-5656-5656-565656565656")
	if err != nil || !ok || id != 56 {
		t.Fatalf("list by uuid: %d %v %v", id, ok, err)
	}
	if _, ok, err := s.ListIDByUUID("00000000-0000-0000-0000-000000000000"); ok || err != nil {
		t.Fatalf("missing list: %v %v", ok, err)
	}
	campID, ids, ok, err := s.CampaignListIDs("99999999-9999-9999-9999-999999999999")
	if err != nil || !ok || campID != 9 || len(ids) != 2 || ids[0] != 1 || ids[1] != 56 {
		t.Fatalf("campaign lists: %d %v %v %v", campID, ids, ok, err)
	}
	if _, _, ok, err := s.CampaignListIDs("00000000-0000-0000-0000-000000000000"); ok || err != nil {
		t.Fatalf("missing campaign: %v %v", ok, err)
	}

	before := time.Now().Add(-time.Minute)
	n, err := s.UnsubscribeFromLists(7, []int{56}, 9)
	if err != nil || n != 1 {
		t.Fatalf("unsubscribe: %d %v", n, err)
	}
	type row struct {
		ListID  int       `db:"list_id"`
		Status  string    `db:"status"`
		Updated time.Time `db:"updated_at"`
	}
	read := func() map[int]row {
		var rows []row
		if err := db.Select(&rows, `SELECT list_id, status::TEXT AS status, updated_at FROM subscriber_lists WHERE subscriber_id = 7`); err != nil {
			t.Fatal(err)
		}
		out := map[int]row{}
		for _, r := range rows {
			out[r.ListID] = r
		}
		return out
	}
	r := read()
	if r[56].Status != "unsubscribed" || !r[56].Updated.After(before) {
		t.Fatalf("56: %+v", r[56])
	}
	if r[1].Status != "confirmed" || r[65].Status != "confirmed" || r[1].Updated.After(before) || r[65].Updated.After(before) {
		t.Fatalf("other lists changed: %+v", r)
	}
	var status string
	db.Get(&status, `SELECT status::TEXT FROM subscribers WHERE id = 7`)
	if status != "enabled" {
		t.Fatalf("subscriber status %q", status)
	}

	first := r[56].Updated
	time.Sleep(20 * time.Millisecond)
	if n, err := s.UnsubscribeFromLists(7, []int{56}, 9); err != nil || n != 0 {
		t.Fatalf("repeat: %d %v", n, err)
	}
	if got := read()[56].Updated; !got.Equal(first) {
		t.Fatalf("repeat moved updated_at: %v -> %v", first, got)
	}
	var unsubs int
	db.Get(&unsubs, `SELECT COUNT(*) FROM campaign_unsubs WHERE campaign_id = 9 AND subscriber_id = 7`)
	if unsubs != 1 {
		t.Fatalf("campaign_unsubs rows: %d, want 1 (attributed once, repeat deduped)", unsubs)
	}
	// Without a campaign (the /unsubscribe route), no attribution row.
	db.MustExec(`UPDATE subscriber_lists SET status = 'confirmed' WHERE subscriber_id = 7 AND list_id = 65`)
	if n, err := s.UnsubscribeFromLists(7, []int{65}, 0); err != nil || n != 1 {
		t.Fatalf("no campaign: %d %v", n, err)
	}
	db.Get(&unsubs, `SELECT COUNT(*) FROM campaign_unsubs`)
	if unsubs != 1 {
		t.Fatalf("campaign_unsubs rows after a list unsubscribe: %d, want 1", unsubs)
	}
	if n, err := s.UnsubscribeFromLists(7, nil, 9); err != nil || n != 0 {
		t.Fatalf("no lists: %d %v", n, err)
	}
}
