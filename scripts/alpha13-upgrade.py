#!/usr/bin/env python3
"""Exercise migration and backup recovery between stable 1.2 and a schema 12 candidate."""
import argparse
from contextlib import closing
import importlib.util
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import secrets
import tempfile
import time

scripts = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("upgrade", scripts / "alpha12" / "upgrade.py")
upgrade = importlib.util.module_from_spec(spec)
spec.loader.exec_module(upgrade)
compat = upgrade.compat
channel = "test-1"


def seed_catalogue(root, source):
    # Use the previous version's own catalogue and guide writers.
    data = root / "data"
    seed = scripts / "alpha12" / "upgrade_seed_test.go"
    overlay = root / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(source / "scripts/alpha12" / seed.name): str(seed)}}))
    subprocess.run(["go", "test", "-count=1", "-overlay", str(overlay),
                    "-run", "^TestSeedPreviousAlpha$", "./scripts/alpha12"], cwd=source,
                   env={**os.environ, "ANTENNARR_UPGRADE_SEED": str(data)}, check=True)
    return data


def install_saved_health(data):
    timestamp = int(time.time())
    with closing(sqlite3.connect(data / "database" / "antennarr.db")) as db, db:
        account, stream = db.execute("SELECT account_id,id FROM streams").fetchone()
        db.execute("UPDATE accounts SET state='ready',failures=1,next_check=? WHERE id=?",
                   (timestamp + 7200, account))
        db.execute("INSERT OR REPLACE INTO mappings(channel_id,stream_id,enabled,origin) VALUES(?,?,1,'manual')",
                   (channel, stream))
        db.execute("INSERT INTO roster(channel_id,stream_id,account_id,admitted,verified,due) VALUES(?,?,?,?,?,?)",
                   (channel, stream, account, timestamp, timestamp, timestamp + 7200))
    return account, stream


def database_snapshot(data):
    db_path = data / "database" / "antennarr.db"
    # A writable file handle lets older SQLite versions initialise WAL sidecars.
    with closing(sqlite3.connect(db_path.as_uri() + "?mode=rw", uri=True)) as db:
        return {
            "accounts": db.execute("SELECT id,identity,failures FROM accounts ORDER BY id").fetchall(),
            "roster": db.execute("SELECT channel_id,stream_id,account_id FROM roster ORDER BY channel_id,stream_id").fetchall(),
        }


def web_snapshot(app, profile):
    return {
        "tuner": app.snapshot(),
        "guide_subscription": upgrade.previous_alpha_snapshot(app, profile, channel),
    }


def check_candidate(current, expected, label):
    # 1.2 always maintained XMLTV guides. Only the explicit equivalent of
    # that old default is an acceptable addition on upgrade or restore.
    prior = expected["tuner"]["settings"]
    if "xmltv_disabled" not in prior and current["tuner"]["settings"].get("xmltv_disabled") is False:
        tuner = {**expected["tuner"], "settings": {**prior, "xmltv_disabled": False}}
        expected = {**expected, "tuner": tuner}
    compat.check(current, expected, label)


def read_schema(data):
    db_path = data / "database" / "antennarr.db"
    with closing(sqlite3.connect(db_path.as_uri() + "?mode=rw", uri=True)) as db:
        return db.execute("PRAGMA user_version").fetchone()[0]


def exercise(root, baseline, candidate, source, baseline_version):
    data = seed_catalogue(root, source)
    app = compat.Installation(data)
    with app.running(baseline):
        profile, = app.request("/api/profiles")
        profile = profile["id"]
        app.request("/api/settings", {"scans_paused": True, "roster_target": 11})
        app.request("/api/removal-policy", {"account_failures": 4, "stream_failures": 8})
        password = secrets.token_hex(18)
        app.request("/api/login", {"current_password": "admin", "username": "tester", "password": password})
        app.login = "tester:" + password

    account, stream = install_saved_health(data)
    with app.running(baseline):
        expected = web_snapshot(app, profile)
        backup = app.request("/api/backup", {})
        archive = app.request(backup["download"], raw=True)
    compat.check(read_schema(data), 11, "published catalogue schema")
    db_before = database_snapshot(data)
    compat.check(db_before["roster"], [(channel, stream, account)], "fixture roster membership")
    compat.check(db_before["accounts"][0][2], 1, "fixture account strike")

    saved = root / "original"
    data.rename(saved)
    shutil.copytree(saved, data)
    with app.running(candidate):
        check_candidate(web_snapshot(app, profile), expected, "upgraded tuner, subscription, and guide")
        policy = app.request("/api/removal-policy")
        compat.check((policy["account_failures"], policy["stream_failures"]), (4, 8), "preserved failure cutoffs")
        compat.check(policy["account_capacity"], 5, "new capacity cutoff")
        compat.check(database_snapshot(data), db_before, "preserved account and roster")
    compat.check(read_schema(data), 12, "candidate catalogue schema")

    # Roll back through the published version's own restore path and backup.
    data.rename(root / "upgraded")
    old_login = app.login
    app.login = "admin:admin"
    with app.running(baseline):
        app.restore(backup["backup"], archive)
    app.login = old_login
    with app.running(baseline):
        compat.check(web_snapshot(app, profile), expected, "restored stable tuner, subscription, and guide")
        compat.check(database_snapshot(data), db_before, "restored stable account and roster")
    compat.check(read_schema(data), 11, "restored stable catalogue schema")

    # Recheck backup restore on the candidate as well as the previous release.
    data.rename(root / "restored")
    app.login = "admin:admin"
    with app.running(candidate):
        app.restore(backup["backup"], archive)
    app.login = old_login
    with app.running(candidate):
        check_candidate(web_snapshot(app, profile), expected, "restored candidate tuner, subscription, and guide")
        compat.check(database_snapshot(data), db_before, "restored candidate account and roster")
    print(f"Passed {baseline_version} upgrade and pre-upgrade backup restoration on both binaries.")
    print("Verified tuner identity and address, lineup, guide pin, account, roster, ordinary strikes, settings, and login.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline-version", default="v1.2.4")
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("baseline_source", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="antennarr-alpha13-upgrade-") as temp:
        exercise(Path(temp), args.baseline.resolve(), args.candidate.resolve(), args.baseline_source.resolve(),
                 args.baseline_version)
