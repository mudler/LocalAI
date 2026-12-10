# Attribution

The detection rules in `rules.go` and the checks in this package are ported from
[gguf-radar](https://github.com/Root0ne/gguf-radar) by @Root0ne.

- Code: MIT License, Copyright (c) Root0ne.
- Detection rules (`rules/gguf_supply_chain_threats.yar` upstream): Creative Commons
  Attribution 4.0 International (CC BY 4.0), https://creativecommons.org/licenses/by/4.0/.
  The rules here are adapted: translated from YARA into Go data and conditions, with
  the `at 0` anchors applied to the header or overlay region.
- Research the rules come from: https://malspark.com/blog/malicious-gguf-models-hugging-face/
