import { useTranslation } from 'react-i18next'
import { PATCHES_SET } from '../../../utils/engineSettings'
// eslint-disable-next-line no-unused-vars
import ProfileChoice from './ProfileChoice'
import { useProfileSet } from './useProfileSet'

// The patches change no memory figure, so the choice has no estimate.
const NO_ESTIMATES = { answers: {}, status: 'idle' }

// The one choice at the top of the LocalAI speed patches group: Recommended
// (no switch is set, so each patch does what its own default says) or
// Upstream llama.cpp (every switch off). Switches set one by one read as
// Custom, and Custom changes nothing.
//
//   schema    the normalized schema (patchProfiles)
//   values    the editor's flat values
//   onPick    (profile) => void; applies the profile like a preset
//   readOnly  draw the choice without any way to change it
export default function PatchesProfile({ schema, values, onPick, readOnly = false }) {
  const { t } = useTranslation('modelEditor')
  const state = useProfileSet({
    t, set: PATCHES_SET, schema, values, profiles: schema.patchProfiles, estimates: NO_ESTIMATES, hasEstimate: false,
    customInChoice: true, onPick, readOnly, noMemory: true,
  })
  return (
    <div className="rt-patches__profile">
      <ProfileChoice t={t} testId="rt-patches" title={t('engineSettings.patches.title')} state={state} />
    </div>
  )
}
