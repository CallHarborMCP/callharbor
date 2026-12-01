# CallHarbor design system

Source: `web/src/design/`. Components consume tokens; they do not hard-code colors.

## Tokens

`tokens.css` defines CSS custom properties on `:root`, selected by data attributes set on `<html>`:

- `data-theme`: `light` or `dark`. Resolved from the user's choice; `system` follows `prefers-color-scheme`.
- `data-preset`: `console` (default) or `harbor`.
- `data-accent`: `blue` (default), `teal`, `violet`, `green`.
- `data-density`: `comfortable` (default) or `compact`.

Spacing, radius, control size (44px minimum tap target) and motion durations are tokens. Reduced motion sets durations to 0.

## Appearance preferences

- Model and validation: `appearance.ts`. Unknown values fall back to defaults per field.
- Provider: `AppearanceProvider.tsx` applies attributes and follows OS scheme changes.
- Settings UI: `AppearanceSettings.tsx`, English-only copy.
- Storage: per user on the server (`GET`/`PUT /api/preferences/appearance`, table `user_preferences`). The choice follows the account across devices. `localStorage` holds only a per-user cache for the first paint and is overwritten by the server value on sign-in.

Limitation: preferences are not yet synced across devices. Server persistence needs a per-user preferences API, which is not implemented.

## Layout and responsiveness

- Desktop (above 768px): sidebar navigation.
- Phone and tablet (768px and below): fixed bottom navigation bar. Its six items sit in a 3 × 2 grid so every label stays whole and every target is at least 44px tall.
- No horizontal scrolling of the page; tested at 320, 360, 390, 768, 1024 and 1440px.
- Tables and card lists: the calls list renders one or the other, chosen by a media query at 768px (`useMediaQuery`), not by CSS hiding. Only the chosen layout is in the DOM.

## Navigation

- Sections are URL paths: `/` (dashboard), `/calls`, `/calls/{id}`, `/users` (administrators), `/profiles`, `/apps`, `/settings`. Back and forward work.
- Nav items are buttons in a `Sections` navigation landmark, with `aria-current="page"` on the active item.
- After a view change, focus moves to that view's h1.
- Non-administrators do not see Users. Opening `/users` shows a short "available to administrators" note.

## Stats

- Dashboard numbers come from one stats request per window (7 days, 30 days, all time). The window control uses `aria-pressed`.
- Connected calls and task success are separate figures. Connected means the call reached the recipient; it does not mean the task succeeded. Success rate counts only assessed calls, and shows "—" when none are assessed.
- Costs are grouped by currency and never summed across currencies. Confirmed and estimated costs are separate groups, and calls without cost data are counted in a note.

## Badges

- Status and outcome are text badges (`ch-badge`, with `ch-badge--{status}` and `ch-badge--outcome-{outcome}` modifiers). Color supports the text and never replaces it.
- Pending assessment is dashed, to read as "not yet known" rather than as a result.

## Table and card patterns

- Desktop table: `<caption>`, `<th scope="col">` headers, recipient as the only link in the row.
- Phone card list: each card is one link to the call, with title, number, time and duration, badges, and cost.
- Missing recipient reads "No recipient recorded". Timestamps use `<time dateTime>`.

## Accessibility

- Focus ring uses a token, 3px outline, visible on all interactive controls.
- Toggle groups use `aria-pressed`; the swatch buttons are labelled.
- Settings changes are announced through a polite live region. The calls list announces its count and "more calls loaded" the same way.
- axe checks (WCAG 2.0/2.1/2.2 A and AA) report no critical or serious violations on the settings screen in light and dark.

## Not yet covered

- Screenshot regression baselines are not stored; screenshots are generated for review only.
- Automated checks do not replace a visual review.
- Call transcript, recording and timeline are not part of this view (issue #85).
