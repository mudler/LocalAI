+++
disableToc = false
title = "Depth Estimation"
weight = 25
+++

The `/v1/depth` endpoint runs a Depth Anything model on one image. It returns a
depth map and, when the model supports them, confidence, sky, camera pose and a
3D point cloud. The backend is
[depth-anything.cpp](https://github.com/mudler/depth-anything.cpp).

## Request

```bash
curl http://localhost:8080/v1/depth \
  -H "Content-Type: application/json" \
  -d '{
    "model": "<your-depth-model>",
    "image": "https://example.com/room.jpg",
    "exports": ["glb", "colmap"]
  }'
```

| Field | Description |
|---|---|
| `model` | Name of an installed depth model. |
| `image` | URL, base64 data, or data URI of the image. |
| `include_depth`, `include_confidence`, `include_pose`, `include_sky`, `include_points` | Select the outputs. With none set, the answer has depth, confidence, pose and sky. |
| `points_conf_thresh` | Keep only points with at least this confidence. |
| `exports` | Files to make: `glb` (point cloud), `colmap` (sparse model). |

## Exports

The answer has `export_urls`, one URL per requested export in the order of the
request:

```json
{
  "export_urls": [
    "http://localhost:8080/generated-3d/depth-123456/pointcloud.glb",
    "http://localhost:8080/generated-3d/depth-123456/colmap.zip"
  ]
}
```

- A `glb` export is one file.
- A `colmap` export is one zip with the `cameras`, `images` and `points3D` files.
- The server chooses where to write. A request cannot name a directory.
- A request that may not keep content (zero retention) gets each export as a
  `data:` URI, and the server keeps no file.
- Exports need a generated content directory
  (`--generated-content-path`). Without one, the request fails with status 400.
- `localai-proxy` backends do not support exports.

{{% notice warning %}}
Earlier versions took a `dst` directory in the request and answered with
`export_paths`, which were paths on the server. Both fields are removed. The
server ignores `dst` if a client still sends it.
{{% /notice %}}
