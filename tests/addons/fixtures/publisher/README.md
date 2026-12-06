# Private publisher development fixtures

From the repository root, run `go run ./tests/addons/fixtures/publisher ./publisher-demo` with a **new** output directory. Both ZIPs contain the same linux/amd64 sample image and the same descriptor. `repository.zip` signs the repository statement. `digest-only.zip` signs just the image: valid for a scoped OCI pull but insufficient for a detached private upload. The generator uses an ephemeral loopback registry and new test-only Fulcio, CT and Rekor keys. `trusted_root.json` contains their public material only. Do not enroll fixture roots on production systems. Fixture identity: `builder@example.invalid`; issuer: `https://issuer.invalid`; scope: `registry.example/team/sample`.

## Signing a detached upload

Produce **exactly** these bytes (ASCII; LF after each line, no BOM, spaces or CR):

```sh
printf 'localai-oci-repository/v1\n%s\n%s\n' "$repository" "$digest" > statement
```

`repository` is a fully qualified canonical OCI repository without a scheme, tag or digest. `digest` is `sha256:` and 64 lowercase hex digits for the layout root manifest or index (not the ZIP). With cosign configured for your private Sigstore services, `cosign sign-blob --bundle signature.sigstore.json statement` must produce a Sigstore **message signature** bundle with certificate, SCT and verifiable Rekor evidence. Supply that JSON as the signed ZIP's existing `signature.sigstore.json` entry. The statement file itself is not a ZIP entry. The verifier reconstructs it; it does not trust a repository selected by a user, an unsigned descriptor, or the ZIP filename. A different repository or different layout changes the signed bytes. A public digest signature remains on the existing public verification path.
