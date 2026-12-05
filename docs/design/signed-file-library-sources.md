# Fixed library sources in a signed package

Signed-file install contract (manifest `featureLevel: 23`). The declarations belong at JSON pointer `/librarySources` in `/manifest.json` at the root of the signed package image. Do not put them in the ZIP descriptor. The following is a manifest fragment; the ordinary manifest fields are still required.

```json
{
  "librarySources": [
    {
      "id": "fixture-addons",
      "name": "Fixture add-ons",
      "kind": "addon",
      "format": "library",
      "url": "oci://registry.example/release/library:1",
      "policy": {
        "issuer": "https://issuer.example",
        "identityRegex": "^builder@example\\.invalid$",
        "sourceRepository": "https://code.invalid/fixture/release"
      }
    }
  ]
}
```

* Omission means no request. Otherwise supply 1–8 entries, at most 32 KiB total. IDs and normalized addresses must be unique. Use a release-selected explicit OCI tag or digest. Do not put credentials in the URL.
* `kind` / `format` pairs: `addon` / `library`, `backend` / `gallery`, `model` / `gallery`. Every entry requires `id`, `name`, `kind`, `format`, `url`, `policy`. No mirrors, flags, credentials, trust roots, callbacks or operation names.
* `policy` requires exact `issuer` and exactly one of `identity` or anchored `identityRegex`. A pattern also requires `sourceRepository`; reusable workflows must pin the caller even when using exact identity. Verification is mandatory. The backend entry alone can specify `imagePolicy` of the same shape when images have a different signer. Otherwise the index policy applies to its images too.
* Verify the signed package first. Manual installation requires review of all definitions, including both signers, and approval bound to the reviewed package and set. Unattended installation requires matching independent deployment authorization. Do not derive authorization from any manifest. Reject store conflicts, disabled sources and tombstones, without partial writes; exact matches are no-ops. An unattended entry must set `librarySourcesDigest` to the independently approved signed OCI root digest. The add-on library in the signed set must match the transport library ID, URL and signer policy. These declarations are for initial installation, not an update mechanism.

## Readiness evidence

On **both** a preinstalled instance and a clean manual instance, record installed inventories before activation. After activation, do fresh authenticated index reads through the host, with expected source IDs, index types, verified signed digests and expected entries for all three. Activation alone must not install any catalog content. Explicitly install a separate add-on and backend and check completed operations and installed receipts/state. Restart without changing configuration and verify all three reads again, one record per source, with no credential re-entry. A saved credential, cached listing or HTTP 200 without signature evidence does not establish readiness. Keep evidence free of credentials.

### Setup query

Call the granted `credentials.status` system operation with `{"verifyLibrarySources":true}`. With `{}` its existing answer is unchanged. With verification requested it also returns `libraryReadiness: {ready, sources}`. Each row has `id`, `kind`, `verified`; success adds `digest` and `entries`. Only the committed enabled package's declared set and granted, populated credential hosts are probed. No source arguments are accepted. Leave the waiting state only for `ready:true` and all expected ID/kind pairs with verified digests and positive counts. Partial, unavailable or missing evidence means retry with backoff. This query does not install content or mark setup complete.
