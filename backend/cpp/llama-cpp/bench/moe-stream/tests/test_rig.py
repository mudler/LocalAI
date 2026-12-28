#!/usr/bin/env python3
"""Unit and integration tests for the MoE cold-decode measurement rig."""

import http.server
import json
import os
import platform
import subprocess
import sys
import tempfile
import threading
import unittest
from types import SimpleNamespace

BENCH_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
LIB_DIR = os.path.join(BENCH_DIR, "lib")
sys.path.insert(0, LIB_DIR)

import bench  # noqa: E402
import cold_verify  # noqa: E402
import drive_probe  # noqa: E402
import report  # noqa: E402
import stall_log  # noqa: E402


class ColdVerifyTests(unittest.TestCase):
    def test_zero_reads_never_classified_as_verified_cold(self):
        # Counterexample: memory-resident model with requested cold flag and no disk reads
        status, reason = cold_verify.classify_cold_status(
            requested_cold=True,
            read_bytes=0,
            cap_enforced=True,
            eviction_ok=True,
        )
        self.assertEqual(status, "unverified")
        self.assertEqual(reason, "no_storage_reads_observed")

    def test_warm_control_always_warm(self):
        status, reason = cold_verify.classify_cold_status(
            requested_cold=False,
            read_bytes=1024 * 1024,
            cap_enforced=True,
            eviction_ok=True,
        )
        self.assertEqual(status, "warm")
        self.assertIsNone(reason)

    def test_verified_cold_requires_reads_eviction_and_cap(self):
        status, reason = cold_verify.classify_cold_status(
            requested_cold=True,
            read_bytes=64 * 1024 * 1024,
            cap_enforced=True,
            eviction_ok=True,
        )
        self.assertEqual(status, "verified")
        self.assertIsNone(reason)

        status_nocap, reason_nocap = cold_verify.classify_cold_status(
            requested_cold=True,
            read_bytes=64 * 1024 * 1024,
            cap_enforced=False,
            eviction_ok=True,
        )
        self.assertEqual(status_nocap, "unverified")
        self.assertEqual(reason_nocap, "memory_cap_not_enforced")

        status_noevict, reason_noevict = cold_verify.classify_cold_status(
            requested_cold=True,
            read_bytes=64 * 1024 * 1024,
            cap_enforced=True,
            eviction_ok=False,
        )
        self.assertEqual(status_noevict, "unverified")
        self.assertEqual(reason_noevict, "page_cache_eviction_unverified")

    @unittest.skipUnless(platform.system() == "Linux", "Linux mincore/posix_fadvise check")
    def test_drop_and_verify_real_temp_file(self):
        # Use a disk-backed directory (not tmpfs /tmp) so posix_fadvise can evict pages.
        with tempfile.NamedTemporaryFile(dir=BENCH_DIR, prefix=".tmp-cold-verify-", delete=False) as tf:
            tf.write(b"x" * (256 * 1024))
            tf.flush()
            os.fsync(tf.fileno())
            path = tf.name
        try:
            # Touch the file so pages are resident before drop
            with open(path, "rb") as f:
                _ = f.read()
            res = cold_verify.drop_and_verify([path])
            self.assertTrue(res["fadvise_supported"])
            self.assertTrue(res["mincore_supported"])
            self.assertEqual(res["total_bytes"], 256 * 1024)
            self.assertGreater(res["resident_before_bytes"], 0)
            self.assertEqual(res["resident_after_bytes"], 0)
            self.assertTrue(res["eviction_ok"])
        finally:
            os.unlink(path)


