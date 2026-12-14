# SPDX-License-Identifier: MIT
"""Check engine_defaults from a fresh gfx1151 gRPC backend with no env overrides."""

import argparse
import json

import grpc
import backend_pb2
import backend_pb2_grpc


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("model", help="absolute GGUF path on the backend host")
    parser.add_argument("--address", default="127.0.0.1:50051")
    parser.add_argument("--mode", choices=("on", "off"), default="on")
    args = parser.parse_args()
    expected = {
        "localai_moe_group_small": args.mode,
        "localai_mmvq_geom": args.mode,
        "localai_hc_norm": "not_used",
        "localai_ssm_conv_prefill": "not_used",
    }
    value = "true" if args.mode == "on" else "false"
    request = backend_pb2.ModelOptions(
        ModelFile=args.model, NGPULayers=99, ContextSize=2048, NBatch=512, Threads=4,
        Options=[f"{name}:{value}" for name in expected],
    )
    with grpc.insecure_channel(args.address) as channel:
        result = backend_pb2_grpc.BackendStub(channel).LoadModel(
            request, timeout=120, wait_for_ready=True
        )
    if not result.success:
        raise SystemExit(result.message)

    report = json.loads(result.metadata)["engine_defaults"]
    if [d["generation"] for d in report["devices"]] != ["gfx1151"]:
        raise SystemExit("Expected one gfx1151 device")
    actual = {s["option"]: s for s in report["switches"]}
    errors = []
    for option, state in expected.items():
        switch = actual.get(option, {})
        if switch.get("set_by") != "model" or switch.get("state") != state:
            errors.append(f"{option} expected {state} from model, got {switch}")
    if errors:
        raise SystemExit("\n".join(errors))
    print("HIP patch report OK")


if __name__ == "__main__":
    main()
