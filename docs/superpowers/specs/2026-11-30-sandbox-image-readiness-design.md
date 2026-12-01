# Prepare sandbox images before the first command

The first command can spend its turn downloading and converting a guest image. Move that work earlier without delaying ordinary chat or downloading every profile.

## When to prepare an image

- When the Sandbox add-on starts after enablement, prepare the default profile in the background on the machine that runs the add-on. Do not wait for the image before accepting chat requests. A backend that does not use a guest image does nothing.
- When a user selects an optional profile, start preparation after the server accepts the selection and checks policy. Opening the picker or viewing a profile does not start a download. Preparation does not start a sandbox or execute a command.
- Use the existing image delivery and cache. A concurrent selection or command that needs the same digest shares the pull. A cached image needs no download. Keep upgrade preparation, pinning, retry limits and explicit fallback notices intact.

## What the user sees

Use the picker's existing status wording and indicator inside the existing tool-call row, only while that call waits for its image. For example: “Preparing the Media image, 40%.” Show no percentage if the backend cannot measure progress. Once ready, return the row to its normal execution state. Clear the preparation indicator on cancellation, failure or fallback. A background pull alone must not make a chat look busy. No banner or modal.

## Acceptance checks

Use a slow fake image cache to verify that enablement returns before preparation finishes, a call joins an active pull, and repeated selection results in one download. Check cached, denied-profile and host-backend cases without network access. Exercise the tool row with a waiting call and an unrelated call: only the waiter shows progress, and a late update cannot overwrite a completed call. Verify that a failed optional pull retains the existing fallback notice.
