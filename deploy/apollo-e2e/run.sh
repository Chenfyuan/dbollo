#!/usr/bin/env bash
# End-to-end test of `dbollo import-apollo` against a real Apollo 2.4.0:
#   1. starts Apollo with two environments (DEV, PRO) in Docker
#   2. seeds apps, formats, clusters, public namespaces, a gray branch...
#   3. imports into two fresh Dbollo instances, one through the Open API and
#      one straight from the ConfigDBs, and checks a second run is a no-op
#   4. compares what clients get from Apollo and from Dbollo
# Needs docker compose, go, curl, jq and python3 with pyyaml. Ports used:
# 13306 (MySQL), 18070 (Portal), 18080/18081 (config services), 18888/18889.
# `./run.sh down` removes everything.
set -euo pipefail
cd "$(dirname "$0")"
if [ "${1:-}" = down ]; then docker compose down -v; rm -rf sql work; exit 0; fi

V=v2.4.0
mkdir -p sql work
if [ ! -s sql/1-portal.sql ]; then
  echo "== downloading Apollo $V SQL scripts"
  base=https://raw.githubusercontent.com/apolloconfig/apollo/$V/scripts/sql/profiles
  curl -sfL "$base/mysql-default/apolloportaldb.sql" -o sql/1-portal.sql
  curl -sfL "$base/mysql-default/apolloconfigdb.sql" -o sql/2-configdb-dev.sql
  { echo 'CREATE DATABASE IF NOT EXISTS ApolloConfigDBPro DEFAULT CHARACTER SET = utf8mb4; USE ApolloConfigDBPro;'
    curl -sfL "$base/mysql-database-not-specified/apolloconfigdb.sql"; } > sql/3-configdb-pro.sql
  cat > sql/4-setup.sql <<'SQL'
UPDATE ApolloPortalDB.ServerConfig SET Value='dev,pro' WHERE `Key`='apollo.portal.envs';
UPDATE ApolloPortalDB.ServerConfig SET Value='{"DEV":"http://apollo-config-dev:8080","PRO":"http://apollo-config-pro:8080"}' WHERE `Key`='apollo.portal.meta.servers';
UPDATE ApolloPortalDB.ServerConfig SET Value='' WHERE `Key`='configView.memberOnly.envs';
UPDATE ApolloConfigDB.ServerConfig SET Value='http://apollo-config-dev:8080/eureka/' WHERE `Key`='eureka.service.url';
UPDATE ApolloConfigDBPro.ServerConfig SET Value='http://apollo-config-pro:8080/eureka/' WHERE `Key`='eureka.service.url';
CREATE USER IF NOT EXISTS 'apollo'@'%' IDENTIFIED BY 'apollo';
GRANT ALL ON ApolloPortalDB.* TO 'apollo'@'%';
GRANT ALL ON ApolloConfigDB.* TO 'apollo'@'%';
GRANT ALL ON ApolloConfigDBPro.* TO 'apollo'@'%';
-- read-only account for import-apollo --apollo-db
CREATE USER IF NOT EXISTS 'reader'@'%' IDENTIFIED BY 'reader';
GRANT SELECT ON ApolloConfigDB.* TO 'reader'@'%';
GRANT SELECT ON ApolloConfigDBPro.* TO 'reader'@'%';
SQL
fi

echo "== starting a fresh Apollo"
docker compose down -v >/dev/null 2>&1 || true
docker compose up -d --quiet-pull
for port in 18080 18081; do
  until curl -sf "http://127.0.0.1:$port/services/admin" | grep -q ADMINSERVICE; do sleep 3; done
done
until curl -sf -o /dev/null http://127.0.0.1:18070/signin; do sleep 3; done
sleep 20 # the Portal refreshes its admin service addresses every few seconds

echo "== seeding Apollo"
out=$(./seed.sh)
echo "$out" | grep -v APOLLO_TOKEN
export APOLLO_TOKEN=$(echo "$out" | sed -n 's/^APOLLO_TOKEN=//p')

echo "== building dbollo"
(cd ../../server && CGO_ENABLED=0 go build -o ../deploy/apollo-e2e/work/dbollo ./cmd/dbollo)
D=work/dbollo
pids=()
trap 'kill "${pids[@]}" 2>/dev/null || true' EXIT
start() { rm -rf "work/data-$1"; DBOLLO_ADMIN_PASSWORD=admin123 $D -addr ":$1" -data "work/data-$1" >"work/dbollo-$1.log" 2>&1 & pids+=($!); until curl -sf -o /dev/null "http://127.0.0.1:$1/healthz"; do sleep 0.2; done; }
start 18888
start 18889
export DBOLLO_PASSWORD=admin123
OWNERS="--public-owner TEST1.redis=InfraCommon,TEST1.logging.yaml=InfraCommon"
DBS="--apollo-db DEV=mysql://reader:reader@127.0.0.1:13306/ApolloConfigDB --apollo-db PRO=mysql://reader:reader@127.0.0.1:13306/ApolloConfigDBPro"

echo "== Open API -> :18888 (dry run, import, re-run)"
$D import-apollo --apollo-portal http://127.0.0.1:18070 $OWNERS --server http://127.0.0.1:18888 --skip-invalid-keys --secret-keys default --dry-run --quiet | tail -2
$D import-apollo --apollo-portal http://127.0.0.1:18070 $OWNERS --server http://127.0.0.1:18888 --skip-invalid-keys --secret-keys default --quiet --report work/openapi-report.json
$D import-apollo --apollo-portal http://127.0.0.1:18070 $OWNERS --server http://127.0.0.1:18888 --skip-invalid-keys --secret-keys default --quiet | grep '^合计' | tee work/rerun.txt
grep -q '无变化 21$' work/rerun.txt || { echo "second run was not a no-op"; exit 1; }

echo "== ConfigDB -> :18889"
$D import-apollo $DBS --server http://127.0.0.1:18889 --skip-invalid-keys --quiet | tail -2
$D import-apollo $DBS --export work/snapshot.json --quiet

echo "== comparing what clients get (2 differences are expected, see README)"
python3 verify.py work/snapshot.json http://127.0.0.1:18888 admin123 > work/verify-openapi.txt || true
python3 verify.py work/snapshot.json http://127.0.0.1:18889 admin123 > work/verify-configdb.txt || true
for f in work/verify-openapi.txt work/verify-configdb.txt; do
  echo "-- $f"; grep -v '^  same' "$f"
done
