"""Exercise schema-24 keys and column comparisons with disposable SQLite files."""

import json
import sqlite3
import subprocess
import sys
import tempfile
from contextlib import closing
from pathlib import Path

KEYS = {
    "settings": "id",
    "sessions": "agent,session_id",
    "events": "id",
    "attempts": "id",
    "event_inbox": "id",
    "ingress_cutover": "id",
    "ingress_observations": "agent,session_id",
    "title_operations": "op_id",
}

with tempfile.TemporaryDirectory(prefix="atm-compare-") as temp:
    files = [Path(temp, name) for name in ("old.sqlite3", "new.sqlite3")]
    for path in files:
        with closing(sqlite3.connect(path)) as db:
            for table, fields in KEYS.items():
                keys = fields.split(",")
                definitions = ", ".join(f"{key} TEXT NOT NULL" for key in keys)
                db.execute(f"CREATE TABLE {table}({definitions}, value BLOB, PRIMARY KEY ({fields}))")
                placeholders = ",".join("?" for _ in range(len(keys) + 1))
                db.execute(f"INSERT INTO {table} VALUES({placeholders})", [*keys, b"private fixture"])
            db.commit()
    args = [sys.executable, "-I", Path(__file__).with_name("compare.py"), *files]
    result = subprocess.run(args, capture_output=True, text=True, check=True)
    assert set(json.loads(result.stdout)) == set(KEYS)
    with closing(sqlite3.connect(files[1])) as db:
        db.execute("ALTER TABLE sessions ADD COLUMN new_column TEXT NOT NULL DEFAULT ''")
        db.execute("UPDATE settings SET value=cast(value AS TEXT)")
        db.execute("UPDATE ingress_cutover SET value=x'01'")
        db.commit()
    result = subprocess.run(args, capture_output=True, text=True)
    assert result.returncode == 1
    diff = json.loads(result.stdout)
    assert diff["settings"]["changed"] == diff["ingress_cutover"]["changed"] == 1
    assert diff["sessions"]["changed"] == 0
    assert "private fixture" not in result.stdout
print("Eight-table comparison and privacy checks passed")
