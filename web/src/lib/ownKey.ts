// Own-property lookup for label and message tables. Server-supplied strings (error codes,
// messages, enum-like fields) are untrusted keys: a plain bracket read would return inherited
// members such as "constructor" (a function) or "__proto__" (Object.prototype), which then
// render as text or crash React. Use this helper for every table indexed by such a key.

/** The value stored under an own key of the table, or undefined. Inherited keys are never returned. */
export function ownValue<T>(table: Readonly<Record<string, T>>, key: string): T | undefined {
  return Object.hasOwn(table, key) ? table[key] : undefined;
}
