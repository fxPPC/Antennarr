#!/usr/bin/env python3
"""Exercise a Linux Docker daemon on this host, using only disposable data."""
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request

IMAGE = os.environ["ANTENNARR_TEST_IMAGE"]
PREFIX = "ant-deploy-" + secrets.token_hex(6)
LOCAL_HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def docker(*args, data=None, check=True, timeout=60, settings=None):
    command = ["sudo", "-n"]
    if settings:
        command += ["env", *(f"{key}={value}" for key, value in settings.items())]
    result = subprocess.run([*command, "docker", *args], input=data, capture_output=True,
                            timeout=timeout)
    if check and result.returncode:
        raise RuntimeError(f"docker {args[0]} failed: {result.stderr.decode(errors='replace')}")
    return result.stdout.decode().strip() if check else result


def free_block():
    # Probe all seven before starting Docker. Ask the kernel to reject any
    # concurrent claimant; an occupied port never belongs to this test.
    for _ in range(100):
        first = 42000 + secrets.randbelow(12000)
        with ExitStack() as stack:
            try:
                for port in range(first, first + 7):
                    sock = stack.enter_context(socket.socket())
                    sock.bind(("0.0.0.0", port))
            except OSError:
                continue
            return first
    raise RuntimeError("No free test port block")


def request(name, path, data=None):
    args = ["exec", name, "curl", "--fail", "--silent", "--show-error", "-u", "admin:admin"]
    if data is not None:
        args += ["-H", "Content-Type: application/json", "-H", "X-Antennarr-Request: 1",
                 "-d", json.dumps(data)]
    return json.loads(docker(*args, path))


def healthy(name):
    for _ in range(160):
        status = docker("inspect", "-f", "{{.State.Status}} {{.State.Health.Status}}", name)
        if status == "running healthy":
            assert docker("exec", name, "antennarr", "healthcheck") == ""
            return
        if not status.startswith("running"):
            break
        time.sleep(0.25)
    raise RuntimeError(f"{name} did not become healthy: {status}: {docker('logs', name)}")


def start(stack, name, *args):
    docker("run", "-d", "--name", name, "--health-interval", "1s", "--health-start-period", "1s",
           "--read-only", "--tmpfs", "/tmp:mode=1777,size=32m", *args, IMAGE)
    stack.callback(docker, "rm", "-fv", name, check=False)
    healthy(name)


def add_fixture(name, admin):
    p = request(name, admin + "/api/profiles", {"preset_id": "us-nyc"})
    request(name, admin + "/api/profiles/" + p["id"], {"enabled": True})
    request(name, admin + "/api/settings", {"scans_paused": True})
    request(name, admin + "/api/channels", {"profile_id": p["id"], "id": "720", "number": "9002",
                                             "name": "Generated test picture", "enabled": True})
    return p["id"]


def decode(name, url):
    # Stop between complete HTTP writes so the test retains complete pictures.
    with LOCAL_HTTP.open(url, timeout=12) as media:
        data = bytearray()
        while len(data) < 120_000 or media.chunk_left:
            chunk = media.read1(65536)
            if not chunk:
                raise RuntimeError("Tuner closed before the sample finished")
            data.extend(chunk)
    for i in range(0, len(data), 188):
        assert data[i] == 0x47
    result = docker("exec", "-i", name, "ffmpeg", "-nostdin", "-v", "error", "-xerror", "-threads", "1",
                    "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-",
                    data=bytes(data), check=False)
    assert result.returncode == 0 and not result.stderr, result.stderr
    return len(data)


def check_failure(name, *args, reasons):
    cid = docker("create", "--name", name, *args, IMAGE)
    try:
        docker("start", cid)
        code = int(docker("wait", cid, timeout=15))
        output = docker("logs", cid, check=False)
        message = (output.stdout + output.stderr).decode(errors="replace").lower()
        assert code != 0 and any(reason in message for reason in reasons), (code, message)
    finally:
        docker("rm", "-fv", cid)


