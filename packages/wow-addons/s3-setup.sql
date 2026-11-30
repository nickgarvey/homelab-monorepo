-- DuckDB setup for reading s3://wow-ah with the read-only key (AWS profile
-- wow-ah on talos), as packages/wow-ah/duckdb/wow-ah.sql does. collector-data
-- runs it first unless WOWAH_ROOT points at a local copy.
INSTALL httpfs; LOAD httpfs;
INSTALL aws; LOAD aws;
CREATE OR REPLACE SECRET wowah (
  TYPE s3, PROVIDER credential_chain, CHAIN 'config', PROFILE 'wow-ah', VALIDATION 'none',
  ENDPOINT 'rgw.home.garvey.sh', URL_STYLE 'path', REGION 'default', SCOPE 's3://wow-ah');
