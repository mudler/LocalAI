#!/usr/bin/env python3
"""BlueTTS v3 unit tests for the LocalAI gRPC backend.

SPDX-License-Identifier: MIT
"""

import os
import tempfile
import unittest


class TestBackendModule(unittest.TestCase):
    def test_module_is_importable_for_syntax_and_grpc_stubs(self):
        import backend

        servicer = backend.BackendServicer()
        self.assertTrue(hasattr(servicer, "Health"))
        self.assertTrue(hasattr(servicer, "LoadModel"))
        self.assertTrue(hasattr(servicer, "TTS"))

    def test_parse_helpers(self):
        import backend

        self.assertTrue(backend.parse_bool("true"))
        self.assertFalse(backend.parse_bool("false"))
        self.assertEqual(backend.parse_float("1.25", 1.0), 1.25)
        self.assertEqual(backend.parse_float("bad", 1.0), 1.0)
        self.assertEqual(backend.parse_int("8", 4), 8)
        self.assertEqual(backend.parse_int("bad", 4), 4)


if __name__ == "__main__":
    unittest.main()
