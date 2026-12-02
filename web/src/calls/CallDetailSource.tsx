// Where the call detail sections read their data. The provider component is here; the context and
// hook are in callDetailContext.ts, and the owner and administrator sources in callDetailSources.ts.
// Both report failures as CallsApiError.

import type { ReactNode } from "react";
import type { CallDetailSource } from "./callDetailSources";
import { CallDetailSourceContext } from "./callDetailContext";

export type { CallDetailSource } from "./callDetailSources";

export function CallDetailSourceProvider({ source, children }: { readonly source: CallDetailSource; readonly children: ReactNode }) {
  return <CallDetailSourceContext.Provider value={source}>{children}</CallDetailSourceContext.Provider>;
}
