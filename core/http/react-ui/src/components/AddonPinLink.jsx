/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { NavLink } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Icon from './Icon'
import { apiUrl } from '../utils/basePath'

// The icon of a pinned add-on: its own image, or a named icon.
export function AddonPinIcon({ link, className }) {
  return link.source === 'builtin' || !link.icon
    ? <Icon name={link.iconName || 'puzzle'} className={className} aria-hidden="true" />
    : <img className={className} src={apiUrl(link.icon)} alt="" width="18" height="18" />
}

// A pinned add-on as a sidebar entry. label is the name the person gave it in
// nav.json; a collapsed sidebar shows the icon and names it in the tooltip.
export default function AddonPinLink({ link, label, fresh, collapsed, onClose }) {
  const { t } = useTranslation('nav')
  const title = label || (link.titleKey ? t(link.titleKey) : link.title)
  return (
    <div className="nav-pin" data-fresh={fresh}>
      <NavLink
        to={link.to}
        onClick={onClose}
        className={({ isActive }) => `nav-item${isActive ? ' active' : ''}${link.stopped ? ' nav-item--muted' : ''}`}
        title={collapsed ? title : undefined}
        data-testid="apps-pinned-link"
        data-app={link.id}
      >
        <AddonPinIcon link={link} className="nav-icon" />
        <span className="nav-label">{title}</span>
      </NavLink>
    </div>
  )
}
