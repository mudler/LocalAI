# One chat button per addon

The shared puzzle-piece button hides which addons are available in chat. Replace it with one button per addon that contributes visible composer actions. Reuse the resolved addon icon and localized name. If the icon is missing or fails to load, show the first letter of the name rather than a broken image.

For one action, clicking the button runs that action directly. Use the addon name and action label as both the tooltip and accessible name (for example, “Tables: Select database”). For multiple actions, the button opens a menu containing only that addon's actions. Preserve action order, keyboard access, and existing action dispatch. Addons with no visible actions get no button. Other chat surfaces and the addon manifest format do not change.

Verify that Tables opens its database picker in one click, two contributors get separate buttons, and a multi-action menu contains no other addon's actions. Check the fallback with a missing icon and verify that no shared puzzle button appears.
