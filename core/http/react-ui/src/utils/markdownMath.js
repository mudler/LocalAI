// LaTeX math in rendered Markdown: $...$ inline and $$...$$ as a block, drawn
// by KaTeX. Kept apart from markdown.js (which pulls in the highlighter and the
// stylesheet) so the node unit tests can load it.
import markedKatex from 'marked-katex-extension'

// throwOnError: false keeps a malformed or half-streamed formula as its source
// in the error colour instead of failing the whole reply.
// nonStandard: false needs the closing $ to be followed by a space, punctuation
// or the end of the text, so prices such as "$5 and $10" stay plain text.
export function mathExtension() {
  return markedKatex({
    throwOnError: false,
    nonStandard: false,
    errorColor: 'var(--color-error)',
  })
}

// KaTeX puts the TeX source in <semantics><annotation> for screen readers and
// copy. DOMPurify drops both tags by default but keeps their text, which
// leaves the raw source inside <math>. Plain <annotation> holds text only (it
// is not an HTML integration point, unlike annotation-xml), so allowing it adds
// no way to run markup.
export const MATH_SANITIZE = {
  ADD_TAGS: ['semantics', 'annotation'],
  ADD_ATTR: ['encoding'],
}
