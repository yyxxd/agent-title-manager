"""Compare two offline SQLite copies without displaying titles, IDs or credentials."""

import json
import pathlib
import sqlite3
import sys
from contextlib import closing


def open_copy(argument):
    path = pathlib.Path(argument).resolve(strict=True)
    return sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)


def verify(connection):
    if connection.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
        raise ValueError("SQLite integrity check failed")
    if connection.execute("PRAGMA foreign_key_check").fetchone():
        raise ValueError("SQLite foreign-key check failed")


def column_names(connection, name):
    return {row[1] for row in connection.execute(f"PRAGMA table_info({name})")}


TABLES = {
    "settings": ("id",),
    "sessions": ("agent", "session_id"),
    "events": ("id",),
    "attempts": ("id",),
    "title_operations": ("op_id",),
    "event_inbox": ("id",),
    "ingress_cutover": ("id",),
    "ingress_observations": ("agent", "session_id"),
}
OPTIONAL_QUEUE_TABLES = {
    "session_reconciles": ("request_id",),
    "session_recovery_attempts": ("source_id", "session_id"),
}


def rows(connection, table, keys, names):
    identifiers = [f'"{name.replace(chr(34), chr(34) * 2)}"' for name in (*keys, *names)]
    columns = ",".join(identifiers + [f"typeof({name})" for name in identifiers[len(keys):]])
    result = {}
    for row in connection.execute(f"SELECT {columns} FROM {table}"):
        key = row[: len(keys)]
        if key in result:
            raise ValueError("Duplicate comparison key")
        result[key] = row[len(keys) :]
    return result


def compare(before, after):
    result = {}
    for table, keys in (TABLES | OPTIONAL_QUEUE_TABLES).items():
        original = column_names(before, table)
        if not original and table in OPTIONAL_QUEUE_TABLES:
            continue
        if not set(keys) <= original or not original <= column_names(after, table):
            raise ValueError(f"Missing expected table or columns: {table}")
        columns = sorted(original.difference(keys))
        old = rows(before, table, keys, columns)
        new = rows(after, table, keys, columns)
        result[table] = dict(
            added=len(new.keys() - old.keys()),
            removed=len(old.keys() - new.keys()),
            changed=sum(old[key] != new[key] for key in old.keys() & new.keys()),
        )
    return result


if len(sys.argv) != 3:
    sys.exit("usage: compare.py <before copy> <after copy>")
with closing(open_copy(sys.argv[1])) as before, closing(open_copy(sys.argv[2])) as after:
    verify(before)
    verify(after)
    result = compare(before, after)
print(json.dumps(result, indent=2))
sys.exit(1 if any(count for table in result.values() for count in table.values()) else 0)
