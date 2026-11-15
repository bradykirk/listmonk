#!/usr/bin/env bash
# FORK(hcm) e2e: brand-scoped public pages and /unsubscribe/:listUUID/:subUUID.
# Plan: email-infra docs/plans/2026-11-15-creator-welcome-and-brand-pages.md (Part B).
#
# Runs a local build against a throwaway database on a LOCAL Postgres and
# checks the pages through Host headers. No mail is sent (no campaign starts).
#
# Usage: PGDSN='postgres://lmtest:lmtest@127.0.0.1:55432/lmtest?sslmode=disable' bash scripts/fork/brand-pages-e2e.sh
set -euo pipefail

PGDSN=${PGDSN:?set PGDSN to a local admin DSN}
case "$PGDSN" in *127.0.0.1*|*localhost*) ;; *) echo "PGDSN must be local" >&2; exit 1 ;; esac
APP_ADDR="127.0.0.1:19124"
ROOT="$(git rev-parse --show-toplevel)"
WORK="$(mktemp -d)"
DB="lm_brandpages_$$"
APP_PID=""

proto=${PGDSN%%://*}; rest=${PGDSN#*://}; cred=${rest%%@*}; hostpart=${rest#*@}; hostport=${hostpart%%/*}
PGUSER_=${cred%%:*}; PGPASS_=${cred#*:}; PGHOST_=${hostport%%:*}; PGPORT_=${hostport##*:}
DBDSN="$proto://$cred@$hostport/$DB?sslmode=disable"

cleanup() {
  if [ -n "$APP_PID" ]; then kill "$APP_PID" 2>/dev/null || true; fi
  psql "$PGDSN" -qc "DROP DATABASE IF EXISTS $DB" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; [ -f "$WORK/app.log" ] && tail -20 "$WORK/app.log" >&2; exit 1; }
pass() { echo "ok:   $*"; }
sql() { psql "$DBDSN" -Atq -v ON_ERROR_STOP=1 -c "$1"; }
get() { curl -s -o "$WORK/body" -w '%{http_code}' -H "Host: $1" "http://$APP_ADDR$2"; }
post() { curl -s -o "$WORK/body" -w '%{http_code}' -H "Host: $1" -X POST --data "$3" "http://$APP_ADDR$2"; }
body_has() { grep -q -- "$1" "$WORK/body"; }

psql "$PGDSN" -qc "CREATE DATABASE $DB" >/dev/null
export LISTMONK_db__host="$PGHOST_" LISTMONK_db__port="$PGPORT_" LISTMONK_db__user="$PGUSER_" \
  LISTMONK_db__password="$PGPASS_" LISTMONK_db__database="$DB" LISTMONK_db__ssl_mode=disable \
  LISTMONK_app__address="$APP_ADDR"

mkdir -p "$ROOT/frontend/dist"
(cd "$ROOT" && go build -o "$WORK/listmonk" ./cmd)
(cd "$ROOT" && "$WORK/listmonk" --config '' --install --idempotent --yes) >"$WORK/install.log" 2>&1 || { cat "$WORK/install.log"; fail install; }

# Fixtures: RI public list, CT private list, TA private list; one shared subscriber on all three;
# a CT campaign; brand link hosts; every privacy feature and the public pages on.
sql "UPDATE settings SET value='true' WHERE key IN ('privacy.allow_preferences','privacy.allow_blocklist','privacy.allow_export','privacy.allow_wipe','app.enable_public_subscription_page','app.enable_public_archive')"
sql "UPDATE settings SET value='\"https://news.rangeinsiders.example/logo.png\"' WHERE key='app.logo_url'"
sql "INSERT INTO lists (id, uuid, name, type, optin, tags) VALUES
  (101, '11111111-1111-1111-1111-111111111111', 'RI Newsletter', 'public', 'single', '{ri}'),
  (156, '56565656-5656-5656-5656-565656565656', 'CT Site Signups', 'private', 'single', '{ct}'),
  (165, '65656565-6565-6565-6565-656565656565', 'TA Signups', 'private', 'single', '{ta}');
INSERT INTO subscribers (id, uuid, email, first_name, status) VALUES
  (901, 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa', 'shared@example.com', 'Shared', 'enabled');
INSERT INTO subscriber_lists (subscriber_id, list_id, status, updated_at) VALUES
  (901, 101, 'confirmed', now() - interval '1 day'), (901, 156, 'confirmed', now() - interval '1 day'),
  (901, 165, 'confirmed', now() - interval '1 day');
INSERT INTO campaigns (id, uuid, name, subject, from_email, body, messenger, status, template_id) VALUES
  (801, 'cccccccc-cccc-cccc-cccc-cccccccccccc', 'CT seed', 'S', 'deals@news.civtac.club', 'b', 'email-ct', 'finished', NULL);
INSERT INTO campaign_lists (campaign_id, list_id, list_name) VALUES (801, 156, 'CT Site Signups');"

(cd "$ROOT" && exec "$WORK/listmonk" --config '') >"$WORK/app.log" 2>&1 &
APP_PID=$!
for _ in $(seq 1 60); do curl -sf "http://$APP_ADDR/health" >/dev/null 2>&1 && break; sleep 0.5; done
curl -sf "http://$APP_ADDR/health" >/dev/null || fail "app did not start"
# Brands are seeded on first start; the public pages read them fresh.
sql "UPDATE ext.brands SET link_host='https://news.civtac.club', name='Civilian Tactical' WHERE slug='ct'"
sql "UPDATE ext.brands SET link_host='https://news.tacticaladvisor.net' WHERE slug='ta'"
[ "$(sql "SELECT count(*) FROM ext.brands WHERE link_host <> ''")" = 2 ] || fail "brand fixture"

CT=news.civtac.club; RI=localhost:9000
SUB=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa; CAMP=cccccccc-cccc-cccc-cccc-cccccccccccc
L_CT=56565656-5656-5656-5656-565656565656; L_TA=65656565-6565-6565-6565-656565656565
status() { sql "SELECT list_id || ':' || status FROM subscriber_lists WHERE subscriber_id=901 ORDER BY list_id" | tr '\n' ' '; }

echo "== campaign unsubscribe page on the CT host"
[ "$(get $CT "/subscription/$CAMP/$SUB?manage=true")" = 200 ] || fail "page status"
body_has "Civilian Tactical" || fail "brand name missing"
for bad in localhost:9000 "RI Newsletter" "TA Signups" "subscription/form" "archive.xml" 'img src="http' 'name="blocklist"' 'name="manage"' "data-form"; do
  body_has "$bad" && fail "page contains $bad"
done
pass "page: CT name only, no global controls, no other lists"

echo "== campaign unsubscribe POST with manage, blocklist and an RI list"
[ "$(post $CT "/subscription/$CAMP/$SUB" "manage=true&blocklist=true&l=11111111-1111-1111-1111-111111111111")" = 200 ] || fail "post status"
[ "$(status)" = "101:confirmed 156:unsubscribed 165:confirmed " ] || fail "lists after post: $(status)"
[ "$(sql "SELECT status FROM subscribers WHERE id=901")" = enabled ] || fail "subscriber blocklisted"
[ "$(sql "SELECT count(*) FROM campaign_unsubs WHERE campaign_id=801 AND subscriber_id=901")" = 1 ] || fail "campaign unsubscribe not attributed"
pass "POST unsubscribed CT only, no blocklist"
sql "UPDATE subscriber_lists SET status='confirmed', updated_at=now() - interval '1 day' WHERE subscriber_id=901"

echo "== /unsubscribe/:list/:sub"
[ "$(get $CT "/unsubscribe/$L_CT/$SUB")" = 200 ] || fail "GET confirm page"
body_has "Civilian Tactical" || fail "confirm page brand"
[ "$(status)" = "101:confirmed 156:confirmed 165:confirmed " ] || fail "GET changed something"
[ "$(post $CT "/unsubscribe/$L_TA/$SUB" "List-Unsubscribe=One-Click")" = 404 ] || fail "TA list on CT host must 404"
[ "$(post $RI "/unsubscribe/$L_CT/$SUB" "List-Unsubscribe=One-Click")" = 404 ] || fail "CT list on RI host must 404"
[ "$(post $CT "/unsubscribe/$L_CT/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" "List-Unsubscribe=One-Click")" = 404 ] || fail "unknown subscriber must 404"
[ "$(status)" = "101:confirmed 156:confirmed 165:confirmed " ] || fail "refused requests changed something"
[ "$(post $CT "/unsubscribe/$L_CT/$SUB" "List-Unsubscribe=One-Click")" = 200 ] || fail "one-click"
[ "$(status)" = "101:confirmed 156:unsubscribed 165:confirmed " ] || fail "one-click lists: $(status)"
t1=$(sql "SELECT updated_at FROM subscriber_lists WHERE subscriber_id=901 AND list_id=156")
[ "$(post $CT "/unsubscribe/$L_CT/$SUB" "List-Unsubscribe=One-Click")" = 200 ] || fail "repeat"
[ "$(sql "SELECT updated_at FROM subscriber_lists WHERE subscriber_id=901 AND list_id=156")" = "$t1" ] || fail "repeat moved updated_at"
[ "$(post $CT "/unsubscribe/00000000-0000-0000-0000-000000000000/$SUB" "x=1")" = 200 ] || fail "missing list page"
pass "list-scoped unsubscribe, one-click, refusals, repeat"

echo "== routes a brand host must not serve"
for p in "GET /subscription/form" "GET /api/public/lists" "GET /archive" "GET /archive.xml" "GET /api/public/archive" "GET /subscription/optin/$SUB"; do
  [ "$(get $CT "${p#GET }")" = 404 ] || fail "$p on CT host"
done
[ "$(post $CT /api/public/subscription '{"email":"new@example.com","list_uuids":["11111111-1111-1111-1111-111111111111"]}')" = 404 ] || fail "public subscription API on CT host"
[ "$(post $CT "/subscription/export/$SUB" "")" = 404 ] || fail "export on CT host"
[ "$(post $CT "/subscription/wipe/$SUB" "")" = 404 ] || fail "wipe on CT host"
[ "$(sql "SELECT count(*) FROM subscribers WHERE email='new@example.com'")" = 0 ] || fail "subscriber created via CT host"
[ "$(sql "SELECT count(*) FROM subscribers WHERE id=901")" = 1 ] || fail "wipe ran"
pass "form, lists API, archive, opt-in, export, wipe: 404 on the CT host"

echo "== RI host keeps upstream behavior"
[ "$(get $RI /subscription/form)" = 200 ] || fail "RI form"
body_has "RI Newsletter" || fail "RI form lists"
[ "$(get $RI /api/public/lists)" = 200 ] || fail "RI lists API"
[ "$(get $RI "/subscription/$CAMP/$SUB?manage=true")" = 200 ] || fail "RI manage page"
body_has 'name="manage"' || fail "RI manage form missing"
pass "RI host unchanged"

echo "ALL PASSED"
