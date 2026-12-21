#!/usr/bin/env bash
# End-to-end test of Dbollo single sign-on against real identity systems:
#   1. starts Keycloak (OIDC), Apereo CAS and OpenLDAP in Docker
#   2. starts Dbollo (demo data) with auth.yaml
#   3. signs in with each as a browser would (e2e/main.go): accounts, group
#      to role mapping, logout at the identity system, refusals
# Needs docker compose, go and curl. Ports: 8080 (Dbollo), 8081 (Keycloak),
# 8444 (CAS), 3389 (LDAP). `./run.sh down` removes everything.
set -euo pipefail
cd "$(dirname "$0")"
if [ "${1:-}" = down ]; then docker compose down -v; rm -rf work; exit 0; fi

echo "== starting Keycloak, CAS and OpenLDAP"
docker compose up -d
wait_for() { # name url
  for _ in $(seq 1 120); do curl -sf -o /dev/null "$2" && { echo "   $1 is up"; return 0; }; sleep 2; done
  echo "$1 did not start"; docker compose logs --tail 50; exit 1
}
wait_for Keycloak http://localhost:8081/realms/dbollo/.well-known/openid-configuration
wait_for CAS http://localhost:8444/cas/login
for _ in $(seq 1 60); do docker compose exec -T ldap ldapsearch -x -H ldap://localhost -D cn=dbollo,dc=example,dc=org -w dbollo-bind \
  -b ou=people,dc=example,dc=org uid=bob uid >/dev/null 2>&1 && break; sleep 1; done

echo "== building and starting Dbollo"
mkdir -p work
(cd ../../server && go build -o ../deploy/sso-dev/work/dbollo ./cmd/dbollo)
rm -rf work/data
KEYCLOAK_SECRET=dbollo-dev-secret LDAP_BIND_PASSWORD=dbollo-bind \
  ./work/dbollo -addr 127.0.0.1:8080 -data work/data -demo -auth-config auth.yaml > work/dbollo.log 2>&1 &
pid=$!
trap 'kill $pid 2>/dev/null || true' EXIT
wait_for Dbollo http://127.0.0.1:8080/healthz

echo "== signing in"
(cd e2e && go run . -dbollo http://localhost:8080 -keycloak http://localhost:8081) || { echo "--- dbollo log"; tail -40 work/dbollo.log; exit 1; }
