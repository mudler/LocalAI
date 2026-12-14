#!/usr/bin/env python3
"""BlueTTS v3 LocalAI gRPC backend.

SPDX-License-Identifier: MIT
"""

from concurrent import futures
import argparse
import json
import os
import signal
import sys
import time
import traceback

import grpc
import numpy as np
import soundfile as sf
from huggingface_hub import snapshot_download

import backend_pb2
import backend_pb2_grpc

sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'common'))
sys.path.insert(0, os.path.join(os.path.dirname(__file__), 'common'))
from grpc_auth import get_auth_interceptors

try:
    from blue_onnx import BlueTTS
except Exception:
    BlueTTS = None


_ONE_DAY_IN_SECONDS = 60 * 60 * 24
MAX_WORKERS = int(os.environ.get('PYTHON_GRPC_MAX_WORKERS', '1'))
DEFAULT_MODEL = os.environ.get('BLUE_TTS_MODEL', 'notmax123/BlueV3-onnx')
MODEL_CACHE = os.path.expanduser(
    os.environ.get('BLUE_TTS_CACHE_DIR', '~/.cache/localai/bluetts')
)


def parse_bool(value):
    if isinstance(value, bool):
        return value
    return str(value).strip().lower() in ('1', 'true', 'yes', 'on')


def parse_float(value, default):
    try:
        return float(value)
    except (TypeError, ValueError):
        return default


def parse_int(value, default):
    try:
        return int(value)
    except (TypeError, ValueError):
        return default


def _find_onnx_dir(root):
    """Return the directory containing the BlueV3 ONNX graphs."""
    if not root:
        return ''
    candidates = [root, os.path.join(root, 'onnx')]
    for candidate in candidates:
        if os.path.isfile(os.path.join(candidate, 'vocoder.onnx')):
            return candidate
    for current, _, files in os.walk(root):
        if 'vocoder.onnx' in files and 'text_encoder.onnx' in files:
            return current
    return ''


def _find_voice(root, voice):
    if os.path.isfile(voice):
        return voice
    if not root:
        return ''
    names = {voice, f'{voice}.json'}
    for current, _, files in os.walk(root):
        for filename in files:
            if filename in names:
                return os.path.join(current, filename)
    return ''


def _resolve_bundle(model):
    """Resolve a local BlueV3 bundle or download a Hugging Face repository."""
    model = model or DEFAULT_MODEL
    if os.path.isdir(model):
        root = os.path.abspath(model)
    elif os.path.isabs(model) or model.startswith(('./', '../', '~/')):
        raise FileNotFoundError(f'BlueTTS bundle directory not found: {model}')
    else:
        root = snapshot_download(
            repo_id=model,
            local_dir=os.path.join(MODEL_CACHE, model.replace('/', '--')),
        )
    onnx_dir = _find_onnx_dir(root)
    if not onnx_dir:
        raise FileNotFoundError(
            f'No BlueV3 ONNX graphs found in {root}; expected vocoder.onnx and text_encoder.onnx'
        )
    return root, onnx_dir


