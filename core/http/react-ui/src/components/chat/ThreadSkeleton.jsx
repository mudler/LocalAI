import { useTranslation } from 'react-i18next'

// The shape of a transcript while an existing chat is read: a question, an
// answer, another question. It takes the place the messages will take, and
// fades in after 200 ms so a fast read never flashes it.
export default function ThreadSkeleton() {
  const { t } = useTranslation('common')
  return (
    <div className="cx-skel" role="status" aria-busy="true" aria-label={t('status.loading')} data-testid="chat-thread-loading">
      <span className="skeleton cx-skel__ask" aria-hidden="true" />
      <span className="cx-skel__answer" aria-hidden="true">
        <span className="skeleton skeleton--line" />
        <span className="skeleton skeleton--line" />
        <span className="skeleton skeleton--line skeleton--w60" />
      </span>
      <span className="skeleton cx-skel__ask cx-skel__ask--short" aria-hidden="true" />
      <span className="cx-skel__answer" aria-hidden="true">
        <span className="skeleton skeleton--line" />
        <span className="skeleton skeleton--line skeleton--w40" />
      </span>
    </div>
  )
}
