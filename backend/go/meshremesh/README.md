# Standalone mesh remeshing backend

The native library separates CPU geometry processing from TRELLIS inference:
CGAL Alpha Wrap, AutoRemesher quad-dominant topology, and material projection.
It loads no generation weights. Modes are wrap, quad, or wrap followed by quad.
Quad counts are density hints, not exact output counts. GLB triangulates quads;
the reported pre-triangulation quad count is not a claim of quad polygons in GLB.
Quad extraction can leave boundaries and must not be advertised as watertight.

The Makefile pins [meshremesh](https://github.com/richiejp/meshremesh) and
Eigen to specific commits. The package includes the native library source
and its licenses in `source/native/` and records the upstream commit in
`source/MESHREMESH_VERSION`. The combined library includes CGAL Alpha Wrap
(GPL-3.0-or-later). See `NOTICE` for distribution details.

If switching from the vendored build, run `make clean` once to clear the old CMake source path.
`make build` builds the native library, Go transport and installable `package/`.
Set `MESHREMESH_LIBRARY` to the absolute shared library path when running
`go test` to exercise real wrapping and material projection without a model.
Set `MESHREMESH_PACKAGE` to the absolute package directory to test its launcher,
gRPC model loading and all three remeshing modes in a separate process. These
tests do not require generation weights. The input currently must be a single,
untransformed, unskinned vertex-coloured GLB (such as the TRELLIS output); texture
atlas inputs are rejected rather than silently losing their materials.
The Eigen pin is maintained manually: the repository's
dependency bump bot currently only supports GitHub repositories, not GitLab.
