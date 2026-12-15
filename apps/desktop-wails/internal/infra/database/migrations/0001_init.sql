CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

-- Names only. Values live in the operating system's credential store.
CREATE TABLE secrets (
    name       TEXT PRIMARY KEY,
    updated_at INTEGER NOT NULL
) STRICT;
