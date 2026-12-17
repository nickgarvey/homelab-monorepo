-- DuckDB views over the WoW Forever knowledge corpus that the wow-corpus
-- worker keeps (packages/wow-corpus, k8s/manifests/wow-corpus/README.md).
--
--   duckdb -init packages/wow-ah/duckdb/wow-corpus.sql
--
-- Reads s3://wow-corpus with the AWS profile wow-ah on talos, or a local copy:
-- WOWCORPUS_ROOT=~/wow-corpus (aws s3 sync s3://wow-corpus ~/wow-corpus).
-- Builds are wago.tools versions; a build's number is its last part.

INSTALL httpfs; LOAD httpfs;
INSTALL aws; LOAD aws;

CREATE OR REPLACE SECRET wowcorpus (
  TYPE s3, PROVIDER credential_chain, CHAIN 'config', PROFILE 'wow-ah', VALIDATION 'none',
  ENDPOINT 'rgw.home.garvey.sh', URL_STYLE 'path', REGION 'default', SCOPE 's3://wow-corpus');

SET TimeZone = 'UTC';
SET VARIABLE wc_root = coalesce(nullif(getenv('WOWCORPUS_ROOT'), ''), 's3://wow-corpus');

CREATE OR REPLACE MACRO wc_build_number(v) AS CAST(split_part(v, '.', 4) AS INTEGER);

-- Every client build seen (product wowf, wow_classic_era, wowf_beta), and the
-- worker's newest outcome per stage.
CREATE OR REPLACE VIEW wc_builds AS
  SELECT p.key AS product, b.version, b.created_at::TIMESTAMP AS created_at, b.first_seen::TIMESTAMP AS first_seen
  FROM (SELECT unnest(map_entries(products::MAP(VARCHAR, JSON[]))) AS p
        FROM read_json(getvariable('wc_root') || '/state/builds.json', columns = {products: 'MAP(VARCHAR, JSON[])'})) t,
       LATERAL (SELECT unnest(p.value) AS j) u,
       LATERAL (SELECT j->>'version' AS version, j->>'created_at' AS created_at, j->>'first_seen' AS first_seen) b;
CREATE OR REPLACE VIEW wc_status AS
  SELECT * FROM read_json(getvariable('wc_root') || '/state/status.json');

-- A snapshotted client table, as wago.tools exported it:
-- SELECT * FROM wc_client('wowf', '1.60.1.71309', 'ItemSparse').
CREATE OR REPLACE MACRO wc_client(product, version, tbl) AS TABLE
  SELECT * FROM read_csv(getvariable('wc_root') || '/client/product=' || product || '/build=' || version || '/' || tbl || '.csv.gz',
                         all_varchar = true);

-- The entity index of every Forever build (columns build and era), and the
-- newest one: the newest Forever build's index against the newest Classic
-- Era build it was compared with.
CREATE OR REPLACE VIEW wc_entities_all AS
  SELECT * FROM read_parquet(getvariable('wc_root') || '/entities/*/*/entities.parquet',
                             hive_partitioning = true, hive_types_autocast = false);
CREATE OR REPLACE VIEW wc_changes_all AS
  SELECT * FROM read_parquet(getvariable('wc_root') || '/entities/*/*/changes.parquet',
                             hive_partitioning = true, hive_types_autocast = false);
CREATE OR REPLACE VIEW wc_index AS
  SELECT build, era FROM (SELECT DISTINCT build, era FROM wc_entities_all)
  ORDER BY wc_build_number(build) DESC, wc_build_number(era) DESC LIMIT 1;
CREATE OR REPLACE VIEW wc_entities AS
  SELECT e.* FROM wc_entities_all e JOIN wc_index USING (build, era);
-- Changed columns; minor ones (client layout, not game rules) are kept but
-- do not make an entity changed: filter them out for most questions.
CREATE OR REPLACE VIEW wc_changes AS
  SELECT c.* FROM wc_changes_all c JOIN wc_index USING (build, era);

-- Documents: every revision, and the newest revision of each.
CREATE OR REPLACE VIEW wc_docs_all AS
  SELECT * FROM read_parquet(getvariable('wc_root') || '/docs/*/*.parquet');
CREATE OR REPLACE VIEW wc_docs AS
  SELECT * FROM wc_docs_all QUALIFY row_number() OVER (PARTITION BY source, key ORDER BY fetched_at DESC) = 1;

-- Claims: every labelling kept, and the current one per document (its
-- newest revision, labelled by the newest index). n = -1 is the document's
-- own row, with its strongest label.
CREATE OR REPLACE VIEW wc_claims_all AS
  SELECT * FROM read_parquet(getvariable('wc_root') || '/claims/*/*.parquet');
CREATE OR REPLACE VIEW wc_claims AS
  WITH cur AS (
    SELECT c.doc_key, c.doc_hash, max_by(c.tagged_at, (wc_build_number(c.index), c.tagged_at)) AS tagged_at
    FROM wc_claims_all c JOIN wc_docs d ON d.key = c.doc_key AND d.hash = c.doc_hash
    GROUP BY ALL)
  SELECT c.* FROM wc_claims_all c JOIN cur USING (doc_key, doc_hash, tagged_at);
