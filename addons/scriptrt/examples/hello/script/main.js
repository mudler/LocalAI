addon.tool({
  name: "greet",
  description: "Greet a person by name. Use it when the user asks you to say hello to someone.",
  input: {
    type: "object",
    properties: { name: { type: "string", maxLength: 80, description: "The name to greet." } },
    required: ["name"],
  },
  handler: function (args, ctx) {
    var name = (args.name || "").trim();
    if (!name) return { ok: false, error: "name is empty" };
    var n = (storage.get("greeted") || 0) + 1;
    storage.set("greeted", n);
    return { ok: true, greeting: "Hello, " + name + "!", count: n };
  },
});
