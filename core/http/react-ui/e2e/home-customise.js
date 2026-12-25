// Helpers for specs of the Home page: the layout editor is reached through the
// Customise panel (the loose "Edit layout" and "Ask the assistant" buttons are gone).

export async function openCustomise(page) {
  const panel = page.getByTestId('home-customise-panel')
  if (!(await panel.isVisible())) await page.getByTestId('home-customise').click()
  return panel
}

export async function openLayoutEditor(page) {
  await openCustomise(page)
  await page.getByTestId('home-customise-layout-editor').click()
}
