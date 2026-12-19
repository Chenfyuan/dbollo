"""Compare what Apollo's config service serves with what Dbollo serves.

For every namespace instance in a snapshot (written by
`dbollo import-apollo --export`), ask Apollo's config service and Dbollo's
client API what a client gets, and compare. JSON and YAML are compared
after parsing. Exits 1 when anything differs.

usage: python3 verify.py SNAPSHOT DBOLLO_URL DBOLLO_ADMIN_PASSWORD
Apollo config services: DEV on :18080, PRO on :18081 (docker-compose.yml).
Apollo app ids are lower-cased for Dbollo, as import-apollo does by default.
"""
import http.cookiejar
import json
import sys
import urllib.error
import urllib.request

import yaml  # pip install pyyaml

snap = json.load(open(sys.argv[1]))
base, pw = sys.argv[2], sys.argv[3]
cfg = {"DEV": "http://127.0.0.1:18080", "PRO": "http://127.0.0.1:18081"}
jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

def call(url, body=None, method=None, headers=None):
    req = urllib.request.Request(url, data=None if body is None else json.dumps(body).encode(), method=method, headers=headers or {})
    if body is not None:
        req.add_header("Content-Type", "application/json")
    try:
        with op.open(req) as r:
            return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e:
        return e.code, None

call(base + "/api/login", {"username": "admin", "password": pw})
tokens = {}
def token(app):
    if app not in tokens:
        _, t = call(f"{base}/api/apps/{app}/tokens", {"name": "verify", "scope": "client"})
        tokens[app] = t["token"]
    return tokens[app]

def norm(fmt, conf):
    if fmt in ("json",) and "content" in conf:
        return json.loads(conf["content"])
    if fmt in ("yaml", "yml") and "content" in conf:
        return yaml.safe_load(conf["content"])
    if "content" in conf and fmt in ("xml", "txt"):
        return conf["content"].rstrip("\n")
    return conf

ok = bad = 0
for a in snap["apps"]:
    app = a["id"].lower()
    own = {n["name"]: n for n in a["namespaces"]}
    for e in a["envs"]:
        for c in e["clusters"]:
            for n in c["namespaces"]:
                name = n["name"]
                fmt = own.get(name, snap["public"].get(name, {})).get("format", "properties")
                s1, ap = call(f"{cfg[e['name']]}/configs/{a['id']}/{c['name']}/{name}")
                s2, db = call(f"{base}/v1/configs/{app}/{e['name']}/{c['name']}/{name}", headers={"Authorization": "Bearer " + token(app)})
                where = f"{a['id']}/{e['name']}/{c['name']}/{name}"
                if s1 == 404 and s2 == 404:
                    print(f"  same (both 404)  {where}"); ok += 1; continue
                if s1 != 200 or s2 != 200:
                    print(f"  DIFF status apollo={s1} dbollo={s2}  {where}"); bad += 1; continue
                x, y = norm(fmt, ap["configurations"]), norm(fmt, db["configurations"])
                if x == y:
                    print(f"  same             {where}"); ok += 1
                else:
                    print(f"  DIFF             {where}\n      apollo={x}\n      dbollo={y}"); bad += 1
print(f"same {ok}, different {bad}")
sys.exit(1 if bad else 0)
