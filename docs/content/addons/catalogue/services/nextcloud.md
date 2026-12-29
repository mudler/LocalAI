+++
disableToc = true
title = "Nextcloud"
description = "Connect a Nextcloud account to LocalAI with Nextcloud's own login page. Work in progress: the connection only, no file tools yet."
weight = 50
keywords = ["nextcloud", "files", "login flow", "app password", "add-on"]
+++

The Nextcloud add-on connects LocalAI to your Nextcloud server. This first stage
only makes the connection. The file tools (search, list, read) come in the next
stage.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | A connection to one Nextcloud account. No file tools yet. |
| Needs | The address of a Nextcloud server, and a browser to sign in. |
| Sign-in | [Login Flow v2](https://docs.nextcloud.com/server/latest/developer_manual/client_apis/LoginFlow/index.html#login-flow-v2), the flow the Nextcloud desktop and mobile apps use. |

## How the connection works

1. You type the address of your server, for example `https://cloud.example.org`.
2. LocalAI asks the server to start a login and shows you a link. You open it in
   your browser, sign in to Nextcloud the way you always do (a second factor
   included) and grant access.
3. Nextcloud gives LocalAI an **app password**. LocalAI seals it (AES-256-GCM)
   in the connection, like the other add-on credentials, and keeps nothing else.

LocalAI never asks for your account password and never stores it. The app
password appears in your Nextcloud under *Settings → Security → Devices &
sessions* as "LocalAI Nextcloud add-on". Remove it there at any time to cut the
connection off.

## What to know

- The app password has the rights of your account. Nextcloud cannot limit it to
  some folders. For a sensitive server, connect a dedicated account.
- The address you type is the only server LocalAI talks to. LocalAI refuses an
  answer that points to another host, follows no redirects, and uses a
  self-signed certificate only when you pin its SHA-256 fingerprint at the end
  of the address (`https://cloud.example.org#sha256=...`).
- A plain `http://` address sends the app password in clear text. Use it only on
  a network you trust.
- The login link is valid for 20 minutes. If it runs out, start again.
- A login name that differs from the one you used in the browser (user name
  versus email address) is a Nextcloud rule: use the same one in both.

## Known limits of this stage

- The "Connect with Nextcloud" button on the add-on page is not part of this
  stage; the two page-only tools it will call (`login-start` and `login-poll`)
  are. No model can call them.
- No file tool yet: search, list and read come next, then writes.
