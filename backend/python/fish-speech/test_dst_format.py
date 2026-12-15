# SPDX-License-Identifier: MIT
"""Check TTS output with staging filenames, without loading a speech model."""

import importlib.util
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest.mock import patch

import numpy as np
import soundfile as sf


def _module(name, **attrs):
    module = types.ModuleType(name)
    module.__dict__.update(attrs)
    return module


class TestDestinationFormat(unittest.TestCase):
    def setUp(self):
        stubs = {
            "torch": _module("torch"),
            "grpc": _module("grpc"),
            "backend_pb2": _module("backend_pb2", Result=types.SimpleNamespace),
            "backend_pb2_grpc": _module("backend_pb2_grpc", BackendServicer=object),
            "grpc_auth": _module("grpc_auth", get_auth_interceptors=list),
            "fish_speech": _module("fish_speech"),
            "fish_speech.utils": _module("fish_speech.utils"),
            "fish_speech.utils.schema": _module(
                "fish_speech.utils.schema",
                ServeTTSRequest=types.SimpleNamespace,
                ServeReferenceAudio=types.SimpleNamespace,
            ),
        }
        modules_patch = patch.dict(sys.modules, stubs)
        modules_patch.start()
        self.addCleanup(modules_patch.stop)
        path_patch = patch.object(sys, "path", sys.path[:])
        path_patch.start()
        self.addCleanup(path_patch.stop)

        spec = importlib.util.spec_from_file_location(
            "fish_speech_backend", Path(__file__).with_name("backend.py")
        )
        backend = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(backend)
        self.servicer = backend.BackendServicer()
        self.servicer.options = {}
        self.servicer.voices = {}
        self.servicer.audio_path = None

    def test_tts_writes_wav_for_staging_and_wav_destinations(self):
        samples = [0.0, 0.25, -0.25, 0.5]
        for filename in ("localai-output-1234.tmp", "localai-output-1234", "out.wav"):
            with self.subTest(filename=filename), tempfile.TemporaryDirectory() as tmp:
                dst = Path(tmp) / filename
                self.servicer.engine = types.SimpleNamespace(
                    inference=lambda request: iter(
                        [types.SimpleNamespace(code="final", audio=(44100, samples))]
                    )
                )
                request = types.SimpleNamespace(
                    text="Hello.", voice="", dst=str(dst), params={}
                )

                result = self.servicer.TTS(request, None)

                self.assertTrue(result.success, getattr(result, "message", ""))
                info = sf.info(dst)
                self.assertEqual(info.format, "WAV")
                self.assertEqual(info.samplerate, 44100)
                self.assertEqual(info.channels, 1)
                self.assertEqual(info.frames, len(samples))
                audio, sample_rate = sf.read(dst)
                self.assertEqual(sample_rate, 44100)
                np.testing.assert_allclose(audio, samples, atol=1 / 32768)


if __name__ == "__main__":
    unittest.main()
