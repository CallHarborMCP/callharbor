// History API navigation for the signed-in shell. navigate() pushes a URL and
// then dispatches a popstate event, so the shell has one place that reads the
// location: its popstate listener. Components never read window.location for
// rendering; they receive the route from the shell.

/** Pushes a same-origin path and tells the shell that the location changed. */
export function navigate(url: string): void {
  window.history.pushState(null, "", url);
  window.dispatchEvent(new PopStateEvent("popstate", { state: null }));
}

/**
 * Replaces the current entry without adding history. Used for filter state on
 * the calls list, where the section and call id do not change, so the shell
 * needs no notification.
 */
export function replaceLocation(url: string): void {
  window.history.replaceState(null, "", url);
}

/**
 * Replaces the current entry and tells the shell, so a legacy address (for
 * example /users) becomes its new address without leaving a history entry.
 */
export function redirectLocation(url: string): void {
  window.history.replaceState(null, "", url);
  window.dispatchEvent(new PopStateEvent("popstate", { state: null }));
}
