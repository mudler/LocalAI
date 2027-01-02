var r = callTool("greet", { name: "  Ann " });
assert(r.ok === true && r.greeting === "Hello, Ann!", "greets by name");
assert(callTool("greet", { name: "Bob" }).count === 2, "counts greetings in storage");
assert(callTool("greet", { name: "   " }).ok === false, "empty name is refused");