class BackendServicer(backend_pb2_grpc.BackendServicer):
    """LocalAI backend implementation for BlueTTS v3."""

    def Health(self, request, context):
        return backend_pb2.Reply(message=b'OK')

    def LoadModel(self, request, context):
        if BlueTTS is None:
            return backend_pb2.Result(
                success=False,
                message='blue-onnx is not installed. Install the BlueTTS backend dependencies.',
            )

        options = {}
        for opt in request.Options:
            if ':' not in opt:
                continue
            key, value = opt.split(':', 1)
            options[key.strip()] = value.strip()

        model_file = (getattr(request, 'ModelFile', '') or '').strip()
        model_name = (getattr(request, 'Model', '') or '').strip()
        # ModelFile is ModelPath joined with Model, even for an HF repo ID.
        # Prefer an actual local bundle, otherwise preserve the original ID.
        model = options.get('model_id') or model_name or DEFAULT_MODEL
        if not options.get('model_id') and model_name and not os.path.isdir(model_name):
            if os.path.isdir(model_file):
                model = model_file

        voice = options.get('voice') or options.get('style_json') or 'noa'

        ref_wav = options.get('ref_wav') or options.get('audio')

        providers = options.get('providers')
        if providers:
            provider_list = [p.strip() for p in providers.split(',') if p.strip()]
        else:
            provider_list = None

        precision = options.get('precision')

        try:
            bundle_dir, onnx_dir = _resolve_bundle(model)
            if ref_wav:
                voice_arg = {'ref_wav': ref_wav}
            else:
                voice = _find_voice(bundle_dir, voice)
                if not voice:
                    raise FileNotFoundError(
                        f'Voice {options.get("voice", "noa")!r} was not found in {bundle_dir}'
                    )
                voice_arg = {'style_json': voice}
            self.engine = BlueTTS(
                onnx_dir=onnx_dir,
                providers=provider_list,
                precision=precision,
                **voice_arg,
            )
            self.options = options
            self.model_dir = bundle_dir
            self.voice = voice
            return backend_pb2.Result(
                message='BlueTTS v3 model loaded successfully',
                success=True,
            )
        except Exception as err:
            print(traceback.format_exc(), file=sys.stderr)
            return backend_pb2.Result(
                success=False,
                message=f'Failed to load BlueTTS v3: {type(err).__name__}: {err}',
            )

    def _synthesis_options(self, request):
        language = (getattr(request, 'language', '') or '').strip()
        if not language:
            language = self.options.get('language') or 'he'

        voice = (getattr(request, 'voice', '') or '').strip()
        style = None
        if voice:
            from blue_onnx import load_voice_style
            voice_path = _find_voice(self.model_dir, voice)
            if voice_path:
                style = load_voice_style([voice_path])

        params = getattr(request, 'params', {}) or {}
        speed = parse_float(params.get('speed', self.options.get('speed', 1.0)), 1.0)
        speed = min(4.0, max(0.25, speed))

        total_step = parse_int(
            params.get('total_step', params.get('steps', self.options.get('total_step'))),
            8,
        )
        cfg_scale = parse_float(
            params.get('cfg_scale', self.options.get('cfg_scale', 4.0)),
            4.0,
        )
        silence_duration = parse_float(
            params.get('silence_duration', self.options.get('silence_duration', 0.0)),
            0.0,
        )
        normalize_text = parse_bool(params.get('normalize_text', self.options.get('normalize_text', True)))
        peak_limit = params.get('peak_limit', self.options.get('peak_limit', 0.95))
        peak_limit = None if str(peak_limit).lower() in ('none', 'null', 'off', 'false') else parse_float(peak_limit, 0.95)

        return {
            'lang': language, 'total_step': total_step, 'cfg_scale': cfg_scale,
            'speed': speed, 'silence_duration': silence_duration,
            'peak_limit': peak_limit, 'normalize_text': normalize_text, 'style': style,
        }

    def TTS(self, request, context):
        if not getattr(self, 'engine', None):
            return backend_pb2.Result(success=False, message='BlueTTS model is not loaded')

        dst = getattr(request, 'dst', '')
        text = (getattr(request, 'text', '') or '').strip()
        if not dst:
            return backend_pb2.Result(success=False, message='dst (output path) is required')
        if not text:
            return backend_pb2.Result(success=False, message='Text is empty')

        try:
            options = self._synthesis_options(request)
            params = getattr(request, 'params', {}) or {}
            pace_blend = params.get('pace_blend', self.options.get('pace_blend'))
            pace_blend = None if pace_blend in (None, '') else parse_float(pace_blend, 0.0)
            pace_dpt_ref = params.get('pace_dpt_ref', self.options.get('pace_dpt_ref'))
            pace_dpt_ref = None if pace_dpt_ref in (None, '') else parse_float(pace_dpt_ref, 0.0625)
            audio, sample_rate = self.engine.synthesize(
                text,
                pace_blend=pace_blend,
                pace_dpt_ref=pace_dpt_ref,
                **options,
            )

            audio = np.asarray(audio, dtype=np.float32).reshape(-1)
            if audio.size == 0:
                return backend_pb2.Result(success=False, message='BlueTTS generated no audio')

            parent = os.path.dirname(dst)
            if parent:
                os.makedirs(parent, exist_ok=True)
            sf.write(dst, audio, sample_rate, format='WAV')

            return backend_pb2.Result(success=True)
        except Exception as err:
            print(traceback.format_exc(), file=sys.stderr)
            return backend_pb2.Result(
                success=False,
                message=f'BlueTTS synthesis failed: {type(err).__name__}: {err}',
            )

    def TTSStream(self, request, context):
        if not getattr(self, 'engine', None):
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, 'BlueTTS model is not loaded')
        text = (getattr(request, 'text', '') or '').strip()
        if not text:
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, 'Text is empty')

        params = getattr(request, 'params', {}) or {}
        for key in ('pace_blend', 'pace_dpt_ref'):
            if params.get(key, self.options.get(key)) not in (None, ''):
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, f'{key} is not supported in BlueTTS streaming')

        sent_audio = False
        try:
            options = self._synthesis_options(request)
            sample_rate = int(self.engine.sample_rate)
            if sample_rate <= 0:
                raise ValueError('invalid sample rate')
            chunks = iter(self.engine.stream(text, **options))
            while context.is_active():
                try:
                    chunk = next(chunks)
                except StopIteration:
                    break
                if not context.is_active():
                    return
                audio = np.asarray(chunk, dtype=np.float32).reshape(-1)
                if not audio.size:
                    continue
                if not np.isfinite(audio).all():
                    raise ValueError('audio contains non-finite samples')
                pcm = np.clip(audio * 32768.0, -32768, 32767).astype('<i2').tobytes()
                if not sent_audio:
                    yield backend_pb2.Reply(message=json.dumps({'sample_rate': sample_rate}).encode('utf-8'))
                    sent_audio = True
                    if not context.is_active():
                        return
                yield backend_pb2.Reply(audio=pcm)
        except Exception as err:
            print(traceback.format_exc(), file=sys.stderr)
            context.abort(grpc.StatusCode.INTERNAL, f'BlueTTS streaming failed: {type(err).__name__}: {err}')

        if not sent_audio and context.is_active():
            context.abort(grpc.StatusCode.INTERNAL, 'BlueTTS generated no audio')


def serve(address):
    server = grpc.server(
        futures.ThreadPoolExecutor(max_workers=MAX_WORKERS),
        options=[
            ('grpc.max_message_length', 50 * 1024 * 1024),
            ('grpc.max_send_message_length', 50 * 1024 * 1024),
            ('grpc.max_receive_message_length', 50 * 1024 * 1024),
        ],
        interceptors=get_auth_interceptors(),
    )
    backend_pb2_grpc.add_BackendServicer_to_server(BackendServicer(), server)
    server.add_insecure_port(address)
    server.start()
    print('Server started. Listening on: ' + address, file=sys.stderr)

    def signal_handler(signum, frame):
        server.stop(0)
        sys.exit(0)

    signal.signal(signal.SIGINT, signal_handler)
    signal.signal(signal.SIGTERM, signal_handler)

    try:
        while True:
            time.sleep(_ONE_DAY_IN_SECONDS)
    except KeyboardInterrupt:
        server.stop(0)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description='Run the BlueTTS gRPC backend.')
    parser.add_argument('--addr', default='localhost:50051', help='Address to bind')
    args = parser.parse_args()
    serve(args.addr)
