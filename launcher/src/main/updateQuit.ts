// The quit half of "Restart to update" on macOS and Windows. No Electron import.
//
// Squirrel.Mac's quitAndInstall closes every window and installs once they are
// gone. The window close handler hides the window while a tray exists, unless
// the app is already quitting. So the app must be marked as quitting before the
// call, or the window never closes and the install never starts.

export interface QuitAndInstallDeps {
  /** Stops the server. */
  beforeQuit(): Promise<void>
  /** Marks the app as quitting, so the window close handler lets the window close. Does not exit. */
  markQuitting(): void
  /** Undoes markQuitting when the install did not go through. */
  clearQuitting(): void
  quitAndInstall(): void
}

export async function quitAndInstallUpdate(d: QuitAndInstallDeps): Promise<void> {
  await d.beforeQuit()
  d.markQuitting()
  try {
    d.quitAndInstall()
  } catch (error) {
    d.clearQuitting()
    throw error
  }
}
