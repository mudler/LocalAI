+++
disableToc = true
title = "Mail"
description = "Let agents read a mailbox over IMAP and write mail over SMTP, with any provider."
weight = 20
keywords = ["mail", "imap", "smtp", "add-on"]
+++

Agents can read a mailbox over IMAP and, if you allow it, write mail over SMTP. It works with any provider that offers both protocols.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | List folders, search, read a message or a conversation, read the text of a text attachment, and send or save a plain text email. It never deletes, moves, flags or forwards mail. |
| Needs | A connection with the mailbox address, the username, the password (an app password if your provider offers one) and the IMAP and SMTP server names. |
| Guide | [Mail in Chat apps and connections]({{% relref "/features/chat-apps/accounts#mail-imap-and-smtp" %}}) |

Whatever the agent reads is sent to the chat's model.

By default the add-on only reaches mail servers at public addresses. A mail server on your own network works when the administrator has allowed private addresses for add-ons (`chats_egress_allow_private` in the add-on owner's Settings tab, with the confirmation phrase that setting requires); the permission is read when the add-on launches, so turning it on takes effect at its next launch. Cloud metadata, loopback and the server's own addresses stay refused either way. See [Runtime settings]({{% relref "/administration/runtime-settings" %}}).
