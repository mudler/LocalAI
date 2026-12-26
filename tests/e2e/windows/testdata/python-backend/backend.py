#!/usr/bin/env python3
"""Minimal LocalAI Python backend used by the Windows smoke test.

It implements just enough of the backend gRPC contract for LocalAI to start it
through run.ps1, load a model and serve a chat completion.
"""
import argparse
import sys
import time
from concurrent import futures

import grpc

import backend_pb2
import backend_pb2_grpc

_ONE_DAY_IN_SECONDS = 60 * 60 * 24


class BackendServicer(backend_pb2_grpc.BackendServicer):
    def Health(self, request, context):
        return backend_pb2.Reply(message=b"OK")

    def LoadModel(self, request, context):
        self.model = request.Model
        return backend_pb2.Result(success=True, message=f"loaded {request.Model}")

    def Predict(self, request, context):
        return backend_pb2.Reply(message=b"This is a Python backend response.")

    def Free(self, request, context):
        return backend_pb2.Result(success=True)

    def Status(self, request, context):
        return backend_pb2.StatusResponse(state=backend_pb2.StatusResponse.READY)


def serve(address):
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=1))
    backend_pb2_grpc.add_BackendServicer_to_server(BackendServicer(), server)
    server.add_insecure_port(address)
    server.start()
    print("Server started. Listening on: " + address, file=sys.stderr, flush=True)
    try:
        while True:
            time.sleep(_ONE_DAY_IN_SECONDS)
    except KeyboardInterrupt:
        server.stop(0)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Run the gRPC server.")
    parser.add_argument("--addr", default="localhost:50051", help="The address to bind the server to.")
    args = parser.parse_args()
    serve(args.addr)