def compose_deployment(bind, uid, gid, network, expected_id):
    repository = Path(__file__).resolve().parents[1]
    first = free_block()
    values = {"ANTENNARR_IMAGE": IMAGE, "ANTENNARR_BIND": "127.0.0.1",
              "ANTENNARR_PORT_RANGE": f"{first}-{first+6}", "ANTENNARR_PLEX_HOST": "antennarr",
              "ANTENNARR_DATA_DIR": str(bind), "PUID": uid, "PGID": gid, "PLEX_NETWORK": network}
    compose = ["compose", "--project-name", PREFIX]
    for file in ("compose.portable.yaml", "compose.network.yaml", "compose.range.yaml"):
        compose.extend(["-f", str(repository / file)])
    try:
        docker(*compose, "up", "-d", "--no-build", "--pull", "never", settings=values)
        cid = docker(*compose, "ps", "-q", "antennarr", settings=values)
        healthy(cid)
        discover = json.loads(docker("run", "--rm", "--network", network, "--entrypoint", "curl", IMAGE,
                                     "-fsS", f"http://antennarr:{first+1}/discover.json"))
        assert discover["BaseURL"] == f"http://antennarr:{first+1}"
        assert discover["DeviceID"] == expected_id
        bindings = json.loads(docker("inspect", "-f", "{{json .NetworkSettings.Ports}}", cid))
        assert bindings.get(f"{first}/tcp") == [{"HostIp": "127.0.0.1", "HostPort": str(first)}], bindings
        with LOCAL_HTTP.open(f"http://127.0.0.1:{first}/healthz", timeout=5) as res:
            assert json.load(res)["status"] == "ok"
        print("PASS Compose range and shared-network overlays with saved appdata and peer discovery", flush=True)
    finally:
        docker(*compose, "down", "--timeout", "15", settings=values)


