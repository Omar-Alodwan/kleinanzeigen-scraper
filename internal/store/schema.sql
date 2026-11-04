CREATE TABLE IF NOT EXISTS searches (
  id            INTEGER PRIMARY KEY,
  name          TEXT NOT NULL,
  keyword       TEXT NOT NULL,
  category_id   TEXT NOT NULL DEFAULT '',
  category_name TEXT NOT NULL DEFAULT '',
  location_id   TEXT NOT NULL DEFAULT '',
  location_name TEXT NOT NULL DEFAULT '',
  distance_km   INTEGER NOT NULL DEFAULT 0,
  min_price     INTEGER NOT NULL DEFAULT 0,
  max_price     INTEGER NOT NULL DEFAULT 0,
  private_only  INTEGER NOT NULL DEFAULT 0,
  exclude       TEXT NOT NULL DEFAULT '',
  require       TEXT NOT NULL DEFAULT '',
  offers_only   INTEGER NOT NULL DEFAULT 1,
  max_age_days  INTEGER NOT NULL DEFAULT 30, -- 0: no limit
  attrs         TEXT NOT NULL DEFAULT '{}',
  interval_min  INTEGER NOT NULL DEFAULT 300,
  ends_at       INTEGER NOT NULL DEFAULT 0,
  paused        INTEGER NOT NULL DEFAULT 0,
  baseline      INTEGER NOT NULL DEFAULT 1, -- next run records ads silently
  next_run_at   INTEGER NOT NULL DEFAULT 0,
  last_run_at   INTEGER NOT NULL DEFAULT 0,
  last_error    TEXT NOT NULL DEFAULT '',
  last_total    INTEGER NOT NULL DEFAULT 0,
  web_url       TEXT NOT NULL DEFAULT '',
  source        TEXT NOT NULL DEFAULT 'ka', -- ka: Kleinanzeigen, md: mydealz, both
  alt_keywords  TEXT NOT NULL DEFAULT '',   -- comma separated, each searched too
  md_min_price  INTEGER NOT NULL DEFAULT 0, -- mydealz prices when source is both
  md_max_price  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS ads (
  search_id      INTEGER NOT NULL REFERENCES searches(id) ON DELETE CASCADE,
  ad_id          TEXT NOT NULL,
  title          TEXT NOT NULL,
  price          INTEGER NOT NULL,
  price_type     TEXT NOT NULL DEFAULT '',
  city           TEXT NOT NULL DEFAULT '',
  distance       TEXT NOT NULL DEFAULT '',
  url            TEXT NOT NULL DEFAULT '',
  image          TEXT NOT NULL DEFAULT '',
  first_seen     INTEGER NOT NULL,
  last_seen      INTEGER NOT NULL,
  notified_price INTEGER, -- NULL: no alert has been accepted by Telegram yet
  prev_price     INTEGER, -- price before the latest drop, NULL when there is none
  notified_at    INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (search_id, ad_id)
);
CREATE INDEX IF NOT EXISTS ads_recent ON ads(search_id, first_seen DESC);
CREATE INDEX IF NOT EXISTS ads_notified ON ads(notified_at DESC) WHERE notified_at>0;

-- One row per finished run, the newest 20 per search are kept.
CREATE TABLE IF NOT EXISTS runs (
  search_id INTEGER NOT NULL REFERENCES searches(id) ON DELETE CASCADE,
  at        INTEGER NOT NULL,
  total     INTEGER NOT NULL, -- listed on the sites at that run
  new_ads   INTEGER NOT NULL, -- first seen in that run
  error     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS runs_search ON runs(search_id, at DESC);

CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
