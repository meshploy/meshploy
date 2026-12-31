#!/usr/bin/env python3
"""Tries a k3s release on a real Meshploy before it is offered to servers.

On a server `install.sh --local --auto` just installed with the release before
(--from), it deploys what people deploy, joins a second machine, then:

  1. kills an upgrade half way: the cluster must come back by itself;
  2. upgrades for real, watching that the app keeps answering;
  3. starts every container again, as a restart of the server does.

Everything is checked after each. The releases to try are read from --releases,
and taken one after the other, oldest first.

    sudo scripts/k3s-check/check.py --from v1.37.3+k3s1 --releases next.json

Run it on a machine to throw away.
"""
import argparse, base64, http.client, io, json, os, secrets, signal, socket, ssl, subprocess, sys, tarfile, threading, time
from pathlib import Path

from next import number

HERE = Path(__file__).resolve().parent
OPT = Path("/opt/meshploy")
RUN = Path("/var/lib/meshploy/host/state/k3s-run.json")
DATABASES = {
    "postgres": ("17", "SELECT 40+2 AS n", "42"),
    "mysql": ("8.0", "SELECT 40+2 AS n", "42"),
    "redis": ("7", "PING", "PONG"),
    "mongodb": ("7", None, "1"),  # the console does not query it
}
TLS = ssl._create_unverified_context()  # a local install signs its own names


def say(text):
    print(f"\n▸ {time.strftime('%H:%M:%S')} {text}", flush=True)


def sh(*args, ok=True, stdin=None):
    done = subprocess.run(args, input=stdin, capture_output=True, text=True)
    if ok and done.returncode:
        raise RuntimeError(f"{' '.join(args)}\n{done.stdout[-3000:]}{done.stderr[-3000:]}")
    return done.stdout


def wait(what, probe, seconds=300):
    """Returns probe()'s first true answer."""
    end, last = time.time() + seconds, None
    while time.time() < end:
        try:
            if got := probe():
                print(f"  ✔ {what}", flush=True)
                return got
        except Exception as e:
            last = e
        time.sleep(3)
    raise RuntimeError(f"{what}: not after {seconds}s ({last})")


def env(name):
    for line in (OPT / ".env").read_text().splitlines():
        if line.startswith(name + "="):
            return line.split("=", 1)[1]
    return ""


