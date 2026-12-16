import { createContext } from 'react'

// The held add-on changes of the open chat that the person confirmed later, by
// operation ID (settledChanges). The host notes a confirmation from the
// approval frame at the end of the chat, after the turn that left the change
// waiting; the card of that turn reads this to draw the change as applied
// instead of waiting. The chat page provides it.
export const SettledChangesContext = createContext(null)
