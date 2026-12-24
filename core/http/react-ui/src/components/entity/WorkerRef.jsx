// eslint-disable-next-line no-unused-vars -- used in JSX
import { Link } from 'react-router-dom'
import { useAuth } from '../../context/AuthContext'
import { workerPath } from '../../utils/entityLinks'

// A worker by name: a link to its page for an admin, plain text for anyone
// else. `bare` leaves the look to the class the caller passes.
export default function WorkerRef({ id, name, bare = false, className = '', children, ...rest }) {
  const { isAdmin } = useAuth()
  const content = children ?? name ?? id
  if (!isAdmin) return <span className={className || undefined} {...rest}>{content}</span>
  return (
    <Link className={`${bare ? '' : 'entity-ref '}${className}`.trim()} to={workerPath(id)} {...rest}>
      {content}
    </Link>
  )
}