def main():
    # The Docker daemon and loopback client must be on the same Linux host.
    if sys.platform != "linux":
        raise SystemExit("Run this test on the Linux Docker host")
    with tempfile.TemporaryDirectory(prefix=PREFIX) as temp, ExitStack() as stack:
        root = Path(temp)
        bind = root / "saved data"
        fixture = root / "fixtures"
        bind.mkdir()
        fixture.mkdir()
        uid, gid = os.getuid() or 18741, os.getgid() or 18742
        bind_mount = f"type=bind,src={bind},dst=/data"
        fixtures = f"type=bind,src={fixture},dst=/fixtures"
        docker("run", "--rm", "--network", "none", "--entrypoint", "ffmpeg", "--mount", fixtures,
               IMAGE, "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=480x270:r=25", "-f", "lavfi",
               "-i", "sine=frequency=440", "-t", "3", "-c:v", "libx264", "-preset", "ultrafast",
               "-g", "25", "-c:a", "aac", "-f", "mpegts", "/fixtures/720.ts")
        # The root-owned image can create files on the bind mount as another UID.
        # Restore ownership of these two test directories for the local runner.
        stack.callback(docker, "run", "--rm", "--network", "none", "--entrypoint", "chown",
                       "--mount", bind_mount, IMAGE, "-R", f"{os.getuid()}:{os.getgid()}", "/data")
        first = free_block()
        ports = f"{first}-{first + 6}"
        admin = f"http://127.0.0.1:{first}"
        public = f"http://127.0.0.1:{first + 1}"
        name = PREFIX + "-bridge"
        start(stack, name, "--network", "bridge", "-p", f"127.0.0.1:{first}:{first}",
              "-p", f"127.0.0.1:{first+1}:{first+1}", "--mount", bind_mount,
              "--mount", fixtures + ",readonly", "-e", "ANTENNARR_FIXTURES=/fixtures",
              "-e", f"PUID={uid}", "-e", f"PGID={gid}", "-e", "ANTENNARR_PORT_RANGE=" + ports,
              "-e", "ANTENNARR_BASE_URL=http://127.0.0.1")
        profile_id = add_fixture(name, admin)
        with LOCAL_HTTP.open(public + "/discover.json", timeout=5) as res:
            discovery = json.load(res)
        assert discovery["BaseURL"] == public
        with LOCAL_HTTP.open(public + "/lineup.json", timeout=5) as res:
            channel = next(ch for ch in json.load(res) if ch["GuideNumber"] == "9002")
        assert channel["URL"] == public + "/auto/v9002"
        count = decode(name, channel["URL"])
        docker("stop", "--time", "20", name)
        assert docker("inspect", "-f", "{{.State.ExitCode}}", name) == "0"
        docker("start", name)
        healthy(name)
        assert request(name, admin + "/api/profiles")[0]["id"] == profile_id
        assert request(name, public + "/discover.json")["DeviceID"] == discovery["DeviceID"]
        assert next(ch for ch in request(name, public + "/lineup.json") if ch["GuideNumber"] == "9002") == channel
        print(f"PASS default bridge, published loopback ports, bind mount, restart, and {count} decoded transport bytes", flush=True)

        docker("stop", "--time", "20", name)

        volume = docker("volume", "create", PREFIX + "-data")
        stack.callback(docker, "volume", "rm", volume)
        network = docker("network", "create", PREFIX + "-lan")
        stack.callback(docker, "network", "rm", network)
        name = PREFIX + "-dns"
        start(stack, name, "--network", network, "--network-alias", "tuner-qa", "--mount",
              f"type=volume,src={volume},dst=/data", "-e", "PUID=31841", "-e", "PGID=31842",
              "-e", "ANTENNARR_BASE_URL=http://tuner-qa")
        add_fixture(name, "http://127.0.0.1:39192")
        discover = json.loads(docker("run", "--rm", "--network", network, "--entrypoint", "curl", IMAGE,
                                    "-fsS", "http://tuner-qa:39193/discover.json"))
        assert discover["BaseURL"] == "http://tuner-qa:39193"
        ids = docker("exec", name, "cat", "/proc/1/status").splitlines()
        assert next(line for line in ids if line.startswith("Uid:")).split()[1] == "31841"
        assert next(line for line in ids if line.startswith("Gid:")).split()[1] == "31842"
        print("PASS named bridge DNS from a separate client, named volume, and custom UID/GID", flush=True)

        first = free_block()
        admin = f"http://127.0.0.1:{first}"
        tuner = f"http://127.0.0.1:{first+1}"
        name = PREFIX + "-host"
        start(stack, name, "--network", "host", "--mount", bind_mount, "--user", f"{uid}:{gid}",
              "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "-e",
              f"ANTENNARR_ADMIN_LISTEN=127.0.0.1:{first}", "-e", f"ANTENNARR_LISTEN=127.0.0.1:{first+1}",
              "-e", f"ANTENNARR_TUNER_PORTS={first+2}-{first+6}", "-e", "ANTENNARR_BASE_URL=" + tuner)
        assert request(name, admin + "/api/profiles")[0]["id"] == profile_id
        with LOCAL_HTTP.open(tuner + "/discover.json", timeout=5) as res:
            assert json.load(res)["DeviceID"] == discovery["DeviceID"]
        print("PASS host networking on loopback, numeric --user, capability drop, and saved tuner identity", flush=True)

        docker("stop", "--time", "20", name)
        compose_deployment(bind, uid, gid, PREFIX + "-lan", discovery["DeviceID"])
        check_failure(PREFIX+"-ro", "--network", "none", "--read-only", "--user", f"{uid}:{gid}",
                      "--mount", bind_mount+",readonly", reasons=("read-only", "readonly", "not writable"))
        check_failure(PREFIX+"-range", "--network", "none", "--tmpfs", "/data",
                      "-e", "ANTENNARR_PORT_RANGE=41001-41004", reasons=("seven consecutive",))
        with socket.socket() as reserved:
            first = free_block()
            reserved.bind(("127.0.0.1", first))
            reserved.listen()
            check_failure(PREFIX+"-busy", "--network", "host", "--tmpfs", "/data",
                          "-e", f"ANTENNARR_ADMIN_LISTEN=127.0.0.1:{first}",
                          "-e", f"ANTENNARR_LISTEN=127.0.0.1:{first+1}",
                          "-e", f"ANTENNARR_TUNER_PORTS={first+2}-{first+6}",
                          reasons=("address already in use",))
        print("PASS read-only data, invalid range, and occupied port fail with diagnostics", flush=True)


if __name__ == "__main__":
    main()
