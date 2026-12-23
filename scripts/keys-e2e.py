#!/usr/bin/env python3
"""End-to-end check of key rotation, Vault, AWS KMS and recovery with real
processes, Docker containers and PostgreSQL. It covers, in order:

 1. a database written by Dbollo 1.1 (OLD_BIN, local master key) with secrets
    in draft items, releases, a change request and a schedule
 2. rolling upgrade: new replicas with Vault Transit as the primary key and the
    old key still configured import it as data key 0; an old replica keeps
    working beside them
 3. online rotation on three replicas while a writer keeps changing a secret
    and clients keep fetching; background re-encryption; old replicas refuse
    to start afterwards
 4. destroy data key 0, prune the local wrap, restart without the old key
 5. move from Vault Transit to AWS KMS (LocalStack), then prune
 6. the AWS key is "lost": recover with the offline RSA private key onto a new
    local master key

Needs Docker, Go and a 1.1 binary:

    git worktree add /tmp/dbollo-1.1 <a 1.1 commit>
    (cd /tmp/dbollo-1.1/server && go build -o /tmp/dbollo-old ./cmd/dbollo)
    OLD_BIN=/tmp/dbollo-old python3 -I scripts/keys-e2e.py
"""
import http.cookiejar
import json
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OLD_BIN = os.environ.get("OLD_BIN", "")
PG_PORT, VAULT_PORT, LS_PORT = 15432, 18200, 14566
PG = f"postgres://postgres:dbollo@127.0.0.1:{PG_PORT}/postgres?sslmode=disable"
VAULT = f"http://127.0.0.1:{VAULT_PORT}"
LS = f"http://127.0.0.1:{LS_PORT}"
NOPROXY = urllib.request.build_opener(urllib.request.ProxyHandler({}))
WORK = tempfile.mkdtemp(prefix="dbollo-keys-e2e-")
procs = {}


def log(msg):
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def sh(*args, env=None, check=True, quiet=False):
    r = subprocess.run(args, env=env, capture_output=True, text=True)
    if check and r.returncode != 0:
        sys.exit(f"command failed: {' '.join(args)}\n{r.stdout}\n{r.stderr}")
    if not quiet and r.stdout.strip():
        for line in r.stdout.strip().splitlines():
            print("    " + line)
    return r


def docker(*args, check=True):
    return sh("docker", *args, check=check, quiet=True)


def wait_http(url, secs=60):
    end = time.time() + secs
    while time.time() < end:
        try:
            NOPROXY.open(url, timeout=2).read()
            return
        except Exception:
            time.sleep(0.5)
    sys.exit(f"{url} did not come up")


class API:
    def __init__(self, base):
        self.base = base
        jar = http.cookiejar.CookieJar()
        self.op = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(jar))

    def call(self, method, path, body=None, token=None, ok=(200,)):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Content-Type", "application/json")
        if token:
            req.add_header("Authorization", "Bearer " + token)
        try:
            with self.op.open(req, timeout=15) as r:
                code, raw = r.status, r.read()
        except urllib.error.HTTPError as e:
            code, raw = e.code, e.read()
        if code not in ok:
            raise RuntimeError(f"{method} {path}: HTTP {code}: {raw[:300]!r}")
        return json.loads(raw) if raw[:1] in (b"{", b"[") else raw

    def login(self):
        self.call("POST", "/api/login", {"username": "admin", "password": PW["admin"]})
        return self


# 1.1 created admin with admin123; newer versions make that account choose a
# new password before anything else
PW = {"admin": "admin123"}


def change_admin_password(url):
    a = API(url).login()
    new = "E2e-" + secrets.token_hex(8)
    a.call("POST", "/api/me/password", {"old": PW["admin"], "new": new})
    PW["admin"] = new


BASE = "/api/apps/pay/envs/DEV/clusters/default/namespaces/application"


def start(name, binary, port, env):
    e = dict(os.environ)
    for k in list(e):
        if k.startswith(("DBOLLO_", "VAULT_")):
            del e[k]
    e.update({"DBOLLO_DB": PG, "DBOLLO_ADDR": f"127.0.0.1:{port}", "DBOLLO_NODE_ID": name,
              "DBOLLO_KEY_REFRESH": "1s", "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"})
    e.update(env)
    out = open(os.path.join(WORK, name + ".log"), "a")
    p = subprocess.Popen([binary], env=e, stdout=out, stderr=subprocess.STDOUT)
    procs[name] = p
    try:
        wait_http(f"http://127.0.0.1:{port}/healthz", 30)
    except SystemExit:
        print(open(os.path.join(WORK, name + ".log")).read()[-3000:])
        raise
    return f"http://127.0.0.1:{port}"


