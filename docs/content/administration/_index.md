+++
title = "Administration"
description = "Run, monitor and govern a LocalAI instance."
weight = 6
type = "chapter"
icon = "manage_accounts"
aliases = ["/operations/"]
+++

Set up users and API keys, change settings without a restart, watch traffic, and run several machines.

## Access and settings

- [Authentication and authorization]({{% relref "/administration/authentication" %}}): API keys, users, roles and per-user features.
- [Runtime settings]({{% relref "/administration/runtime-settings" %}}): change settings in the web interface without a restart.
- [Reverse proxy and TLS]({{% relref "/administration/reverse-proxy-tls" %}}): put LocalAI behind a TLS proxy.

## Watch what the instance does

- [Admin overview]({{% relref "/administration/overview" %}}): where to look first.
- [Traffic]({{% relref "/administration/traffic" %}}): usage, failed requests, models.
- [Changes]({{% relref "/administration/activity" %}}): what can be updated, what runs and what changed.
- [Backend monitor]({{% relref "/administration/backend-monitor" %}}): list, pre-load and stop running backends.
- [Tracing]({{% relref "/administration/tracing" %}}) and [Profiling and request diagnostics]({{% relref "/administration/diagnostics" %}}).

## Proxies and middleware

- [Middleware: PII filtering and routing]({{% relref "/administration/middleware" %}})
- [Remotes]({{% relref "/administration/remotes" %}}): use the models of another LocalAI, an OpenAI-compatible service or Anthropic.
- [Cloud passthrough proxy]({{% relref "/administration/cloud-proxy" %}})
- [MITM proxy for Claude Code and Codex CLI]({{% relref "/administration/mitm-proxy" %}})

## More than one machine

- [Replication and backup]({{% relref "/administration/replication" %}}) covers a trusted receiver, retained snapshots and recovery drills.
- [Distributed mode]({{% relref "/administration/distributed-mode" %}})
- [P2P]({{% relref "/administration/p2p" %}}), [Federation]({{% relref "/administration/federation" %}}) and [Model-split workers over P2P]({{% relref "/administration/p2p-model-split" %}})
- [Moving from the old P2P network]({{% relref "/administration/p2p-migration" %}})
- [MLX distributed]({{% relref "/administration/mlx-distributed" %}})

## When something fails

- [Troubleshooting]({{% relref "/administration/troubleshooting" %}})
- [Routing logs in embedded applications]({{% relref "/administration/embedded-routing-log" %}})
