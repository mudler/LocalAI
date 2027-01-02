# scriptrt: the script host of LocalAI add-ons

`scriptrt` is a first-party add-on executable that runs JavaScript. It speaks the
normal add-on protocol (`protocol.Run`, `contract.Runtime`) and runs the script
of its package in a [goja](https://github.com/dop251/goja) VM. A script add-on is
a normal add-on whose executable is `scriptrt`: install, grants, supervisor, data
folder and audit do not change. No Go toolchain is needed to make one.

This is phase 1 (LAI-70, card F1). It has read tools only and no network.
Assembling a zip, the `script_addon` change kind and the chat skill come later.

## Package layout

```
addon.json            id, version, title, description
script/main.js        registers the tools
tests/*.test.js       optional, run by --check
```

`manifest.json` is derived: `scriptrt --describe [dir]` prints it (it passes
`contract.ParseManifest`), so the author never writes ranges or schemas of the host.
See `examples/hello` for the smallest package.

## Script API

```js
addon.tool({
  name: "greet",                       // a-z 0-9 _
  description: "Tells the model when to use it.",
  input: { type: "object", properties: { name: { type: "string" } }, required: ["name"] },
  handler: function (args, ctx) {      // ctx.actor = { id, mode }, from the host, never from args
    return { ok: true };               // any JSON value; a settled promise is accepted
  },
});
storage.get(key) / storage.set(key, json) / storage.delete(key) / storage.list(prefix)
log.info(msg) / log.warn(msg) / log.error(msg)     // also console.log
```

Only `kind: "read"` tools exist. `additionalProperties: false` is forced on the
input schema, and the arguments are checked against it on every call.

## Commands

```
scriptrt --describe [dir]     print the derived manifest
scriptrt --check [dir]        compile, derive and validate the manifest, run tests/*.test.js
scriptrt --localai-addon-v1   serve the protocol (started by the host, the package is the working directory)
```

Tests get two helpers, `assert(cond, message)` and `callTool(name, args)`, and a
temporary storage folder.

## Sandbox and limits

Nothing is bound but the ECMAScript builtins, `addon`, `storage`, `log` and
`console`: no file, process, module, timer or network. A fresh VM runs every
call, so only `storage` keeps state. Per call: 5 s wall clock (VM interrupt, and
the match timeout of the regular expression engine), call stack depth 256, answer
at most 1 MiB, 100 log lines. Storage: keys of `[A-Za-z0-9._-]` up to 64
characters, 1 MiB per value, 16 MiB and 1024 keys per add-on, in the data folder
of the add-on. goja has no memory limit, so the process exits when the heap
passes 256 MiB and the supervisor restarts it. `scriptrt` is an ordinary process
with the privileges of the LocalAI user: there is no OS confinement yet.

## Not in this phase

`http.fetch`, `host.call`, events, settings, action tools, skills in the derived
manifest, the entry in the release platform matrix (`package/platforms.yaml`, the
workflow list and the catalogue), and the server side.
