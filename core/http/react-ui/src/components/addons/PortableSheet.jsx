// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- this config does not count JSX references */
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import { PortablePanel } from './PortableRecovery'

// The sheet of the Add-ons page for the portable backup of every installed
// add-on: the same panel as the page of one add-on, in its "many" mode. The
// page owns the open state, so a list that reloads does not close the sheet.
export default function PortableSheet({ api, refresh, onClose }) {
  const { t } = useTranslation('addons')
  return (
    <SideSheet wide title={t('portable.manyTitle')} onClose={onClose} closeLabel={t('catalog.close')}
      labelId="portable-sheet-title" testId="portable-sheet" bodyClass="ao-pt-sheet">
      <PortablePanel api={api} refresh={refresh} />
    </SideSheet>
  )
}
