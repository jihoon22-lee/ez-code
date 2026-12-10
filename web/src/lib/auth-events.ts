// The link between the REST helper and the store for "the API answered 401".
// Its own module: `api` cannot import the store (the store imports `api`).

let handler: (() => void) | null = null;

/** Registers what happens when the app's API answers 401 (the store checks whether the browser session ended). */
export function onUnauthorized(next: (() => void) | null) {
  handler = next;
}

/** Called by `api` for a 401 its caller does not handle itself. */
export function reportUnauthorized() {
  handler?.();
}
