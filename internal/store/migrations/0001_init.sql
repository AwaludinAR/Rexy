CREATE TABLE providers (
	name TEXT PRIMARY KEY,
	adapter TEXT NOT NULL,
	account TEXT NOT NULL,
	endpoint TEXT NOT NULL,
	password TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE flows (
	id INTEGER PRIMARY KEY,
	started_at INTEGER NOT NULL,
	ended_at INTEGER NOT NULL,
	duration_ms INTEGER NOT NULL,
	source_ip TEXT NOT NULL,
	provider TEXT NOT NULL,
	label TEXT NOT NULL,
	mode TEXT NOT NULL,
	host TEXT NOT NULL,
	port INTEGER NOT NULL,
	method TEXT NOT NULL DEFAULT '',
	url TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL DEFAULT 0,
	sni TEXT NOT NULL DEFAULT '',
	alpn TEXT NOT NULL DEFAULT '',
	tls_version TEXT NOT NULL DEFAULT '',
	cipher TEXT NOT NULL DEFAULT '',
	ja3 TEXT NOT NULL DEFAULT '',
	ja3_hash TEXT NOT NULL DEFAULT '',
	req_headers TEXT NOT NULL DEFAULT '',
	req_body BLOB,
	req_truncated INTEGER NOT NULL DEFAULT 0,
	res_headers TEXT NOT NULL DEFAULT '',
	res_body BLOB,
	res_truncated INTEGER NOT NULL DEFAULT 0,
	req_bytes INTEGER NOT NULL DEFAULT 0,
	res_bytes INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_flows_started ON flows(started_at DESC);
CREATE INDEX idx_flows_source ON flows(source_ip, started_at DESC);
CREATE INDEX idx_flows_host ON flows(host, started_at DESC);

CREATE TABLE provider_sources (
	id INTEGER PRIMARY KEY,
	provider TEXT NOT NULL REFERENCES providers(name) ON DELETE CASCADE,
	url TEXT NOT NULL,
	protocol TEXT NOT NULL,
	added_at INTEGER NOT NULL,
	fetched_at INTEGER NOT NULL DEFAULT 0,
	fetch_error TEXT NOT NULL DEFAULT '',
	UNIQUE (provider, url)
);

CREATE TABLE provider_endpoints (
	id INTEGER PRIMARY KEY,
	provider TEXT NOT NULL REFERENCES providers(name) ON DELETE CASCADE,
	source_id INTEGER REFERENCES provider_sources(id) ON DELETE CASCADE,
	protocol TEXT NOT NULL,
	addr TEXT NOT NULL,
	account TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	imported_at INTEGER NOT NULL,
	checked_at INTEGER NOT NULL DEFAULT 0,
	alive INTEGER NOT NULL DEFAULT 0,
	latency_ms INTEGER NOT NULL DEFAULT 0,
	check_error TEXT NOT NULL DEFAULT '',
	exit_ip TEXT NOT NULL DEFAULT '',
	country TEXT NOT NULL DEFAULT '',
	region TEXT NOT NULL DEFAULT '',
	city TEXT NOT NULL DEFAULT '',
	asn INTEGER NOT NULL DEFAULT 0,
	UNIQUE (provider, protocol, addr, account)
);

CREATE INDEX idx_provider_endpoints_alive ON provider_endpoints(provider, latency_ms) WHERE alive = 1;
CREATE INDEX idx_provider_endpoints_dead ON provider_endpoints(provider, checked_at) WHERE alive = 0;
CREATE INDEX idx_provider_endpoints_source ON provider_endpoints(source_id);
