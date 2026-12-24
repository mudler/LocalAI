// eslint-disable-next-line no-unused-vars -- used in JSX
import { Link, useLocation } from 'react-router-dom'
import { useAuth } from '../../context/AuthContext'
import { fromState } from '../../utils/editorNav'
import { modelPath } from '../../utils/entityLinks'
import { resetWalk } from '../../utils/modelWalk'

// A model by name, wherever a view prints one. An admin gets a link to the
// model's page. That page is for admins only, so anyone else gets the plain
// name, not a link that sends them back to the home page.
//
//   from   the name of the calling page, for "Back to <from>"
export default function ModelRef({ name, from, className = '', children, ...rest }) {
  const { isAdmin } = useAuth()
  const location = useLocation()
  if (!isAdmin) return <span className={className || undefined} {...rest}>{children ?? name}</span>
  return (
    // A list published by the Models page must not give this visit its arrows.
    <Link className={`entity-ref ${className}`.trim()} to={modelPath(name)} state={fromState(location, from)} onClick={resetWalk} {...rest}>
      {children ?? name}
    </Link>
  )
}