class DriveProbeTests(unittest.TestCase):
    def test_dry_run_emits_all_four_profiles(self):
        with tempfile.TemporaryDirectory() as td:
            res = drive_probe.run_probe(td, size="1G", runtime=5, dry_run=True)
            self.assertEqual(res["status"], "dry_run")
            self.assertEqual(
                set(res["profiles"].keys()),
                {"seq_1m_qd32", "rand_4k_qd1", "rand_1536k_qd1", "rand_1536k_qd4"},
            )
            cmd_qd4 = res["profiles"]["rand_1536k_qd4"]["cmd"]
            self.assertIn("--bs=1536k", cmd_qd4)
            self.assertIn("--iodepth=4", cmd_qd4)
            self.assertIn("--direct=1", cmd_qd4)

    def test_parse_fio_json_and_mock_runner(self):
        fake_fio = json.dumps({
            "jobs": [{
                "read": {
                    "bw_bytes": 2600 * 1024 * 1024,
                    "iops": 1733.3,
                    "clat_ns": {
                        "mean": 575000.0,
                        "percentile": {"99.000000": 920000.0},
                    },
                }
            }]
        })
        parsed = drive_probe.parse_fio_json(fake_fio)
        self.assertAlmostEqual(parsed["bw_mib_s"], 2600.0, places=1)
        self.assertAlmostEqual(parsed["lat_mean_us"], 575.0, places=1)
        self.assertAlmostEqual(parsed["lat_p99_us"], 920.0, places=1)

        with tempfile.TemporaryDirectory() as td:
            res = drive_probe.run_probe(
                td,
                runner=lambda cmd: SimpleNamespace(returncode=0, stdout=fake_fio, stderr=""),
            )
            self.assertEqual(res["status"], "ok")
            self.assertEqual(len(res["profiles"]), 4)
            self.assertTrue(all(p["ok"] for p in res["profiles"].values()))


class StallLogTests(unittest.TestCase):
    def test_parses_0080_and_overlap_aware_spans(self):
        sample_log = "\n".join([
            "llama_moe_cache: hit rate = 91.80%",
            "llama_moe_cache: device misses: host hits = 100, host misses = 640, fallback experts = 0, host hit rate = 13.51%; disk: reads = 640, read = 1540.00 MiB",
            "llama_moe_cache: decode span: stage=fill start_us=1000 end_us=4000",
            "llama_moe_cache: decode span: stage=upload start_us=3000 end_us=5000",
        ])
        parsed = stall_log.parse_log_text(sample_log, completion_tokens=20)
        self.assertAlmostEqual(parsed["hit_rate"], 91.8, places=2)
        self.assertAlmostEqual(parsed["host_hit_rate"], 13.51, places=2)
        # Fill = 3.0 ms, upload = 2.0 ms, overlapped union [1000, 5000] = 4.0 ms (not 5.0 ms!)
        self.assertAlmostEqual(parsed["fill_ms"], 3.0, places=3)
        self.assertAlmostEqual(parsed["upload_ms"], 2.0, places=3)
        self.assertAlmostEqual(parsed["stall_ms"], 4.0, places=3)
        self.assertAlmostEqual(parsed["overlap_ms"], 1.0, places=3)
        self.assertAlmostEqual(parsed["fill_ms_per_tok"], 0.15, places=3)
        self.assertAlmostEqual(parsed["upload_ms_per_tok"], 0.10, places=3)
        self.assertAlmostEqual(parsed["misses_per_tok"], 37.0, places=2)


