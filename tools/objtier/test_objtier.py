import datetime as dt
import os
import unittest
import objtier as O


class Mem:
    def __init__(self): self.d = {}
    def put(self, k, v): self.d[k] = v
    def get(self, k): return self.d[k]
    def delete(self, k): del self.d[k]
    def list(self, p): return [k for k in self.d if k.startswith(p)]


class T(unittest.TestCase):
    def test_sigv4_aws_example(self):
        # Example from the AWS S3 SigV4 docs (GET object with Range).
        h = O.sign("GET", "examplebucket.s3.amazonaws.com", "/test.txt", {}, {"Range": "bytes=0-9"},
                   O.EMPTY, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
                   "us-east-1", "20130524T000000Z")
        self.assertTrue(h["authorization"].endswith(
            "Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"))
        self.assertIn("SignedHeaders=host;range;x-amz-content-sha256;x-amz-date", h["authorization"])

    def test_upload_and_prune(self):
        m = Mem()
        s = O.Spiller(m, keep_last=2, keep_daily=3)
        t0 = dt.datetime(2026, 11, 1, 12, tzinfo=dt.timezone.utc)
        for d in range(6):
            for hr in (0, 6):
                s.upload(b"x", t0 - dt.timedelta(days=d, hours=hr))
        gone = s.prune(t0)
        left = sorted(m.d)
        self.assertEqual(len(left), 4)  # newest 2 (same day) + 1/day for 2 older days
        self.assertTrue(all(k not in m.d for k in gone))
        self.assertIn("snap/20261101T120000Z.rdb", left)


    def test_prune_ignores_keys_that_are_not_snapshots(self):
        m = Mem()
        s = O.Spiller(m, keep_last=1, keep_daily=1)
        t0 = dt.datetime(2026, 11, 1, 12, tzinfo=dt.timezone.utc)
        s.upload(b"x", t0)
        s.upload(b"x", t0 - dt.timedelta(days=5))
        m.put("snap/README.txt", b"notes")
        m.put("snap/manual-backup.rdb", b"y")
        gone = s.prune(t0)
        self.assertEqual(gone, ["snap/20261027T120000Z.rdb"])
        self.assertIn("snap/README.txt", m.d)
        self.assertIn("snap/manual-backup.rdb", m.d)

    def _store(self, pages):
        os.environ.setdefault("CMO_S3_KEY_ID", "AKIDEXAMPLE")
        os.environ.setdefault("CMO_S3_SECRET", "secret")
        st = O.S3Store("https://s3.example.test", "bucket")
        st.calls = []

        def fake(method, key="", body=b"", query=None):
            st.calls.append(dict(query or {}))
            return pages[len(st.calls) - 1]
        st._req = fake
        return st

    def test_list_follows_continuation_tokens(self):
        ns = 'xmlns="http://s3.amazonaws.com/doc/2006-03-01/"'
        page1 = ('<ListBucketResult %s><IsTruncated>true</IsTruncated><Contents><Key>snap/a</Key></Contents>'
                 '<Contents><Key>snap/b</Key></Contents><NextContinuationToken>tok/1+2=</NextContinuationToken>'
                 '</ListBucketResult>' % ns).encode()
        page2 = ('<ListBucketResult %s><IsTruncated>false</IsTruncated><Contents><Key>snap/c</Key></Contents>'
                 '</ListBucketResult>' % ns).encode()
        st = self._store([page1, page2])
        self.assertEqual(st.list("snap/"), ["snap/a", "snap/b", "snap/c"])
        self.assertEqual(len(st.calls), 2)
        self.assertNotIn("continuation-token", st.calls[0])
        self.assertEqual(st.calls[1]["continuation-token"], "tok/1+2=")

    def test_request_sends_the_query_it_signs(self):
        seen = {}

        class Resp:
            def __enter__(self): return self
            def __exit__(self, *a): return False
            def read(self): return b""

        def fake_urlopen(req, timeout=None):
            seen["url"] = req.full_url
            return Resp()
        os.environ.setdefault("CMO_S3_KEY_ID", "AKIDEXAMPLE")
        os.environ.setdefault("CMO_S3_SECRET", "secret")
        st = O.S3Store("https://s3.example.test", "bucket")
        real = O.urllib.request.urlopen
        O.urllib.request.urlopen = fake_urlopen
        try:
            q = {"list-type": "2", "prefix": "snap dir/", "continuation-token": "a+b/c="}
            st._req("GET", query=q)
        finally:
            O.urllib.request.urlopen = real
        self.assertEqual(seen["url"].split("?", 1)[1], O.canonical_query(q))
        self.assertIn("prefix=snap%20dir%2F", seen["url"])


if __name__ == "__main__":
    unittest.main()
