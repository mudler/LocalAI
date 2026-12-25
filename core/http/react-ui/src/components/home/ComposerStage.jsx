// The message of a send, drawn on Home as the first bubble of the chat it
// opens (hooks/useComposerTransition.js). It is a picture of what comes: the
// chat page draws the real message a moment later, in the same place, so
// assistive technology is not told twice.
export default function ComposerStage({ stage }) {
  if (!stage) return null
  return (
    <div className="home-stage" aria-hidden="true">
      {stage.text && <div className="home-stage__bubble">{stage.text}</div>}
    </div>
  )
}
