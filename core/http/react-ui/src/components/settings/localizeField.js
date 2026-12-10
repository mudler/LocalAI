import { getValue } from '../../utils/settingsSchema'
import { sizeConversion } from '../../utils/storageReclaim'

// A setting whose words are translated (the Storage group) in the person's
// language. `t` is the admin namespace. A field without `i18n` is returned as
// it is.
export function localizeField(field, t) {
  if (!field.i18n) return field
  const base = `storage.fields.${field.i18n}`
  return {
    ...field,
    label: t(`${base}.label`),
    desc: t(`${base}.desc`),
    where: t('storage.group.label'),
    placeholder: field.placeholderKey ? t(`storage.placeholder.${field.placeholderKey}`) : field.placeholder,
    // Under a size field: what it reads as in the way this UI counts bytes.
    extra: (settings) => {
      const conversion = sizeConversion(field, getValue(field, settings))
      return conversion ? t('storage.conversion', conversion) : null
    },
  }
}
