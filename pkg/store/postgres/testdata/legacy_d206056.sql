-- Schema and data written by fastygo/server d206056, the parent of cbec58f.
CREATE TABLE fastygo_data_migrations (
    name text NOT NULL
);
CREATE TABLE fastygo_dataset_locks (
    dataset_id text NOT NULL
);
CREATE TABLE fastygo_datasets (
    id text NOT NULL,
    name text NOT NULL,
    entity_model text DEFAULT ''::text NOT NULL,
    entity_fingerprint text DEFAULT ''::text NOT NULL,
    bindings_json text DEFAULT '{}'::text NOT NULL,
    revision bigint DEFAULT 0 NOT NULL,
    created_at text NOT NULL,
    updated_at text NOT NULL
);
CREATE TABLE fastygo_idempotency (
    dataset_id text NOT NULL,
    idem_key text NOT NULL,
    record_id text NOT NULL
);
CREATE TABLE fastygo_index_defs (
    dataset_id text NOT NULL,
    collection text NOT NULL,
    name text NOT NULL,
    spec_json text NOT NULL
);
CREATE TABLE fastygo_index_entries (
    dataset_id text NOT NULL,
    collection text NOT NULL,
    name text NOT NULL,
    record_id text NOT NULL,
    idx_key text NOT NULL,
    uniq_key text
);
CREATE TABLE fastygo_job_state (
    seq bigint NOT NULL,
    attempts bigint NOT NULL,
    available_at bigint NOT NULL,
    lease_token text NOT NULL,
    dead bigint NOT NULL,
    last_error text NOT NULL,
    idem_hash text,
    idem_key text NOT NULL
);
CREATE TABLE fastygo_jobs (
    seq bigint NOT NULL,
    id text NOT NULL,
    dataset_id text NOT NULL,
    topic text NOT NULL,
    payload_json jsonb NOT NULL,
    created_at text NOT NULL
);
CREATE SEQUENCE fastygo_jobs_seq_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE fastygo_jobs_seq_seq OWNED BY fastygo_jobs.seq;
CREATE TABLE fastygo_media_blobs (
    digest text NOT NULL,
    data bytea NOT NULL,
    created_at text NOT NULL
);
CREATE TABLE fastygo_record_ancestry (
    dataset_id text NOT NULL,
    collection text NOT NULL,
    id text NOT NULL,
    revision bigint NOT NULL,
    ancestry_json text NOT NULL
);
CREATE TABLE fastygo_records (
    dataset_id text NOT NULL,
    collection text NOT NULL,
    id text NOT NULL,
    version bigint NOT NULL,
    revision bigint NOT NULL,
    data_json jsonb NOT NULL,
    created_at text NOT NULL,
    updated_at text NOT NULL
);
CREATE TABLE fastygo_sync_conflicts (
    dataset_id text NOT NULL,
    collection text NOT NULL,
    id text NOT NULL,
    conflict_json text NOT NULL
);
CREATE TABLE fastygo_tombstones (
    dataset_id text NOT NULL,
    collection text NOT NULL,
    id text NOT NULL,
    revision bigint NOT NULL,
    deleted_at text NOT NULL,
    version bigint DEFAULT 0 NOT NULL
);
CREATE TABLE fastygo_transaction_lock (
    id integer NOT NULL
);
ALTER TABLE ONLY fastygo_jobs ALTER COLUMN seq SET DEFAULT nextval('fastygo_jobs_seq_seq'::regclass);
INSERT INTO fastygo_data_migrations (name) VALUES ('index-empty-strings-v1');
INSERT INTO fastygo_dataset_locks (dataset_id) VALUES ('up');
INSERT INTO fastygo_datasets (id, name, entity_model, entity_fingerprint, bindings_json, revision, created_at, updated_at) VALUES ('up', 'up', '{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[{"name":"deals","fields":[{"name":"title","type":"string"},{"name":"tenant_id","type":"string"}]}]}', '3:ecf48cd318fe2d5c731d7d682deebeb41110f1eadf799035b0372541397fa51c', '{}', 12, '2027-01-01T09:07:41.391407971Z', '2027-01-01T09:07:41.404609563Z');
INSERT INTO fastygo_media_blobs (digest, data, created_at) VALUES ('sha256:042da6c21d4e2b31278258ab917421399b34749b463f8bcdfd7bf0697dede552', '\x6c656761637920506f737467726553514c206d65646961', '2027-01-01T09:07:41.410174965Z');
INSERT INTO fastygo_record_ancestry (dataset_id, collection, id, revision, ancestry_json) VALUES ('up', 'deals', 'gone-a', 4, '{"history":[{"version":1,"hash":"18e4ed1050d82732"}]}');
INSERT INTO fastygo_record_ancestry (dataset_id, collection, id, revision, ancestry_json) VALUES ('up', 'deals', 'recreated-a', 6, '{"history":[{"version":1,"hash":"6426aeb39f48298f"}],"origin":2}');
INSERT INTO fastygo_record_ancestry (dataset_id, collection, id, revision, ancestry_json) VALUES ('up', 'deals', 'gone-b', 10, '{"history":[{"version":1,"hash":"5ea75cf977b054fb"}]}');
INSERT INTO fastygo_record_ancestry (dataset_id, collection, id, revision, ancestry_json) VALUES ('up', 'deals', 'recreated-b', 12, '{"history":[{"version":1,"hash":"9e19b99a30a65915"}],"origin":2}');
INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at) VALUES ('up', 'deals', 'kept-a', 1, 1, '{"title": "a kept-a", "tenant_id": "a"}', '2027-01-01T09:07:41.393110899Z', '2027-01-01T09:07:41.393110899Z');
INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at) VALUES ('up', 'deals', 'recreated-a', 2, 6, '{"title": "a recreated", "tenant_id": "a"}', '2027-01-01T09:07:41.399418714Z', '2027-01-01T09:07:41.399418714Z');
INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at) VALUES ('up', 'deals', 'kept-b', 1, 7, '{"title": "b kept-b", "tenant_id": "b"}', '2027-01-01T09:07:41.400617576Z', '2027-01-01T09:07:41.400617576Z');
INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at) VALUES ('up', 'deals', 'recreated-b', 2, 12, '{"title": "b recreated", "tenant_id": "b"}', '2027-01-01T09:07:41.404717838Z', '2027-01-01T09:07:41.404717838Z');
INSERT INTO fastygo_sync_conflicts (dataset_id, collection, id, conflict_json) VALUES ('up', 'deals', 'kept-a', '{"datasetId":"up","collection":"deals","id":"kept-a","version":1,"local":{"id":"kept-a","datasetId":"up","collection":"deals","version":1,"revision":1,"data":{"tenant_id":"a","title":"a kept-a"},"createdAt":"2027-01-01T09:07:41.393110899Z","updatedAt":"2027-01-01T09:07:41.393110899Z"},"remote":{"id":"kept-a","datasetId":"up","collection":"deals","version":1,"revision":1,"data":{"tenant_id":"a","title":"remote-a"},"createdAt":"2027-01-01T09:07:41.393110899Z","updatedAt":"2026-12-01T00:00:00Z"},"detectedAt":"2027-01-01T09:07:41.406960933Z"}');
INSERT INTO fastygo_sync_conflicts (dataset_id, collection, id, conflict_json) VALUES ('up', 'deals', 'kept-b', '{"datasetId":"up","collection":"deals","id":"kept-b","version":1,"local":{"id":"kept-b","datasetId":"up","collection":"deals","version":1,"revision":7,"data":{"tenant_id":"b","title":"b kept-b"},"createdAt":"2027-01-01T09:07:41.400617576Z","updatedAt":"2027-01-01T09:07:41.400617576Z"},"remote":{"id":"kept-b","datasetId":"up","collection":"deals","version":1,"revision":7,"data":{"tenant_id":"b","title":"remote-b"},"createdAt":"2027-01-01T09:07:41.400617576Z","updatedAt":"2026-12-01T00:00:00Z"},"detectedAt":"2027-01-01T09:07:41.409661789Z"}');
INSERT INTO fastygo_tombstones (dataset_id, collection, id, revision, deleted_at, version) VALUES ('up', 'deals', 'gone-a', 4, '2027-01-01T09:07:41.396831525Z', 1);
INSERT INTO fastygo_tombstones (dataset_id, collection, id, revision, deleted_at, version) VALUES ('up', 'deals', 'gone-b', 10, '2027-01-01T09:07:41.402647302Z', 1);
INSERT INTO fastygo_transaction_lock (id) VALUES (1);
SELECT pg_catalog.setval('fastygo_jobs_seq_seq', 1, false);
ALTER TABLE ONLY fastygo_data_migrations
    ADD CONSTRAINT fastygo_data_migrations_pkey PRIMARY KEY (name);
