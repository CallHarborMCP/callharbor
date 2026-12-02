// Loading state for one call detail section. Each section owns its request, so a
// slow or failed section never blocks the others. Requests are aborted when the
// section unmounts, when its key changes, and when Retry starts a new attempt.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { CallsApiError } from "./api";

export type SectionState<T> =
  | { readonly kind: "loading" }
  | { readonly kind: "error"; readonly code: string }
  | { readonly kind: "ready"; readonly value: T };

export interface SectionLoad<T> {
  readonly state: SectionState<T>;
  readonly retry: () => void;
}

/**
 * Error code of a failed request. CallsApiError and AdminApiError both carry a string code;
 * anything else is reported as internal.
 */
export function errorCodeOf(caught: unknown): string {
  if (caught instanceof CallsApiError) return caught.code;
  if (caught instanceof Error && "code" in caught && typeof caught.code === "string") return caught.code;
  return "internal";
}

/** Loads one value for a key. The loader is read through a ref, so inline closures do not refetch. */
export function useSectionLoad<T>(key: string, load: (signal: AbortSignal) => Promise<T>): SectionLoad<T> {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<SectionState<T>>({ kind: "loading" });
  const loader = useRef(load);
  useLayoutEffect(() => {
    loader.current = load;
  });

  useEffect(() => {
    const controller = new AbortController();
    loader
      .current(controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) setState({ kind: "ready", value });
      })
      .catch((caught: unknown) => {
        if (!controller.signal.aborted) setState({ kind: "error", code: errorCodeOf(caught) });
      });
    return () => controller.abort();
  }, [key, attempt]);

  const retry = useCallback(() => {
    setState({ kind: "loading" });
    setAttempt((count) => count + 1);
  }, []);

  return { state, retry };
}

export type PagedState<P> =
  | { readonly kind: "loading" }
  | { readonly kind: "error"; readonly code: string }
  | {
      readonly kind: "ready";
      readonly pages: readonly P[];
      /** Empty on the last page. */
      readonly nextCursor: string;
      readonly loadingMore: boolean;
      /** Code of a failed "Load more" request. The pages already shown stay visible. */
      readonly moreError: string | null;
    };

export interface PagedLoad<P> {
  readonly state: PagedState<P>;
  readonly retry: () => void;
  readonly loadMore: () => void;
}

/**
 * Loads cursor-paged results. The first page loads on mount; loadMore appends the
 * next page while the cursor is set. A failed page does not discard earlier pages.
 */
export function usePagedSection<P>(
  key: string,
  fetchPage: (cursor: string | undefined, signal: AbortSignal) => Promise<P>,
  nextCursorOf: (page: P) => string,
): PagedLoad<P> {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<PagedState<P>>({ kind: "loading" });
  const latest = useRef({ fetchPage, nextCursorOf });
  const moreRequest = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    latest.current = { fetchPage, nextCursorOf };
  });

  useEffect(() => {
    const controller = new AbortController();
    latest.current
      .fetchPage(undefined, controller.signal)
      .then((page) => {
        if (controller.signal.aborted) return;
        setState({
          kind: "ready",
          pages: [page],
          nextCursor: latest.current.nextCursorOf(page),
          loadingMore: false,
          moreError: null,
        });
      })
      .catch((caught: unknown) => {
        if (!controller.signal.aborted) setState({ kind: "error", code: errorCodeOf(caught) });
      });
    return () => {
      controller.abort();
      moreRequest.current?.abort();
      moreRequest.current = null;
    };
  }, [key, attempt]);

  const loadMore = useCallback(() => {
    if (state.kind !== "ready" || state.loadingMore || state.nextCursor === "") return;
    const cursor = state.nextCursor;
    moreRequest.current?.abort();
    const controller = new AbortController();
    moreRequest.current = controller;
    setState({ ...state, loadingMore: true, moreError: null });
    latest.current
      .fetchPage(cursor, controller.signal)
      .then((page) => {
        if (controller.signal.aborted) return;
        setState((previous) =>
          previous.kind === "ready"
            ? {
                ...previous,
                pages: [...previous.pages, page],
                nextCursor: latest.current.nextCursorOf(page),
                loadingMore: false,
              }
            : previous,
        );
      })
      .catch((caught: unknown) => {
        if (controller.signal.aborted) return;
        setState((previous) =>
          previous.kind === "ready" ? { ...previous, loadingMore: false, moreError: errorCodeOf(caught) } : previous,
        );
      });
  }, [state]);

  const retry = useCallback(() => {
    setState({ kind: "loading" });
    setAttempt((count) => count + 1);
  }, []);

  return { state, retry, loadMore };
}

/** User-facing sentence for a section error. Every code the client can produce has one. */
export function sectionErrorMessage(code: string): string {
  switch (code) {
    case "network":
      return "The server could not be reached. Check your connection and try again.";
    case "unauthenticated":
      return "Your session has ended. Sign in again.";
    case "forbidden":
      return "Only administrators can read call content.";
    default:
      return "Something went wrong. Try again.";
  }
}
