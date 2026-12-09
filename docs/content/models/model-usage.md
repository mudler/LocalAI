+++
disableToc = false
title = "Model Usage Tracking"
weight = 65
+++

LocalAI records when each model was last used. The record lets you see which
installed models are idle, and it is the base for features that free disk space
by removing the models that were used least recently.

## What is recorded

Each request that reaches a model updates one time stamp for that model name.
This includes requests that load the model and requests that use a model that is
already loaded. Recording only changes a value in memory, so it does not slow
down a request.

LocalAI writes the time stamps to one small file in the models directory:

```
<models path>/.localai-model-usage.json
```

It writes the file every 30 seconds when something changed, and once more when
LocalAI shuts down. If LocalAI stops without a clean shutdown, you can lose up
to the last 30 seconds of records.

The file name starts with a dot, so LocalAI does not list it as a model. You can
delete it at any time. LocalAI then starts with no records.

## Models with no record

A model that was never used since this feature was added has no time stamp. In
that case LocalAI uses the install time of the model: the modification time of
its `.yaml` file, or of the weights file if the model has no `.yaml` file. An
upgrade therefore does not make every installed model look old.

## Deleting a model

When you delete a model, LocalAI removes its record.

## Distributed mode

The usage record is per instance. Each frontend records the requests it serves
in the models directory it uses. Worker nodes do not record usage.

- If each frontend has its own models directory, each one has its own file, and
  a frontend only knows about the requests it served.
- If the frontends share one models directory (for example with
  `LOCALAI_DISTRIBUTED_SHARED_MODELS`), they share one file. Before a frontend
  writes the file, it reads the file again and keeps the newest time for each
  model, so one frontend does not erase the records of another. Two writes at the
  same moment can still lose the newest few seconds of one frontend.
