+++
disableToc = true
title = "Paperless-ngx"
description = "Let agents search and read the documents of a Paperless-ngx server with your own account. Read only."
weight = 55
keywords = ["paperless", "paperless-ngx", "documents", "add-on"]
+++

Chats and saved agents can search and read the documents of a Paperless-ngx server.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | Full-text search, the newest documents, the details of a document, its text in parts, its notes, and the tags, document types and correspondents to filter by. It only reads: it cannot upload, file, tag, edit, share, download or delete a document. |
| Search | The full-text search of Paperless. It matches "ä" and "ae" (likewise ö/oe, ü/ue) as different words, so the skill tells the model to write words as the document would and to try the other spelling once when little is found. |
| In a chat | The tools sit behind the tool search (deferred): the model finds them with `tool_search` under "paperless" and runs them with `tool_call`. The `server` argument is optional; left out, the host uses the server of your connection, and with several connections it refuses and names them. |
| Needs | A connection with the API token of your Paperless account and the server address. Paperless-ngx with API version 10. |
| Install | Not in the official library yet. Build the zip with `make addons-zip ADDON=paperless ADDON_LOCAL_CHECK=1` and install it from the file. |
| Connect | The add-on has its own page. Open **Paperless-ngx** on the Add-ons page (or choose **New connection** for the kind **Paperless-ngx** on the **Accounts** tab of **Connections**, which opens the same page with a new connection) and choose **New Paperless connection**. Paste the **API token** from **My Profile** in Paperless and write the **server address** as you open Paperless in a browser. The page refuses an address the add-on would refuse and warns when a plain `http` address sends the token unencrypted. **How to get the token** on the page lists the steps. |
| Guide | [Paperless-ngx in Chat apps and connections]({{% relref "/features/chat-apps/accounts#paperless-ngx" %}}) |
