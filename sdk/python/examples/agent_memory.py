"""Recipe: durable agent memory plus a cache connection.

    CMO_URL=https://cache.example.com CMO_TOKEN=cmo_tok_... python examples/agent_memory.py
"""
import os

from cachemeoutside.api import APIError, Client

c = Client(os.environ["CMO_URL"], os.environ["CMO_TOKEN"])
try:
    c.create_bank("demo-agent", retention_days=30)
except APIError as e:
    if e.status != 409:
        raise
c.remember("demo-agent", "decision", "Use Postgres for the control plane", key="db.engine")
cp = c.checkpoint("demo-agent", "after-db-decision")
for m in c.recall("demo-agent", "postgres", limit=5):
    print(m["id"], m["kind"], m["content"])
print("brief counts:", c.brief("demo-agent")["counts"], "checkpoint:", cp)

# Redis/Valkey connection: the connect endpoint returns the URL; the password
# lives in the environment variable it names.
insts = c.instances()
if insts:
    info = c.connect(insts[0]["id"])
    print("connect with:", info["connection_string"], "password env:", info.get("password_env"))
