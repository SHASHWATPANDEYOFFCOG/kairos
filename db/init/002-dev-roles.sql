-- Development only (docker-entrypoint-initdb.d): login roles with throwaway
-- passwords. Production creates these roles with real secrets.
CREATE ROLE kairos_api LOGIN PASSWORD 'kairos_dev_only';
CREATE ROLE kairos_scheduler LOGIN BYPASSRLS PASSWORD 'kairos_dev_only';