ALTER TABLE ONLY fastygo_dataset_locks
    ADD CONSTRAINT fastygo_dataset_locks_pkey PRIMARY KEY (dataset_id);
ALTER TABLE ONLY fastygo_datasets
    ADD CONSTRAINT fastygo_datasets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fastygo_idempotency
    ADD CONSTRAINT fastygo_idempotency_pkey PRIMARY KEY (dataset_id, idem_key);
ALTER TABLE ONLY fastygo_index_defs
    ADD CONSTRAINT fastygo_index_defs_pkey PRIMARY KEY (dataset_id, collection, name);
ALTER TABLE ONLY fastygo_index_entries
    ADD CONSTRAINT fastygo_index_entries_dataset_id_collection_name_uniq_key_key UNIQUE (dataset_id, collection, name, uniq_key);
ALTER TABLE ONLY fastygo_index_entries
    ADD CONSTRAINT fastygo_index_entries_pkey PRIMARY KEY (dataset_id, collection, name, record_id);
ALTER TABLE ONLY fastygo_job_state
    ADD CONSTRAINT fastygo_job_state_idem_hash_key UNIQUE (idem_hash);
ALTER TABLE ONLY fastygo_job_state
    ADD CONSTRAINT fastygo_job_state_pkey PRIMARY KEY (seq);
