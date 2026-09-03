package store

import "database/sql"

// schema 定义所有建表 SQL。用 embed 或常量字符串都行，这里用常量。
const schema = `
CREATE TABLE IF NOT EXISTS scrape_results (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL UNIQUE,
    domain      TEXT NOT NULL,
    fields_json TEXT NOT NULL,
    meta_json   TEXT,
    errors_json TEXT,
    is_deleted  INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_results_domain   ON scrape_results(domain);
CREATE INDEX IF NOT EXISTS idx_results_deleted  ON scrape_results(is_deleted);
CREATE INDEX IF NOT EXISTS idx_results_created  ON scrape_results(created_at);
`

// migrate 执行建表 SQL，幂等（IF NOT EXISTS）。
func migrate(db *sql.DB) error {
	_, err := db.Exec(schema)
	return err
}
