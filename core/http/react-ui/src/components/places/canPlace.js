// Whether the person picks places for an add-on: it sends messages, and the
// server delivers to places.
export const canPlace = (view) => Boolean(view?.notificationDestinations && view.asks?.includes('connector.notify'))