class Meshploy:
    def __init__(self):
        self.ip, self.token = env("LAN_IP"), ""

    def call(self, method, path, body=None, raw=None):
        c = http.client.HTTPSConnection(self.ip, context=TLS, timeout=90)
        headers = {"Authorization": "Bearer " + self.token} if self.token else {}
        headers["Content-Type"] = "application/gzip" if raw else "application/json"
        c.request(method, "/api/v1" + path, raw or (json.dumps(body) if body is not None else None), headers)
        r = c.getresponse()
        text = r.read().decode(errors="replace")
        if r.status >= 300:
            raise RuntimeError(f"{method} {path}: {r.status} {text[:500]}")
        return json.loads(text) if "json" in r.headers.get("Content-Type", "") else text

    def terminal(self, project, path, command, answer):
        """Types command in a terminal and reads until answer."""
        ticket = self.call("POST", "/terminal/ticket", {"project_id": project})["ticket"]
        s = TLS.wrap_socket(socket.create_connection((self.ip, 443), 60), server_hostname=self.ip)
        key = base64.b64encode(secrets.token_bytes(16)).decode()
        s.sendall((f"GET /api/v1{path}?ticket={ticket} HTTP/1.1\r\nHost: {self.ip}\r\nOrigin: https://{self.ip}\r\nUpgrade: websocket\r\n"
                   f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n").encode())
        data = (command + "\n").encode()
        time.sleep(3)
        # One masked binary frame; a zero mask leaves the bytes as they are.
        s.sendall(bytes([0x82, 0x80 | len(data), 0, 0, 0, 0]) + data)
        s.settimeout(30)
        got = b""
        while answer.encode() not in got:
            more = s.recv(4096)
            if not more:
                raise RuntimeError(f"terminal closed: {got[-300:]}")
            got += more
        s.close()
        return True


class Check:
    def __init__(self, args):
        self.args, self.m = args, Meshploy()
        self.password = secrets.token_urlsafe(16)

    # ── Set up ────────────────────────────────────────────────────────────────

    def set_up(self):
        m = self.m
        say("An account, a project, an app, a volume")
        self.all_on(self.args.start)
        wait("the API answers", lambda: m.call("GET", "/auth/status"))
        m.call("POST", "/auth/register", {"username": "k3scheck", "email": "k3s-check@example.com", "password": self.password, "setup_token": env("SETUP_TOKEN")})
        m.token = m.call("POST", "/auth/login", {"email": "k3s-check@example.com", "password": self.password})["token"]
        org = m.call("GET", "/orgs")[0]["id"]
        self.org = f"/orgs/{org}"
        self.domain = next(d["id"] for d in m.call("GET", self.org + "/domains") if d["is_primary"])
        project = m.call("POST", self.org + "/projects", {"name": "check", "slug": "check"})
        self.project_id = project["id"]
        self.p = f"{self.org}/projects/{project['id']}"

        self.app = self.service("app", from_upload=True, builder="dockerfile", dockerfile_path="Dockerfile", env_vars="GREETING=one",
                                ports=[{"name": "http", "port": 8080, "is_http": True, "is_primary": True, "is_public": True}])
        volume = m.call("POST", self.p + "/volumes", {"name": "data", "storage_gb": 1})
        m.call("POST", f"{self.p}/volumes/{volume['id']}/mounts", {"service_id": self.app, "mount_path": "/data"})
        self.upload()
        self.deployed(self.p, self.app)
        self.route(self.p, self.app, "app")
        self.answers("app", "one kept")

        if self.args.git:
            say("An app built from Git")
            url, branch, folder = self.args.git.split("#")
            self.git = self.service("fromgit", git_repo=url, branch=branch, root_dir=folder, builder="dockerfile", dockerfile_path="Dockerfile", env_vars="GREETING=git",
                                    ports=[{"name": "http", "port": 8080, "is_http": True, "is_primary": True, "is_public": True}])
            m.call("POST", f"{self.p}/services/{self.git}/deployments", {})
            self.deployed(self.p, self.git)

        say("One database of each kind, a scheduled job, a level below")
        self.databases = {}
        for engine, (version, _, _) in DATABASES.items():
            self.databases[engine] = self.service(engine, type="database", engine=engine, version=version, storage_gb=1)
            m.call("POST", f"{self.p}/services/{self.databases[engine]}/deployments", {})
        self.job = m.call("POST", self.p + "/jobs", {"name": "tick", "is_cron": True, "schedule": "* * * * *", "image": "busybox:1.37", "command": "echo ticked"})["id"]
        level = m.call("POST", self.p + "/environments", {"name": "staging", "relative_to": self.project_id, "placement": "below"})
        self.level = f"{self.org}/projects/{level['project_id']}"
        m.call("POST", f"{self.p}/services/{self.app}/copy-to-level", {"level_id": level["project_id"]})
        self.staged = wait("the app is copied into staging", lambda: m.call("GET", self.level + "/services"))[0]["id"]

        say("Somewhere to back up to")
        # On the host's network: Docker keeps the API's own from reaching a port
        # published for another.
        sh("docker", "run", "-d", "--name", "check-s3", "--network", "host", "--entrypoint", "sh", "versity/versitygw:v1.12.0",
           "-c", f"mkdir -p /data/check && exec versitygw --access checkcheck --secret checkcheck --port {env('MESH_IP')}:9000 posix /data")
        storage = m.call("POST", self.org + "/storage-integrations", {"name": "check", "provider": "minio", "endpoint": f"http://{env('MESH_IP')}:9000", "region": "us-east-1",
                                                                      "bucket": "check", "access_key_id": "checkcheck", "secret_access_key": "checkcheck"})
        self.databases_answer()
        self.query("postgres", "CREATE TABLE kept AS SELECT 7 AS n")
        backup = m.call("POST", f"{self.p}/services/{self.databases['postgres']}/backups", {"storage_integration_id": storage["id"], "schedule": "0 4 * * *"})
        self.backups = f"{self.p}/services/{self.databases['postgres']}/backups/{backup['id']}"

        self.second_machine()

    def second_machine(self):
        say("A second machine")
        sh("docker", "build", "-q", "-t", "check-machine", str(HERE / "machine"))
        sh("docker", "run", "-d", "--name", "check-machine", "--hostname", "check-machine", "--privileged", "--cgroupns=private", "--tmpfs", "/run", "--tmpfs", "/tmp:exec",
           "-v", "/lib/modules:/lib/modules:ro", "-v", "/var/lib/rancher", "-v", "/var/lib/kubelet", "-v", "/var/lib/docker", "check-machine")
        sh("docker", "cp", "/usr/local/bin/meshploy", "check-machine:/usr/local/bin/meshploy")
        sh("docker", "cp", str(OPT / "install.sh"), "check-machine:/root/install.sh")
        token = self.m.call("POST", self.org + "/node-provisioning-tokens", {"label": "check"})["token"]
        time.sleep(5)
        print(sh("docker", "exec", "check-machine", "bash", "-c",
                 "set -eo pipefail; "
                 f"curl -fsS http://{self.m.ip}/meshploy-ca.crt -o /usr/local/share/ca-certificates/meshploy.crt; update-ca-certificates; "
                 f"{self.args.join_env} bash /root/install.sh --auto --token={token} --api=https://{self.m.ip} 2>&1 </dev/null | tail -40"))
        self.machine = wait("the second machine is in the cluster", lambda: next(
            (n["name"] for n in self.nodes() if not n["server"] and n["ready"]), None))
        node = next(n["id"] for n in self.m.call("GET", self.org + "/nodes") if n["k3s_role"] != "server")
        self.far = self.service("far", image="nginx:1.29-alpine", node_id=node, ports=[{"name": "http", "port": 80, "is_http": True, "is_primary": True, "is_public": True}])
        self.m.call("POST", f"{self.p}/services/{self.far}/deployments", {})
        self.deployed(self.p, self.far)
        self.route(self.p, self.far, "far")

    def service(self, name, **body):
        return self.m.call("POST", self.p + "/services", {"name": name, **body})["id"]

    def route(self, project, service, name):
        self.m.call("POST", project + "/routes", {"domain_id": self.domain, "zone": "public", "subdomain": name, "targets": [{"path": "/", "strip_path": False, "service_id": service}]})

    def upload(self):
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w:gz") as t:
            # Another image each time, as a new version is: identical ones share
            # a digest, and cleaning up the oldest would remove them all.
            text = f"{(HERE / 'app' / 'Dockerfile').read_text()}LABEL check={secrets.token_hex(4)}\n".encode()
            entry = tarfile.TarInfo("Dockerfile")
            entry.size = len(text)
            t.addfile(entry, io.BytesIO(text))
        self.m.call("POST", f"{self.p}/services/{self.app}/source?name=app&deploy=true", raw=buf.getvalue())

    # ── What must work, each time ─────────────────────────────────────────────

    def everything(self, greeting):
        m, app = self.m, f"{self.p}/services/{self.app}"
        wait("the API answers", lambda: m.call("POST", "/me/reauth", {"password": self.password}) or True)
        self.answers("app", f"{greeting} kept")
        self.answers("far", "nginx")
        wait("its logs", lambda: "check app started" in m.call("GET", app + "/logs"))
        pod = wait("its pod", lambda: next((p["name"] for p in m.call("GET", app + "/pods") if p["phase"] == "Running"), None))
        wait("its terminal", lambda: m.terminal(self.project_id, f"{app}/pods/{pod}/terminal", "echo $((40+2))ok", "42ok"))
        wait("its metrics", lambda: m.call("GET", app + "/pods/metrics"))
        self.databases_answer()
        if "7" not in json.dumps(self.query("postgres", "SELECT n FROM kept")["rows"]):
            raise RuntimeError("Postgres lost its row")

        before = len(self.runs())
        wait("the scheduled job runs", lambda: len(self.runs()) > before, 180)

        say("A new version, and back")
        # Not the first one each time: only an app's last images are kept.
        previous = m.call("GET", app + "/deployments")[0]["id"]
        m.call("PATCH", app, {"env_vars": "GREETING=two"})
        self.upload()
        self.deployed(self.p, self.app, "two kept")
        m.call("PATCH", app, {"env_vars": "GREETING=one"})
        m.call("POST", f"{app}/deployments/{previous}/rollback", {})
        self.deployed(self.p, self.app, "one kept")
        m.call("POST", f"{self.level}/services/{self.staged}/deployments", {})
        self.deployed(self.level, self.staged)
        if self.args.git:
            m.call("POST", f"{self.p}/services/{self.git}/deployments", {})
            self.deployed(self.p, self.git)

        say("A backup, and its restore")
        m.call("POST", self.backups + "/trigger", {})
        objects = len(self.objects())
        wait("a backup is made", lambda: len(self.objects()) > objects)
        self.query("postgres", "DELETE FROM kept")
        newest = max(self.objects(), key=lambda o: o["last_modified"])["key"]
        m.call("POST", self.backups + "/restore", {"key": newest})
        wait("the row is back", lambda: "7" in json.dumps(self.query("postgres", "SELECT n FROM kept")["rows"]))

    def answers(self, name, text):
        host = f"{name}.{env('DOMAIN')}"
        wait(f"https://{host} answers", lambda: text in self.get(host))

    def get(self, host):
        c = http.client.HTTPSConnection(host, context=TLS, timeout=10)
        # The name resolves nowhere: Caddy is on this machine.
        c.sock = TLS.wrap_socket(socket.create_connection((self.m.ip, 443), 10), server_hostname=host)
        c.request("GET", "/", headers={"Host": host})
        r = c.getresponse()
        if r.status != 200:
            raise RuntimeError(f"{host}: {r.status}")
        return r.read().decode()

    def deployed(self, project, service, text=None):
        """Waits for the newest deployment, and returns it."""
        def last():
            d = self.m.call("GET", f"{project}/services/{service}/deployments")[0]
            if d["status"] == "failed":
                raise SystemExit("deployment failed:\n" + d["log"][-4000:])
            return d["status"] in ("running", "success") and d["id"]
        got = wait("deployed", last, 900)
        if text:
            self.answers("app", text)
        return got

    def query(self, engine, query):
        return self.m.call("POST", f"{self.p}/services/{self.databases[engine]}/db/query", {"query": query, "read_only": False})

    def databases_answer(self):
        for engine, (_, query, answer) in DATABASES.items():
            wait(f"{engine} answers", lambda: answer in (json.dumps(self.query(engine, query)["rows"]) if query else self.mongo()))

    def mongo(self):
        name = next(n for n in sh("k3s", "kubectl", "get", "deploy", "-n", "check", "-o", "name").split() if "/mongodb" in n)
        return sh("k3s", "kubectl", "exec", "-n", "check", name, "--", "mongosh", "--quiet", "--eval", "db.runCommand({ping: 1}).ok")

    def runs(self):
        return [r for r in self.m.call("GET", f"{self.p}/jobs/{self.job}/runs") if r["status"] == "success"]

    def objects(self):
        return self.m.call("GET", self.backups + "/objects") or []

    # ── The cluster ───────────────────────────────────────────────────────────

    def nodes(self):
        items = json.loads(sh("k3s", "kubectl", "get", "nodes", "-o", "json"))["items"]
        return [{"name": n["metadata"]["name"], "server": "node-role.kubernetes.io/control-plane" in n["metadata"]["labels"],
                 "version": n["status"]["nodeInfo"]["kubeletVersion"],
                 "ready": any(c["type"] == "Ready" and c["status"] == "True" for c in n["status"]["conditions"])} for n in items]

    def all_on(self, version):
        wait(f"every machine runs {version}", lambda: all(n["version"] == version and n["ready"] for n in self.nodes()))

    def upgrade(self, release):
        only = Path("/tmp/k3s-check-next.json")
        only.write_text(json.dumps([release]))
        upgrade = ["meshploy", "k3s", "upgrade", "--releases", str(only)]
        # k3s redeploys its own components after it moved, which is waited for.
        wait("nothing stands in the way", lambda: subprocess.run([*upgrade, "--check"], capture_output=True).returncode == 0)
        return subprocess.Popen(upgrade)

    def killed_half_way(self, release):
        say("An upgrade killed half way")
        p = self.upgrade(release)
        wait("the server moved", lambda: p.poll() is not None or json.loads(RUN.read_text()).get("server_moved"))
        time.sleep(5)
        if p.poll() is not None:
            raise RuntimeError("the upgrade ended before it could be killed")
        p.send_signal(signal.SIGKILL)
        p.wait()
        wait("the host agent took it back", lambda: (r := json.loads(RUN.read_text()))["state"] == "failed" and r["rolled_back"], 900)
        self.all_on(self.args.start)
        self.answers("app", "one kept")

    def for_real(self, release):
        to = release["k3s"]
        say(f"The upgrade to {to}")
        host, asked, refused, over = f"app.{env('DOMAIN')}", 0, 0, threading.Event()

        def ask():
            nonlocal asked, refused
            while not over.wait(1):
                asked += 1
                try:
                    self.get(host)
                except Exception:
                    refused += 1
        watcher = threading.Thread(target=ask)
        watcher.start()
        code = self.upgrade(release).wait()
        over.set()
        watcher.join()
        if code:
            raise RuntimeError(f"the upgrade failed: {RUN.read_text()}")
        print(f"  the app was asked {asked} times and did not answer {refused}")
        if refused > 5:
            raise RuntimeError("the app stopped answering during the upgrade")
        self.all_on(to)

    def start_again(self):
        # What a restart changes for the cluster: every container starts anew,
        # under the AppArmor profile this containerd writes.
        say("Everything started again, as a restart does")
        sh("k3s-killall.sh")
        profile = "cri-containerd.apparmor.d"
        if profile in Path("/sys/kernel/security/apparmor/profiles").read_text():
            sh("apparmor_parser", "-R", stdin=f"profile {profile} {{}}")
        sh("systemctl", "restart", "docker")
        sh("systemctl", "start", "k3s")
        sh("docker", "start", "check-machine", "check-s3")


def main():
    a = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    a.add_argument("--from", dest="start", required=True, help="the release the server was installed with")
    a.add_argument("--releases", required=True, help="a versions.json holding the releases to try")
    a.add_argument("--git", default="", help="an app to build from Git, as <https url>#<branch>#<folder>")
    a.add_argument("--join-env", default="", help="variables for the second machine's install")
    args = a.parse_args()
    releases = sorted(json.loads(Path(args.releases).read_text()), key=lambda r: number(r["k3s"]))
    to = releases[-1]["k3s"]

    c = Check(args)
    c.set_up()
    c.everything("one")
    c.killed_half_way(releases[0])
    for release in releases:
        c.for_real(release)
    c.everything("one")
    c.start_again()
    c.all_on(to)
    c.everything("one")
    say(f"✔ k3s {to} works with Meshploy")


if __name__ == "__main__":
    try:
        main()
    except (Exception, SystemExit) as e:
        print(f"\n✘ {e}\n", file=sys.stderr)
        apps = sh("k3s", "kubectl", "get", "deploy", "-n", "check", "-o", "name", ok=False).split()
        for args in (*(["k3s", "kubectl", "logs", "-n", "check", app, "--tail=15"] for app in apps),
                     ["k3s", "kubectl", "get", "nodes,pods", "-A", "-o", "wide"], ["k3s", "kubectl", "get", "events", "-A", "--sort-by=.lastTimestamp"],
                     ["journalctl", "-u", "k3s", "-n", "60", "--no-pager"], ["docker", "logs", "--tail", "60", "meshploy-api-1"], ["cat", str(RUN)]):
            print(f"--- {' '.join(args)}\n" + sh(*args, ok=False)[-6000:], file=sys.stderr)
        sys.exit(1)
