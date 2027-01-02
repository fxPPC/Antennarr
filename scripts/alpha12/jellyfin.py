#!/usr/bin/env python3
"""Exercise a real Jellyfin DVR and the release image in a disposable Linux Docker network."""
from array import array
import argparse
import base64
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from datetime import datetime
from fractions import Fraction
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import tempfile
from threading import Event
import time
import urllib.error
import urllib.request
from urllib.parse import urlsplit
from uuid import UUID
from xml.etree import ElementTree

ROOT = Path(__file__).resolve().parents[2]
JELLYFIN = ("ghcr.io/jellyfin/jellyfin:12.4@"
            "sha256:fea863d0cd9ec445985d9c75fc6ed64e38a1d2766cf0c250a33d553f4fc1b771")
http = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def docker(*args):
    result = subprocess.run(["docker", *args], capture_output=True, text=True)
    if result.returncode:
        raise RuntimeError(f"docker {args[0]} failed: {result.stderr[-1800:]}")
    return result.stdout.strip()


def request(base, path, data=None, headers=None):
    payload = json.dumps(data).encode() if data is not None else None
    req = urllib.request.Request(base + path, data=payload,
                                 headers={"Content-Type": "application/json", **(headers or {})})
    try:
        with http.open(req, timeout=12) as reply:
            content = reply.read()
            return json.loads(content) if content else None
    except urllib.error.HTTPError as err:
        if err.code in (502, 503, 504):
            raise
        raise RuntimeError(f"{req.method if hasattr(req, 'method') else req.get_method()} {path}: HTTP {err.code}") from err


def wait(label, action, seconds=90):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            value = action()
        except urllib.error.URLError:
            value = None
        if value:
            return value
        time.sleep(1)
    raise RuntimeError("Timed out waiting for " + label)


def make_media(directory):
    # Keep both clips longer than the 35-second replay history so only the
    # intended source drop and AAC clock fault trigger a switch.
    # Broadcast sources can have different frame rates and B-frame delays.
    sources = [("720", "1280x720", "red", 440, "30000/1001", "30", "3"),
               ("480", "854x480", "lime", 880, "24000/1001", "24", "0")]
    for name, resolution, colour, tone, rate, gop, bframes in sources:
        run("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", f"testsrc2=s={resolution}:r={rate}",
            "-f", "lavfi", "-i", f"sine=frequency={tone}:sample_rate=48000",
            "-vf", f"drawbox=x=0:y=0:w=64:h=64:color={colour}:t=fill", "-t", "45",
            "-c:v", "libx264", "-preset", "ultrafast", "-g", gop, "-bf", bframes, "-b:v", "900k",
            "-c:a", "aac", "-b:a", "96k", "-f", "mpegts", str(directory / (name + ".ts")))
    # The green standby starts with normal timing. After it replaces the red
    # primary, its AAC timestamps advance by only half the encoded sample time.
    # Keep video and sample payloads intact, and avoid looping past the fault.
    clean = directory / "480.ts"
    damaged = directory / "clock-drift.ts"
    run("ffmpeg", "-nostdin", "-v", "error", "-stream_loop", "-1", "-i", str(clean),
        "-t", "125", "-map", "0:v:0", "-map", "0:a:0", "-c", "copy",
        "-bsf:a", r"setts=ts=TS-max(0\,TS-STARTPTS-35/TB)/2",
        "-muxdelay", "0", "-muxpreload", "0", "-f", "mpegts", str(damaged))
    damaged.replace(clean)


