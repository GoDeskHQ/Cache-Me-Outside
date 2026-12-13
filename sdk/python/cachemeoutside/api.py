"""Control-plane client for Cache Me Outside (stdlib only).

    from cachemeoutside.api import Client
    c = Client("https://cache.example.com", token="cmo_tok_...")
    c.remember("my-agent", "decision", "Use Postgres", key="db.engine")
"""
import json
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional

__all__ = ["Client", "APIError"]


class APIError(Exception):
    def __init__(self, status: int, message: str):
        super().__init__("cmod: %d %s" % (status, message))
        self.status = status
        self.message = message


def _q(s: str) -> str:
    return urllib.parse.quote(s, safe="")


class Client:
    def __init__(self, base_url: str, token: str, timeout: float = 30.0):
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    def _do(self, method: str, path: str, body: Any = None) -> Any:
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base_url + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + self.token)
        req.add_header("Accept", "application/json")
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as r:
                raw = r.read()
        except urllib.error.HTTPError as e:
            msg = ""
            try:
                msg = json.loads(e.read() or b"{}").get("error", "")
            except ValueError:
                pass
            raise APIError(e.code, msg) from None
        return json.loads(raw) if raw else None

    # instances
    def instances(self) -> List[Dict[str, Any]]:
        return self._do("GET", "/api/instances")["instances"]

    def create_instance(self, name: str, memory_mb: int = 0) -> Dict[str, Any]:
        body: Dict[str, Any] = {"name": name}
        if memory_mb:
            body["memory_mb"] = memory_mb
        return self._do("POST", "/api/instances", body)

    def connect(self, instance_id: str, user: str = "") -> Dict[str, Any]:
        p = "/api/instances/%s/connect" % _q(instance_id)
        if user:
            p += "?user=" + _q(user)
        return self._do("GET", p)

    # snapshots
    def request_snapshot(self, instance_id: str) -> Dict[str, Any]:
        return self._do("POST", "/api/instances/%s/snapshots" % _q(instance_id))

    def snapshots(self, instance_id: str) -> List[Dict[str, Any]]:
        return self._do("GET", "/api/instances/%s/snapshots" % _q(instance_id))["snapshots"]

    # agent memory
    def create_bank(self, name: str, retention_days: int = 0) -> Dict[str, Any]:
        return self._do("POST", "/api/memory/banks", {"name": name, "retention_days": retention_days})

    def remember(self, bank: str, kind: str, content: str, key: str = "", tags: Optional[List[str]] = None,
                 session: str = "", ttl_seconds: int = 0, if_match: str = "") -> Dict[str, Any]:
        body: Dict[str, Any] = {"kind": kind, "content": content}
        for k, v in (("key", key), ("tags", tags), ("session", session), ("ttl_seconds", ttl_seconds), ("if_match", if_match)):
            if v:
                body[k] = v
        return self._do("POST", "/api/memory/banks/%s/memories" % _q(bank), body)

    def recall(self, bank: str, query: str = "", kind: str = "", tag: str = "", session: str = "",
               as_of: int = 0, limit: int = 0) -> List[Dict[str, Any]]:
        params = {k: v for k, v in (("q", query), ("kind", kind), ("tag", tag), ("session", session),
                                    ("as_of", as_of), ("limit", limit)) if v}
        p = "/api/memory/banks/%s/memories?%s" % (_q(bank), urllib.parse.urlencode(sorted(params.items())))
        return self._do("GET", p)["memories"]

    def brief(self, bank: str, session: str = "") -> Dict[str, Any]:
        p = "/api/memory/banks/%s/brief" % _q(bank)
        if session:
            p += "?session=" + _q(session)
        return self._do("GET", p)

    def forget(self, bank: str, memory_id: str) -> None:
        self._do("DELETE", "/api/memory/banks/%s/memories/%s" % (_q(bank), _q(memory_id)))

    def checkpoint(self, bank: str, name: str) -> str:
        return self._do("POST", "/api/memory/banks/%s/checkpoints" % _q(bank), {"name": name})["id"]

    def restore(self, bank: str, checkpoint_id: str) -> Dict[str, int]:
        return self._do("POST", "/api/memory/banks/%s/checkpoints/%s/restore" % (_q(bank), _q(checkpoint_id)))
