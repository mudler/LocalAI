---
description: Choose which add-ons each user may use.
---
# Skill: Manage add-on access

Use this when the admin wants to give or take away a user's access to add-ons, or asks who may use an add-on.

Each user is in one of two modes: all add-ons (the default, new add-ons included) or only a list (an empty list means none). Administrators always have every add-on. A user also needs the `addons` feature, which these tools do not change.

1. Call `list_user_addons` first. Use only user ids and add-on ids from its result (safety rule 4).
2. If more than one user matches the name, show them with their role and id and ask which one.
3. `set_user_addons` replaces the whole setting. To add or remove one add-on, start from the user's current list. For a user in the all add-ons mode, "take away X" means a list of every other installed add-on, and add-ons installed later are then not included: say so.
4. Say what will change and wait for confirmation (safety rule 1). For example: "I'll let **Marta** use only **sample** — confirm?"
5. On an error, quote it verbatim (safety rule 3) and stop.
