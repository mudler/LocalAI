#!/usr/bin/env python3
"""BlueTTS v3 unit tests for the LocalAI gRPC backend.

SPDX-License-Identifier: MIT
"""

import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import backend
import backend_pb2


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

    def test_load_huggingface_id_not_joined_model_file(self):
        with tempfile.TemporaryDirectory() as root:
            bundle = os.path.join(root, "download")
            os.makedirs(os.path.join(bundle, "onnx"))
            os.makedirs(os.path.join(bundle, "voices"))
            for path in ("onnx/vocoder.onnx", "voices/noa.json"):
                Path(bundle, path).touch()
            request = backend_pb2.ModelOptions(
                Model="notmax123/BlueV3-onnx",
                ModelFile=os.path.join(root, "models/notmax123/BlueV3-onnx"),
                ModelPath=os.path.join(root, "models"),
            )
            with mock.patch.object(backend, "snapshot_download", return_value=bundle) as download, \
                    mock.patch.object(backend, "BlueTTS") as engine:
                result = backend.BackendServicer().LoadModel(request, None)
            self.assertTrue(result.success, result.message)
            self.assertEqual(download.call_args.kwargs["repo_id"], "notmax123/BlueV3-onnx")
            self.assertEqual(engine.call_args.kwargs["onnx_dir"], os.path.join(bundle, "onnx"))

    def test_load_existing_bundle_under_models_path(self):
        with tempfile.TemporaryDirectory() as root:
            bundle = os.path.join(root, "local-bundle")
            os.makedirs(os.path.join(bundle, "onnx"))
            os.makedirs(os.path.join(bundle, "voices"))
            for path in ("onnx/vocoder.onnx", "voices/noa.json"):
                Path(bundle, path).touch()
            request = backend_pb2.ModelOptions(
                Model="local-bundle", ModelFile=bundle, ModelPath=root
            )
            with mock.patch.object(backend, "snapshot_download") as download, \
                    mock.patch.object(backend, "BlueTTS") as engine:
                result = backend.BackendServicer().LoadModel(request, None)
            self.assertTrue(result.success, result.message)
            download.assert_not_called()
            self.assertEqual(engine.call_args.kwargs["onnx_dir"], os.path.join(bundle, "onnx"))

    def test_model_id_option_overrides_joined_path(self):
        with tempfile.TemporaryDirectory() as root:
            Path(root, "vocoder.onnx").touch()
            Path(root, "noa.json").touch()
            request = backend_pb2.ModelOptions(
                Model="another/model", ModelFile="/models/another/model",
                ModelPath="/models", Options=["model_id:owner/explicit"],
            )
            with mock.patch.object(backend, "snapshot_download", return_value=root) as download, \
                    mock.patch.object(backend, "BlueTTS"):
                result = backend.BackendServicer().LoadModel(request, None)
            self.assertTrue(result.success, result.message)
            self.assertEqual(download.call_args.kwargs["repo_id"], "owner/explicit")

    def test_missing_absolute_bundle_is_not_sent_to_huggingface(self):
        with tempfile.TemporaryDirectory() as root:
            path = os.path.join(root, "missing")
            with mock.patch.object(backend, "snapshot_download") as download:
                with self.assertRaisesRegex(FileNotFoundError, "bundle directory not found"):
                    backend._resolve_bundle(path)
            download.assert_not_called()


if __name__ == "__main__":
    unittest.main()
