// The page frame: one left edge, one top padding and one of four widths.
//
//   width   default (no modifier): --page-max-default, 1600 px; lists,
//           overviews, dashboards and the detail of one record
//           narrow: --page-max-narrow, 760 px; one record or a short form
//           medium: --page-max-medium, 1080 px; settings, editors, reading
//           wide: --page-max-wide, 2000 px; workbenches (logs, traces, a
//           model catalogue)
//
// It renders the .page wrapper with at most one width modifier, so a page keeps
// the padding and the gutter of every other page. A width this list does not
// name is the default.
const MODIFIED = new Set(['narrow', 'medium', 'wide'])

export default function Page({ width = 'default', as: Tag = 'div', className = '', children, ...rest }) {
  const modifier = MODIFIED.has(width) ? ` page--${width}` : ''
  return (
    <Tag className={`page${modifier} ${className}`.trim()} {...rest}>
      {children}
    </Tag>
  )
}