def verify_recording(path, wall_seconds=None):
    # Decode the entire actual recording. Verify independent audio AND video markers
    # on either side of the forced upstream loss, not just transport availability.
    common = ["ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", str(path)]
    def decode(*args):
        decoded = subprocess.run([*common, *args], capture_output=True)
        # FFmpeg can return success after reporting missing parameter sets while
        # probing the first pictures. Those still mean a reader started badly.
        if decoded.returncode or decoded.stderr:
            reason = decoded.stderr.decode(errors="replace")[-2000:]
            raise RuntimeError(f"Unclean recording {path.name} (FFmpeg exit {decoded.returncode}): {reason}")
        return decoded.stdout
    pixels = decode("-map", "0:v:0", "-an", "-vf", "fps=2,crop=2:2:8:8,scale=1:1",
                    "-pix_fmt", "rgb24", "-f", "rawvideo", "-")
    colours = []
    for r, g, b in zip(pixels[::3], pixels[1::3], pixels[2::3]):
        colours.append("red" if r > 160 and g < 80 else "green" if g > 140 and r < 80 else "other")
    audio = array("h")
    audio.frombytes(decode("-vn", "-map", "0:a:0", "-ar", "8000", "-ac", "1",
                           "-f", "s16le", "-"))
    if sys.byteorder == "big":
        audio.byteswap()
    tones = []
    for pos in range(0, len(audio) - 7999, 8000):
        samples = audio[pos:pos + 8000]
        frequency = sum(a < 0 <= b for a, b in zip(samples, samples[1:]))
        tones.append("440" if 420 <= frequency <= 460 else "880" if 850 <= frequency <= 910 else "other")
    for seq, primary, standby in [(colours, "red", "green"), (tones, "440", "880")]:
        # The third source has the healthy red picture and 440 Hz tone again.
        # Require several seconds of each stage, so one stray sample cannot pass.
        stages = [primary, standby, primary]
        index = count = 0
        for marker in seq:
            count = count + 1 if marker == stages[index] else 0
            if count >= 4:
                index += 1
                count = 0
                if index == len(stages):
                    break
        if index != len(stages):
            raise RuntimeError(f"{path.name} lacks ordered markers {stages}: {dict(Counter(seq))}")
    gap, minimum_step, spans = decoded_timeline(path)
    if wall_seconds is not None and any(abs(span - wall_seconds) > 4 for span in spans.values()):
        raise RuntimeError(f"{path.name}: track spans {spans} exceed the 4 s tolerance for {wall_seconds:.3f} s of recording")
    return {"max_decoded_gap_seconds": gap, "min_decoded_step_seconds": minimum_step,
            "track_seconds": spans, "wall_seconds": wall_seconds,
            "video_samples": dict(Counter(colours)), "audio_seconds": dict(Counter(tones)),
            "bytes": path.stat().st_size}


def decoded_timeline(path):
    probe = json.loads(run("ffprobe", "-v", "error", "-show_frames", "-show_streams", "-show_entries",
                           "frame=stream_index,pts,best_effort_timestamp,nb_samples:"
                           "stream=index,codec_type,time_base,sample_rate", "-of", "json", str(path),
                           stdout=subprocess.PIPE).stdout)
    gap = {}
    minimum_step = {}
    spans = {}
    for kind in ("video", "audio"):
        stream = next(s for s in probe["streams"] if s.get("codec_type") == kind)
        tick = Fraction(stream["time_base"])
        frames = [f for f in probe["frames"] if f["stream_index"] == stream["index"]]
        stamps = [f.get("pts", f.get("best_effort_timestamp")) for f in frames]
        if len(stamps) < 2 or None in stamps:
            raise RuntimeError("Missing decoded timestamps for " + kind)
        deltas = [float((b - a) * tick) for a, b in zip(stamps, stamps[1:])]
        gap[kind] = round(max(deltas), 3)
        minimum_step[kind] = round(min(deltas), 6)
        spans[kind] = float((stamps[-1] - stamps[0]) * tick)
        if min(deltas) <= 0 or max(deltas) > 2:
            raise RuntimeError(f"{kind} timeline discontinuity: {min(deltas):.3f}…{max(deltas):.3f} s")
        if kind == "audio":
            # A one-tick step advances the clock but overlaps the previous AAC frame.
            # Allow one tick of rounding when the container quantises sample times.
            rate = int(stream["sample_rate"])
            for a, b, frame in zip(stamps, stamps[1:], frames):
                if (b - a + 1) * tick * rate < frame["nb_samples"]:
                    raise RuntimeError(f"Overlapping decoded audio at timestamp {b}")
    if abs(spans["video"] - spans["audio"]) > 2:
        raise RuntimeError(f"Audio and video durations disagree: {spans}")
    return gap, minimum_step, spans


def capture_tuner(url, path, finished):
    # read1 never crosses an HTTP chunk boundary. A TCP read can still return
    # part of one chunk, so keep reading until that entire tuner write arrived.
    with http.open(url, timeout=30) as response, path.open("wb") as output:
        if not response.chunked:
            raise RuntimeError("Expected HTTP/1.1 chunked tuner output")
        first = None
        while block := response.read1(65536):
            now = time.monotonic()
            if first is None:
                first = now
            output.write(block)
            if response.chunk_left == 0 and finished(output.tell()):
                return now - first
        raise RuntimeError("Tuner closed before the capture completed")


