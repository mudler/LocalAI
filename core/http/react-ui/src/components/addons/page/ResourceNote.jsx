/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Trans, useTranslation } from 'react-i18next'
import { resourceNoun } from '../../../addons/delegationModel'

// A sentence about a default of the add-on. It names the resources of an add-on
// that has a word for them (resource, from the delegation view) with the key
// named, and says the same with the key plain otherwise.
export default function ResourceNote({ resource, plain, named, id, testId }) {
  const { t, i18n } = useTranslation('addons')
  const word = resourceNoun(resource, i18n.language)
  return (
    <p className="ao-note" id={id} data-testid={testId}>
      {word
        ? <Trans t={t} i18nKey={named} values={{ noun: word.noun, plural: word.plural }} components={{ n: <bdi lang={word.lang} /> }} />
        : t(plain)}
    </p>
  )
}
