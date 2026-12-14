+++
disableToc = true
title = "NostrFace search"
description = "Find models and datasets shared over BitTorrent in the NostrFace archive index."
weight = 75
keywords = ["nostrface", "model search", "dataset", "torrent", "magnet", "add-on"]
+++

Install **NostrFace search** (`nostrface-search`) to search [NostrFace](https://nostrface.co) from **Models → Explore** or the Assistant.

## Search archives

1. Pick **NostrFace** in the library menu. Enter part of a repository ID or title, such as `qwen`. Matching ignores case.
2. Open **Filters**. Turn off **GGUF only** to include other formats and datasets. Raise **Minimum seeders** to hide archives with fewer peers.
3. Open an archive's NostrFace page to review its contents and license. A dataset is for use as data and cannot run as a model.

The same source is available through the model search API. For example, this request asks for up to five archives with at least two seeders.

```sh
curl "$LOCALAI_URL/api/models/search?providers=nostrface&q=qwen&format=any&filters.nostrface.min-seeders=2&limit=5"
```

Each result gives the repository ID (`id`), name (`title`), size in bytes (`size_bytes`), license, seeders and NostrFace page (`url`). The `tags` list contains the file formats and marks datasets with `dataset`. When available, `upstream` links to the Hugging Face repository and `revision` identifies the archived version.

Both `uri` and `magnet` contain the same magnet link. It includes the v1 info hash (`urn:btih:`) and the v2 SHA-256 multihash (`urn:btmh:1220`) when available. Only archives with a valid v1 hash appear. The link includes two public UDP trackers for peer discovery, OpenTrackr and open.stealth.si. See [Download over BitTorrent]({{% relref "/models/setting-up-models" %}}#download-over-bittorrent) for file selection and integrity checks.

## Network access

For each uncached search the add-on requests `https://nostrface.co/api/stats.json` once. It filters the full `archives` list locally in index order before applying the limit. The query stays on the server when you search only NostrFace. Search never contacts trackers or peers. Opening a magnet link in a torrent client can expose your network address to them.
