// The call detail source context and its hook. No components here, so react-refresh is satisfied.
// The provider is in CallDetailSource.tsx.

import { createContext, useContext } from "react";
import { ownerCallDetailSource, type CallDetailSource } from "./callDetailSources";

export const CallDetailSourceContext = createContext<CallDetailSource>(ownerCallDetailSource);

/** The data source for the call detail sections. The owner source unless a provider supplies another. */
export function useCallDetailSource(): CallDetailSource {
  return useContext(CallDetailSourceContext);
}
