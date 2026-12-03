import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Button, Segmented } from '../../ui'
import Icon from '../../Icon'
import { useLoadedModel } from '../../../hooks/useLoadedModel'
import { automaticDraft, readDraftLength, writeDraftLength } from '../../../utils/drafting'

// The draft length choice of the Drafting section. Automatic is the unset
// setting, so its words say what the loaded model reported for it, as the
// speed patch switches do.
export default function DraftLength({ schema, engine, model, values, commit, readOnly }) {
  const { t } = useTranslation('modelEditor')
  const { status, defaults } = useLoadedModel(model)
  const length = schema.drafting.length
  const { value, set } = readDraftLength(schema, values)
  const report = automaticDraft(defaults?.drafting)
  const name = (v) => t(`engineSettings.drafting.length.choices.${v}`, { defaultValue: v })

  let autoLabel = name(length.auto)
  if (report?.kind === 'auto' && report.count) autoLabel = t('engineSettings.drafting.length.auto.upTo', { count: report.count })
  if (report?.kind === 'other') autoLabel = t(`engineSettings.drafting.length.auto.${report.mode}`, { defaultValue: autoLabel })

  let about = t(`engineSettings.drafting.length.docs.${value}`, { defaultValue: '' })
  if (value === length.auto && report?.kind === 'auto') {
    about = report.count
      ? t('engineSettings.drafting.length.auto.drafts', { engine: engine.name, count: report.count })
      : t('engineSettings.drafting.length.auto.draftsNoCount', { engine: engine.name })
  }

  const change = (next) => {
    if (!readOnly) commit(draft => writeDraftLength(schema, draft, next))
  }

  return (
    <div className="dk-field rt-field" data-testid="rt-draft-length-field">
      <span className="dk-label" id="rt-draft-length-label">{t('engineSettings.drafting.length.label')}</span>
      <Segmented
        mode="radio"
        labelledBy="rt-draft-length-label"
        value={value}
        options={length.choices.map(v => ({ id: v, label: v === length.auto ? autoLabel : name(v), disabled: readOnly }))}
        onChange={change}
        itemTestId="rt-draft-length-"
        testId="rt-draft-length"
      />
      {set && (
        <p className="rt-override" data-testid="rt-draft-length-override">
          <span>{t('engineSettings.drafting.length.override', { mode: name(value) })}</span>
          {!readOnly && (
            <Button size="sm" variant="ghost" icon="undo" onClick={() => change(length.auto)} data-testid="rt-draft-length-automatic">
              {t('engineSettings.patches.backToAutomatic')}
            </Button>
          )}
        </p>
      )}
      <div className="dk-hint rt-field__hint">
        <code className="rt-flag rt-flag--hint">{length.item.option}</code>
        <span data-testid="rt-draft-length-about">{about}</span>
      </div>
      {report?.kind === 'other' && report.flag && !set && (
        <p className="rt-override rt-override--note" data-testid="rt-draft-length-flag">
          <Icon name="info" />
          <span>{t('engineSettings.drafting.length.auto.flag')}</span>
        </p>
      )}
      {status === 'unloaded' && (
        <p className="rt-override rt-override--note" data-testid="rt-draft-length-not-loaded">
          <Icon name="info" />
          <span>{t('engineSettings.drafting.length.notLoaded')}</span>
        </p>
      )}
    </div>
  )
}
