CREATE TABLE sessions (
	provider TEXT NOT NULL REFERENCES providers(name) ON DELETE CASCADE,
	sid TEXT NOT NULL,
	upstream_sid TEXT NOT NULL,
	rotated_at INTEGER NOT NULL,
	PRIMARY KEY (provider, sid)
);
