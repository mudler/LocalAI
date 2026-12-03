+++
disableToc = true
title = "Gmail"
description = "Let agents read mail, and save and send drafts with your approval."
weight = 10
keywords = ["gmail", "mail", "google", "add-on"]
+++

Agents can search and read your Gmail. With your permission, they can save and send drafts, manage primary-calendar events and attendees, and create task lists and manage tasks in a selected Google Tasks list.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | Search mail, read a message or a thread, list labels and read the text of an attachment. Drafts and sends wait for your OK by default. It never deletes, trashes, labels or forwards mail. |
| Needs | A Google OAuth client, which an administrator saves once because LocalAI ships none. Then each person connects their own Google account. |
| Guide | [Gmail in Chat apps and connections]({{% relref "/features/chat-apps/accounts#gmail" %}}) |

Whatever the agent reads is sent to the chat's model. Calendar and Tasks require the `ALL` connection entry, which also grants access to the whole mailbox; Gmail labels do not restrict calendar or task access.

Calendar and Tasks changes follow the connection's write mode, including
deletions. Calendar events may include a location and can be timed or all-day,
including multiple days. All-day end dates are exclusive (the day after the
last day). A calendar event may include attendees; the add-on requests Google
attendee email notifications only when `sendUpdates` is explicitly `all`. When updating
attendees, the supplied list replaces the existing list. The approval preview
refuses events with more than 20 attendees or a preview too large to show.
Google Tasks stores due dates without the time. None of these operations
automatically schedules a Telegram reminder.
