+++
disableToc = true
title = "Telegram"
description = "Bind a Telegram bot to a saved agent, so people can talk to the agent from Telegram."
weight = 10
keywords = ["telegram", "bot", "chat app", "add-on"]
+++

Connect a Telegram bot to one of your saved agents. Anyone who messages the bot talks to that agent, and the answer comes back in Telegram.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | A Telegram bot for one saved agent. Each sender gets their own conversation. It shows in the agent owner's chats. |
| Needs | The Saved agents (`agents`) and Chat connectors (`connectors`) permissions. Both are off by default for new users on a server with accounts. A new bot answers nobody until you add its allowed senders. |
| Guide | [Telegram in Chat apps and connections]({{% relref "/features/chat-apps#telegram" %}}) |

## Group replies

The Telegram connector requires host feature level 37. It identifies groups
and supergroups, including forum topics. To receive [add-on replies in a group]({{% relref "/features/chat-apps/answers#conversations-conversation" %}}),
mark your paired account **This is me** and start a new conversation.
Use `/new@your_bot` in the group or topic. In thread mode, start a new topic
or send a separate message outside a topic.