def stop(name):
    p = procs.pop(name, None)
    if p:
        p.terminate()
        p.wait(10)


def stop_all():
    for n in list(procs):
        stop(n)


def keys_cli(binary, env, *args, check=True):
    e = {k: v for k, v in os.environ.items() if not k.startswith(("DBOLLO_", "VAULT_"))}
    e.update({"DBOLLO_DB": PG, "DBOLLO_KEY_REFRESH": "1s", "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"})
    e.update(env)
    log("$ dbollo keys " + " ".join(args))
    return sh(binary, "keys", *args, env=e, check=check)


def status(binary, env):
    r = keys_cli(binary, env, "status", "-count", "-json")
    return json.loads(r.stdout)


IDS = {}


def check_data(api, token):
    """Every secret reads back: releases through a client, drafts through the
    console, and the change request and schedule snapshots (their pages
    decrypt them to show the changes)."""
    conf = api.call("GET", "/v1/configs/pay/DEV/default/application", token=token)["configurations"]
    for i in range(1, 20):  # db.pw0 is the one the writer changes
        assert conf[f"db.pw{i}"] == f"pw-{i}", (i, conf.get(f"db.pw{i}"))
    assert conf["db.user"] == "app"
    assert api.call("POST", "/api/apps/pay/envs/FAT/clusters/default/namespaces/application/items/token/reveal")["value"] == "sched-secret"
    assert api.call("POST", "/api/apps/risk/envs/PRO/clusters/default/namespaces/application/items/api.key/reveal")["value"] == "cr-secret"
    req = api.call("GET", f"/api/requests/{IDS['request']}")
    assert any(c["key"] == "api.key" for c in req["changes"]), req
    sch = api.call("GET", f"/api/schedules/{IDS['schedule']}")
    assert any(c["key"] == "token" for c in sch["changes"]), sch


