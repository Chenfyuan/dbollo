#!/usr/bin/env bash
# Seeds the two-environment Apollo of docker-compose.yml with data that
# exercises `dbollo import-apollo`: several apps, formats, clusters, public
# namespaces with overrides, an unpublished edit, a gray branch and a key
# Dbollo can't store. Prints an Open API token at the end.
set -euo pipefail
P=${APOLLO_PORTAL:-http://127.0.0.1:18070}
JAR=$(mktemp)
trap 'rm -f "$JAR"' EXIT
curl -sf -c "$JAR" -o /dev/null -d 'username=apollo&password=admin' "$P/signin"
api() { # method path [json]
  local out
  out=$(curl -s -b "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} -w '\n%{http_code}' "$P$2")
  local code=${out##*$'\n'}
  if [[ $code != 2* ]]; then echo "  $1 $2 -> $code ${out%$'\n'*}" | head -c 300 >&2; echo >&2; fi
  printf '%s' "${out%$'\n'*}"
}
app() { api POST /apps "{\"appId\":\"$1\",\"name\":\"$2\",\"orgId\":\"TEST1\",\"orgName\":\"样例部门1\",\"ownerName\":\"apollo\",\"admins\":[\"apollo\"]}" >/dev/null; }
appns() { api POST "/apps/$1/appnamespaces?appendNamespacePrefix=${5:-false}" "{\"appId\":\"$1\",\"name\":\"$2\",\"format\":\"$3\",\"isPublic\":$4,\"comment\":\"$2 命名空间\"}" >/dev/null; }
cluster() { api POST "/apps/$1/envs/$2/clusters" "{\"appId\":\"$1\",\"name\":\"$3\"}" >/dev/null; }
link() { api POST "/apps/$1/namespaces" "[{\"env\":\"$2\",\"namespace\":{\"appId\":\"$1\",\"clusterName\":\"${4:-default}\",\"namespaceName\":\"$3\"}}]" >/dev/null; }
# item app env cluster ns key value [comment]
item() { api POST "/apps/$1/envs/$2/clusters/$3/namespaces/$4/item" "$(jq -nc --arg k "$5" --arg v "$6" --arg c "${7:-}" '{key:$k,value:$v,comment:$c}')" >/dev/null; }
release() { api POST "/apps/$1/envs/$2/clusters/$3/namespaces/$4/releases" "{\"releaseTitle\":\"$5\",\"releaseComment\":\"seed\",\"isEmergencyPublish\":false}" >/dev/null; }

echo "apps and namespaces"
app InfraCommon 基础组件
app SampleApp 示例应用
app order-service 订单服务
app EmptyApp 空应用
for a in InfraCommon SampleApp order-service EmptyApp; do
  miss=$(api GET "/apps/$a/miss_envs" "" | jq -r '.entities[]?.body // empty' 2>/dev/null || true)
  if [ -n "$miss" ]; then echo "app $a is missing in $miss: the Portal can't reach that environment's admin service yet" >&2; exit 1; fi
done
appns InfraCommon redis properties true true      # -> TEST1.redis
appns InfraCommon logging yaml true true         # -> TEST1.logging.yaml
appns SampleApp datasource json false            # -> datasource.json
appns SampleApp rules yaml false                 # -> rules.yaml
appns SampleApp banner txt false                 # -> banner.txt
appns SampleApp layout xml false                 # -> layout.xml
appns SampleApp legacy properties false
cluster SampleApp PRO SHAJQ
for env in DEV PRO; do
  link SampleApp $env TEST1.redis
  link order-service $env TEST1.redis
  link order-service $env TEST1.logging.yaml
done
link SampleApp PRO TEST1.redis SHAJQ

echo "public layer"
for env in DEV PRO; do
  host=redis-$(tr A-Z a-z <<<"$env").internal
  item InfraCommon $env default TEST1.redis redis.host "$host" "Redis 地址"
  item InfraCommon $env default TEST1.redis redis.port 6379
  item InfraCommon $env default TEST1.redis redis.timeout 2000
  release InfraCommon $env default TEST1.redis "redis $env"
  item InfraCommon $env default TEST1.logging.yaml content "$(printf 'logging:\n  level: INFO\n  appenders:\n    - console\n  pattern: "%%d %%-5level %%msg%%n"\n')"
  release InfraCommon $env default TEST1.logging.yaml "logging $env"
done

echo "SampleApp"
for env in DEV PRO; do
  lc=$(tr A-Z a-z <<<"$env")
  item SampleApp $env default application server.port 8080 "端口"
  item SampleApp $env default application app.name "示例应用 $env"
  item SampleApp $env default application db.password "s3cr3t-$lc" "数据库密码"
  item SampleApp $env default application feature.list 'a,b=c:d'
  item SampleApp $env default application empty.value ''
  item SampleApp $env default application multi.line "$(printf 'line1\nline2')"
  release SampleApp $env default application "app $env"
  item SampleApp $env default datasource.json content "{\"url\":\"jdbc:mysql://db-$lc:3306/app\",\"pool\":{\"max\":20,\"min\":2}}"
  release SampleApp $env default datasource.json "ds $env"
  item SampleApp $env default rules.yaml content "$(printf 'rules:\n  - name: vip\n    discount: 0.9\n  - name: new\n    discount: 0.95\n')"
  release SampleApp $env default rules.yaml "rules $env"
  item SampleApp $env default banner.txt content "Welcome to $env"
  release SampleApp $env default banner.txt "banner $env"
  item SampleApp $env default layout.xml content "<layout><env>$env</env></layout>"
  release SampleApp $env default layout.xml "layout $env"
done
# PRO overrides the public redis host for SampleApp; SHAJQ cluster has its own
item SampleApp PRO default TEST1.redis redis.host redis-sampleapp.internal "SampleApp 专用"
release SampleApp PRO default TEST1.redis "override"
item SampleApp PRO SHAJQ application server.port 9090
item SampleApp PRO SHAJQ application idc SHAJQ
release SampleApp PRO SHAJQ application "shajq"
item SampleApp PRO SHAJQ TEST1.redis redis.host redis-shajq.internal
release SampleApp PRO SHAJQ TEST1.redis "shajq redis"
# DEV: a key Dbollo can't store
item SampleApp DEV default legacy 'old key with spaces' 1
item SampleApp DEV default legacy ok.key 2
release SampleApp DEV default legacy "legacy"
# DEV: an edit that was never published
api PUT /apps/SampleApp/envs/DEV/clusters/default/namespaces/application/item \
  "$(curl -s -b "$JAR" "$P/apps/SampleApp/envs/DEV/clusters/default/namespaces/application" | jq -c '.items[]|select(.item.key=="app.name").item | .value="未发布的新名字"')" >/dev/null
# PRO: a gray branch on application
branch=$(api POST /apps/SampleApp/envs/PRO/clusters/default/namespaces/application/branches "" | jq -r .clusterName)
item SampleApp PRO "$branch" application server.port 8081
api POST "/apps/SampleApp/envs/PRO/clusters/default/namespaces/application/branches/$branch/releases" "{\"releaseTitle\":\"gray\",\"releaseComment\":\"gray\",\"isEmergencyPublish\":false}" >/dev/null

echo "order-service"
for env in DEV PRO; do
  item order-service $env default application order.timeout 30s
  release order-service $env default application "order $env"
done
item order-service PRO default TEST1.logging.yaml content "$(printf 'logging:\n  level: WARN\n')"
release order-service PRO default TEST1.logging.yaml "warn in pro"

echo "open api token"
tok=$(api POST /consumers '{"appId":"dbollo-import","name":"dbollo-import","orgId":"TEST1","orgName":"样例部门1","ownerName":"apollo","allowCreateApplication":false}' | jq -r '.token // empty')
if [ -z "$tok" ]; then tok=$(api GET /consumers/by-appId?appId=dbollo-import "" | jq -r .token); fi
for a in InfraCommon SampleApp order-service EmptyApp; do
  api POST "/consumers/$tok/assign-role?type=AppRole" "{\"appId\":\"$a\"}" >/dev/null
done
echo "APOLLO_TOKEN=$tok"