def start(stack, name, image, network, *options):
    docker("run", "-d", "--name", name, "--network", network, *options, image)
    stack.callback(subprocess.run, ["docker", "rm", "-fv", name], stdout=subprocess.DEVNULL)
    return docker("inspect", "--format={{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)


def jellyfin_setup(base, recording_path="/recordings"):
    password = secrets.token_urlsafe(24)
    client = 'MediaBrowser Client="Antennarr acceptance", Device="ARM64", DeviceId="alpha-dvr-test", Version="1"'
    headers = {"Authorization": client}
    # The public info endpoint can answer while the wizard still returns 503.
    wait("Jellyfin startup wizard", lambda: request(base, "/Startup/Configuration", headers=headers) is not None)
    request(base, "/Startup/Configuration", {"ServerName": "Antennarr DVR fixture", "UICulture": "en-GB",
            "MetadataCountryCode": "GB", "PreferredMetadataLanguage": "en"}, headers)
    request(base, "/Startup/User", headers=headers)  # Initialises the first local user.
    request(base, "/Startup/User", {"Name": "fixture", "Password": password}, headers)
    request(base, "/Startup/Complete", {}, headers)
    result = request(base, "/Users/AuthenticateByName", {"Username": "fixture", "Pw": password}, headers)
    headers["Authorization"] = client + ', Token="' + result["AccessToken"] + '"'
    def jf(path, data=None):
        return request(base, path, data, headers)
    cfg = jf("/System/Configuration/livetv")
    cfg.update(RecordingPath=recording_path, MovieRecordingPath=recording_path, SeriesRecordingPath=recording_path)
    jf("/System/Configuration/livetv", cfg)
    return jf


def exercise(stack, work, image, recording_seconds=90):
    network = "ant-dvr-" + secrets.token_hex(6)
    uid = f"{os.getuid()}:{os.getgid()}"
    recordings = work / "recordings"
    recordings.mkdir()
    media = work / "media"
    media.mkdir()
    make_media(media)
    docker("pull", JELLYFIN)
    docker("network", "create", "--internal", network)
    stack.callback(subprocess.run, ["docker", "network", "rm", network], stdout=subprocess.DEVNULL)
    jf_ip = start(stack, network + "-jf", JELLYFIN, network, "--user", uid,
                  "--tmpfs", "/config:mode=1777", "--tmpfs", "/cache:mode=1777",
                  "-v", f"{recordings}:/recordings")
    jf = jellyfin_setup(f"http://{jf_ip}:8096")
    root = work / "data"
    run("go", "test", "-count=1", "-run", "^TestSeedJellyfinDVR$", "./scripts/alpha12",
        cwd=ROOT, env={**os.environ, "ANTENNARR_ALPHA_SEED": str(root),
                       "ANTENNARR_DVR_SECONDS": str(recording_seconds)})
    ant_ip = start(stack, network + "-ant", image, network, "--user", uid, "--network-alias", "antennarr",
                   "-v", f"{root}:/data", "-v", f"{media}:/fixtures:ro", "-e", "ANTENNARR_FIXTURES=/fixtures",
                   "-e", "ANTENNARR_BASE_URL=http://antennarr:39193", "-e", "ANTENNARR_TEST_FAILOVER=1",
                   "-e", "ANTENNARR_PORT_RANGE=39192-39198")
    outcome = check_scheduled_recording(work, jf, ant_ip, 39192, "antennarr")
    return {**outcome, "jellyfin_image_id": docker("image", "inspect", "--format={{.Id}}", JELLYFIN),
            "candidate_image_id": docker("image", "inspect", "--format={{.Id}}", image)}


def check_scheduled_recording(work, jf, ant_ip, admin_port, advertised_host):
    recordings = work / "recordings"
    admin = f"http://{ant_ip}:{admin_port}"
    auth = {"Authorization": "Basic " + base64.b64encode(b"admin:admin").decode(), "X-Antennarr-Request": "1"}
    def an(path, data=None):
        return request(admin, path, data, auth)
    profiles = wait("Antennarr ready", lambda: an("/api/profiles"))
    hosts = {}
    def plex_channel(p, port, number):
        # The runner reaches the same bridge interface by IP. Validate everything
        # the server advertises before translating only Docker's network alias.
        public = f"http://{advertised_host}:{port}"
        bridge = f"http://{ant_ip}:{port}"
        discovery = request(bridge, "/discover.json")
        if (p["tuner_url"] != public or discovery["BaseURL"] != public or
                discovery["DeviceID"] != p["device_id"].upper() or
                discovery["FriendlyName"] != p["name"] or discovery["TunerCount"] < 1 or
                discovery["LineupURL"] != public + "/lineup.json"):
            raise RuntimeError(f"Incorrect HDHomeRun discovery for {p['name']}")
        with http.open(bridge + "/device.xml", timeout=10) as response:
            device = ElementTree.parse(response)
        if (device.findtext(".//{*}serialNumber", "").upper() != discovery["DeviceID"] or
                device.findtext(".//{*}friendlyName") != p["name"] or
                device.findtext(".//{*}URLBase") != public + "/"):
            raise RuntimeError("UPnP device and JSON discovery disagree")
        status = request(bridge, "/lineup_status.json")
        if status["ScanInProgress"] or status["Source"] not in status["SourceList"]:
            raise RuntimeError("HDHomeRun lineup is unavailable")
        lineup = request(bridge, urlsplit(discovery["LineupURL"]).path)
        if len(lineup) != 1 or lineup[0]["GuideNumber"] != number or lineup[0]["URL"] != public + "/auto/v" + number:
            raise RuntimeError(f"Incorrect HDHomeRun lineup on {port}: {lineup}")
        playback = bridge + urlsplit(lineup[0]["URL"]).path
        with http.open(urllib.request.Request(playback, method="HEAD"), timeout=10) as response:
            if response.status != 200 or response.headers.get_content_type() != "video/mpeg":
                raise RuntimeError("HDHomeRun playback probe failed")
        return lineup[0]["GuideName"], playback

    if len({p["device_id"].upper() for p in profiles}) != 2:
        raise RuntimeError("Expected two distinct HDHomeRun devices")
    for p in profiles:
        port = admin_port + 1 + p["port_offset"]
        lan = p["tuner_url"]
        name, _ = plex_channel(p, port, "7")
        host = jf("/LiveTv/TunerHosts", {"Type": "m3u", "Url": lan + "/playlist.m3u",
                  "FriendlyName": p["name"], "TunerCount": 3})
        jf("/LiveTv/ListingProviders", {"Type": "xmltv", "Path": lan + "/guide.xml",
           "EnableAllTuners": False, "EnabledTuners": [host["Id"]]})
        hosts[name] = (p, port)
    def programmes():
        items = jf("/LiveTv/Programs?limit=100")["Items"]
        found = {v["Name"]: v for v in items}
        if {"News, London Fixture on Air", "5 New York Fixture on Air"} <= found.keys():
            return found
        return None
    tasks = jf("/ScheduledTasks")
    guide_task = next(t for t in tasks if t.get("Key") == "RefreshGuide" or
                      ("guide" in t.get("Name", "").lower() and "refresh" in t["Name"].lower()))
    task_id = guide_task["Id"]
    def guide_idle():
        return jf("/ScheduledTasks/" + task_id)["State"] == "Idle"
    def refresh_guide():
        wait("Jellyfin guide task to become idle", guide_idle)
        jf("/ScheduledTasks/Running/" + task_id, {})
    refresh_guide()
    entries = wait("two distinct Jellyfin guide entries", programmes)
    def number(channel):
        return str(channel.get("ChannelNumber") or channel.get("Number"))
    channels = {v["Name"]: v for v in jf("/LiveTv/Channels")["Items"]}
    for name in hosts:
        if number(channels[name]) != "7":
            raise RuntimeError(f"Jellyfin did not import channel 7 from {name}")
        if entries[name + " on Air"]["ChannelId"] != channels[name]["Id"]:
            raise RuntimeError(f"Wrong programme for {name}")
    if len(hosts) != 2 or len({v["Id"] for v in channels.values()}) != 2:
        raise RuntimeError("Same-number channels collided")
    ny, port = hosts["5 New York Fixture"]
    item = entries["5 New York Fixture on Air"]
    def playlist_urls():
        with http.open(f"http://{ant_ip}:{port}/playlist.m3u", timeout=12) as response:
            return [s for s in response.read().decode().splitlines() if s.startswith("http://")]
    urls_before = playlist_urls()
    if len(urls_before) != 1:
        raise RuntimeError("Expected one channel in New York's M3U")
    timer = jf("/LiveTv/Timers/Defaults?programId=" + item["Id"])
    timer.update(ProgramId=item["Id"], ChannelId=item["ChannelId"], PrePaddingSeconds=0, PostPaddingSeconds=0)
    jf("/LiveTv/Timers", timer)
    def single_timer(status):
        timers = jf("/LiveTv/Timers?" + status + "=true")["Items"]
        if len(timers) > 1:
            raise RuntimeError("Duplicate Jellyfin timers on a single recording request")
        return timers[0] if timers else None
    booked = wait("future Jellyfin timer to be scheduled", lambda: single_timer("isScheduled"), 20)
    def timer_time(field):
        # Jellyfin emits seven fractional digits. Python 3.9 accepts six.
        stamp = re.sub(r"(\.\d{6})\d+", r"\1", booked[field])
        return datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
    scheduled_start, scheduled_end = timer_time("StartDate"), timer_time("EndDate")
    def timer_identity(t):
        return tuple(UUID(t[k]) for k in ("Id", "ChannelId", "ProgramId"))
    if timer_identity(booked)[1:] != (UUID(item["ChannelId"]), UUID(item["Id"])):
        raise RuntimeError("Recording timer points at the wrong channel or programme")

    # The user edits the presentation while a future programme is booked.
    # Refresh the actual DVR and require evidence it has consumed the new lineup.
    edited_name = "5 New York Fixture HD"
    an("/api/channels", {"profile_id": ny["id"], "id": "test-1", "name": edited_name,
                         "number": "17", "region": "US", "aliases": ["5 New York Fixture"], "enabled": True})
    if playlist_urls() != urls_before:
        raise RuntimeError("Channel edit changed the Jellyfin stream URL")
    refresh_guide()
    def edited_channels():
        rows = jf("/LiveTv/Channels")["Items"]
        by_name = {v["Name"]: v for v in rows}
        updated = by_name.get(edited_name)
        if updated and number(updated) == "17":
            if len(rows) != 2 or set(by_name) != {edited_name, "News, London Fixture"}:
                raise RuntimeError("Guide refresh left duplicate channels or lost the second tuner")
            return by_name
        return None
    refreshed = wait("Jellyfin to report the edited channel name and number", edited_channels, 70)
    if number(refreshed["News, London Fixture"]) != "7":
        raise RuntimeError("Renumbering New York affected London's tuner")
    wait("edited Jellyfin guide refresh to finish", guide_idle, 30)
    updated_guide = wait("listings after Jellyfin refreshed", programmes, 20)
    for before_name, after_name in [("5 New York Fixture", edited_name), ("News, London Fixture", "News, London Fixture")]:
        show = before_name + " on Air"
        if (refreshed[after_name]["Id"] != channels[before_name]["Id"]
                or updated_guide[show]["Id"] != entries[show]["Id"]
                or updated_guide[show]["ChannelId"] != refreshed[after_name]["Id"]):
            raise RuntimeError(f"Jellyfin channel or programme changed identity for {before_name}")
    preserved = single_timer("isScheduled")
    if not preserved or timer_identity(preserved) != timer_identity(booked):
        raise RuntimeError("Scheduled timer was replaced, remapped, or started before the guide check")

    def recording_files():
        return [p for p in recordings.rglob("*") if p.suffix.lower() in {".ts", ".mkv", ".mp4"}]
    def first_write():
        if any(p.stat().st_size > 0 for p in recording_files()):
            return time.monotonic(), time.time()
        return None
    # A timer fires before Jellyfin has opened the tuner and started its file.
    # Measure that startup cost separately from the rate of recorded media.
    first_recorded, first_wall = wait("Jellyfin to write its first recording bytes", first_write,
                                      max(1, scheduled_start - time.time() + 15))
    startup = first_wall - scheduled_start
    def live():
        return [v for v in an("/api/monitor")["live"] or [] if v["channel_id"] == "test-1"]
    wait("Jellyfin DVR primary and hot standby",
         lambda: any(v["primary"] == -1 and v["ghost"] != 0 for v in live()), 175)
    active = wait("Jellyfin timer to enter recording", lambda: single_timer("isActive"), 10)
    if timer_identity(active) != timer_identity(booked):
        raise RuntimeError("Active recording differs from the timer booked before the edit")
    edited_plex_name, playback = plex_channel(ny, port, "17")
    if edited_plex_name != edited_name:
        raise RuntimeError("Plex-compatible lineup retained the previous channel name")
    # Keep a second, independent recording of the tuner's HTTP output through
    # timer expiry. This distinguishes damage upstream from damage introduced
    # while Jellyfin opens or closes its own recording.
    direct = work / "shared-tuner-output.ts"
    stop = Event()
    with ThreadPoolExecutor(max_workers=1) as pool:
        observer = pool.submit(capture_tuner, playback, direct, lambda _: stop.is_set())
        try:
            wait("shared HDHomeRun tuner observer",
                 lambda: an("/api/monitor")["playback"]["viewers"] >= 2 and direct.exists()
                 and direct.stat().st_size >= 2048 * 188, 30)
            if len(live()) != 1:
                raise RuntimeError("Jellyfin and HDHomeRun reader did not share one controller")
            switched = wait("forced failover during DVR",
                            lambda: next((v for v in live() if v["failovers"] and v["primary"] == -2), None))
            recovered = wait("healthy replacement for the running source with a failing clock",
                             lambda: next((v for v in live() if v["failovers"] >= 2 and v["primary"] < -2), None))
            if recovered["output_restarts"] or switched["output_restarts"]:
                raise RuntimeError("Tuner output restarted during a source change")
            def completed():
                files = recording_files()
                active = jf("/LiveTv/Timers?isActive=true")["Items"]
                viewers = an("/api/monitor")["playback"]["viewers"]
                return files[0] if len(files) == 1 and not active and viewers == 1 else None
            recording = wait("completed Jellyfin recording", completed, max(30, scheduled_end - time.time() + 30))
            finished = time.time()
            last_write = recording.stat().st_mtime
            finish_offset = finished - scheduled_end
            write_offset = last_write - scheduled_end
            recording_wall = time.monotonic() - first_recorded - (finished - last_write)
            if not -2 <= finish_offset <= 10:
                raise RuntimeError(f"Jellyfin finished {finish_offset:+.3f} s from scheduled end")
            if abs(write_offset) > 2:
                raise RuntimeError(f"Jellyfin's last media write was {write_offset:+.3f} s from scheduled end")
        finally:
            stop.set()
        direct_wall = observer.result(timeout=30)
    wait("release of both tuner readers", lambda: not live(), 30)
    direct_result = verify_recording(direct, direct_wall)
    outcome = verify_recording(recording, recording_wall)
    return {**outcome, "direct_tuner_output": direct_result, "jellyfin": jf("/System/Info/Public")["Version"],
            "profiles": sorted(hosts), "shared_controller": True, "failovers": recovered["failovers"],
            "clock_fault_recovered": True, "output_restarts": recovered["output_restarts"],
            "scheduled_seconds": scheduled_end - scheduled_start, "recording_startup_seconds": round(startup, 3),
            "seconds_from_scheduled_end": round(finish_offset, 3),
            "last_write_from_scheduled_end": round(write_offset, 3),
            "hdhomerun_discovery_and_lineup_verified": True, "hdhomerun_audio_video_decoded": True,
            "stable_playback_url": True, "jellyfin_channel_and_programme_ids_preserved": True,
            "scheduled_timer_survived_channel_edit": True, "other_tuner_preserved": True,
            "recording_decoded": True}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", required=True)
    parser.add_argument("--report", type=Path, required=True)
    parser.add_argument("--recording-seconds", type=int, default=90,
                        help="Length of the scheduled programme (90–3600 seconds)")
    args = parser.parse_args()
    if not 90 <= args.recording_seconds <= 3600:
        parser.error("--recording-seconds must be between 90 and 3600")
    with tempfile.TemporaryDirectory(prefix="ant-dvr-") as temp, ExitStack() as cleanup:
        report = exercise(cleanup, Path(temp), args.image, args.recording_seconds)
    args.report.write_text(json.dumps(report, indent=2) + "\n")
    print(json.dumps(report))