def main():
    if not OLD_BIN or not os.path.exists(OLD_BIN):
        sys.exit(__doc__)
    log(f"work dir {WORK}")
    new_bin = os.path.join(WORK, "dbollo")
    subprocess.run(["go", "build", "-o", new_bin, "./cmd/dbollo"], cwd=os.path.join(ROOT, "server"), check=True,
                   env={**os.environ, "CGO_ENABLED": "0"})

    log("starting PostgreSQL, Vault and LocalStack")
    for n in ("pg", "vault", "ls"):
        docker("rm", "-f", "dbollo-e2e-" + n, check=False)
    docker("run", "-d", "--name", "dbollo-e2e-pg", "-p", f"{PG_PORT}:5432", "-e", "POSTGRES_PASSWORD=dbollo", "postgres:17-alpine")
    docker("run", "-d", "--name", "dbollo-e2e-vault", "--cap-add=IPC_LOCK", "-p", f"{VAULT_PORT}:8200",
           "-e", "VAULT_DEV_ROOT_TOKEN_ID=root", "-e", "VAULT_DEV_LISTEN_ADDRESS=0.0.0.0:8200", "hashicorp/vault:1.18")
    docker("run", "-d", "--name", "dbollo-e2e-ls", "-p", f"{LS_PORT}:4566", "-e", "SERVICES=kms", "localstack/localstack:4")
    for _ in range(60):
        if docker("exec", "dbollo-e2e-pg", "pg_isready", "-U", "postgres", check=False).returncode == 0:
            break
        time.sleep(1)
    wait_http(VAULT + "/v1/sys/health")
    wait_http(LS + "/_localstack/health", 120)
    vault = ["docker", "exec", "-e", "VAULT_ADDR=http://127.0.0.1:8200", "-e", "VAULT_TOKEN=root", "dbollo-e2e-vault", "vault"]
    sh(*vault, "secrets", "enable", "transit", quiet=True)
    sh(*vault, "write", "-f", "transit/keys/dbollo", quiet=True)
    # a policy that can only encrypt and decrypt with that key, as in production
    pol = 'path "transit/encrypt/dbollo" { capabilities = ["update"] }\npath "transit/decrypt/dbollo" { capabilities = ["update"] }\npath "transit/rewrap/dbollo" { capabilities = ["update"] }\npath "transit/keys/dbollo" { capabilities = ["read"] }\n'
    subprocess.run(vault[:2] + ["-i"] + vault[2:] + ["policy", "write", "dbollo", "-"], input=pol, text=True, check=True, capture_output=True)
    vtoken = sh(*vault, "token", "create", "-policy=dbollo", "-field=token", quiet=True).stdout.strip()
    req = urllib.request.Request(LS + "/", data=b"{}", method="POST", headers={
        "X-Amz-Target": "TrentService.CreateKey", "Content-Type": "application/x-amz-json-1.1",
        "Authorization": "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/kms/aws4_request, SignedHeaders=host, Signature=x"})
    kms_key = json.loads(NOPROXY.open(req).read())["KeyMetadata"]["KeyId"]
    old_key = secrets.token_hex(32)
    vault_env = {"VAULT_ADDR": VAULT, "VAULT_TOKEN": vtoken, "DBOLLO_KMS": "vault-transit://dbollo"}
    aws = {"AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test", "AWS_REGION": "us-east-1"}
    aws_uri = f"awskms://{kms_key}?endpoint={LS}"

    # ---------- 1. a 1.1 database ----------
    log("1. Dbollo 1.1 with a local master key writes secrets everywhere")
    u = start("old-1", OLD_BIN, 18081, {"DBOLLO_MASTER_KEY": old_key})
    api = API(u).login()
    api.call("POST", "/api/apps", {"id": "pay", "name": "Pay"})
    for i in range(20):
        api.call("PUT", f"{BASE}/items/db.pw{i}", {"value": f"pw-{i}", "secret": True})
    api.call("PUT", f"{BASE}/items/db.user", {"value": "app"})
    api.call("POST", f"{BASE}/publish", {"title": "r1"})
    fat = "/api/apps/pay/envs/FAT/clusters/default/namespaces/application"
    api.call("PUT", f"{fat}/items/token", {"value": "sched-secret", "secret": True})
    at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 3600))
    IDS["schedule"] = api.call("POST", f"{fat}/publish", {"scheduleAt": at})["schedule"]["id"]
    api.call("POST", "/api/apps", {"id": "risk", "name": "Risk"})
    api.call("PUT", "/api/apps/risk/namespaces/application", {"requireApproval": True})
    pro = "/api/apps/risk/envs/PRO/clusters/default/namespaces/application"
    api.call("PUT", f"{pro}/items/api.key", {"value": "cr-secret", "secret": True})
    res = api.call("POST", f"{pro}/publish", {"title": "needs review"})
    IDS["request"] = res["request"]["id"]
    token = api.call("POST", "/api/apps/pay/tokens", {"name": "e2e", "scope": "client"})["token"]
    check_data(api, token)

    # ---------- 2. rolling upgrade ----------
    log("2. rolling upgrade: two new replicas with Vault Transit + the old key, one 1.1 replica still running")
    rec_priv, rec_pub = os.path.join(WORK, "recovery.pem"), os.path.join(WORK, "recovery.pub.pem")
    keys_cli(new_bin, {}, "gen-recovery-key", "-out", rec_priv, "-pub", rec_pub)
    new_env = {**vault_env, "DBOLLO_MASTER_KEY": old_key, "DBOLLO_RECOVERY_PUBLIC_KEY": rec_pub}
    u2 = start("new-2", new_bin, 18082, new_env)
    u3 = start("new-3", new_bin, 18083, new_env)
    change_admin_password(u2)
    for url in (u, u2, u3):
        check_data(API(url).login(), token)
    st = status(new_bin, new_env)
    assert st["active"] == 0 and len(st["keys"]) == 1, st
    assert any(w.startswith("vault-transit:") for w in st["keys"][0]["wrappedBy"]) and any(w.startswith("rsa:") for w in st["keys"][0]["wrappedBy"]), st
    stop("old-1")
    u1 = start("new-1", new_bin, 18081, new_env)

    # ---------- 3. online rotation under load ----------
    log("3. rotate through the API while a writer changes a secret and clients fetch")
    stop_flag = threading.Event()
    errors, last = [], {"v": "pw-0"}

    def writer():
        w = API(u2).login()
        i = 0
        while not stop_flag.is_set():
            v = f"hot-{i}"
            try:
                w.call("PUT", f"{BASE}/items/db.pw0", {"value": v, "secret": True})
                last["v"] = v
                if i % 10 == 0:
                    w.call("POST", f"{BASE}/publish", {"title": f"hot {i}"})
            except Exception as e:  # noqa: BLE001
                errors.append(f"write: {e}")
            i += 1
            time.sleep(0.03)

    fetches = [0]

    def reader():
        r = API(u3)
        while not stop_flag.is_set():
            try:
                c = r.call("GET", "/v1/configs/pay/DEV/default/application", token=token)["configurations"]
                assert c["db.pw7"] == "pw-7", c["db.pw7"]
                fetches[0] += 1
            except Exception as e:  # noqa: BLE001
                errors.append(f"fetch: {e}")
            time.sleep(0.01)

    th = [threading.Thread(target=writer), threading.Thread(target=reader)]
    for t in th:
        t.start()
    time.sleep(1)
    rot = API(u1).login().call("POST", "/api/admin/keys/rotate")
    assert rot["active"] == 1, rot
    deadline = time.time() + 120
    while True:
        st = API(u1).login().call("GET", "/api/admin/keys")
        j = st.get("reencrypt") or {}
        if j.get("phase") == "done":
            break
        assert time.time() < deadline, j
        time.sleep(1)
    time.sleep(2)  # a few more writes after the job
    stop_flag.set()
    for t in th:
        t.join()
    assert not errors, errors[:5]
    log(f"   re-encryption done on {j.get('holder') or 'the leader'}: {j['resealed']} values resealed, {j['conflicts']} skipped on concurrent edits; {fetches[0]} client fetches, no errors")
    st = status(new_bin, new_env)
    vals = {k["version"]: k.get("values") for k in st["keys"]}
    assert vals[0] == 0 and vals[1] > 20, vals
    assert API(u2).login().call("POST", f"{BASE}/items/db.pw0/reveal")["value"] == last["v"]
    for url in (u1, u2, u3):
        check_data(API(url).login(), token)
    r = subprocess.run([OLD_BIN], env={**os.environ, "DBOLLO_DB": PG, "DBOLLO_MASTER_KEY": old_key, "DBOLLO_ADDR": "127.0.0.1:18089"},
                       capture_output=True, text=True, timeout=30)
    assert r.returncode != 0 and "master key" in (r.stdout + r.stderr), r
    log("   a 1.1 replica now refuses to start: " + (r.stdout + r.stderr).strip().splitlines()[-1][-120:])

    # ---------- 4. destroy the old key ----------
    log("4. destroy data key 0, drop the local wrap, restart without the old key")
    keys_cli(new_bin, new_env, "destroy", "-version", "0", "-yes")
    keys_cli(new_bin, new_env, "prune-wraps", "-yes")
    stop_all()
    env4 = {**vault_env, "DBOLLO_RECOVERY_PUBLIC_KEY": rec_pub}
    u1 = start("new-1", new_bin, 18081, env4)
    u2 = start("new-2", new_bin, 18082, env4)
    check_data(API(u1).login(), token)
    keys_cli(new_bin, env4, "status")

    # ---------- 5. Vault Transit -> AWS KMS ----------
    log("5. move from Vault Transit to AWS KMS (LocalStack)")
    env5 = {**aws, "VAULT_ADDR": VAULT, "VAULT_TOKEN": vtoken, "DBOLLO_KMS": aws_uri,
            "DBOLLO_PREVIOUS_KMS": "vault-transit://dbollo", "DBOLLO_RECOVERY_PUBLIC_KEY": rec_pub}
    keys_cli(new_bin, env5, "rewrap")
    stop_all()
    u1 = start("new-1", new_bin, 18081, env5)
    keys_cli(new_bin, env5, "prune-wraps", "-yes")
    stop_all()
    env5b = {**aws, "DBOLLO_KMS": aws_uri, "DBOLLO_RECOVERY_PUBLIC_KEY": rec_pub}
    u1 = start("new-1", new_bin, 18081, env5b)
    check_data(API(u1).login(), token)
    st = status(new_bin, env5b)
    assert all(not w.startswith("vault") for k in st["keys"] for w in k["wrappedBy"]), st
    keys_cli(new_bin, env5b, "status")

    # ---------- 6. recovery ----------
    log("6. the AWS key is lost: recover with the offline RSA private key onto a new local master key")
    stop_all()
    new_master = secrets.token_hex(32)
    env6 = {"DBOLLO_MASTER_KEY": new_master, "DBOLLO_PREVIOUS_KMS": "rsa-private://" + rec_priv}
    keys_cli(new_bin, env6, "rewrap")
    env6b = {"DBOLLO_MASTER_KEY": new_master}
    r = keys_cli(new_bin, env6b, "status", check=False)
    assert r.returncode == 0, r.stderr
    u1 = start("new-1", new_bin, 18081, env6b)
    check_data(API(u1).login(), token)
    log("all steps passed")


if __name__ == "__main__":
    try:
        main()
    finally:
        stop_all()
        if os.environ.get("KEEP") != "1":
            for n in ("pg", "vault", "ls"):
                docker("rm", "-f", "dbollo-e2e-" + n, check=False)
            shutil.rmtree(WORK, ignore_errors=True)
