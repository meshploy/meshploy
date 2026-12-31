export const day = 864e5

/** How long a new key lasts unless told otherwise. */
export const DEFAULT_DAYS = 90

/** The end a new key gets unless told otherwise. */
export const defaultExpiry = () => new Date(Date.now() + DEFAULT_DAYS * day).toISOString()