ALTER TABLE ONLY fastygo_jobs
    ADD CONSTRAINT fastygo_jobs_pkey PRIMARY KEY (seq);
ALTER TABLE ONLY fastygo_media_blobs
    ADD CONSTRAINT fastygo_media_blobs_pkey PRIMARY KEY (digest);
ALTER TABLE ONLY fastygo_record_ancestry
    ADD CONSTRAINT fastygo_record_ancestry_pkey PRIMARY KEY (dataset_id, collection, id);
ALTER TABLE ONLY fastygo_records
    ADD CONSTRAINT fastygo_records_pkey PRIMARY KEY (dataset_id, collection, id);
ALTER TABLE ONLY fastygo_sync_conflicts
    ADD CONSTRAINT fastygo_sync_conflicts_pkey PRIMARY KEY (dataset_id, collection, id);
ALTER TABLE ONLY fastygo_tombstones
    ADD CONSTRAINT fastygo_tombstones_pkey PRIMARY KEY (dataset_id, collection, id);
ALTER TABLE ONLY fastygo_transaction_lock
    ADD CONSTRAINT fastygo_transaction_lock_pkey PRIMARY KEY (id);
CREATE INDEX idx_fastygo_index_lookup ON fastygo_index_entries USING btree (dataset_id, collection, name, idx_key);
CREATE INDEX idx_fastygo_job_state_ready ON fastygo_job_state USING btree (dead, available_at);
CREATE INDEX idx_fastygo_records_page ON fastygo_records USING btree (dataset_id, collection, id COLLATE "C");
CREATE INDEX idx_fastygo_records_rev ON fastygo_records USING btree (dataset_id, revision);
CREATE INDEX idx_fastygo_tombstones_rev ON fastygo_tombstones USING btree (dataset_id, revision);
