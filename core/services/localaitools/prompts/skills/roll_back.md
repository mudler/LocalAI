---
description: Undo an update.
---
# Skill: Roll back an update

Use this when the user says that a backend or a model got worse, or stopped working, after an update, or asks to undo an update.

1. Call `list_previous_versions`. Only an item with `available` true can go back. If the item is missing or not available, say so with its `reason`; do not offer a roll back.
2. Say what will happen and wait for confirmation (safety rule 1): the name, the version that runs now and the one it goes back to. A backend stops the models that run with it. With `download` true, say how much is downloaded. With `config_edited` true, say that edits of the model config since the update are undone. On a cluster, name the nodes that are not `ready`: they stay as they are.
3. Call `roll_back` with `action` `roll_back`, `kind` and `name`. Poll `get_job_status` until done and report the outcome and its warnings. When the old version does not start, the current one stays.
4. Say that the backend or model is now held: automatic updates leave it alone. When the user wants updates again, confirm and call `roll_back` with `action` `release_hold`.
5. To free the disk space, confirm, then call `roll_back` with `action` `delete`. After that there is nothing to go back to.
