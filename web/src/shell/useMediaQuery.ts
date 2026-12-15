import { useSyncExternalStore } from "react";

/** Phone and tablet layouts apply at this width and below. Must match the CSS breakpoint. */
export const PHONE_QUERY = "(max-width: 768px)";

/**
 * Whether a media query currently matches. Without matchMedia (for example in
 * a test environment) it reports false, which selects the desktop layout.
 */
export function useMediaQuery(query: string): boolean {
  return useSyncExternalStore(
    (onChange) => {
      if (typeof window.matchMedia !== "function") return () => undefined;
      const list = window.matchMedia(query);
      list.addEventListener("change", onChange);
      return () => list.removeEventListener("change", onChange);
    },
    () => typeof window.matchMedia === "function" && window.matchMedia(query).matches,
    () => false,
  );
}
