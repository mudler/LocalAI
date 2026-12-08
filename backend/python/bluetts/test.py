#!/usr/bin/env python3
"""BlueTTS v3 unit tests for the LocalAI gRPC backend.

SPDX-License-Identifier: MIT
"""

from concurrent import futures
import json
import os
from pathlib import Path
import tempfile
import threading
import unittest
from unittest import mock

import grpc
import numpy as np

import backend
import backend_pb2
import backend_pb2_grpc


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


class TestStreaming(unittest.TestCase):
    def setUp(self):
        self.servicer = backend.BackendServicer()
        self.servicer.engine = mock.Mock()
        self.servicer.engine.sample_rate = 24000
        self.servicer.options = {}
        self.servicer.model_dir = ""
        self.server = grpc.server(futures.ThreadPoolExecutor(max_workers=2))
        backend_pb2_grpc.add_BackendServicer_to_server(self.servicer, self.server)
        port = self.server.add_insecure_port("127.0.0.1:0")
        self.server.start()
        self.channel = grpc.insecure_channel(f"127.0.0.1:{port}")
        self.stub = backend_pb2_grpc.BackendStub(self.channel)

    def tearDown(self):
        self.channel.close()
        self.server.stop(0).wait()

    def test_streams_framed_pcm_incrementally_with_request_options(self):
        proceed = threading.Event()

        def audio_chunks(*args, **kwargs):
            yield np.array([-1.5, -0.5, 0, 0.5, 1.5], dtype=np.float32)
            if not proceed.wait(5):
                raise TimeoutError("second chunk was not released")
            yield np.array([0.25], dtype=np.float32)

        self.servicer.engine.stream.side_effect = audio_chunks
        self.servicer.options = {"language": "he", "speed": "0.5", "total_step": "8"}
        request = backend_pb2.TTSRequest(
            text=" Hello. World. ", language="en",
            params={"speed": "9", "steps": "12", "cfg_scale": "3", "normalize_text": "false"},
        )
        try:
            replies = self.stub.TTSStream(request, timeout=10)
            self.assertEqual(json.loads(next(replies).message), {"sample_rate": 24000})
            self.assertEqual(next(replies).audio, np.array(
                [-32768, -16384, 0, 16384, 32767], dtype="<i2"
            ).tobytes())
            proceed.set()
            self.assertEqual(next(replies).audio, np.array([8192], dtype="<i2").tobytes())
            with self.assertRaises(StopIteration):
                next(replies)
        finally:
            proceed.set()
        args, kwargs = self.servicer.engine.stream.call_args
        self.assertEqual(args, ("Hello. World.",))
        self.assertEqual(kwargs["lang"], "en")
        self.assertEqual(kwargs["speed"], 4.0)
        self.assertEqual(kwargs["total_step"], 12)
        self.assertEqual(kwargs["cfg_scale"], 3.0)
        self.assertFalse(kwargs["normalize_text"])

    def test_voice_and_common_options_match_unary(self):
        self.servicer.options = {"speed": "1.25", "language": "he"}
        self.servicer.engine.stream.return_value = iter([np.array([0.5])])
        self.servicer.engine.synthesize.return_value = (np.array([0.5]), 24000)
        request = backend_pb2.TTSRequest(
            text="hello", dst="out.wav", voice="test", params={"peak_limit": "off"}
        )
        style = object()
        with mock.patch.object(backend, "_find_voice", return_value="/voices/test.json"), \
                mock.patch("blue_onnx.load_voice_style", return_value=style), \
                mock.patch.object(backend.sf, "write"):
            self.assertTrue(self.servicer.TTS(request, None).success)
            self.assertEqual(len(list(self.stub.TTSStream(request, timeout=5))), 2)
        unary = self.servicer.engine.synthesize.call_args.kwargs
        streaming = self.servicer.engine.stream.call_args.kwargs
        self.assertIs(streaming["style"], style)
        self.assertIsNone(streaming["peak_limit"])
        self.assertEqual(streaming, {k: v for k, v in unary.items() if not k.startswith("pace_")})

    def test_upstream_stream_generator_through_grpc(self):
        engine = backend.BlueTTS.__new__(backend.BlueTTS)
        engine.tts = mock.Mock(return_value=[(np.array([0.25], dtype=np.float32), 24000)])
        engine.tts.sample_rate = 24000
        engine.tts.release = {}
        engine.style = object()
        self.servicer.engine = engine
        replies = list(self.stub.TTSStream(
            backend_pb2.TTSRequest(text="First sentence. Second sentence.", language="en"),
            timeout=5,
        ))
        self.assertEqual(json.loads(replies[0].message), {"sample_rate": 24000})
        self.assertEqual([reply.audio for reply in replies[1:]], [
            np.array([8192], dtype="<i2").tobytes(),
            np.array([8192], dtype="<i2").tobytes(),
        ])
        self.assertEqual(engine.tts.call_count, 2)

    def test_invalid_requests_and_unsupported_pacing_return_grpc_errors(self):
        cases = [
            ({}, backend_pb2.TTSRequest(text=" "), grpc.StatusCode.INVALID_ARGUMENT, "Text is empty"),
            ({"pace_blend": "0.5"}, backend_pb2.TTSRequest(text="hello"), grpc.StatusCode.INVALID_ARGUMENT, "pace_blend"),
            ({}, backend_pb2.TTSRequest(text="hello", params={"pace_dpt_ref": "0.1"}), grpc.StatusCode.INVALID_ARGUMENT, "pace_dpt_ref"),
        ]
        for options, request, code, message in cases:
            with self.subTest(message=message):
                self.servicer.options = options
                with self.assertRaises(grpc.RpcError) as caught:
                    list(self.stub.TTSStream(request, timeout=5))
                self.assertEqual(caught.exception.code(), code)
                self.assertIn(message, caught.exception.details())
        self.servicer.engine = None
        with self.assertRaises(grpc.RpcError) as caught:
            list(self.stub.TTSStream(backend_pb2.TTSRequest(text="hello"), timeout=5))
        self.assertEqual(caught.exception.code(), grpc.StatusCode.FAILED_PRECONDITION)

    def test_empty_invalid_and_failing_audio_return_errors(self):
        cases = [
            ([], "generated no audio"),
            ([np.array([float("nan")])], "non-finite"),
            (RuntimeError("engine failed"), "engine failed"),
        ]
        for chunks, message in cases:
            with self.subTest(message=message):
                self.servicer.engine.stream.side_effect = chunks if isinstance(chunks, Exception) else None
                self.servicer.engine.stream.return_value = iter(chunks) if isinstance(chunks, list) else None
                with self.assertRaises(grpc.RpcError) as caught:
                    list(self.stub.TTSStream(backend_pb2.TTSRequest(text="hello"), timeout=5))
                self.assertEqual(caught.exception.code(), grpc.StatusCode.INTERNAL)
                self.assertIn(message, caught.exception.details())

    def test_cancellation_stops_before_generating_next_chunk(self):
        chunks = mock.MagicMock()
        chunks.__iter__ = mock.Mock(return_value=chunks)
        chunks.__next__ = mock.Mock(return_value=np.array([0.5]))
        self.servicer.engine.stream.return_value = chunks
        context = mock.Mock()
        context.is_active.side_effect = [True, True, True, False, False]
        replies = list(self.servicer.TTSStream(backend_pb2.TTSRequest(text="hello"), context))
        self.assertEqual(len(replies), 2)
        self.assertEqual(chunks.__next__.call_count, 1)
        context.abort.assert_not_called()

    def test_error_after_first_chunk_terminates_stream_with_error(self):
        def audio_chunks():
            yield np.array([0.5])
            raise RuntimeError("late engine failure")

        self.servicer.engine.stream.return_value = audio_chunks()
        replies = self.stub.TTSStream(backend_pb2.TTSRequest(text="hello"), timeout=5)
        self.assertEqual(json.loads(next(replies).message), {"sample_rate": 24000})
        self.assertTrue(next(replies).audio)
        with self.assertRaises(grpc.RpcError) as caught:
            next(replies)
        self.assertEqual(caught.exception.code(), grpc.StatusCode.INTERNAL)
        self.assertIn("late engine failure", caught.exception.details())


if __name__ == "__main__":
    unittest.main()
