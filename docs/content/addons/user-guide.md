+++
disableToc = false
title = "Add-ons: user guide"
description = "Find, install, turn on, update and remove add-ons."
weight = 10
+++

Add-ons give LocalAI new tools, pages and services: a mailbox, office files, a sandbox, a calendar. Open **Add-ons**, pick one and install it.

{{% callout style="warning" %}}
An add-on runs as the operating system user that runs LocalAI. Nothing confines it. Install only add-ons you trust. An add-on that you install from a local file is not signed.
{{% /callout %}}

{{< diagram "addons-permissions" "Add-ons: an admin installs and turns them on, users with the add-ons feature use them, each person connects their own accounts. An add-on can add tools, skills, pages and services, and it runs as trusted code." >}}

## Who can do what

| Task | Who |
|---|---|
| Install, update, remove, change the library | An administrator. With authentication off, you are the administrator. |
| Install a plugin that runs no code for yourself | A user who has the `plugins` feature (on by default), while personal installs are allowed. See [Plugins](#plugins). |
| Use an installed add-on | A user who has the `addons` feature. It is off by default for new users on a server with accounts. The user then switches it on in a chat (see below). |
| Connect your own account to a service, such as a mailbox | Each user, for their own account. An administrator approves the service client first. |

## Find and install

1. Sign in as an administrator and open **Add-ons**.
2. Choose **Find add-ons**. The list is the library for this operating system and architecture. Which add-ons you see depends on your build (see [The library, sources and channels](#the-library-sources-and-channels)).
3. Pick an add-on and choose **Install**. To install several, tick **Add to queue** on each card, then choose **Review and queue**.
4. The dialog lists what the add-on may do on the host. Accept it there. The add-on goes to the install queue, which downloads and installs it in the background and shows its progress.
5. When the install ends, turn the add-on on in **My add-ons**. The install never turns it on.

The install checks the package digest and the signature against the policy of the library before anything runs. The add-on then shows in **My add-ons**. Use **Show in sidebar** to pin it.

A fresh install has no add-ons. **Find add-ons** reads the official library over the network. Without a network, mirror the packages in a private library or install a zip file.

In a container, keep the `addons` folder of the data path on a volume, or you must install the add-ons again when the container is replaced. For example, set `LOCALAI_DATA_PATH=/data` and mount a volume on `/data`.

## The library, sources and channels

LocalAI registers one library, `official`, on the first start. Which index it reads depends on the build.

- A release build reads the index attached to that release. Its add-ons are fixed versions, built and signed with that release.
- Any other build, such as a source build or a development build, reads the index on the master branch. Those add-ons are in the `development` channel, and they change over time.

The **Sources** tab shows all libraries. An administrator can add another library, turn one off or remove it. When two libraries list the same add-on, a library that you added wins over a default. Two that you added conflict, and LocalAI refuses to install that add-on until you resolve it. A library that a signed file added serves only the add-ons installed from its files; to browse it, remove it and add it again.

A library that cannot be read does not hide the others. **Find add-ons** lists the add-ons of every library that loaded and shows a notice with the name and the reason of each library that failed. The **Sources** tab shows the same reason on the row of that library, and the time of its last good refresh. Fix the address or the credential, then choose **Refresh** on the row. The add-ons of a library that failed are not listed until it loads again.

## Install from a file

Choose **Install from file** and pick a file. For a [signed bundle]({{% relref "/addons/install-and-update#install-a-signed-file" %}}), LocalAI checks the signature and the dialog shows the signer and the library address. Nothing signs an add-on zip, so LocalAI cannot tell who made it. The dialog shows the checksum, the version and the permissions the add-on asks for, and the note "Local file, unsigned". You can check a file first with `local-ai addons inspect <file>`. An unsigned file that asks for control of the instance or its download credentials also needs a separate tick, [described here]({{% relref "/addons/install-and-update#unsigned-files-that-ask-for-control" %}}).

## Use an add-on in a chat

An installed add-on isn't on in every chat. Switch it on in the **Tools** menu of a chat. A chat uses the connections you switch on for it in the same menu. A saved agent gets only the add-ons you name in the agent. When an add-on can change something, such as send mail, the write mode decides whether LocalAI asks you first. The write mode a new connection starts with depends on the add-on, so check it when you save the connection.

## Settings and connections

Open an add-on in **My add-ons** to see what it can do, its settings and its connections. An add-on that talks to a service, such as Gmail or Telegram, needs a connection. Each catalogue page says what its connection holds. For a service that uses an OAuth login, an administrator saves the client ID and secret once, and registers the redirect address with the service. Then each person signs in with their own account. The host keeps the tokens. The add-on never stores them.

### Set up an add-on that acts for you

Some add-ons ask to act for you when you are not using them, for example to send you a message on one of your connections and read your answer, or to run a model for you. The page of such an add-on has a **Your setup** tab. Choose the connection and the model it may use. A bar then shows what is not saved, with **Discard** and **Save**. Just after a save you can **Undo** it; no Undo is offered when LocalAI cannot put back exactly what you had, and it never allows more than you had.

#### Places

A place is where an add-on can reach you: a channel or chat of one of your bots, or LocalAI notifications. On the add-on's page, **Where it reaches you** lists its places; **Choose places** opens the picker. An add-on can also open the same picker, which saves only what you confirm. You choose the place, and that choice alone lets the add-on send there. It does not make the bot listen or answer in that channel. You choose from a list; there is no chat ID to type, and another person's direct chat is never in it. To add a channel that is missing, list it on the connection. You can send a test message to a place, choose who may answer the add-on's questions there (only you, verified people or everyone in the channel), see whether the last message arrived (a test counts, also one sent before you added the place), and remove the place. The picker only adds places; places you already have are listed under **Already added** there, and you change or remove them on the add-on's page. A place that you add on that page or in a chat gets the add-on's messages, also when the add-on does not name where they go. A place that you confirmed only because the add-on asked for it (for example for one board) gets what the add-on sends there; add it on the page to have it receive the rest too. The summary on the page and the answer in a chat name these places apart from the others. **Default delivery**, under **Advanced** on that page, lists connections that also get the messages for which the add-on names no destination. Adding a place does not change or replace them. Only you can do this, from your own browser. The routes are in the [host operations reference]({{% relref "/addons/contract-reference/host-operations" %}}).

##### Who can answer

When an add-on posts a question or buttons to a channel, a group or a direct chat, you choose for each place and each add-on whose answer counts:

| Choice | Who is accepted |
|---|---|
| **Only me** (the default) | An account you verified on that connection and marked **This is me**. |
| **Verified people** | Any verified person of the connection. |
| **Everyone here** | Every member of the channel. Any of them can then approve work in your name. |

You can verify a person from the picker itself. Without an account marked **This is me**, **Only me** accepts nobody, and the picker says so. When a verification ends, the add-on still posts there, but answers that need it are refused until you verify again. The choice covers answers to the add-on's own messages only: it does not change whom the bot listens to, and it never lets another person change where the add-on sends.

If authentication is off, LocalAI cannot tell you from any other program that reaches the server, so such a program can also add or remove places. Keep authentication on if others can reach your server.

#### Set it up with an agent

For an add-on that works through an agent of yours, **Set up with an agent** on **Your setup** opens a panel that LocalAI draws. An add-on page can also ask for it to open over itself; it can do nothing else with it. The panel has up to five steps:

1. **Agent.** Choose one of your agents, and the role it fills when the add-on has roles. **Make a new agent for this** creates an agent with the name and model you give, at once. An agent that is shared with you cannot be chosen, because you cannot change it.
2. **Changes.** What the add-on suggests for the agent: the add-on itself, its skills, text for the instructions and permissions to act on its own. The text is the add-on's: it is shown as plain text, you can edit it, and exactly what you see is added at the end of the instructions. A permission to act on its own is marked **Widens what it may do** and starts off. So does the add-on itself for an agent that may already use add-on actions on its own. These changes apply to the agent everywhere you use it.
3. **Tools.** The tools the agent has after the ticked changes. For an add-on whose runs [follow the agent's tools](#runs-that-follow-the-agents-tools), a new choice starts with every tool on. For a ticked list, tools that only read start ticked, except those that read your own data (your files, documents, collections, saved agents or the skills you wrote) and those of other add-ons, which would show this add-on what the other one holds. Those, and a tool that changes things, stay off until you tick them. An add-on never runs a tool that reads your files, documents or collections by itself.
4. **Reaching you.** Your connections, what each is for, and the other choices below. Nothing is turned on that you did not have on.
5. **Review.** What will change. Nothing is applied before you press **Apply**. If the save confirms what another agent of this add-on may now do, you tick that first.

If the agent changed while the panel was open, nothing is applied, your choices stay and the panel says what changed. If the agent was changed and the rest could not be saved, the panel lists what was applied and offers to undo it. After a setup, **Undo all** takes back what was added to the agent and puts back your earlier setup. When LocalAI cannot put it back exactly, it says so and offers **Stop everything**; it never allows more than you had before.

#### Roles and connections

When an add-on declares roles, **Your setup** has one place for each. An agent can fill several roles and a role has one agent. The agents of the roles are the defaults: the add-on uses them unless something inside it chooses another. If the add-on can use several agents, **Other agents the add-on can use** lets you allow more of them with **Add an agent**. They hold no role, so no role changes and none of them is a default. The add-on can use any agent on this page, so allow only agents that you want it to run. Each has its own tools and permissions, and you remove it as any other. If you give such an agent a role and take it away again before you save, it stays in this list. After you save it with a role, taking away its last role removes it, as for any agent with a role. When it declares what its messages are for, add one or more connections and choose for each what it takes; **Use LocalAI notifications as a backup** takes what no connection can. Your default connections are shared: the add-on uses them for everything in it that does not choose its own. For an add-on that names its resources, such as boards, the page says so with that word. The page marks these connections, and the agents of the roles, with **Default**. Before you save a new default connection, or a default that takes more than before, the page names the chat that gets the messages: everyone in that chat can read them. The chat that a connection has for notifications also gets what your triggers send to your LocalAI notifications. An add-on's reminders go there only if you choose that connection for them. When a new version drops everything you chose a connection for, it takes nothing until you choose again. If your setup changed in another window, **Save** stores nothing and shows what is there now. The names and descriptions of roles and purposes are the add-on's own.

**Use by default** sends automatic messages for every purpose you selected
on that connection. Existing connections keep their previous behavior.
New connections start with the switch off. You can still select them inside
an add-on that supports individual destinations.

To send to a channel, choose it as a place (see [Places](#places)). You do not
have to approve it on the connection first. A channel saved for an add-on before
places existed keeps working while the connection allows it. If the connection no
longer does, the channel shows as **Paused** under **Where it reaches you**:
**Confirm again** adds it as a place, and **Remove** takes it off the add-on. An
add-on can send to a place even when the connection has no default chat, and
choosing a place leaves the connection's notification chat unchanged.

**What it can do for you**, beside the tabs, shows what is saved, and **Stop everything** takes it all back at once. **Needs you** lists what stops the add-on from working, for example a connection that is off, each with the way to fix it. It sees only their names. A choice of agents made before LocalAI told you about tool names shows them to the add-on only after you **Save** again. Its model calls count against your usage and quota.

An add-on can also ask to run saved agents of yours. Choose an agent, then choose **Tools** to tick the tools its runs may use. The list of tools has a search, groups by where each tool comes from, a filter for tools that only read or that change things, **Tick everything that only reads**, **Untick all**, and **Copy ticks from** another agent of this add-on (only tools that are the same on both agents are copied). For an add-on that supports several agents, **Add another agent** gives it a further one, with its own ticked tools; the add-on sees the names of the agents, and of the tools you tick with where each comes from (the name of an MCP server of the model, or only that it is a connector, an add-on or LocalAI), and picks an agent for each run, and all of them share the same limits on how often it can run them. In a run only the ticked tools run, and a tool you add to the agent later stays off until you tick it, unless the runs [follow the agent's tools](#runs-that-follow-the-agents-tools). Tools that only read start ticked, except those that read your own data and those of other add-ons; these, and a tool marked **Changes things**, stay off until you tick them. This is where a first choice starts: a choice you saved does not change. If a tool you allowed changes, or the agent is allowed to do more than when you chose, the section says so and the runs keep only what you confirmed until you save again. With several agents, a save confirms the agents whose **Tools** you opened; the others keep their warning. A save with no edit and no tools opened confirms all of them as shown. If the agent changes while the page is open, **Save** stores nothing and asks you to review the tools again. The chats of these runs show under **Add-on** in the chats that you did not start, with the name of the add-on and a link to its page. An agent runs as you, with its own model and instructions, and treats what the add-on sends as data, not as your instructions. An agent that shows **Any model** runs on the first chat model that is installed; with no chat model installed the run does not start. If a run lacks a tool you expected, for example one of an MCP connection you added after you ticked the tools, tick it again under **Tools**: a tool that was never ticked, or that changed since, is left out of the run, and LocalAI logs its name once per run ("tools left out of an add-on run"). Its runs show in the agent's run history, where you can stop them. If you delete an agent, the add-on's runs of it are refused. An agent with a folder or of a project works in its runs only where it works in its chats. If the tools of an agent cannot be read, for example because its folder was deleted, the section says so and keeps your choice; you can still change the other agents, remove this one or **Stop everything**. The list of tools that this section shows for an agent, and the list of tools that an add-on reads for a delegation, may be up to three seconds old: LocalAI keeps it for that long so that a busy page does not rebuild it for each read. Saving the agent shows at once, and so does a **Save** of your choice, which always checks the tools as they are now. If you install or remove an add-on, grant it something, or change an MCP server and look at the page within three seconds, reload it. With several frontends the same limit holds for a change made through another frontend. A tool you ticked is never run from a kept list: each call of a tool checks your choice and the tool as they are at that moment. An add-on that asks for nothing has no **Your setup** tab.

#### Runs that follow the agent's tools

Some add-ons let their runs use the same tools as your agent. For such an
add-on, a new setup shows every tool of the agent switched on, and you switch
off what runs must not have. The runs also get the tools that the agent gets
later, from you, from an add-on update or from a connected server, without a
new question. This includes tools that change, send or spend, as far as the
permissions of the agent allow.

If an update of the add-on stops using your agent's tools and a later one
starts again, the runs keep the ticked list until you select **Follow the
agent** once more.

A setup that you saved before keeps its ticked list. **Follow the agent** on
**Your setup** changes it, after it shows the tools that this adds. Press
**Save** to apply the change.

A tool that cannot be listed now, for example because its add-on is not ready,
is marked **Unavailable now** and stays allowed, unless you turn it off.

Three further choices are off until you tick them. **Let it look things up by itself** lets it read with those tools when it likes, without a model run; a tool that may write or act never runs this way. **Let it post in your chats** lets it report back in a chat where you used one of its tools, in the web app or in a direct chat on your connection, never in a group. Its messages carry its name, may offer buttons, and your agent reads them with your next message as information, not as your instructions. **Let it send you notifications** lets it add notifications to your LocalAI inbox, also when you are not using it. They carry its name and icon, can open only its own pages, and reach the browsers where you turned notifications on. **Stop everything**, or unticking it and saving, ends this; what it already sent stays until you delete it.

#### Ask in a chat

You can also ask an assistant, on the web or in a messaging app, for every add-on that can send you messages: "where does Notes send its reports?", "send Notes to this channel", "stop sending Notes to #ops". The assistant has one tool, `delivery`, which appears when you have at least one such add-on. It can read your places and propose a change. It cannot make the change: LocalAI shows you the add-on, the place, and what changes, and nothing is written until you confirm within 24 hours. On the web, confirm on the card, or press **Choose another** to open the picker. In a messaging app, press **Confirm** or **Cancel**, or reply with the words the message gives. No approval mode or other setting skips this step. Runs that start by themselves (triggers, jobs, add-on runs, sub-agents) cannot use the tool, and a turn that a loop, a wait, a goal or a sub-agent's report started cannot propose a change. This also applies to a report that arrives while the chat is answering: from then on, that answer cannot propose a change. Ask again.

In a messaging app a plain "yes" or "ok" does not confirm such a change: press the button, or reply with the word **and the code** of the message. A change that LocalAI could not send to the chat cannot be answered there; confirm it in the web app. The confirmation says who can read the place (also people you have not verified), that the add-on may send any of its messages there, and, if **Everyone** may answer, that any member can then approve work in your name. If authentication is off, a program that can reach your server can send the same request as your browser, so keep authentication on if programs or models with network access must not confirm changes for you.

Only you can use it. In a messaging app your account must be marked **This is me** on the connection, both when you ask and when you confirm. Anyone else gets a short refusal and no information. In a channel that others read, the assistant does not list your places, and the confirmation names only the place you asked about. "Here" means the channel or chat that your message came from, with the bot you wrote to (a thread counts as its channel); a channel does not have to be listed on the connection first. When a place is added, LocalAI sends one line to it, which also shows that it works. A default connection set under **Default delivery** is changed on the add-on's page, not from a chat. A change for one resource of an add-on, for example one board, cannot be made from a chat. So when you remove a place in a chat, LocalAI says that the add-on's own settings, or a default connection, may still send there or elsewhere.

### Reminders

Some add-ons report things that have a time, and LocalAI can remind you of them without an agent or a model. Turn reminders on for one resource on the add-on's page: at the time, some time ahead, or as a daily list. Then choose in **Your setup** where they arrive: your LocalAI notifications, your connections, or both. Without a saved setting and a place to arrive, you get nothing, whatever the add-on asks. A chat message about one thing has **In 1 hour** and **Got it**. A message that cannot be delivered is not sent again, and your inbox keeps the 20 newest notifications of one add-on.

What you choose for an add-on that only reminds is used for reminders only. If a new version asks to send messages of its own, **Your setup** says so, and the add-on can send them only after you save again. The details are in [Reminders]({{% relref "/addons/contract-reference/reminders" %}}).

## First-run setup by an add-on

An add-on can hold the setup page of a server, for example to ask for a key.
The install dialog lists the access it needs for that. Until the add-on says the
setup is done, an administrator who opens the home page lands on its page
instead of the first-run screen, and so does the administrator who has just
approved its install or upgrade and has stayed on that page. This happens once for each browser session of a
tab. Choose **Skip for now** to leave it until that session ends. If the add-on does not run, the home page says so and
everything else works as usual. See
[Setup page]({{% relref "/addons/contract-reference/host-operations#setup-page" %}}).

## Update and remove

When a newer version is in the library, the row shows **Update**. An upgrade starts the new version, and if it does not become ready, the old one starts again. To remove an add-on, open the menu of its row and choose **Remove**. Removing an add-on keeps its data.

## Plugins

The **Plugins** tab of the Add-ons page lists plugins in the Claude Code plugin format: skills, slash commands and connections to remote MCP servers that a plugin bundles. They are not add-ons and run nothing on the server.

1. Open **Add-ons**, then **Plugins**. **Browse** shows the plugins of the marketplaces your administrator added; the curated `localai` marketplace is there by default.
2. Choose **Install** on a plugin. LocalAI fetches it and shows a review: "Community plugin, not signed", the commit, what it adds, and the hosts it connects to. Confirm to install it for yourself. A plugin that runs code is installed by an administrator, for everyone.
3. The install runs in the background. The tab tells you when it shows under **Installed**, and your notifications say how it ended.
4. In a chat, the plugin's skills are in the **Skills** menu under **Plugin: `<name>`**, its commands are in the `/` menu as `/<name>:<command>`, and its connectors have one switch in the **Tools** menu. Switch a plugin off for one chat there.

A plugin installed for everyone starts off for you: turn it on under **Installed**. When an update adds code, the plugin stays off until you choose **Turn on again**. See [Plugins]({{% relref "/features/plugins" %}}) for the details.

## Troubleshooting

| You see | Do this |
|---|---|
| A strip at the top says an add-on is not running | It stopped or failed to start. LocalAI restarts an add-on that stopped, and keeps trying. An administrator can choose **Review**, then **Try again** to start it at once. Other add-ons keep running. |
| "This add-on needs a newer LocalAI" | The add-on needs a feature that your version does not have. Update LocalAI. |
| "Could not read the host access this add-on asks for", or "Add-ons are not available right now" | Try again. When it keeps failing on a server without a separate owner, look in its log for an `Addon request failed` line. The server writes one for a failure it cannot classify, with the action, the add-on and the reason. |
| Install from file is refused with `locked_by_deployment` | Sign-in is off or the grants are locked. Turn on sign-in, or set `--addon-host-ui-grants-without-auth` knowingly. |
| A notice says a library could not be read | The reason is on its row in the **Sources** tab. Check the address and the credential, then choose **Refresh**. The other libraries keep working. |
| No add-ons in the list | Check that the official library is on, that `--addons-enabled` is not false, and that the server can reach the network. |

For the full specification, see the [contract reference]({{% relref "/addons/contract-reference" %}}).