class ReportTests(unittest.TestCase):
    def test_separates_verified_warm_and_unverified_and_computes_spread(self):
        rows = [
            {"device": "thor", "arm": "hostcache", "case": "short", "cold": True, "cold_status": "verified",
             "ok": True, "prompt_tokens": 20, "completion_tokens": 200, "wall_s": 10.0, "read_bytes": 15000000000,
             "server_decode_tps": 14.0, "rss_peak_bytes": 16 * 2**30, "hit_rate": 91.8,
             "fill_ms_per_tok": 29.0, "upload_ms_per_tok": 4.5, "misses_per_tok": 37.0, "output_sha256": "aaaa1111"},
            {"device": "thor", "arm": "hostcache", "case": "short", "cold": True, "cold_status": "verified",
             "ok": True, "prompt_tokens": 20, "completion_tokens": 200, "wall_s": 10.1, "read_bytes": 15100000000,
             "server_decode_tps": 14.2, "rss_peak_bytes": 16 * 2**30, "hit_rate": 91.7,
             "fill_ms_per_tok": 29.4, "upload_ms_per_tok": 4.6, "misses_per_tok": 37.2, "output_sha256": "aaaa1111"},
            {"device": "thor", "arm": "hostcache", "case": "short", "cold": True, "cold_status": "unverified",
             "cold_reason": "no_storage_reads_observed", "ok": True, "prompt_tokens": 20, "completion_tokens": 200,
             "wall_s": 4.0, "read_bytes": 0, "server_decode_tps": 50.0, "rss_peak_bytes": 48 * 2**30,
             "output_sha256": "aaaa1111"},
            {"device": "thor", "arm": "hostcache", "case": "short", "cold": False, "cold_status": "warm",
             "ok": True, "prompt_tokens": 20, "completion_tokens": 200, "wall_s": 4.0, "read_bytes": 0,
             "server_decode_tps": 49.5, "rss_peak_bytes": 48 * 2**30, "output_sha256": "aaaa1111"},
        ]
        summary = report.summarize_rows(rows)
        labels = [r["cache"] for r in summary["rows"]]
        self.assertEqual(labels, ["cold (verified)", "warm", "unverified"])
        verified_row = summary["rows"][0]
        self.assertLessEqual(verified_row["decode_spread_pct"], 2.0)
        md = report.render_markdown(summary)
        self.assertIn("cold (verified)", md)
        self.assertIn("Unverified cold runs", md)
        self.assertIn("no_storage_reads_observed", md)

    def test_schema1_zero_read_cold_labelled_unverified(self):
        legacy_row = {
            "schema": 1, "device": "m4", "arm": "hostcache", "case": "short", "cold": True,
            "ok": True, "prompt_tokens": 20, "completion_tokens": 200, "wall_s": 5.0, "read_bytes": 0,
            "decode_tps": 40.0, "output_sha256": "bbbb2222",
        }
        summary = report.summarize_rows([legacy_row])
        self.assertEqual(summary["rows"][0]["cache"], "unverified")


class EndToEndBenchTest(unittest.TestCase):
    def test_mock_openai_stream_through_bench_and_report(self):
        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                _ = self.rfile.read(int(self.headers.get("Content-Length", "0")))
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                for tok in ("Hello", " world", "!"):
                    ev = {"choices": [{"delta": {"content": tok}}]}
                    self.wfile.write(("data: " + json.dumps(ev) + "\n\n").encode())
                final = {
                    "choices": [],
                    "usage": {"prompt_tokens": 12, "completion_tokens": 3},
                    "timings": {"prompt_per_second": 120.0, "predicted_per_second": 15.0, "prompt_n": 12, "predicted_n": 3},
                }
                self.wfile.write(("data: " + json.dumps(final) + "\n\n").encode())
                self.wfile.write(b"data: [DONE]\n\n")

            def log_message(self, fmt, *args):
                pass

        srv = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        port = srv.server_address[1]
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            args = SimpleNamespace(
                url=f"http://127.0.0.1:{port}",
                case="short",
                model="test-moe",
                endpoint="chat",
                n_predict=3,
                words_per_token=0.83,
                ignore_eos=True,
                no_cache_prompt=True,
                no_think=False,
                extra=None,
                timeout=10.0,
            )
            res = bench.run(args)
            self.assertTrue(res["ok"])
            self.assertEqual(res["completion_tokens"], 3)
            self.assertAlmostEqual(res["server_decode_tps"], 15.0, places=2)
        finally:
            srv.shutdown()
            srv.server_close()

    def test_run_sh_syntax_valid(self):
        proc = subprocess.run(["bash", "-n", os.path.join(BENCH_DIR, "run.sh")], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)


if __name__ == "__main__":
    unittest.main()
